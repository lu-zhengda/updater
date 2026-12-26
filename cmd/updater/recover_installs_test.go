package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/lu-zhengda/updater/internal/app"
	"github.com/lu-zhengda/updater/internal/checker"
	"github.com/lu-zhengda/updater/internal/config"
	"github.com/lu-zhengda/updater/internal/history"
	"github.com/lu-zhengda/updater/internal/installer"
)

type breakingRunner struct {
	during func()
	err    error
	calls  []string
}

func (r *breakingRunner) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	call := name + " " + strings.Join(args, " ")
	r.calls = append(r.calls, call)
	if strings.Contains(call, "upgrade") {
		r.during()
		return nil, r.err
	}
	if strings.HasPrefix(call, "brew info") {
		return []byte(`{"casks":[{"token":"fixture","installed":"1.0","artifacts":[{"app":["Fixture.app"]}]}]}`), nil
	}
	return nil, errors.New("not running")
}

func brokenUpdate(t *testing.T, source string) (*checker.UpdateResult, *recordingNotifier) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	previous := installer.InstallsDir
	installer.InstallsDir = func() string { return dir }
	t.Cleanup(func() { installer.InstallsDir = previous })
	cfg := &config.Config{YOLOMode: true}
	if err := cfg.Save(config.DefaultPath()); err != nil {
		t.Fatal(err)
	}
	a := &app.App{Name: "Fixture", BundleID: "com.example.fixture", Version: "1.0", Path: filepath.Join(t.TempDir(), "Fixture.app")}
	if source == "brew" {
		a.CaskName, a.InstalledViaBrew = "fixture", true
	} else {
		a.MASID = "123"
	}
	writeFakeAppPlist(t, a.Path, a.BundleID, a.Version)
	n := &recordingNotifier{}
	useNotifier(t, n)
	return &checker.UpdateResult{App: a, Source: source, HasUpdate: true, CurrentVersion: "1.0", LatestVersion: "2.0"}, n
}

func TestUnattendedUpdatePutsLostAppBack(t *testing.T) {
	for _, source := range []string{"brew", "mas"} {
		for _, failure := range []error{errors.New("killed"), nil} {
			r, _ := brokenUpdate(t, source)
			runner := &breakingRunner{err: failure, during: func() {
				if err := os.RemoveAll(r.App.Path); err != nil {
					t.Fatal(err)
				}
			}}
			useRunner(t, runner)
			cfg, err := config.Load(config.DefaultPath())
			if err != nil {
				t.Fatal(err)
			}
			updated, failed := autoUpdateAfterNotify(t.Context(), cfg, []*checker.UpdateResult{r})
			if len(updated) != 0 || len(failed) != 1 {
				t.Errorf("%s, installer error %v: updated %v, failed %v", source, failure, updated, failed)
			}
			if !r.App.MatchesInstallation() {
				t.Errorf("%s, installer error %v: the app is gone", source, failure)
			}
			entries, err := history.List(history.DefaultPath())
			if err != nil || len(entries) != 1 || entries[0].Success || !entries[0].RolledBack {
				t.Errorf("history = %+v, %v", entries, err)
			}
			for _, call := range runner.calls {
				if strings.HasPrefix(call, "open ") {
					t.Errorf("handed off after losing the app: %s", call)
				}
			}
		}
	}
}

func TestNextStartReportsRestoredApp(t *testing.T) {
	r, n := brokenUpdate(t, "brew")
	runner := &breakingRunner{during: func() {
		if err := os.RemoveAll(r.App.Path); err != nil {
			t.Fatal(err)
		}
		panic("crash")
	}}
	func() {
		defer func() { _ = recover() }()
		_ = brewUpgrade(t.Context(), r.App, runner, false, installer.New(runner, nil))
	}()
	useRunner(t, runner)
	recoverInstalls(t.Context())
	if !r.App.MatchesInstallation() {
		t.Fatal("the next start did not put the app back")
	}
	if len(n.notices) != 1 || n.notices[0].title != "Restored Fixture" || !strings.Contains(n.notices[0].body, "brew reinstall --cask fixture") {
		t.Fatalf("notices = %+v", n.notices)
	}
	recoverInstalls(t.Context())
	if len(n.notices) != 1 {
		t.Fatal("reported the same recovery twice")
	}
}

func crashedUpdate(t *testing.T, source string) (*checker.UpdateResult, *recordingNotifier) {
	t.Helper()
	r, n := brokenUpdate(t, source)
	runner := &breakingRunner{}
	useRunner(t, runner)
	func() {
		defer func() { _ = recover() }()
		target := installer.AppBundle{Path: r.App.Path, Name: r.App.Name, Cask: r.App.CaskName}
		_ = installer.New(runner, nil).KeepCopy(t.Context(), target, func(context.Context) error {
			if err := os.RemoveAll(r.App.Path); err != nil {
				t.Fatal(err)
			}
			panic("crash")
		})
	}()
	return r, n
}

type runnerFunc func(string, ...string) ([]byte, error)

func (f runnerFunc) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	return f(name, args...)
}

func useRunner(t *testing.T, runner checker.CmdRunner) {
	t.Helper()
	previous := newRunner
	newRunner = func() checker.CmdRunner { return runner }
	t.Cleanup(func() { newRunner = previous })
}

func TestOnlyUpdateCommandsRecover(t *testing.T) {
	r, _ := crashedUpdate(t, "mas")
	previous := discoverAll
	discoverAll = func(context.Context, *config.Config, checker.CmdRunner) ([]*app.App, error) { return nil, nil }
	t.Cleanup(func() {
		discoverAll = previous
		flagDryRun = false
		rootCmd.SetArgs(nil)
		rootCmd.SetOut(nil)
	})
	rootCmd.SetOut(io.Discard)
	for _, args := range [][]string{{"--version"}, {"check", "--json"}, {"update", "--dry-run"}, {"update"}} {
		rootCmd.SetArgs(args)
		flagDryRun = false
		if err := rootCmd.ExecuteContext(t.Context()); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		if want := args[0] == "update" && len(args) == 1; r.App.MatchesInstallation() != want {
			t.Errorf("%v: recovered = %v, want %v", args, !want, want)
		}
	}
}

func TestMenubarRecoversSoonAfterBusyInstaller(t *testing.T) {
	r, n := crashedUpdate(t, "mas")
	records, err := filepath.Glob(filepath.Join(installer.InstallsDir(), "*.json"))
	if err != nil || len(records) != 1 {
		t.Fatalf("records = %v, %v", records, err)
	}
	lock, err := os.OpenFile(records[0]+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	previous := recoverRetry
	recoverRetry = 20 * time.Millisecond
	t.Cleanup(func() { recoverRetry = previous })
	recoverUntilIdle()
	recoverUntilIdle()
	if r.App.MatchesInstallation() {
		t.Fatal("recovered while the installer was still running")
	}
	_ = lock.Close()
	for deadline := time.Now().Add(10 * time.Second); recoverWaits.Load(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("still waiting")
		}
	}
	if !r.App.MatchesInstallation() || len(n.notices) != 1 {
		t.Fatalf("the app did not come back once: %+v", n.notices)
	}
}

type slowRunner struct {
	breakingRunner
	asked atomic.Bool
}

func (r *slowRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	if r.asked.CompareAndSwap(false, true) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return r.breakingRunner.Run(ctx, name, args...)
}

func TestMenubarRecoversSoonAfterTimeout(t *testing.T) {
	r, n := crashedUpdate(t, "brew")
	useRunner(t, &slowRunner{})
	limit, retry := recoverLimit, recoverRetry
	recoverLimit, recoverRetry = 3*time.Second, 20*time.Millisecond
	t.Cleanup(func() { recoverLimit, recoverRetry = limit, retry })
	recoverUntilIdle()
	for deadline := time.Now().Add(30 * time.Second); recoverWaits.Load(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("still waiting")
		}
	}
	if !r.App.MatchesInstallation() || len(n.notices) != 1 {
		t.Fatalf("the app did not come back once: %+v", n.notices)
	}
}

func TestBrewUpgradeDoesNotReopenDamagedApp(t *testing.T) {
	r, _ := brokenUpdate(t, "brew")
	real := filepath.Join(t.TempDir(), "Fixture.app")
	if err := errors.Join(os.Rename(r.App.Path, real), os.Symlink(real, r.App.Path)); err != nil {
		t.Fatal(err)
	}
	quit := false
	var opened bool
	runner := runnerFunc(func(name string, args ...string) ([]byte, error) {
		switch {
		case name == "pgrep" && quit:
			return nil, errors.New("not running")
		case name == "osascript":
			quit = true
		case name == "open":
			opened = true
		case name == "brew" && args[0] == "upgrade":
			return nil, errors.Join(errors.New("killed"), os.RemoveAll(real))
		}
		return nil, nil
	})
	inst := installer.New(runner, nil)
	inst.AllowAuthorizationPrompt = true
	if err := brewUpgrade(t.Context(), r.App, runner, false, inst); !errors.Is(err, installer.ErrAppDamaged) || !quit || opened {
		t.Fatalf("err = %v, quit = %v, opened = %v; want a damaged app that stays closed", err, quit, opened)
	}
}

func TestDamagedRecordBlocksHandoff(t *testing.T) {
	for _, source := range []string{"mas", "brew"} {
		r, _ := brokenUpdate(t, source)
		path, err := filepath.EvalSymlinks(r.App.Path)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256([]byte(path))
		record := filepath.Join(installer.InstallsDir(), fmt.Sprintf("%x.json", sum[:8]))
		if err := os.WriteFile(record, []byte("{"), 0600); err != nil {
			t.Fatal(err)
		}
		runner := &directInstallRunner{}
		err, rolledBack := executeUpdate(t.Context(), r, runner, nil, installer.New(runner, nil))
		if !errors.Is(err, installer.ErrRecordUnreadable) || runner.opened || rolledBack {
			t.Fatalf("%s: err=%v opened=%t rollback=%t", source, err, runner.opened, rolledBack)
		}
	}
}
