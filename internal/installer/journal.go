package installer

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/lu-zhengda/updater/internal/checker"
	"github.com/lu-zhengda/updater/internal/procs"
	"golang.org/x/sys/unix"
	"howett.net/plist"
)

var (
	// ErrInstallBusy means another process is still updating the same app.
	ErrInstallBusy = errors.New("another update of this app is still running")
	// ErrAppOpened means the app started during the swap, so the swap was undone.
	ErrAppOpened = errors.New("the app was opened during the update; quit it and try again")
	// ErrRestored means an outside installer lost or broke the app and the
	// previous version was put back.
	ErrRestored = errors.New("the previous version was put back")
	// ErrAppDamaged means the app is missing or broken and could not be put back.
	ErrAppDamaged = errors.New("the app is missing or damaged and must be reinstalled")
)

const (
	stagePrefix   = ".updater-staging-"
	staleStageAge = 24 * time.Hour
)

var (
	toolExitWait = 30 * time.Second
	checkpoint   = func(string) {}
)

// InstallsDir returns the folder that records unfinished installs.
// It is a variable so tests can override it.
var InstallsDir = func() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".local", "share", "updater", "installs")
}

type health int

const (
	healthMissing health = iota
	healthPresent
	healthRunnable
	healthSigned
)

func bundleHealth(ctx context.Context, path string) (health, error) {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return healthMissing, nil
	}
	if err != nil {
		return healthMissing, err
	}
	if !info.IsDir() || !runnableBundle(path) {
		return healthPresent, nil
	}
	err = exec.CommandContext(ctx, "/usr/bin/codesign", "--verify", "--deep", path).Run()
	if err == nil {
		return healthSigned, nil
	}
	if exit, ok := errors.AsType[*exec.ExitError](err); ok && exit.ExitCode() > 0 {
		return healthRunnable, nil
	}
	return healthMissing, fmt.Errorf("could not check %s: %w", path, err)
}

func runnableBundle(path string) bool {
	data, err := os.ReadFile(filepath.Join(path, "Contents", "Info.plist"))
	if err != nil {
		return false
	}
	var info struct {
		ID         string `plist:"CFBundleIdentifier"`
		Executable string `plist:"CFBundleExecutable"`
	}
	if _, err := plist.Unmarshal(data, &info); err != nil || info.ID == "" {
		return false
	}
	name := info.Executable
	if name == "" {
		name = strings.TrimSuffix(filepath.Base(path), ".app")
	}
	binary, err := os.Stat(filepath.Join(path, "Contents", "MacOS", name))
	return err == nil && binary.Mode().IsRegular() && binary.Size() > 0
}

type install struct {
	App    string `json:"app"`
	Name   string `json:"name"`
	Cask   string `json:"cask,omitempty"`
	Stage  string `json:"stage"`
	Bundle string `json:"bundle"`
	Health health `json:"health"`
	Tool   bool   `json:"tool,omitempty"`

	record string
	lock   *os.File
}

func (in *install) incoming() string { return filepath.Join(in.Stage, "new", in.Bundle) }
func (in *install) ready() string    { return filepath.Join(in.Stage, "ready", in.Bundle) }

func recordPath(app string) string {
	sum := sha256.Sum256([]byte(app))
	return filepath.Join(InstallsDir(), hex.EncodeToString(sum[:8])+".json")
}

func lockRecord(record string) (*os.File, error) {
	name := record + ".lock"
	for {
		f, err := os.OpenFile(name, os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			return nil, err
		}
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			_ = f.Close()
			if errors.Is(err, syscall.EWOULDBLOCK) {
				return nil, ErrInstallBusy
			}
			return nil, err
		}
		held, heldErr := f.Stat()
		current, currentErr := os.Stat(name)
		if heldErr == nil && currentErr == nil && os.SameFile(held, current) {
			return f, nil
		}
		_ = f.Close()
	}
}

func (in *install) unlock() {
	_ = os.Remove(in.lock.Name())
	_ = in.lock.Close()
}

func beginInstall(ctx context.Context, runner checker.CmdRunner, target AppBundle, bundle string, tool bool) (*install, error) {
	app := target.Path
	if resolved, err := filepath.EvalSymlinks(app); err == nil {
		app = resolved
	}
	if err := os.MkdirAll(InstallsDir(), 0o700); err != nil {
		return nil, fmt.Errorf("could not record the update: %w", err)
	}
	record := recordPath(app)
	lock, err := lockRecord(record)
	if err != nil {
		return nil, err
	}
	if earlier, err := loadInstall(record); err == nil {
		if _, err := earlier.resume(ctx, runner); err != nil {
			_ = lock.Close()
			return nil, err
		}
	}
	suffix := make([]byte, 6)
	_, _ = rand.Read(suffix)
	if bundle == "" {
		bundle = filepath.Base(app)
	}
	in := &install{
		App: app, Name: target.Name, Cask: target.Cask, Bundle: bundle, Tool: tool,
		Stage:  filepath.Join(filepath.Dir(app), stagePrefix+hex.EncodeToString(suffix)),
		record: record, lock: lock,
	}
	if in.Health, err = bundleHealth(ctx, app); err != nil {
		in.unlock()
		return nil, err
	}
	if err := in.save(); err != nil {
		in.unlock()
		return nil, fmt.Errorf("could not record the update: %w", err)
	}
	checkpoint("recorded")
	removeStaleStages(filepath.Dir(app))
	if err := os.MkdirAll(filepath.Join(in.Stage, "new"), 0o700); err != nil {
		in.cleanUp()
		in.unlock()
		if errors.Is(err, os.ErrPermission) {
			return nil, fmt.Errorf("%w: %w", ErrAppManagement, err)
		}
		return nil, fmt.Errorf("failed to create app staging directory: %w", err)
	}
	checkpoint("staging")
	return in, nil
}

func loadInstall(record string) (*install, error) {
	data, err := os.ReadFile(record)
	if err != nil {
		return nil, err
	}
	in := &install{record: record}
	if err := json.Unmarshal(data, in); err != nil {
		return nil, err
	}
	if recordPath(in.App) != record || filepath.Dir(in.Stage) != filepath.Dir(in.App) ||
		!strings.HasPrefix(filepath.Base(in.Stage), stagePrefix) || filepath.Base(in.Bundle) != in.Bundle {
		return nil, fmt.Errorf("invalid install record %s", record)
	}
	return in, nil
}

func (in *install) save() error {
	data, err := json.Marshal(in)
	if err != nil {
		return err
	}
	temp := in.record + ".tmp"
	f, err := os.OpenFile(temp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	err = errors.Join(err, f.Sync(), f.Close())
	if err == nil {
		err = os.Rename(temp, in.record)
	}
	if err != nil {
		_ = os.Remove(temp)
		return err
	}
	syncDir(filepath.Dir(in.record))
	return nil
}

func (in *install) markReady() error {
	checkpoint("copied")
	err := filepath.WalkDir(in.Stage, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() {
			return err
		}
		f, err := os.Open(path)
		if errors.Is(err, os.ErrPermission) {
			return nil
		}
		if err != nil {
			return err
		}
		return errors.Join(unix.Fsync(int(f.Fd())), f.Close())
	})
	if err != nil {
		return fmt.Errorf("could not write the staged app to disk: %w", err)
	}
	if err := os.Rename(filepath.Join(in.Stage, "new"), filepath.Join(in.Stage, "ready")); err != nil {
		return err
	}
	syncDir(in.Stage)
	checkpoint("ready")
	return nil
}

func (in *install) exchange() error {
	if err := unix.RenamexNp(in.ready(), in.App, unix.RENAME_SWAP); err != nil {
		return err
	}
	syncDir(filepath.Dir(in.App))
	return nil
}

func (in *install) commit(ctx context.Context, original os.FileInfo) (keep bool, err error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Minute)
	defer cancel()
	want, err := bundleHealth(ctx, in.ready())
	if err != nil {
		return false, err
	}
	candidate, err := os.Stat(in.ready())
	if err != nil {
		return false, err
	}
	checkpoint("swap")
	current, err := os.Stat(in.App)
	if err != nil {
		return false, fmt.Errorf("the installed app is no longer there: %w", err)
	}
	if !os.SameFile(original, current) {
		return false, fmt.Errorf("%s changed during the update; try again", filepath.Base(in.App))
	}
	if err := in.exchange(); err != nil {
		if errors.Is(err, os.ErrPermission) {
			return false, fmt.Errorf("%w: %w", ErrAppManagement, err)
		}
		return false, fmt.Errorf("failed to swap app bundle: %w", err)
	}
	checkpoint("swapped")
	if procs.InBundle(in.ready(), 0) > 0 && procs.InBundle(in.App, 0) == 0 {
		return in.undo("the app was opened during the update", ErrAppOpened)
	}
	placed, statErr := os.Stat(in.App)
	got, err := bundleHealth(ctx, in.App)
	if err == nil && (statErr != nil || !os.SameFile(candidate, placed) || got < want) {
		err = errors.New("the installed copy is not the verified download")
	}
	if err != nil {
		return in.undo(fmt.Sprintf("the new version failed its check: %v", err), fmt.Errorf("the new version failed its check and %w: %w", ErrRestored, err))
	}
	checkpoint("verified")
	return procs.InBundle(in.ready(), 0) > 0, nil
}

func (in *install) undo(cause string, undone error) (keep bool, err error) {
	if err := in.exchange(); err != nil {
		return true, &installError{err: fmt.Errorf("%s; could not put the previous version back: %w", cause, err), mayHaveModified: true}
	}
	return false, undone
}

func (in *install) settle(ctx context.Context, runner checker.CmdRunner) (restored bool, err error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Minute)
	defer cancel()
	now, err := bundleHealth(ctx, in.App)
	if err != nil {
		return false, err
	}
	removed := now == healthMissing && (!in.Tool || (in.Cask != "" && checker.CaskDroppedApp(ctx, runner, in.Cask, in.App)))
	if removed || now >= max(in.Health, healthPresent) {
		_ = in.finish()
		return false, nil
	}
	saved, err := bundleHealth(ctx, in.ready())
	if err != nil {
		return false, err
	}
	if saved < max(in.Health, healthPresent) {
		_ = in.finish()
		return false, ErrAppDamaged
	}
	if now == healthMissing {
		err = unix.RenamexNp(in.ready(), in.App, unix.RENAME_EXCL)
		syncDir(filepath.Dir(in.App))
	} else {
		err = in.exchange()
	}
	if err != nil {
		return false, fmt.Errorf("%w: %w; a copy is in %s", ErrAppDamaged, err, in.Stage)
	}
	checkpoint("restored")
	_ = in.finish()
	return true, nil
}

func (in *install) finish() error {
	err := os.Rename(filepath.Join(in.Stage, "ready"), filepath.Join(in.Stage, "old"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	checkpoint("discarding")
	if err := removeStage(in.Stage); err != nil {
		return err
	}
	checkpoint("discarded")
	if err := os.Remove(in.record); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (in *install) cleanUp() {
	if err := in.finish(); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "  could not remove app staging directory %s: %v\n", in.Stage, err)
	}
}

func removeStage(stage string) error {
	err := os.RemoveAll(stage)
	if err == nil {
		return nil
	}
	_ = filepath.WalkDir(stage, func(path string, entry fs.DirEntry, walkErr error) error {
		if entry != nil && entry.IsDir() {
			_ = os.Chmod(path, 0o700)
		}
		return nil
	})
	return os.RemoveAll(stage)
}

func removeStaleStages(dir string) {
	stages, _ := filepath.Glob(filepath.Join(dir, stagePrefix+"*"))
	if len(stages) == 0 {
		return
	}
	recorded := map[string]bool{}
	for _, record := range installRecords() {
		if in, err := loadInstall(record); err == nil {
			recorded[in.Stage] = true
		}
	}
	for _, stage := range stages {
		info, err := os.Lstat(stage)
		if err != nil || recorded[stage] || !info.IsDir() || time.Since(info.ModTime()) < staleStageAge {
			continue
		}
		if owner, ok := info.Sys().(*syscall.Stat_t); ok && int(owner.Uid) == os.Getuid() && procs.InBundle(stage, 0) == 0 {
			_ = removeStage(stage)
		}
	}
}

func installRecords() []string {
	records, _ := filepath.Glob(filepath.Join(InstallsDir(), "*.json"))
	return records
}

func syncDir(dir string) {
	if f, err := os.Open(dir); err == nil {
		_ = f.Sync()
		_ = f.Close()
	}
}

// AppBundle names an installed app that is about to be updated.
type AppBundle struct {
	Path, Name, Cask string
}

// KeepCopy runs an installer Updater does not control, such as brew or mas,
// with a complete copy of the app beside it. When the installer leaves the app
// missing or broken, the copy goes back and the error wraps ErrRestored. The
// copy also survives a crash, and Recover finishes the job. An unattended
// update does not start when no copy can be made.
func (inst *Installer) KeepCopy(ctx context.Context, target AppBundle, run func() error) error {
	if inst == nil || target.Path == "" {
		return run()
	}
	// platform: a cask that links its app out of the Caskroom replaces the folder the link points to.
	if app, err := filepath.EvalSymlinks(target.Path); err != nil || strings.Contains(app, "/Caskroom/") {
		return run()
	}
	in, err := beginInstall(ctx, inst.runner, target, "", true)
	if errors.Is(err, ErrInstallBusy) || errors.Is(err, ErrAppDamaged) {
		return err
	}
	var tool *os.File
	if err == nil {
		defer in.unlock()
		if tool, err = in.copyInstalled(ctx); err != nil {
			in.cleanUp()
		}
	}
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !inst.AllowAuthorizationPrompt {
			return fmt.Errorf("could not keep a copy of %s, so it was not updated: %w", target.Name, err)
		}
		_, _ = fmt.Fprintf(os.Stderr, "  warning: could not keep a copy of %s: %v\n", target.Name, err)
		return run()
	}
	defer func() { _ = tool.Close() }()
	checkpoint("tool")
	runErr := run()
	_ = tool.Close()
	checkpoint("tool done")
	if runErr != nil {
		for deadline := time.Now().Add(toolExitWait); in.toolRunning(); time.Sleep(50 * time.Millisecond) {
			if time.Now().After(deadline) {
				return fmt.Errorf("%w; its installer is still running", runErr)
			}
		}
	}
	restored, err := in.settle(ctx, inst.runner)
	switch {
	case restored && runErr != nil:
		return fmt.Errorf("%w; %w", runErr, ErrRestored)
	case restored:
		return fmt.Errorf("the installer finished without a working app; %w", ErrRestored)
	case err != nil:
		return errors.Join(runErr, err)
	default:
		return runErr
	}
}

func (in *install) copyInstalled(ctx context.Context) (*os.File, error) {
	if out, err := exec.CommandContext(ctx, "/bin/cp", "-ac", in.App, in.incoming()).CombinedOutput(); err != nil {
		return nil, fmt.Errorf("%s: %w", strings.TrimSpace(string(out)), err)
	}
	if in.Health >= healthRunnable && !runnableBundle(in.incoming()) {
		return nil, errors.New("the copy is incomplete")
	}
	if err := in.markReady(); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(in.Stage, "tool"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
	if err == nil {
		// platform: a child keeps this flock only when it inherits the descriptor.
		_, err = unix.FcntlInt(f.Fd(), unix.F_SETFD, 0)
	}
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

func (in *install) toolRunning() bool {
	f, err := os.Open(filepath.Join(in.Stage, "tool"))
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	return errors.Is(syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB), syscall.EWOULDBLOCK)
}

func (in *install) resume(ctx context.Context, runner checker.CmdRunner) (bool, error) {
	if _, err := os.Stat(filepath.Dir(in.App)); err != nil {
		return false, err
	}
	if in.toolRunning() || procs.InBundle(in.ready(), 0) > 0 {
		return false, ErrInstallBusy
	}
	return in.settle(ctx, runner)
}

// Recovery reports an app that an interrupted update had left missing or broken.
type Recovery struct {
	Name, Path, Cask string
	Restored         bool
	Err              error
}

// Recover finishes or undoes installs that a crash or power loss interrupted.
// It skips installs that another process is still running. The result lists only
// apps that were put back or that need to be reinstalled.
func Recover(ctx context.Context, runner checker.CmdRunner) []Recovery {
	var recovered []Recovery
	for _, record := range installRecords() {
		lock, err := lockRecord(record)
		if err != nil {
			continue
		}
		in, err := loadInstall(record)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				_ = os.Remove(record)
			}
			in = &install{}
			in.lock = lock
			in.unlock()
			continue
		}
		in.lock = lock
		restored, err := in.resume(ctx, runner)
		in.unlock()
		if restored || errors.Is(err, ErrAppDamaged) {
			recovered = append(recovered, Recovery{Name: in.Name, Path: in.App, Cask: in.Cask, Restored: restored, Err: err})
		}
	}
	return recovered
}

// RestoreCopy puts the app bundle saved at backup back at path in one step.
func RestoreCopy(ctx context.Context, runner checker.CmdRunner, backup, path string) error {
	in, err := beginInstall(ctx, runner, AppBundle{Path: path, Name: strings.TrimSuffix(filepath.Base(path), ".app")}, filepath.Base(path), false)
	if err != nil {
		return err
	}
	defer in.unlock()
	keep := false
	defer func() {
		if !keep {
			in.cleanUp()
		}
	}()
	if _, err := runner.Run(ctx, "cp", "-a", backup, in.incoming()); err != nil {
		return err
	}
	saved, err := bundleHealth(ctx, in.incoming())
	if err != nil {
		return err
	}
	if saved < healthRunnable {
		return errors.New("the backup is incomplete")
	}
	if err := in.markReady(); err != nil {
		return err
	}
	original, err := os.Stat(in.App)
	if errors.Is(err, os.ErrNotExist) {
		checkpoint("swap")
		return unix.RenamexNp(in.ready(), in.App, unix.RENAME_EXCL)
	}
	if err != nil {
		return err
	}
	keep, err = in.commit(ctx, original)
	return err
}
