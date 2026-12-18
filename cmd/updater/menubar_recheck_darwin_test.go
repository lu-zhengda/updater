package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/lu-zhengda/updater/internal/app"
	"github.com/lu-zhengda/updater/internal/checker"
	"github.com/lu-zhengda/updater/internal/config"
	"github.com/lu-zhengda/updater/internal/history"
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
