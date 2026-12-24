package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lu-zhengda/updater/internal/app"
	"github.com/lu-zhengda/updater/internal/backup"
	"github.com/lu-zhengda/updater/internal/checker"
	"github.com/lu-zhengda/updater/internal/config"
	"github.com/lu-zhengda/updater/internal/history"
	"github.com/lu-zhengda/updater/internal/installer"
)

func TestDeferredQuitRecheckError(t *testing.T) {
	h := newRefreshDeferredHarness(t, nil)
	assertRow := func(outcome string, failed bool) {
		t.Helper()
		h.m.mu.Lock()
		defer h.m.mu.Unlock()
		rows := buildPanelSnapshot(h.m.panelBuild("", 0)).Rows
		if len(rows) != 1 || rows[0].Outcome != outcome || rows[0].RecheckFailed != failed {
			t.Fatalf("want %s recheckFailed=%t, got %+v", outcome, failed, rows)
		}
	}
	assertRow("pending", false)
	if len(h.notifier.notices) != 0 {
		t.Fatal("unexpected notice before quit")
	}
	h.cat.mu.Lock()
	h.cat.failErr = errors.New("fixture catalog unavailable")
	h.cat.mu.Unlock()
	h.waitAfterQuit(t, false)
	assertRow("pending", true)
	entries, err := history.List(history.DefaultPath())
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("after quit: queued=%d installs=%d history=%d notices=%+v pendingRow=%v", len(h.m.deferred), h.installs.Load(), len(entries), h.notifier.notices, h.m.results[0].HasUpdate)
	if len(h.m.deferred) != 0 || !h.m.results[0].HasUpdate {
		t.Fatal("expected the update to remain available without a queued retry")
	}
	if len(entries) != 0 || h.installs.Load() != 0 {
		t.Fatal("recheck was counted as an install")
	}
	if got := h.notifier.notices; len(got) != 1 || !strings.Contains(got[0].body, "RunningApp") || !strings.Contains(got[0].body, "Check Now") {
		t.Errorf("want one actionable recheck notice, got %+v", got)
	}
	h.cat.failErr = nil
	h.m.refresh()
	assertRow("current", false)
	entries, err = history.List(history.DefaultPath())
	if err != nil || len(entries) != 1 || !entries[0].Success || entries[0].FromVersion != "1.0.0" || entries[0].ToVersion != "2.0.0" {
		t.Fatalf("unexpected recovery history: %+v, %v", entries, err)
	}
	if h.installs.Load() != 1 || h.m.results[0].HasUpdate {
		t.Fatal("ordinary refresh did not recover")
	}
	t.Logf("next healthy refresh: installs=%d", h.installs.Load())
}

func TestDeferredQuitRecheckAlreadyCurrent(t *testing.T) {
	h := newRefreshDeferredHarness(t, nil)
	h.cat.mu.Lock()
	h.cat.latest = "1.0.0"
	h.cat.mu.Unlock()
	h.waitAfterQuit(t, false)
	if h.installs.Load() != 0 || h.m.results[0].HasUpdate {
		t.Fatal("current app should leave the pending list without an install")
	}
	assertNoInstall(t, h.notifier)
}

type interruptedQuitChecker struct {
	*refreshDeferredChecker
	interrupt func()
}

func (c interruptedQuitChecker) Check(context.Context, *app.App) (*checker.UpdateResult, error) {
	c.interrupt()
	return nil, errors.New("fixture catalog unavailable")
}

func TestDeferredQuitRecheckInterrupted(t *testing.T) {
	for _, mode := range []string{"cancel", "disable"} {
		t.Run(mode, func(t *testing.T) {
			h := newRefreshDeferredHarness(t, nil)
			h.stopWatch(t, 2*time.Second)
			h.stopRunning()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			called := false
			interrupt := func() {
				called = true
				if mode == "cancel" {
					cancel()
					return
				}
				if err := (&config.Config{YOLOMode: false}).Save(config.DefaultPath()); err != nil {
					t.Error(err)
				}
			}
			menubarBuildCheckers = func(checker.CmdRunner, string) []checker.Checker {
				return []checker.Checker{interruptedQuitChecker{h.cat, interrupt}}
			}
			h.m.retryExited(ctx)
			if !called || h.installs.Load() != 0 {
				t.Fatal("expected interruption during check before install")
			}
			assertNoInstall(t, h.notifier)
		})
	}
}

func TestDeferredBrewFallbackRecheck(t *testing.T) {
	const outdated = "brew outdated --cask --greedy --json"
	const info = "brew info --cask --json=v2 sample"
	for _, mode := range []string{"failed", "fallback-success", "pinned", "manual", "replaced", "upgraded"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			t.Setenv("HOMEBREW_NO_AUTO_UPDATE", "1")
			a := &app.App{
				Name: "Sample", BundleID: "org.example.sample", Version: "1.0",
				Path:   filepath.Join(t.TempDir(), "Sample.app"),
				Source: app.SourceBrew, InstalledViaBrew: true, CaskName: "sample",
			}
			writeFakeAppPlist(t, a.Path, a.BundleID, a.Version)
			cfg := &config.Config{YOLOMode: true}
			if err := cfg.Save(config.DefaultPath()); err != nil {
				t.Fatal(err)
			}
			withStubbedPipeline(t, []*app.App{a})
			run := &yoloRunner{}
			run.Responses = map[string]checker.MockResponse{
				outdated: {Output: []byte(`[{"name":"sample","current_version":"2.0"}]`)},
			}
			newRunner = func() checker.CmdRunner { return run }
			n := &recordingNotifier{}
			useNotifier(t, n)
			pid, stop := startBundleProcess(t, a.Path)
			m := &menubarApp{notified: map[string]string{}}
			m.refresh()
			if len(m.results) != 1 || m.results[0].Source != "brew" || m.deferred[m.results[0]] == nil || m.deferred[m.results[0]].pid != pid {
				t.Fatalf("expected queued brew update, calls=%v", run.calls)
			}
			assertNoInstall(t, n)
			stop()
			run.calls = nil
			run.Responses[outdated] = checker.MockResponse{Err: errors.New("outdated unavailable")}
			run.Responses[info] = checker.MockResponse{Err: errors.New("info unavailable")}
			wantCalls := []string{outdated, info, info}
			switch mode {
			case "fallback-success":
				run.Responses[info] = checker.MockResponse{Output: []byte(`{"casks":[{"version":"2.0"}]}`)}
				wantCalls = []string{outdated, info}
			case "pinned", "manual":
				if mode == "pinned" {
					cfg.Pin(a.BundleID)
				} else {
					cfg.SetPolicy(a.BundleID, config.PolicyManual)
				}
				if err := cfg.Save(config.DefaultPath()); err != nil {
					t.Fatal(err)
				}
				wantCalls = nil
			case "replaced":
				writeFakeAppPlist(t, a.Path, "org.example.other", a.Version)
				wantCalls = nil
			case "upgraded":
				writeFakeAppPlist(t, a.Path, a.BundleID, "3.0")
				wantCalls = nil
			}
			m.retryExited(t.Context())
			rows := buildPanelSnapshot(m.panelBuild("", 0)).Rows
			entries, err := history.List(history.DefaultPath())
			if err != nil || len(entries) != 0 || len(m.deferred) != 0 || !slices.Equal(run.calls, wantCalls) {
				t.Fatalf("calls=%q history=%v err=%v deferred=%d", run.calls, entries, err, len(m.deferred))
			}
			want := mode == "failed"
			if want {
				if len(n.notices) != 1 || !strings.Contains(n.notices[0].body, "Sample") || !strings.Contains(n.notices[0].body, "Check Now") {
					t.Fatalf("expected one actionable notice, got %+v", n.notices)
				}
			} else {
				assertNoInstall(t, n)
			}
			if len(rows) != 1 || rows[0].Outcome != "pending" || rows[0].RecheckFailed != want {
				t.Fatalf("want warning=%t, rows=%+v notices=%+v calls=%q", want, rows, n.notices, run.calls)
			}
		})
	}
}

func TestDeferredQuitRecheckShowsWhatItFound(t *testing.T) {
	for _, tc := range []struct {
		name    string
		install func(h *refreshDeferredHarness) error
		pending string
		queued  bool
	}{
		{"install fails", func(*refreshDeferredHarness) error { return errors.New("installer failed") }, "com.example.running=3.0.0", false},
		{"app opens again", func(*refreshDeferredHarness) error { return &deferredUpdate{pid: 1 << 30, cfg: &config.Config{}} }, "com.example.running=3.0.0", true},
		{"automatic updates turned off", func(h *refreshDeferredHarness) error {
			h.m.mutate(func(cfg *config.Config) { cfg.YOLOMode = false })
			return errors.New("installer failed")
		}, "com.example.running=3.0.0", false},
		{"install succeeds", func(*refreshDeferredHarness) error { return nil }, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newRefreshDeferredHarness(t, nil)
			h.stopWatch(t, 2*time.Second)
			panel, old := &recordingPanel{}, panelUI
			panelUI = panel
			t.Cleanup(func() { panelUI = old })
			h.cat.set("", errors.New("offline"))
			h.m.refresh()
			if snap := menubarSnapshot(h.m); pendingRows(snap) != "com.example.running=2.0.0" || snap.UncheckedApps != 1 {
				t.Fatalf("seed: %+v", snap)
			}
			h.cat.set("3.0.0", nil)
			useExecuteUpdateFn(t, func(context.Context, *checker.UpdateResult, checker.CmdRunner, *backup.Manager, *installer.Installer) (error, bool) {
				return tc.install(h), false
			})
			h.stopRunning()
			h.m.retryExited(t.Context())

			for name, snap := range map[string]panelSnapshot{"state": menubarSnapshot(h.m), "published": panel.last()} {
				if pendingRows(snap) != tc.pending || snap.CheckFailed || snap.UncheckedApps != 0 {
					t.Errorf("%s: pending=%q %+v, want %q and no failure", name, pendingRows(snap), snap, tc.pending)
				}
			}
			if (len(h.m.deferred) == 1) != tc.queued || tc.queued && h.m.deferred[h.m.results[0]] == nil {
				t.Errorf("queue = %v, want the shown update queued=%t", h.m.deferred, tc.queued)
			}
			cached, err := os.ReadFile(checkCachePath())
			if err != nil || !strings.Contains(string(cached), "3.0.0") {
				t.Errorf("saved check = %s, %v", cached, err)
			}
		})
	}
}
