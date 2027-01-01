//go:build darwin

package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/lu-zhengda/updater/internal/app"
	"github.com/lu-zhengda/updater/internal/backup"
	"github.com/lu-zhengda/updater/internal/checker"
	"github.com/lu-zhengda/updater/internal/config"
	"github.com/lu-zhengda/updater/internal/history"
	"github.com/lu-zhengda/updater/internal/installer"
)

type refreshDeferredChecker struct {
	beforeCheck func()
	mu          sync.Mutex
	failErr     error
	latest      string
	source      string
}

func (c *refreshDeferredChecker) Name() string             { return "github" }
func (c *refreshDeferredChecker) CanCheck(_ *app.App) bool { return true }
func (c *refreshDeferredChecker) Check(_ context.Context, a *app.App) (*checker.UpdateResult, error) {
	if c.beforeCheck != nil {
		c.beforeCheck()
	}
	c.mu.Lock()
	failErr := c.failErr
	latest := c.latest
	src := c.source
	c.mu.Unlock()
	if failErr != nil {
		return nil, failErr
	}
	if src == "" {
		src = "github"
	}
	cur, err := a.InstalledVersion()
	if err != nil {
		cur = a.Version
	}
	return &checker.UpdateResult{
		App:            a,
		Source:         src,
		CurrentVersion: cur,
		LatestVersion:  latest,
		HasUpdate:      cur != latest,
		DownloadURL:    "https://example.invalid/" + a.Name + "-" + latest + ".zip",
	}, nil
}

type refreshDeferredHarness struct {
	runningPath  string
	m            *menubarApp
	cat          *refreshDeferredChecker
	notifier     *recordingNotifier
	installs     *atomic.Int32
	installDelay *atomic.Int64
	discoverMu   *sync.Mutex
	discoverMode *string
	stopRunning  func()
	stopWatch    func(t *testing.T, timeout time.Duration)
}

func waitDeferredWatcherIdle(t *testing.T, m *menubarApp, stopWatch func(*testing.T, time.Duration), timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		m.mu.Lock()
		done := m.retryDone
		idle := !m.refreshing && len(m.deferred) == 0
		m.mu.Unlock()
		if done != nil {
			remaining := time.Until(deadline)
			if remaining <= 0 {
				t.Fatalf("timed out waiting for in-flight retryDone")
			}
			timer := time.NewTimer(remaining)
			select {
			case <-done:
				timer.Stop()
			case <-timer.C:
				t.Fatalf("timed out waiting for retryDone to close")
			}
			continue
		}
		if idle {
			break
		}
		if !time.Now().Before(deadline) {
			m.mu.Lock()
			remRefreshing, remDeferred := m.refreshing, len(m.deferred)
			m.mu.Unlock()
			t.Fatalf("timed out waiting for deferred watcher idle: refreshing=%v deferred=%d", remRefreshing, remDeferred)
		}
		time.Sleep(5 * time.Millisecond)
	}
	stopWatch(t, timeout)
}

func startTestDeferredWatcher(t *testing.T, m *menubarApp) func(*testing.T, time.Duration) {
	t.Helper()
	watchCtx, watchCancel := context.WithCancel(t.Context())
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		m.watchDeferred(watchCtx, 10*time.Millisecond)
	}()
	var stopOnce sync.Once
	stopWatch := func(t *testing.T, timeout time.Duration) {
		t.Helper()
		stopOnce.Do(func() {
			watchCancel()
			timer := time.NewTimer(timeout)
			defer timer.Stop()
			select {
			case <-watchDone:
			case <-timer.C:
				t.Fatalf("timed out waiting for watchDeferred goroutine exit")
			}
		})
	}
	t.Cleanup(func() {
		stopOnce.Do(func() {
			watchCancel()
			<-watchDone
		})
	})
	return stopWatch
}

func newRefreshDeferredHarness(t *testing.T, failInstallErr error) *refreshDeferredHarness {
	t.Helper()
	h := newUnwatchedDeferredHarness(t, failInstallErr)
	h.watch(t)
	return h
}

func newUnwatchedDeferredHarness(t *testing.T, failInstallErr error) *refreshDeferredHarness {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("UPDATER_AGENT_MODE", "0")
	resetBackgroundAdminPkgCache(t)

	cfg := &config.Config{YOLOMode: true, ScheduledAutoUpdate: false}
	if err := cfg.Save(config.DefaultPath()); err != nil {
		t.Fatal(err)
	}

	appsDir := filepath.Join(t.TempDir(), "Applications")
	runningPath := filepath.Join(appsDir, "RunningApp.app")
	writeFakeAppPlist(t, runningPath, "com.example.running", "1.0.0")

	var discoverMu sync.Mutex
	discoverMode := "normal"
	withStubbedPipeline(t, nil)
	discoverAll = func(_ context.Context, _ *config.Config, _ checker.CmdRunner) ([]*app.App, error) {
		discoverMu.Lock()
		mode := discoverMode
		discoverMu.Unlock()
		switch mode {
		case "absent":
			return nil, nil
		case "error":
			return nil, errors.New("transient discovery error")
		}
		found, err := app.Discover(appsDir)
		if err != nil {
			return nil, err
		}
		for _, item := range found {
			item.Source = app.SourceGitHub
			item.GitHubRepo = "example/" + item.Name
		}
		return found, nil
	}
	newRunner = func() checker.CmdRunner { return &yoloRunner{} }

	cat := &refreshDeferredChecker{latest: "2.0.0", source: "github"}
	oldBuild := menubarBuildCheckers
	menubarBuildCheckers = func(checker.CmdRunner, string) []checker.Checker {
		return []checker.Checker{cat}
	}
	t.Cleanup(func() { menubarBuildCheckers = oldBuild })

	n := &recordingNotifier{}
	useNotifier(t, n)

	var installs atomic.Int32
	var installDelay atomic.Int64
	useExecuteUpdateFn(t, func(_ context.Context, r *checker.UpdateResult, _ checker.CmdRunner, _ *backup.Manager, inst *installer.Installer) (error, bool) {
		if inst != nil && inst.BeforeInstall != nil {
			if err := inst.BeforeInstall(); err != nil {
				return err, false
			}
		}
		installs.Add(1)
		if delay := time.Duration(installDelay.Load()); delay > 0 {
			time.Sleep(delay)
		}
		if failInstallErr != nil {
			return failInstallErr, false
		}
		writeFakeAppPlist(t, r.App.Path, r.App.BundleID, r.LatestVersion)
		return nil, false
	})

	pid, stopRunning := startBundleProcess(t, runningPath)
	m := &menubarApp{notified: map[string]string{}, quitWake: make(chan struct{}, 1)}

	m.refresh()
	m.mu.Lock()
	seeded := len(m.deferred)
	m.mu.Unlock()
	if seeded != 1 || installs.Load() != 0 || runningBundlePID(runningPath, pid) != pid {
		t.Fatalf("seed failed: deferred=%d installs=%d runningPID=%d want 1, 0, %d",
			seeded, installs.Load(), runningBundlePID(runningPath, pid), pid)
	}

	return &refreshDeferredHarness{
		runningPath:  runningPath,
		m:            m,
		cat:          cat,
		notifier:     n,
		installs:     &installs,
		installDelay: &installDelay,
		discoverMu:   &discoverMu,
		discoverMode: &discoverMode,
		stopRunning:  stopRunning,
	}
}

func (h *refreshDeferredHarness) watch(t *testing.T) {
	t.Helper()
	h.stopWatch = startTestDeferredWatcher(t, h.m)
}

func (h *refreshDeferredHarness) waitAfterQuit(t *testing.T, _ bool) {
	t.Helper()
	h.stopRunning()
	if got := runningBundlePID(h.runningPath, 0); got > 0 {
		t.Fatalf("fixture process still running after stop: pid=%d", got)
	}
	waitDeferredWatcherIdle(t, h.m, h.stopWatch, 2*time.Second)
	h.m.retryExited(t.Context())
}

func TestMenubarDeferredPreservedAcrossInconclusiveRefresh(t *testing.T) {
	cases := []struct {
		name      string
		intervene func(h *refreshDeferredHarness)
	}{
		{
			name: "control_successful_later_refresh",
			intervene: func(h *refreshDeferredHarness) {
				h.m.refresh()
			},
		},
		{
			name: "later_refresh_checker_error",
			intervene: func(h *refreshDeferredHarness) {
				h.cat.mu.Lock()
				h.cat.failErr = errors.New("transient checker error")
				h.cat.mu.Unlock()
				h.m.refresh()
				h.cat.mu.Lock()
				h.cat.failErr = nil
				h.cat.mu.Unlock()
			},
		},
		{
			name: "later_refresh_momentarily_absent",
			intervene: func(h *refreshDeferredHarness) {
				h.discoverMu.Lock()
				*h.discoverMode = "absent"
				h.discoverMu.Unlock()
				h.m.refresh()
				h.discoverMu.Lock()
				*h.discoverMode = "normal"
				h.discoverMu.Unlock()
			},
		},
		{
			name: "later_refresh_discover_error",
			intervene: func(h *refreshDeferredHarness) {
				h.discoverMu.Lock()
				*h.discoverMode = "error"
				h.discoverMu.Unlock()
				h.m.refresh()
				h.discoverMu.Lock()
				*h.discoverMode = "normal"
				h.discoverMu.Unlock()
			},
		},
		{
			name: "no_duplicate_queue_across_inconclusive_then_healthy_refresh",
			intervene: func(h *refreshDeferredHarness) {
				h.cat.mu.Lock()
				h.cat.failErr = errors.New("transient checker error")
				h.cat.mu.Unlock()
				h.m.refresh()
				h.cat.mu.Lock()
				h.cat.failErr = nil
				h.cat.mu.Unlock()
				h.m.refresh()
			},
		},
		{
			name: "delayed_installer_waits_for_full_retry_completion",
			intervene: func(h *refreshDeferredHarness) {
				h.installDelay.Store(int64(80 * time.Millisecond))
				h.cat.mu.Lock()
				h.cat.failErr = errors.New("transient checker error")
				h.cat.mu.Unlock()
				h.m.refresh()
				h.cat.mu.Lock()
				h.cat.failErr = nil
				h.cat.mu.Unlock()
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newRefreshDeferredHarness(t, nil)
			tc.intervene(h)

			h.m.mu.Lock()
			afterDeferred := len(h.m.deferred)
			h.m.mu.Unlock()
			if afterDeferred != 1 || h.installs.Load() != 0 {
				t.Fatalf("after intervening refresh: deferred=%d installs=%d, want 1 and 0", afterDeferred, h.installs.Load())
			}

			h.waitAfterQuit(t, true)

			runningApp := &app.App{Name: "RunningApp", BundleID: "com.example.running", Path: h.runningPath}
			ver, err := runningApp.InstalledVersion()
			if err != nil {
				t.Fatal(err)
			}
			entries, err := history.List(history.DefaultPath())
			if err != nil {
				t.Fatal(err)
			}
			if h.installs.Load() != 1 || ver != "2.0.0" || len(entries) != 1 || !entries[0].Success {
				t.Fatalf("after quit: installs=%d ver=%s history=%+v, want 1, 2.0.0, 1 success entry",
					h.installs.Load(), ver, entries)
			}
			h.m.mu.Lock()
			remainingDeferred := len(h.m.deferred)
			h.m.mu.Unlock()
			if remainingDeferred != 0 {
				t.Fatalf("deferred len after completed quit retry = %d, want 0", remainingDeferred)
			}
		})
	}
}

func TestMenubarDeferredNotPreservedWhenConclusiveOrInvalidated(t *testing.T) {
	cases := []struct {
		name               string
		expectDeferredZero bool
		mutateAndRefresh   func(t *testing.T, h *refreshDeferredHarness)
	}{
		{
			name:               "explicit_successful_no_update",
			expectDeferredZero: true,
			mutateAndRefresh: func(_ *testing.T, h *refreshDeferredHarness) {
				h.cat.mu.Lock()
				h.cat.latest = "1.0.0"
				h.cat.mu.Unlock()
				h.m.refresh()
				h.cat.mu.Lock()
				h.cat.latest = "2.0.0"
				h.cat.mu.Unlock()
			},
		},
		{
			name:               "manual_upgrade_before_inconclusive_refresh",
			expectDeferredZero: true,
			mutateAndRefresh: func(t *testing.T, h *refreshDeferredHarness) {
				writeFakeAppPlist(t, h.runningPath, "com.example.running", "2.0.0")
				h.cat.mu.Lock()
				h.cat.failErr = errors.New("transient checker error")
				h.cat.mu.Unlock()
				h.m.refresh()
				h.cat.mu.Lock()
				h.cat.failErr = nil
				h.cat.mu.Unlock()
			},
		},
		{
			name:               "true_uninstall_before_inconclusive_refresh",
			expectDeferredZero: true,
			mutateAndRefresh: func(t *testing.T, h *refreshDeferredHarness) {
				if err := os.RemoveAll(h.runningPath); err != nil {
					t.Fatal(err)
				}
				h.discoverMu.Lock()
				*h.discoverMode = "absent"
				h.discoverMu.Unlock()
				h.m.refresh()
				h.discoverMu.Lock()
				*h.discoverMode = "normal"
				h.discoverMu.Unlock()
			},
		},
		{
			name:               "replaced_with_different_bundle_id_before_inconclusive_refresh",
			expectDeferredZero: true,
			mutateAndRefresh: func(t *testing.T, h *refreshDeferredHarness) {
				writeFakeAppPlist(t, h.runningPath, "com.example.otherapp", "1.0.0")
				h.cat.mu.Lock()
				h.cat.failErr = errors.New("transient checker error")
				h.cat.mu.Unlock()
				h.m.refresh()
				h.cat.mu.Lock()
				h.cat.failErr = nil
				h.cat.mu.Unlock()
			},
		},
		{
			name:               "true_uninstall_after_inconclusive_refresh_before_quit",
			expectDeferredZero: false,
			mutateAndRefresh: func(t *testing.T, h *refreshDeferredHarness) {
				h.cat.mu.Lock()
				h.cat.failErr = errors.New("transient checker error")
				h.cat.mu.Unlock()
				h.m.refresh()
				h.cat.mu.Lock()
				h.cat.failErr = nil
				h.cat.mu.Unlock()
				if err := os.RemoveAll(h.runningPath); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name:               "yolo_disabled_before_inconclusive_refresh",
			expectDeferredZero: true,
			mutateAndRefresh: func(t *testing.T, h *refreshDeferredHarness) {
				cfg := &config.Config{YOLOMode: false, ScheduledAutoUpdate: false}
				if err := cfg.Save(config.DefaultPath()); err != nil {
					t.Fatal(err)
				}
				h.cat.mu.Lock()
				h.cat.failErr = errors.New("transient checker error")
				h.cat.mu.Unlock()
				h.m.refresh()
				h.cat.mu.Lock()
				h.cat.failErr = nil
				h.cat.mu.Unlock()
			},
		},
		{
			name:               "yolo_disabled_after_inconclusive_refresh_before_quit",
			expectDeferredZero: false,
			mutateAndRefresh: func(t *testing.T, h *refreshDeferredHarness) {
				h.discoverMu.Lock()
				*h.discoverMode = "error"
				h.discoverMu.Unlock()
				h.m.refresh()
				h.discoverMu.Lock()
				*h.discoverMode = "normal"
				h.discoverMu.Unlock()
				cfg := &config.Config{YOLOMode: false, ScheduledAutoUpdate: false}
				if err := cfg.Save(config.DefaultPath()); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name:               "pinned_before_inconclusive_refresh",
			expectDeferredZero: true,
			mutateAndRefresh: func(t *testing.T, h *refreshDeferredHarness) {
				cfg := &config.Config{YOLOMode: true, ScheduledAutoUpdate: false}
				cfg.Pin("com.example.running")
				if err := cfg.Save(config.DefaultPath()); err != nil {
					t.Fatal(err)
				}
				h.cat.mu.Lock()
				h.cat.failErr = errors.New("transient checker error")
				h.cat.mu.Unlock()
				h.m.refresh()
				h.cat.mu.Lock()
				h.cat.failErr = nil
				h.cat.mu.Unlock()
			},
		},
		{
			name:               "ignored_before_inconclusive_refresh",
			expectDeferredZero: true,
			mutateAndRefresh: func(t *testing.T, h *refreshDeferredHarness) {
				cfg := &config.Config{YOLOMode: true, ScheduledAutoUpdate: false}
				cfg.Ignore("com.example.running")
				if err := cfg.Save(config.DefaultPath()); err != nil {
					t.Fatal(err)
				}
				h.m.refresh()
			},
		},
		{
			name:               "incompatible_source_config_change",
			expectDeferredZero: true,
			mutateAndRefresh: func(t *testing.T, h *refreshDeferredHarness) {
				cfg := &config.Config{
					YOLOMode:       true,
					GitHubMappings: map[string]string{"com.example.running": "other/repo"},
				}
				if err := cfg.Save(config.DefaultPath()); err != nil {
					t.Fatal(err)
				}
				h.cat.mu.Lock()
				h.cat.failErr = errors.New("transient checker error")
				h.cat.mu.Unlock()
				h.m.refresh()
				h.cat.mu.Lock()
				h.cat.failErr = nil
				h.cat.mu.Unlock()
			},
		},
		{
			name:               "incompatible_source_config_change_after_inconclusive_refresh",
			expectDeferredZero: false,
			mutateAndRefresh: func(t *testing.T, h *refreshDeferredHarness) {
				h.cat.mu.Lock()
				h.cat.failErr = errors.New("transient checker error")
				h.cat.mu.Unlock()
				h.m.refresh()
				h.cat.mu.Lock()
				h.cat.failErr = nil
				h.cat.mu.Unlock()
				cfg := &config.Config{
					YOLOMode:       true,
					GitHubMappings: map[string]string{"com.example.running": "other/repo"},
				}
				if err := cfg.Save(config.DefaultPath()); err != nil {
					t.Fatal(err)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newUnwatchedDeferredHarness(t, nil)
			tc.mutateAndRefresh(t, h)

			if tc.expectDeferredZero {
				h.m.mu.Lock()
				got := len(h.m.deferred)
				h.m.mu.Unlock()
				if got != 0 {
					t.Fatalf("expected deferred to be cleared immediately, got len=%d", got)
				}
			}

			h.watch(t)
			h.waitAfterQuit(t, false)

			entries, err := history.List(history.DefaultPath())
			if err != nil {
				t.Fatal(err)
			}
			if h.installs.Load() != 0 || len(entries) != 0 {
				t.Fatalf("stale deferred attempt ran unexpectedly: installs=%d history=%+v", h.installs.Load(), entries)
			}
		})
	}
}

func TestMenubarPreservedDeferredFailureStillRecordsOnce(t *testing.T) {
	h := newRefreshDeferredHarness(t, errors.New("genuine installer failure"))
	h.installDelay.Store(int64(80 * time.Millisecond))
	h.cat.mu.Lock()
	h.cat.failErr = errors.New("transient checker error")
	h.cat.mu.Unlock()
	h.m.refresh()
	h.cat.mu.Lock()
	h.cat.failErr = nil
	h.cat.mu.Unlock()

	noticesBefore := len(h.notifier.notices)
	h.waitAfterQuit(t, true)

	entries, err := history.List(history.DefaultPath())
	if err != nil {
		t.Fatal(err)
	}
	if h.installs.Load() != 1 || len(entries) != 1 || entries[0].Success {
		t.Fatalf("preserved post-quit failure mismatch: installs=%d history=%+v", h.installs.Load(), entries)
	}
	if len(h.notifier.notices) != noticesBefore+1 {
		t.Fatalf("expected 1 failure notice, got delta=%d", len(h.notifier.notices)-noticesBefore)
	}
}

type staleMetadataChecker struct {
	mu      sync.Mutex
	failErr error
	calls   atomic.Int32
}

func (c *staleMetadataChecker) Name() string             { return "github" }
func (c *staleMetadataChecker) CanCheck(_ *app.App) bool { return true }
func (c *staleMetadataChecker) Check(_ context.Context, a *app.App) (*checker.UpdateResult, error) {
	c.calls.Add(1)
	c.mu.Lock()
	failErr := c.failErr
	c.mu.Unlock()
	if failErr != nil {
		return nil, failErr
	}
	return &checker.UpdateResult{
		App:            a,
		Source:         "github",
		CurrentVersion: "1.0.0",
		LatestVersion:  "2.0.0",
		HasUpdate:      true,
		DownloadURL:    "https://example.invalid/" + a.Name + "-2.0.0.zip",
	}, nil
}

func TestMenubarPreservedDeferredReplacedWithV3BeforeQuit(t *testing.T) {
	cases := []struct {
		name        string
		replaceV3   bool
		wantExec    int32
		wantVer     string
		wantHistory int
	}{
		{
			name:        "replaced_with_v3_before_quit_blocks_stale_v2_downgrade",
			replaceV3:   true,
			wantExec:    0,
			wantVer:     "3.0.0",
			wantHistory: 0,
		},
		{
			name:        "unchanged_normal_control_updates_to_v2",
			replaceV3:   false,
			wantExec:    1,
			wantVer:     "2.0.0",
			wantHistory: 1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			t.Setenv("UPDATER_AGENT_MODE", "0")
			resetBackgroundAdminPkgCache(t)

			cfg := &config.Config{YOLOMode: true, ScheduledAutoUpdate: false}
			if err := cfg.Save(config.DefaultPath()); err != nil {
				t.Fatal(err)
			}

			appsDir := filepath.Join(t.TempDir(), "Applications")
			runningPath := filepath.Join(appsDir, "RunningApp.app")
			writeFakeAppPlist(t, runningPath, "com.example.running", "1.0.0")

			withStubbedPipeline(t, nil)
			discoverAll = func(_ context.Context, _ *config.Config, _ checker.CmdRunner) ([]*app.App, error) {
				found, err := app.Discover(appsDir)
				if err != nil {
					return nil, err
				}
				for _, item := range found {
					item.Source = app.SourceGitHub
					item.GitHubRepo = "example/" + item.Name
				}
				return found, nil
			}
			newRunner = func() checker.CmdRunner { return &yoloRunner{} }

			cat := &staleMetadataChecker{}
			oldBuild := menubarBuildCheckers
			menubarBuildCheckers = func(checker.CmdRunner, string) []checker.Checker {
				return []checker.Checker{cat}
			}
			t.Cleanup(func() { menubarBuildCheckers = oldBuild })

			useNotifier(t, &recordingNotifier{})

			var postQuitExecCalls atomic.Int32
			var installs atomic.Int32
			useExecuteUpdateFn(t, func(_ context.Context, r *checker.UpdateResult, _ checker.CmdRunner, _ *backup.Manager, inst *installer.Installer) (error, bool) {
				if inst != nil && inst.RetryAfterQuit {
					postQuitExecCalls.Add(1)
				}
				if inst != nil && inst.BeforeInstall != nil {
					if err := inst.BeforeInstall(); err != nil {
						return err, false
					}
				}
				installs.Add(1)
				writeFakeAppPlist(t, r.App.Path, r.App.BundleID, r.LatestVersion)
				return nil, false
			})

			pid, stopRunning := startBundleProcess(t, runningPath)
			m := &menubarApp{notified: map[string]string{}, quitWake: make(chan struct{}, 1)}
			stopWatch := startTestDeferredWatcher(t, m)

			m.refresh()
			m.mu.Lock()
			seeded := len(m.deferred)
			m.mu.Unlock()
			if seeded != 1 || installs.Load() != 0 || runningBundlePID(runningPath, pid) != pid {
				t.Fatalf("seed failed: deferred=%d installs=%d runningPID=%d", seeded, installs.Load(), runningBundlePID(runningPath, pid))
			}

			cat.mu.Lock()
			cat.failErr = errors.New("transient checker failure")
			cat.mu.Unlock()
			m.refresh()
			cat.mu.Lock()
			cat.failErr = nil
			cat.mu.Unlock()

			m.mu.Lock()
			preserved := len(m.deferred)
			m.mu.Unlock()
			if preserved != 1 {
				t.Fatalf("deferred len after transient checker failure = %d, want 1", preserved)
			}

			if tc.replaceV3 {
				writeFakeAppPlist(t, runningPath, "com.example.running", "3.0.0")
			}

			checksBeforeQuit := cat.calls.Load()
			stopRunning()
			if got := runningBundlePID(runningPath, 0); got > 0 {
				t.Fatalf("fixture process still running after stop: pid=%d", got)
			}

			waitDeferredWatcherIdle(t, m, stopWatch, 2*time.Second)
			m.retryExited(t.Context())

			m.mu.Lock()
			remainingDeferred := len(m.deferred)
			m.mu.Unlock()
			if remainingDeferred != 0 {
				t.Fatalf("old deferred queue remained after quit: len=%d, want 0", remainingDeferred)
			}
			if postQuitExecCalls.Load() != tc.wantExec || installs.Load() != tc.wantExec {
				t.Fatalf("postQuitExecCalls=%d installs=%d, want %d", postQuitExecCalls.Load(), installs.Load(), tc.wantExec)
			}
			if tc.replaceV3 && cat.calls.Load() != checksBeforeQuit {
				t.Fatalf("stale checker was invoked after v3 replacement: calls=%d before=%d", cat.calls.Load(), checksBeforeQuit)
			}
			runningApp := &app.App{Name: "RunningApp", BundleID: "com.example.running", Path: runningPath}
			ver, err := runningApp.InstalledVersion()
			if err != nil {
				t.Fatal(err)
			}
			if ver != tc.wantVer {
				t.Fatalf("installed version = %s, want %s", ver, tc.wantVer)
			}
			entries, err := history.List(history.DefaultPath())
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != tc.wantHistory {
				t.Fatalf("history len = %d (%+v), want %d", len(entries), entries, tc.wantHistory)
			}
		})
	}
}

func TestMenubarPreviouslyAttemptedOrScheduledNotResurrected(t *testing.T) {
	cases := []struct {
		name        string
		refresh2Err error
		wantHistory int
	}{
		{name: "scheduled_not_resurrected", refresh2Err: checker.ErrUpdateScheduled, wantHistory: 0},
		{name: "failed_attempt_not_resurrected", refresh2Err: errors.New("genuine installer error"), wantHistory: 1},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			t.Setenv("UPDATER_AGENT_MODE", "0")
			resetBackgroundAdminPkgCache(t)

			cfg := &config.Config{YOLOMode: true, ScheduledAutoUpdate: false}
			if err := cfg.Save(config.DefaultPath()); err != nil {
				t.Fatal(err)
			}

			appsDir := filepath.Join(t.TempDir(), "Applications")
			runningPath := filepath.Join(appsDir, "RunningApp.app")
			writeFakeAppPlist(t, runningPath, "com.example.running", "1.0.0")

			withStubbedPipeline(t, nil)
			discoverAll = func(_ context.Context, _ *config.Config, _ checker.CmdRunner) ([]*app.App, error) {
				found, err := app.Discover(appsDir)
				if err != nil {
					return nil, err
				}
				for _, item := range found {
					item.Source = app.SourceGitHub
					item.GitHubRepo = "example/" + item.Name
				}
				return found, nil
			}
			newRunner = func() checker.CmdRunner { return &yoloRunner{} }

			cat := &refreshDeferredChecker{latest: "2.0.0", source: "github"}
			oldBuild := menubarBuildCheckers
			menubarBuildCheckers = func(checker.CmdRunner, string) []checker.Checker {
				return []checker.Checker{cat}
			}
			t.Cleanup(func() { menubarBuildCheckers = oldBuild })

			useNotifier(t, &recordingNotifier{})

			var execMode atomic.Int32
			var execCalls atomic.Int32
			useExecuteUpdateFn(t, func(_ context.Context, r *checker.UpdateResult, _ checker.CmdRunner, _ *backup.Manager, inst *installer.Installer) (error, bool) {
				mode := execMode.Load()
				if mode == 1 {
					execCalls.Add(1)
					return tc.refresh2Err, false
				}
				if mode == 2 {
					execCalls.Add(1)
					return nil, false
				}
				if inst != nil && inst.BeforeInstall != nil {
					if err := inst.BeforeInstall(); err != nil {
						return err, false
					}
				}
				execCalls.Add(1)
				return nil, false
			})

			pid, stopRunning := startBundleProcess(t, runningPath)
			m := &menubarApp{notified: map[string]string{}, quitWake: make(chan struct{}, 1)}
			stopWatch := startTestDeferredWatcher(t, m)

			m.refresh()
			m.mu.Lock()
			seeded := len(m.deferred)
			m.mu.Unlock()
			if seeded != 1 || runningBundlePID(runningPath, pid) != pid {
				t.Fatalf("seed failed: deferred=%d pid=%d", seeded, pid)
			}

			execMode.Store(1)
			m.refresh()
			m.mu.Lock()
			afterAttempt := len(m.deferred)
			m.mu.Unlock()
			if afterAttempt != 0 || execCalls.Load() != 1 {
				t.Fatalf("after conclusive attempt/schedule: deferred=%d execCalls=%d, want 0 and 1", afterAttempt, execCalls.Load())
			}

			execMode.Store(2)
			cat.mu.Lock()
			cat.failErr = errors.New("transient checker error")
			cat.mu.Unlock()
			m.refresh()
			cat.mu.Lock()
			cat.failErr = nil
			cat.mu.Unlock()

			m.mu.Lock()
			afterInconclusive := len(m.deferred)
			m.mu.Unlock()
			if afterInconclusive != 0 {
				t.Fatalf("previously attempted/scheduled app resurrected: deferred=%d, want 0", afterInconclusive)
			}

			stopRunning()
			if got := runningBundlePID(runningPath, 0); got > 0 {
				t.Fatalf("fixture process still running after stop: pid=%d", got)
			}
			waitDeferredWatcherIdle(t, m, stopWatch, 2*time.Second)
			m.retryExited(t.Context())

			if execCalls.Load() != 1 {
				t.Fatalf("unexpected post-quit execution after prior attempt/schedule: execCalls=%d, want 1", execCalls.Load())
			}
			entries, err := history.List(history.DefaultPath())
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != tc.wantHistory {
				t.Fatalf("history len = %d (%+v), want %d", len(entries), entries, tc.wantHistory)
			}
		})
	}
}

func TestMenuChangeDuringDeferredCommit(t *testing.T) {
	for _, mode := range []string{"disable", "pin", "ignore", "interval"} {
		t.Run(mode, func(t *testing.T) {
			h := newRefreshDeferredHarness(t, nil)
			h.stopWatch(t, 2*time.Second)
			m := h.m
			id := m.results[0].App.BundleID
			started, resume := make(chan struct{}), make(chan struct{})
			update := executeUpdateFn
			useExecuteUpdateFn(t, func(ctx context.Context, r *checker.UpdateResult, runner checker.CmdRunner, bm *backup.Manager, inst *installer.Installer) (error, bool) {
				err, rolledBack := update(ctx, r, runner, bm, inst)
				close(started)
				<-resume
				return err, rolledBack
			})
			done := make(chan struct{})
			go func() { defer close(done); m.refresh() }()
			select {
			case <-started:
			case <-done:
				t.Fatal("scan did not attempt to defer")
			}
			m.mutate(func(c *config.Config) {
				switch mode {
				case "disable":
					c.YOLOMode = false
				case "pin":
					c.Pin(id)
				case "ignore":
					c.Ignore(id)
				case "interval":
					c.ScheduleInterval = 12
				}
			})
			close(resume)
			<-done
			cfg, err := config.Load(config.DefaultPath())
			if err != nil {
				t.Fatal(err)
			}
			snap := menubarSnapshot(m)
			wait := mode == "interval"
			if snap.UpdateAutomatically != cfg.YOLOMode || snap.CheckHours != cfg.ScheduleIntervalOrDefault() || snap.Rows[0].Pinned != cfg.IsPinned(id) || snap.Rows[0].Ignored != cfg.IsIgnored(id) || (len(m.deferred) > 0) != wait || len(h.notifier.notices) != 0 {
				t.Fatalf("stale scan committed over %s: auto=%v hours=%d pinned=%v ignored=%v queued=%d notices=%d", mode, snap.UpdateAutomatically, snap.CheckHours, snap.Rows[0].Pinned, snap.Rows[0].Ignored, len(m.deferred), len(h.notifier.notices))
			}
		})
	}
}

func TestPanelChangeThenExternalPinDuringCheck(t *testing.T) {
	h := newRefreshDeferredHarness(t, nil)
	h.stopWatch(t, 2*time.Second)
	m := h.m
	id := m.results[0].App.BundleID
	h.cat.beforeCheck = func() {
		m.mutate(func(c *config.Config) { c.ScheduleInterval = 12 })
		if _, err := config.Update(config.DefaultPath(), func(c *config.Config) { c.Pin(id) }); err != nil {
			t.Error(err)
		}
	}
	m.refresh()
	snap := menubarSnapshot(m)
	if snap.CheckHours != 12 || len(snap.Rows) == 0 || !snap.Rows[0].Pinned || len(m.deferred) != 0 || len(h.notifier.notices) != 0 {
		t.Fatalf("lost settings: rows=%+v hours=%d queued=%d notices=%d", snap.Rows, snap.CheckHours, len(m.deferred), len(h.notifier.notices))
	}
}

func TestMenuSkipsLockedBundleWithoutWaitingForQuit(t *testing.T) {
	h := newRefreshDeferredHarness(t, nil)
	h.stopWatch(t, 2*time.Second)
	useExecuteUpdateFn(t, executeUpdate)
	bundle, err := os.Open(h.runningPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = bundle.Close() }()
	if err := syscall.Flock(int(bundle.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	if _, err := h.m.runCheck(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(h.m.deferred) != 0 {
		t.Fatal("busy bundle left a quit watcher without a process")
	}
}
