//go:build darwin

package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/lu-zhengda/updater/internal/app"
	"github.com/lu-zhengda/updater/internal/backup"
	"github.com/lu-zhengda/updater/internal/checker"
	"github.com/lu-zhengda/updater/internal/config"
	"github.com/lu-zhengda/updater/internal/history"
	"github.com/lu-zhengda/updater/internal/installer"
)

type yoloFixtureCatalog struct {
	mu     sync.Mutex
	latest string
}

func (c *yoloFixtureCatalog) Name() string             { return "github" }
func (c *yoloFixtureCatalog) CanCheck(_ *app.App) bool { return true }
func (c *yoloFixtureCatalog) Check(_ context.Context, a *app.App) (*checker.UpdateResult, error) {
	c.mu.Lock()
	latest := c.latest
	c.mu.Unlock()
	cur, err := a.InstalledVersion()
	if err != nil {
		cur = a.Version
	}
	hasUpdate := cur != latest
	if a.BundleID == "com.example.adminpkg" {
		return &checker.UpdateResult{
			App:              a,
			Source:           "brew-info",
			CurrentVersion:   cur,
			LatestVersion:    latest,
			HasUpdate:        hasUpdate,
			DownloadURL:      "https://example.invalid/AdminPkgApp-" + latest + ".dmg",
			InstallerPackage: "AdminPkgApp.pkg",
		}, nil
	}
	return &checker.UpdateResult{
		App:            a,
		Source:         "github",
		CurrentVersion: cur,
		LatestVersion:  latest,
		HasUpdate:      hasUpdate,
		DownloadURL:    "https://example.invalid/" + a.Name + "-" + latest + ".zip",
	}, nil
}

func TestYOLODeferredQuitFailureRecordedAndRetriedOnNextOrdinaryCheck(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("UPDATER_AGENT_MODE", "0")
	resetBackgroundAdminPkgCache(t)

	cfg := &config.Config{YOLOMode: true, ScheduledAutoUpdate: false}
	cfg.Pin("com.example.pinned")
	if err := cfg.Save(config.DefaultPath()); err != nil {
		t.Fatal(err)
	}

	appsDir := filepath.Join(t.TempDir(), "Applications")
	stoppedPath := filepath.Join(appsDir, "StoppedApp.app")
	runningPath := filepath.Join(appsDir, "RunningApp.app")
	pinnedPath := filepath.Join(appsDir, "PinnedApp.app")
	pkgPath := filepath.Join(appsDir, "AdminPkgApp.app")
	unrelatedPath := filepath.Join(appsDir, "UnrelatedApp.app")
	writeFakeAppPlist(t, stoppedPath, "com.example.stopped", "1.0.0")
	writeFakeAppPlist(t, runningPath, "com.example.running", "1.0.0")
	writeFakeAppPlist(t, pinnedPath, "com.example.pinned", "1.0.0")
	writeFakeAppPlist(t, pkgPath, "com.example.adminpkg", "1.0.0")

	withStubbedPipeline(t, nil)
	discoverAll = func(_ context.Context, _ *config.Config, _ checker.CmdRunner) ([]*app.App, error) {
		found, err := app.Discover(appsDir)
		if err != nil {
			return nil, err
		}
		for _, item := range found {
			if item.BundleID == "com.example.adminpkg" {
				item.Source = app.SourceBrewInfo
			} else {
				item.Source = app.SourceGitHub
				item.GitHubRepo = "example/" + item.Name
			}
		}
		return found, nil
	}
	runner := &yoloRunner{}
	newRunner = func() checker.CmdRunner { return runner }
	oldBuild := menubarBuildCheckers
	menubarBuildCheckers = func(checker.CmdRunner, string) []checker.Checker {
		return []checker.Checker{&yoloFixtureCatalog{latest: "2.0.0"}}
	}
	t.Cleanup(func() { menubarBuildCheckers = oldBuild })

	n := &recordingNotifier{}
	useNotifier(t, n)

	var attempts []string
	failRunningOnce := true
	useExecuteUpdateFn(t, func(_ context.Context, r *checker.UpdateResult, _ checker.CmdRunner, _ *backup.Manager, inst *installer.Installer) (error, bool) {
		if inst != nil && inst.BeforeInstall != nil {
			if err := inst.BeforeInstall(); err != nil {
				return err, false
			}
		}
		attempts = append(attempts, r.App.BundleID)
		if r.App.BundleID == "com.example.running" && failRunningOnce {
			failRunningOnce = false
			return errors.New("genuine post-quit installer error"), false
		}
		writeFakeAppPlist(t, r.App.Path, r.App.BundleID, r.LatestVersion)
		return nil, false
	})

	pid, stopRunning := startBundleProcess(t, runningPath)
	m := &menubarApp{notified: map[string]string{}, quitWake: make(chan struct{}, 1)}

	remaining, err := m.runCheck(t.Context())
	if err != nil {
		t.Fatalf("initial runCheck error: %v", err)
	}
	stoppedApp := &app.App{Name: "StoppedApp", BundleID: "com.example.stopped", Path: stoppedPath}
	runningApp := &app.App{Name: "RunningApp", BundleID: "com.example.running", Path: runningPath}
	pinnedApp := &app.App{Name: "PinnedApp", BundleID: "com.example.pinned", Path: pinnedPath}
	pkgApp := &app.App{Name: "AdminPkgApp", BundleID: "com.example.adminpkg", Path: pkgPath}

	if ver, _ := stoppedApp.InstalledVersion(); ver != "2.0.0" {
		t.Fatalf("stopped eligible app did not install immediately: ver=%s", ver)
	}
	if ver, _ := runningApp.InstalledVersion(); ver != "1.0.0" || runningBundlePID(runningPath, pid) != pid {
		t.Fatalf("running app was disturbed while live: ver=%s", ver)
	}
	if ver, _ := pinnedApp.InstalledVersion(); ver != "1.0.0" || slices.Contains(attempts, "com.example.pinned") {
		t.Fatalf("pinned app was attempted: ver=%s attempts=%v", ver, attempts)
	}
	if ver, _ := pkgApp.InstalledVersion(); ver != "1.0.0" || slices.Contains(attempts, "com.example.adminpkg") {
		t.Fatalf("admin .pkg was attempted in unattended YOLO: ver=%s attempts=%v", ver, attempts)
	}
	if len(remaining) != 2 || len(m.deferred) != 1 {
		t.Fatalf("remaining=%d deferred=%d, want 2 and 1", len(remaining), len(m.deferred))
	}

	stopRunning()
	noticesBeforeFail := len(n.notices)
	m.retryExited(t.Context())

	if ver, _ := runningApp.InstalledVersion(); ver != "1.0.0" {
		t.Fatalf("running app version after failed quit retry = %s, want 1.0.0", ver)
	}
	if len(m.deferred) != 0 {
		t.Fatalf("deferred len = %d after post-quit attempt, want 0", len(m.deferred))
	}
	m.retryExited(t.Context())
	if len(attempts) != 2 {
		t.Fatalf("subsequent retryExited spun: attempts=%v", attempts)
	}
	for _, call := range runner.calls {
		if call != "" {
			t.Fatalf("unexpected external reopen command on deferred failure: %q", call)
		}
	}
	entriesAfterFail, err := history.List(history.DefaultPath())
	if err != nil {
		t.Fatal(err)
	}
	if len(entriesAfterFail) != 2 || entriesAfterFail[1].Success || entriesAfterFail[1].BundleID != "com.example.running" || entriesAfterFail[1].FromVersion != "1.0.0" || entriesAfterFail[1].ToVersion != "2.0.0" {
		t.Fatalf("genuine post-quit failure was not recorded durably once: %+v", entriesAfterFail)
	}
	if len(n.notices) != noticesBeforeFail+1 {
		t.Fatalf("expected 1 failure notice after genuine post-quit failure, got delta=%d (%+v)", len(n.notices)-noticesBeforeFail, n.notices)
	}

	writeFakeAppPlist(t, unrelatedPath, "com.example.unrelated", "1.0.0")
	if _, err := m.runCheck(t.Context()); err != nil {
		t.Fatalf("next ordinary runCheck error: %v", err)
	}
	if ver, _ := runningApp.InstalledVersion(); ver != "2.0.0" {
		t.Fatalf("next ordinary scan did not install exact same version 2.0.0: ver=%s", ver)
	}
	unrelatedApp := &app.App{Name: "UnrelatedApp", BundleID: "com.example.unrelated", Path: unrelatedPath}
	if ver, _ := unrelatedApp.InstalledVersion(); ver != "2.0.0" {
		t.Fatalf("unrelated eligible app was suppressed: ver=%s", ver)
	}
	entriesFinal, _ := history.List(history.DefaultPath())
	if len(entriesFinal) != 4 {
		t.Fatalf("final history entries = %d (%+v), want 4", len(entriesFinal), entriesFinal)
	}
}

func TestYOLONegativesDoNotRecordFailureOrSuccess(t *testing.T) {
	for _, tc := range []struct {
		name string
	}{
		{name: "cancel_during_installer_post_quit"},
		{name: "cancel_during_installer_ordinary_scan"},
		{name: "pin_before_post_quit"},
		{name: "yolo_disabled_before_post_quit"},
		{name: "admin_pkg_quiet_skip"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			t.Setenv("UPDATER_AGENT_MODE", "0")
			resetBackgroundAdminPkgCache(t)

			cfg := &config.Config{YOLOMode: true, ScheduledAutoUpdate: false}
			if err := cfg.Save(config.DefaultPath()); err != nil {
				t.Fatal(err)
			}

			appsDir := filepath.Join(t.TempDir(), "Applications")
			targetID := "com.example.running"
			targetName := "RunningApp"
			if tc.name == "admin_pkg_quiet_skip" {
				targetID = "com.example.adminpkg"
				targetName = "AdminPkgApp"
			}
			targetPath := filepath.Join(appsDir, targetName+".app")
			writeFakeAppPlist(t, targetPath, targetID, "1.0.0")

			targetApp := &app.App{Name: targetName, BundleID: targetID, Version: "1.0.0", Path: targetPath, Source: app.SourceGitHub, GitHubRepo: "example/app"}
			if targetID == "com.example.adminpkg" {
				targetApp.Source = app.SourceBrewInfo
			}
			withStubbedPipeline(t, []*app.App{targetApp})
			newRunner = func() checker.CmdRunner { return &checker.MockCmdRunner{} }
			oldBuild := menubarBuildCheckers
			menubarBuildCheckers = func(checker.CmdRunner, string) []checker.Checker {
				return []checker.Checker{&yoloFixtureCatalog{latest: "2.0.0"}}
			}
			t.Cleanup(func() { menubarBuildCheckers = oldBuild })

			n := &recordingNotifier{}
			useNotifier(t, n)

			runCtx, cancelRun := context.WithCancel(t.Context())
			defer cancelRun()

			useExecuteUpdateFn(t, func(ctx context.Context, _ *checker.UpdateResult, _ checker.CmdRunner, _ *backup.Manager, inst *installer.Installer) (error, bool) {
				if inst != nil && inst.BeforeInstall != nil {
					if err := inst.BeforeInstall(); err != nil {
						return err, false
					}
				}
				if tc.name == "cancel_during_installer_post_quit" || tc.name == "cancel_during_installer_ordinary_scan" {
					cancelRun()
					return errors.New("aborted mid-install"), false
				}
				return errors.New("unexpected install execution"), false
			})

			m := &menubarApp{notified: map[string]string{}, quitWake: make(chan struct{}, 1)}

			switch tc.name {
			case "cancel_during_installer_ordinary_scan", "admin_pkg_quiet_skip":
				if _, err := m.runCheck(runCtx); err != nil {
					t.Fatal(err)
				}
			default:
				_, stopRunning := startBundleProcess(t, targetPath)
				if _, err := m.runCheck(t.Context()); err != nil {
					t.Fatal(err)
				}
				stopRunning()
				if tc.name == "pin_before_post_quit" {
					cfg.Pin(targetID)
					if err := cfg.Save(config.DefaultPath()); err != nil {
						t.Fatal(err)
					}
				}
				if tc.name == "yolo_disabled_before_post_quit" {
					cfg.YOLOMode = false
					if err := cfg.Save(config.DefaultPath()); err != nil {
						t.Fatal(err)
					}
				}
				m.retryExited(runCtx)
			}

			entries, err := history.List(history.DefaultPath())
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 0 || len(n.notices) != 0 {
				t.Fatalf("%s recorded unexpected history/notices: entries=%+v notices=%+v", tc.name, entries, n.notices)
			}
			if ver, _ := targetApp.InstalledVersion(); ver != "1.0.0" {
				t.Fatalf("%s mutated installed version to %s", tc.name, ver)
			}
		})
	}
}

func TestYOLOWrappedChildDeadlineRecordedWhileParentLive(t *testing.T) {
	for _, mode := range []string{"ordinary_scan", "post_quit_retry"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			t.Setenv("UPDATER_AGENT_MODE", "0")
			resetBackgroundAdminPkgCache(t)

			cfg := &config.Config{YOLOMode: true, ScheduledAutoUpdate: false}
			if err := cfg.Save(config.DefaultPath()); err != nil {
				t.Fatal(err)
			}

			appsDir := filepath.Join(t.TempDir(), "Applications")
			targetPath := filepath.Join(appsDir, "RunningApp.app")
			writeFakeAppPlist(t, targetPath, "com.example.running", "1.0.0")
			targetApp := &app.App{Name: "RunningApp", BundleID: "com.example.running", Version: "1.0.0", Path: targetPath, Source: app.SourceGitHub, GitHubRepo: "example/running"}

			withStubbedPipeline(t, []*app.App{targetApp})
			newRunner = func() checker.CmdRunner { return &checker.MockCmdRunner{} }
			oldBuild := menubarBuildCheckers
			menubarBuildCheckers = func(checker.CmdRunner, string) []checker.Checker {
				return []checker.Checker{&yoloFixtureCatalog{latest: "2.0.0"}}
			}
			t.Cleanup(func() { menubarBuildCheckers = oldBuild })

			n := &recordingNotifier{}
			useNotifier(t, n)

			useExecuteUpdateFn(t, func(ctx context.Context, _ *checker.UpdateResult, _ checker.CmdRunner, _ *backup.Manager, inst *installer.Installer) (error, bool) {
				if inst != nil && inst.BeforeInstall != nil {
					if err := inst.BeforeInstall(); err != nil {
						return err, false
					}
				}
				if ctx.Err() != nil {
					t.Fatalf("parent ctx unexpectedly done: %v", ctx.Err())
				}
				return fmt.Errorf("failed to download: %w", context.DeadlineExceeded), false
			})

			m := &menubarApp{notified: map[string]string{}, quitWake: make(chan struct{}, 1)}
			if mode == "ordinary_scan" {
				if _, err := m.runCheck(t.Context()); err != nil {
					t.Fatal(err)
				}
			} else {
				_, stopRunning := startBundleProcess(t, targetPath)
				if _, err := m.runCheck(t.Context()); err != nil {
					t.Fatal(err)
				}
				stopRunning()
				m.retryExited(t.Context())
			}

			entries, err := history.List(history.DefaultPath())
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 1 || entries[0].Success || entries[0].BundleID != "com.example.running" || entries[0].FromVersion != "1.0.0" || entries[0].ToVersion != "2.0.0" {
				t.Fatalf("%s: expected 1 durable failed history entry for wrapped child deadline, got %+v", mode, entries)
			}
			if len(n.notices) != 1 {
				t.Fatalf("%s: expected 1 failure notice for wrapped child deadline, got %+v", mode, n.notices)
			}
			if ver, _ := targetApp.InstalledVersion(); ver != "1.0.0" {
				t.Fatalf("%s: expected installed version 1.0.0, got %s", mode, ver)
			}
		})
	}
}
