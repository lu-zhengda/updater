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
	"slices"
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
	// ErrDiskSpace means an unattended update did not start on a nearly full disk.
	ErrDiskSpace = errors.New("not enough free disk space")

	errAppChanged       = errors.New("the app changed during the update; try again")
	errNotJournal       = errors.New("not an install record filename")
	ErrRecordUnreadable = errors.New("the record of an earlier update cannot be read")
	errRecordInvalid    = fmt.Errorf("%w: invalid install record", ErrRecordUnreadable)
)

const stagePrefix = ".updater-staging-"

var (
	toolExitWait        = 30 * time.Second
	restoreWait         = 10 * time.Second
	minFreeSpace uint64 = 1 << 30
	checkpoint          = func(string) {}

	// platform: an installer that an administrator authorizes runs outside Updater's process tree.
	systemInstallers = []string{"/usr/sbin/installer", "/mas"}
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
	checkpoint("codesign")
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
	executable := filepath.Join(path, "Contents", "MacOS", name)
	binary, err := os.Stat(executable)
	return err == nil && binary.Mode().IsRegular() && binary.Size() > 0 && unix.Access(executable, unix.X_OK) == nil
}

type install struct {
	App    string `json:"app"`
	Name   string `json:"name"`
	Cask   string `json:"cask,omitempty"`
	Stage  string `json:"stage"`
	Bundle string `json:"bundle"`
	Health health `json:"health"`
	Tool   bool   `json:"tool,omitempty"`
	Ready  uint64 `json:"ready,omitempty"`

	record string
}

func (in *install) incoming() string { return filepath.Join(in.Stage, "new", in.Bundle) }
func (in *install) ready() string    { return filepath.Join(in.Stage, "ready", in.Bundle) }
func (in *install) toolLock() string { return in.record + ".tool" }

func inode(path string) (uint64, error) {
	var stat unix.Stat_t
	err := unix.Lstat(path, &stat)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	return stat.Ino, err
}

type snapshot struct {
	inode uint64
	tree  [sha256.Size]byte
}

func observe(app string) (seen snapshot, err error) {
	if seen.inode, err = inode(app); err != nil || seen.inode == 0 {
		return seen, err
	}
	sum := sha256.New()
	_ = filepath.WalkDir(app, func(path string, entry fs.DirEntry, err error) error {
		var stat unix.Stat_t
		if err = errors.Join(err, unix.Lstat(path, &stat)); err != nil {
			_, _ = fmt.Fprintf(sum, "%q unreadable\n", strings.TrimPrefix(path, app))
			return nil
		}
		_, _ = fmt.Fprintf(sum, "%q %o %d", strings.TrimPrefix(path, app), stat.Mode, stat.Ino)
		if !entry.IsDir() {
			_, _ = fmt.Fprint(sum, " ", stat.Size, stat.Mtim, stat.Ctim)
		}
		_, _ = fmt.Fprintln(sum)
		return nil
	})
	sum.Sum(seen.tree[:0])
	return seen, nil
}

const recordIDBytes = 8

func recordPath(app string) string {
	sum := sha256.Sum256([]byte(app))
	return filepath.Join(InstallsDir(), hex.EncodeToString(sum[:recordIDBytes])+".json")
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

func unlockRecord(lock *os.File) {
	_ = os.Remove(lock.Name())
	_ = lock.Close()
}

type claim struct {
	app        string
	resolveErr error
	apps       []string
	locks      []*os.File
}

func claimApp(path string) (*claim, error) {
	if err := os.MkdirAll(InstallsDir(), 0o700); err != nil {
		return nil, fmt.Errorf("could not record the update: %w", err)
	}
	place := filepath.Clean(path)
	if dir, err := filepath.EvalSymlinks(filepath.Dir(place)); err == nil {
		place = filepath.Join(dir, filepath.Base(place))
	}
	c := &claim{}
	if err := c.lock(place); err != nil {
		return nil, err
	}
	if c.app, c.resolveErr = resolveApp(path); c.resolveErr == nil && c.app != place {
		if err := c.lock(c.app); err != nil {
			c.release()
			return nil, err
		}
	}
	return c, nil
}

func (c *claim) lock(app string) error {
	lock, err := lockRecord(recordPath(app))
	if errors.Is(err, ErrInstallBusy) {
		return err
	}
	if err != nil {
		return fmt.Errorf("could not record the update: %w", err)
	}
	c.apps, c.locks = append(c.apps, app), append(c.locks, lock)
	return nil
}

func (c *claim) release() {
	for _, lock := range c.locks {
		unlockRecord(lock)
	}
}

func (c *claim) settleEarlier(ctx context.Context, runner checker.CmdRunner, restoring bool) error {
	for _, lock := range c.locks {
		earlier, err := loadInstall(strings.TrimSuffix(lock.Name(), ".lock"))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if _, err := earlier.resume(ctx, runner); err != nil {
			if restoring && errors.Is(err, ErrAppDamaged) {
				if _, statErr := os.Lstat(earlier.record); errors.Is(statErr, os.ErrNotExist) {
					continue
				}
			}
			return err
		}
	}
	return c.resolveErr
}

func resolveApp(path string) (string, error) {
	dir, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return "", err
	}
	app := filepath.Join(dir, filepath.Base(path))
	if info, err := os.Lstat(app); err != nil || info.Mode()&os.ModeSymlink == 0 {
		return app, nil
	}
	if app, err = filepath.EvalSymlinks(app); err != nil {
		return "", fmt.Errorf("%s is a broken link: %w", path, err)
	}
	return app, nil
}

func (c *claim) beginInstall(ctx context.Context, target AppBundle, bundle string, tool bool) (in *install, err error) {
	app := c.app
	suffix := make([]byte, 6)
	_, _ = rand.Read(suffix)
	if bundle == "" {
		bundle = filepath.Base(app)
	}
	in = &install{
		App: app, Name: target.Name, Cask: target.Cask, Bundle: bundle, Tool: tool,
		Stage:  filepath.Join(filepath.Dir(app), stagePrefix+hex.EncodeToString(suffix)),
		record: recordPath(app),
	}
	if tool {
		if in.Health, err = bundleHealth(ctx, app); err != nil {
			return nil, err
		}
	}
	if err := in.save(); err != nil {
		return nil, fmt.Errorf("could not record the update: %w", err)
	}
	checkpoint("recorded")
	if err := os.MkdirAll(filepath.Join(in.Stage, "new"), 0o700); err != nil {
		in.cleanUp()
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
	if errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRecordUnreadable, err)
	}
	in := &install{record: record}
	id, err := hex.DecodeString(strings.TrimSuffix(filepath.Base(record), ".json"))
	if err != nil || len(id) != recordIDBytes {
		return nil, errNotJournal
	}
	if err := json.Unmarshal(data, in); err != nil {
		return nil, fmt.Errorf("%w %s: %w", errRecordInvalid, record, err)
	}
	staged := filepath.Dir(in.Stage) == filepath.Dir(in.App) && strings.HasPrefix(filepath.Base(in.Stage), stagePrefix)
	withoutCopy := in.Stage == "" && in.Tool && in.Ready == 0
	if recordPath(in.App) != record || !staged && !withoutCopy || !filepath.IsAbs(in.App) || filepath.Clean(in.App) != in.App ||
		filepath.Base(in.Bundle) != in.Bundle || in.Bundle == "." || in.Bundle == ".." || in.Health < healthMissing || in.Health > healthSigned {
		return nil, fmt.Errorf("%w %s", errRecordInvalid, record)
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

func (in *install) markReady(want health) error {
	checkpoint("copied")
	if info, err := os.Lstat(in.incoming()); err != nil {
		return err
	} else if !info.IsDir() {
		return fmt.Errorf("the staged %s is not an app folder", in.Bundle)
	}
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
	in.Health = want
	if in.Ready, err = inode(in.ready()); err != nil {
		return err
	}
	if err := in.save(); err != nil {
		return fmt.Errorf("could not record the update: %w", err)
	}
	checkpoint("ready")
	return nil
}

func (in *install) exchange(flags uint32) error {
	if err := unix.RenamexNp(in.ready(), in.App, flags); err != nil {
		return err
	}
	syncDir(filepath.Dir(in.App))
	return nil
}

func (in *install) exchangeBack(flags uint32, seen snapshot) (err error) {
	// platform: APFS refuses a rename on a full disk, and for a while after files are deleted.
	for deadline := time.Now().Add(restoreWait); ; time.Sleep(restoreWait / 20) {
		if now, err := observe(in.App); err != nil {
			return err
		} else if now != seen {
			return errAppChanged
		}
		if err = in.exchange(flags); !errors.Is(err, syscall.ENOSPC) || time.Now().After(deadline) {
			return err
		}
	}
}

func (in *install) commit(ctx context.Context, original snapshot) (keep bool, err error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Minute)
	defer cancel()
	staged, err := observe(in.ready())
	if err != nil {
		return false, fmt.Errorf("failed to inspect the staged app: %w", err)
	}
	checkpoint("swap")
	current, err := observe(in.App)
	if err != nil {
		return false, fmt.Errorf("failed to inspect installed app: %w", err)
	}
	if current.inode == 0 {
		return false, errors.New("the installed app is no longer there")
	}
	if current != original {
		return false, errAppChanged
	}
	if err := in.exchange(unix.RENAME_SWAP); err != nil {
		if errors.Is(err, os.ErrPermission) {
			return false, fmt.Errorf("%w: %w", ErrAppManagement, err)
		}
		return false, fmt.Errorf("failed to swap app bundle: %w", err)
	}
	checkpoint("swapped")
	seen, err := observe(in.App)
	if err != nil {
		return true, &installError{err: fmt.Errorf("could not inspect the new version: %w", err), mayHaveModified: true}
	}
	opened := procs.InBundle(in.ready(), 0) > 0 && procs.InBundle(in.App, 0) == 0
	if opened && seen == staged {
		return in.undo(staged, "the app was opened during the update", ErrAppOpened)
	}
	got, err := bundleHealth(ctx, in.App)
	var placed uint64
	if err == nil {
		placed, err = inode(in.App)
	}
	if err == nil && (placed != in.Ready || got < in.Health) {
		err = errors.New("the installed copy is not the verified download")
	}
	if err != nil {
		return in.undo(seen, fmt.Sprintf("the new version failed its check: %v", err), fmt.Errorf("the new version failed its check and %w: %w", ErrRestored, err))
	}
	if opened {
		return procs.InBundle(in.ready(), 0) > 0, errAppChanged
	}
	checkpoint("verified")
	return procs.InBundle(in.ready(), 0) > 0, nil
}

func (in *install) undo(seen snapshot, cause string, undone error) (keep bool, err error) {
	checkpoint("undo")
	if err = errAppChanged; seen.inode == in.Ready {
		err = in.exchangeBack(unix.RENAME_SWAP, seen)
	}
	if errors.Is(err, errAppChanged) {
		return procs.InBundle(in.ready(), 0) > 0, err
	}
	if err != nil {
		return true, &installError{err: fmt.Errorf("%s; could not put the previous version back: %w", cause, err), mayHaveModified: true}
	}
	return false, undone
}

func (in *install) settle(ctx context.Context, runner checker.CmdRunner) (restored bool, err error) {
	seen, err := observe(in.App)
	if err != nil {
		return false, err
	}
	now, err := bundleHealth(ctx, in.App)
	if err != nil {
		return false, err
	}
	if now >= max(in.Health, healthPresent) || in.renamed(ctx, runner, now) {
		_ = in.finish()
		return false, nil
	}
	return in.putBack(ctx, now, seen)
}

func (in *install) renamed(ctx context.Context, runner checker.CmdRunner, now health) bool {
	if now != healthMissing || in.Cask == "" {
		return false
	}
	_, keepsApp, err := checker.CaskState(ctx, runner, in.Cask, in.App)
	return err == nil && !keepsApp
}

func (in *install) putBack(ctx context.Context, now health, seen snapshot) (bool, error) {
	saved, err := bundleHealth(ctx, in.ready())
	if err != nil {
		return false, err
	}
	if saved <= now || saved < min(in.Health, healthRunnable) {
		_ = in.finish()
		return false, ErrAppDamaged
	}
	flags := uint32(unix.RENAME_EXCL)
	if now != healthMissing {
		flags = unix.RENAME_SWAP
		if procs.InBundle(in.App, 0) != 0 {
			return false, fmt.Errorf("%w: it is still open; a copy is in %s", ErrAppDamaged, in.Stage)
		}
	}
	checkpoint("put back")
	err = in.exchangeBack(flags, seen)
	if errors.Is(err, errAppChanged) {
		return false, ErrInstallBusy
	}
	if err != nil {
		return false, fmt.Errorf("%w: %w; a copy is in %s", ErrAppDamaged, err, in.Stage)
	}
	checkpoint("restored")
	_ = in.finish()
	return true, nil
}

func (in *install) finish() (err error) {
	if in.Stage != "" {
		err = os.Rename(filepath.Join(in.Stage, "ready"), filepath.Join(in.Stage, "old"))
		if err == nil || errors.Is(err, os.ErrNotExist) {
			checkpoint("discarding")
			err = removeStage(in.Stage)
			checkpoint("discarded")
		}
	}
	for _, name := range []string{in.toolLock(), in.record} {
		if removeErr := os.Remove(name); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			err = errors.Join(err, removeErr)
		}
	}
	return err
}

func (in *install) cleanUp() {
	if err := in.finish(); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "  could not clean up the update of %s: %v\n", in.Name, err)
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
// update does not start when no copy can be made. The installer must run with
// the context that run receives, so that it holds the lock Recover looks for.
// The app stays locked until that installer exits, also when there is no copy
// or Updater dies first.
func (inst *Installer) KeepCopy(ctx context.Context, target AppBundle, run func(context.Context) error) error {
	if inst == nil || target.Path == "" {
		return run(ctx)
	}
	claim, err := claimApp(target.Path)
	if err != nil {
		return err
	}
	defer claim.release()
	err = claim.settleEarlier(ctx, inst.runner, false)
	if err != nil && !errors.Is(err, claim.resolveErr) {
		return errors.Join(err, ctx.Err())
	}
	link := false
	if err == nil {
		link, err = caskLink(target)
	}
	if err == nil && !inst.AllowAuthorizationPrompt {
		err = requireFreeSpace(target.Path)
	}
	if err == nil && link {
		return claim.runWithoutCopy(ctx, inst.runner, target, run)
	}
	var in *install
	if err == nil {
		in, err = claim.beginInstall(ctx, target, "", true)
	}
	var tool *os.File
	if err == nil {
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
		return claim.runWithoutCopy(ctx, inst.runner, target, run)
	}
	runErr, running := in.runTool(ctx, tool, run)
	if running {
		return runErr
	}
	settleCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Minute)
	defer cancel()
	restored, err := in.settle(settleCtx, inst.runner)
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

func (in *install) runTool(ctx context.Context, tool *os.File, run func(context.Context) error) (err error, running bool) {
	defer func() { _ = tool.Close() }()
	checkpoint("tool")
	err = run(checker.WithInheritedFile(ctx, tool))
	_ = tool.Close()
	checkpoint("tool done")
	busy := in.toolLocked
	if err != nil {
		busy = in.toolRunning
	}
	for deadline := time.Now().Add(toolExitWait); busy(); time.Sleep(50 * time.Millisecond) {
		if !time.Now().After(deadline) {
			continue
		}
		if err == nil {
			return fmt.Errorf("%w: its installer has not finished", ErrInstallBusy), true
		}
		return fmt.Errorf("%w; its installer is still running", err), true
	}
	return err, false
}

func caskLink(target AppBundle) (bool, error) {
	info, err := os.Lstat(target.Path)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		return false, err
	}
	app, err := filepath.EvalSymlinks(target.Path)
	if err != nil {
		return false, err
	}
	if target.Cask != "" && strings.Contains(app, "/Caskroom/"+target.Cask+"/") {
		return true, nil
	}
	return false, fmt.Errorf("%s is a link to %s", target.Path, app)
}

func (c *claim) runWithoutCopy(ctx context.Context, runner checker.CmdRunner, target AppBundle, run func(context.Context) error) error {
	before, beforeErr := bundleHealth(ctx, target.Path)
	records, tool, err := c.recordTool(target)
	defer func() {
		for _, in := range records {
			in.cleanUp()
		}
	}()
	if err != nil {
		return err
	}
	err, running := records[0].runTool(ctx, tool, run)
	if running {
		records = nil
		return err
	}
	ctx = context.WithoutCancel(ctx)
	now, nowErr := bundleHealth(ctx, target.Path)
	in := &install{App: target.Path, Cask: target.Cask}
	if beforeErr == nil && nowErr == nil && now < before && !in.renamed(ctx, runner, now) {
		return errors.Join(err, ErrAppDamaged)
	}
	return err
}

func (c *claim) recordTool(target AppBundle) (records []*install, tool *os.File, err error) {
	for _, app := range c.apps {
		in := &install{App: app, Name: target.Name, Cask: target.Cask, Bundle: filepath.Base(app), Tool: true, record: recordPath(app)}
		if err := in.save(); err != nil {
			return records, nil, fmt.Errorf("could not record the update: %w", err)
		}
		records = append(records, in)
	}
	if tool, err = records[0].lockTool(); err != nil {
		return records, nil, err
	}
	for _, in := range records[1:] {
		if err := os.Link(tool.Name(), in.toolLock()); err != nil {
			_ = tool.Close()
			return records, nil, fmt.Errorf("could not lock the update: %w", err)
		}
	}
	return records, tool, nil
}

func requireFreeSpace(path string) error {
	app, err := resolveApp(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	need := minFreeSpace
	_ = filepath.WalkDir(app, func(_ string, entry fs.DirEntry, err error) error {
		if err == nil && entry.Type().IsRegular() {
			if info, err := entry.Info(); err == nil {
				need += uint64(info.Size())
			}
		}
		return nil
	})
	var disk unix.Statfs_t
	if err := unix.Statfs(filepath.Dir(app), &disk); err != nil {
		return err
	}
	if free := disk.Bavail * uint64(disk.Bsize); free < need {
		return fmt.Errorf("%w: %d MB free, %d MB needed", ErrDiskSpace, free>>20, need>>20)
	}
	return nil
}

func (in *install) copyInstalled(ctx context.Context) (*os.File, error) {
	// platform: HFS+ cannot swap two folders, so a broken app could not be put back.
	probe := filepath.Join(in.Stage, "probe")
	if err := errors.Join(os.Mkdir(probe, 0o700), unix.RenamexNp(probe, filepath.Join(in.Stage, "new"), unix.RENAME_SWAP), os.Remove(probe)); err != nil {
		return nil, fmt.Errorf("could not test the disk: %w", err)
	}
	if out, err := exec.CommandContext(ctx, "/bin/cp", "-ac", in.App, in.incoming()).CombinedOutput(); err != nil {
		return nil, fmt.Errorf("%s: %w", strings.TrimSpace(string(out)), err)
	}
	if in.Health >= healthRunnable && !runnableBundle(in.incoming()) {
		return nil, errors.New("the copy is incomplete")
	}
	if err := in.markReady(in.Health); err != nil {
		return nil, err
	}
	return in.lockTool()
}

func (in *install) lockTool() (*os.File, error) {
	f, err := os.OpenFile(in.toolLock(), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("could not lock the update: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("could not lock the update: %w", err)
	}
	return f, nil
}

func (in *install) toolRunning() bool {
	for _, name := range systemInstallers {
		if procs.Executable(name) != 0 {
			return true
		}
	}
	return in.toolLocked()
}

func (in *install) toolLocked() bool {
	f, err := os.Open(in.toolLock())
	if err != nil {
		return !errors.Is(err, os.ErrNotExist)
	}
	defer func() { _ = f.Close() }()
	return syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB) != nil
}

func (in *install) resume(ctx context.Context, runner checker.CmdRunner) (bool, error) {
	if in.Tool && in.toolRunning() {
		return false, ErrInstallBusy
	}
	if in.Stage == "" {
		_ = in.finish()
		return false, nil
	}
	if _, err := os.Stat(filepath.Dir(in.App)); err != nil {
		return false, err
	}
	if procs.InBundle(in.ready(), 0) > 0 {
		return false, ErrInstallBusy
	}
	seen, err := observe(in.App)
	if err != nil {
		return false, err
	}
	altered := in.Ready != 0 && (in.Tool || seen.inode == in.Ready)
	if !altered {
		_ = in.finish()
		return false, nil
	}
	now, err := bundleHealth(ctx, in.App)
	if err != nil {
		return false, err
	}
	switch {
	case now >= max(in.Health, healthPresent):
		_ = in.finish()
		return false, nil
	case in.Tool && now >= healthRunnable:
		_ = in.finish()
		return false, fmt.Errorf("%w: its signature is broken, but it may be another version by now", ErrAppDamaged)
	case now != healthMissing && procs.InBundle(in.App, 0) != 0:
		return false, ErrInstallBusy
	case now == healthMissing && in.Cask != "":
		installed, keepsApp, err := checker.CaskState(ctx, runner, in.Cask, in.App)
		if err != nil {
			return false, fmt.Errorf("%w: Homebrew did not answer: %w; a copy is in %s", ErrAppDamaged, err, in.Stage)
		}
		if !keepsApp || !installed {
			_ = in.finish()
			if !keepsApp {
				return false, nil
			}
			return false, fmt.Errorf("%w: Homebrew no longer has it installed", ErrAppDamaged)
		}
	}
	return in.putBack(ctx, now, seen)
}

// Recovery reports an app that an interrupted update had left missing or broken.
type Recovery struct {
	Name, Path, Cask string
	Restored         bool
	Err              error
}

// Recover finishes or undoes installs that a crash or power loss interrupted.
// It skips installs that another process is still running, and reports that some
// are busy. The result lists only apps that were put back or that need to be
// reinstalled. An app that ctx leaves no time for waits for the next call.
func Recover(ctx context.Context, runner checker.CmdRunner) (recovered []Recovery, busy bool) {
	records, _ := filepath.Glob(filepath.Join(InstallsDir(), "*.json"))
	locks, _ := filepath.Glob(filepath.Join(InstallsDir(), "*.json.lock"))
	for _, lock := range locks {
		records = append(records, strings.TrimSuffix(lock, ".lock"))
	}
	slices.Sort(records)
	for _, record := range slices.Compact(records) {
		lock, err := lockRecord(record)
		if err != nil {
			busy = busy || errors.Is(err, ErrInstallBusy)
			continue
		}
		in, err := loadInstall(record)
		if err != nil {
			if errors.Is(err, errNotJournal) {
				_ = os.Remove(record)
			} else if !errors.Is(err, os.ErrNotExist) {
				busy = busy || !errors.Is(err, errRecordInvalid)
				_, _ = fmt.Fprintf(os.Stderr, "  %v\n", err)
			}
			unlockRecord(lock)
			continue
		}
		restored, err := in.resume(ctx, runner)
		unlockRecord(lock)
		_, gone := os.Stat(record)
		if errors.Is(err, ErrInstallBusy) || ctx.Err() != nil && gone == nil {
			busy = true
		} else if restored || errors.Is(err, ErrAppDamaged) {
			recovered = append(recovered, Recovery{Name: in.Name, Path: in.App, Cask: in.Cask, Restored: restored, Err: err})
		}
	}
	return recovered, busy
}

// RestoreCopy puts the app bundle saved at backup back at path in one step.
func RestoreCopy(ctx context.Context, runner checker.CmdRunner, backup, path string) error {
	claim, err := claimApp(path)
	if err != nil {
		return err
	}
	defer claim.release()
	if err := claim.settleEarlier(ctx, runner, true); err != nil {
		return err
	}
	original, err := observe(claim.app)
	if err != nil {
		return err
	}
	in, err := claim.beginInstall(ctx, AppBundle{Path: path, Name: strings.TrimSuffix(filepath.Base(path), ".app")}, "", false)
	if err != nil {
		return err
	}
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
	if err := in.markReady(saved); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if original.inode == 0 {
		checkpoint("swap")
		if err := in.exchange(unix.RENAME_EXCL); !errors.Is(err, os.ErrExist) {
			return err
		}
		return errAppChanged
	}
	keep, err = in.commit(ctx, original)
	return err
}
