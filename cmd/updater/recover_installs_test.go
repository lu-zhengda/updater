package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
			previous := newRunner
			newRunner = func() checker.CmdRunner { return runner }
			t.Cleanup(func() { newRunner = previous })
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
	previous := newRunner
	newRunner = func() checker.CmdRunner { return runner }
	t.Cleanup(func() { newRunner = previous })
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
