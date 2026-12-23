//go:build darwin

package main

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lu-zhengda/updater/internal/app"
	"github.com/lu-zhengda/updater/internal/checker"
	"github.com/lu-zhengda/updater/internal/config"
)

func TestCheckScheduleUsesWallClock(t *testing.T) {
	start := time.Now()
	var s checkSchedule
	s.record(fullCheck, start, 0, 10, nil)
	for _, tc := range []struct {
		name  string
		after time.Duration
		want  bool
	}{
		{"before the interval", 23 * time.Hour, false},
		{"at the interval", 24 * time.Hour, true},
		{"clock set back", -time.Hour, true},
	} {
		kind, due := s.next(start.Add(tc.after), 24*time.Hour)
		if due != tc.want || (due && kind != fullCheck) {
			t.Errorf("%s: kind=%d due=%t, want full check due=%t", tc.name, kind, due, tc.want)
		}
	}
	slept := time.Unix(0, start.Add(25*time.Hour).UnixNano())
	if _, due := s.next(slept, 24*time.Hour); !due {
		t.Error("a day that passed asleep did not count toward the interval")
	}
	if _, due := s.next(start.Add(2*time.Hour), time.Hour); !due {
		t.Error("a shorter interval did not apply to the next tick")
	}
}

func TestCheckScheduleRetriesFailuresAndKeepsTheInterval(t *testing.T) {
	start := time.Now()
	var s checkSchedule
	s.record(fullCheck, start, 9, 10, nil)
	now := start
	for i, delay := range []time.Duration{2 * time.Minute, 10 * time.Minute, 30 * time.Minute, time.Hour, time.Hour} {
		if _, due := s.next(now.Add(delay-time.Second), 24*time.Hour); due {
			t.Fatalf("retry %d ran early", i)
		}
		now = now.Add(delay)
		kind, due := s.next(now, 24*time.Hour)
		if !due || kind != retryCheck {
			t.Fatalf("retry %d: kind=%d due=%t", i, kind, due)
		}
		s.record(kind, now, 9, 10, nil)
	}
	if kind, due := s.next(start.Add(24*time.Hour), 24*time.Hour); !due || kind != fullCheck {
		t.Fatalf("failed retries postponed the full check: kind=%d due=%t", kind, due)
	}
	s.record(retryCheck, now, 0, 10, nil)
	if _, due := s.next(now.Add(23*time.Hour), 24*time.Hour); due || s.failures != 0 {
		t.Fatalf("recovery kept retrying: %+v", s)
	}
}

func TestInconclusiveNeedsAMajority(t *testing.T) {
	for _, tc := range []struct {
		unchecked, checked int
		want               bool
	}{{0, 0, false}, {1, 202, false}, {1, 2, false}, {2, 3, true}, {34, 43, true}, {1, 1, true}} {
		if got := inconclusive(tc.unchecked, tc.checked); got != tc.want {
			t.Errorf("inconclusive(%d, %d) = %t", tc.unchecked, tc.checked, got)
		}
	}
}

func menubarSnapshot(m *menubarApp) panelSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	return buildPanelSnapshot(m.panelBuild("", 0))
}

func newScheduleHarness(t *testing.T) (*menubarApp, *refreshDeferredChecker, *[]*app.App) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	if err := (&config.Config{}).Save(config.DefaultPath()); err != nil {
		t.Fatal(err)
	}
	withStubbedPipeline(t, nil)
	apps := []*app.App{
		{Name: "One", BundleID: "org.example.one", Version: "1.0"},
		{Name: "Two", BundleID: "org.example.two", Version: "1.0"},
	}
	discoverAll = func(context.Context, *config.Config, checker.CmdRunner) ([]*app.App, error) {
		return slices.Clone(apps), nil
	}
	source := &refreshDeferredChecker{latest: "1.0"}
	oldBuild := menubarBuildCheckers
	menubarBuildCheckers = func(checker.CmdRunner, string) []checker.Checker { return []checker.Checker{source} }
	t.Cleanup(func() { menubarBuildCheckers = oldBuild })
	useNotifier(t, &recordingNotifier{})
	return &menubarApp{notified: map[string]string{}, quitWake: make(chan struct{}, 1)}, source, &apps
}

func (c *refreshDeferredChecker) set(latest string, err error) {
	c.mu.Lock()
	c.latest, c.failErr = latest, err
	c.mu.Unlock()
}

func TestMenubarOfflineCheckIsNotUpToDate(t *testing.T) {
	m, source, _ := newScheduleHarness(t)
	source.set("1.0", errors.New("offline"))
	m.refresh()
	snap := menubarSnapshot(m)
	if snap.Phase != "checkFailed" || !snap.CheckFailed || snap.UncheckedApps != 2 || snap.AttemptedApps != 2 || snap.LastChecked != 0 {
		t.Fatalf("offline check: %+v", snap)
	}
	source.set("1.0", nil)
	m.refreshAs(retryCheck)
	snap = menubarSnapshot(m)
	if snap.Phase != "upToDate" || snap.CheckFailed || snap.LastChecked == 0 {
		t.Fatalf("recovered check: %+v", snap)
	}
}

func TestMenubarDiscoveryErrorIsNotUpToDate(t *testing.T) {
	m, _, _ := newScheduleHarness(t)
	m.refresh()
	good := menubarSnapshot(m).LastChecked
	discoverAll = func(context.Context, *config.Config, checker.CmdRunner) ([]*app.App, error) {
		return nil, errors.New("no applications folder")
	}
	panel := &recordingPanel{}
	old := panelUI
	panelUI = panel
	t.Cleanup(func() { panelUI = old })
	m.refresh()
	if snap := panel.last(); snap.Phase != "checkFailed" || !snap.CheckFailed || snap.LastChecked != good {
		t.Fatalf("discovery error: %+v", snap)
	}
}

func TestMenubarFailedRetryKeepsKnownUpdates(t *testing.T) {
	m, source, apps := newScheduleHarness(t)
	source.set("2.0", nil)
	m.refresh()
	before := menubarSnapshot(m)
	results := m.results
	source.set("2.0", errors.New("offline"))
	all := *apps
	*apps = all[:1]
	m.refreshAs(retryCheck)
	after := menubarSnapshot(m)
	if len(after.Rows) != 2 || after.Phase != "updates" || after.Rows[0].Latest != "2.0" || !slices.Equal(results, m.results) {
		t.Fatalf("failed retry replaced known updates: before %+v after %+v", before, after)
	}
	if !after.CheckFailed || after.LastChecked != before.LastChecked {
		t.Fatalf("failed retry not reported: %+v", after)
	}
}

func TestMenubarFailedRetryKeepsDeferredUpdateQueued(t *testing.T) {
	h := newRefreshDeferredHarness(t, nil)
	h.cat.set("2.0.0", errors.New("offline"))
	h.m.refreshAs(retryCheck)
	h.m.mu.Lock()
	queued := len(h.m.deferred)
	h.m.mu.Unlock()
	if queued != 1 || h.installs.Load() != 0 {
		t.Fatalf("queued=%d installs=%d", queued, h.installs.Load())
	}
	h.cat.set("2.0.0", nil)
	h.waitAfterQuit(t, false)
	if h.installs.Load() != 1 {
		t.Fatalf("installs after quit = %d", h.installs.Load())
	}
}

type countingChecker struct {
	*refreshDeferredChecker
	calls atomic.Int32
}

func (c *countingChecker) Check(ctx context.Context, a *app.App) (*checker.UpdateResult, error) {
	c.calls.Add(1)
	return c.refreshDeferredChecker.Check(ctx, a)
}

func TestMenubarScheduleRecoversAfterSleepWithoutNetwork(t *testing.T) {
	m, source, apps := newScheduleHarness(t)
	*apps = (*apps)[:1]
	counter := &countingChecker{refreshDeferredChecker: source}
	menubarBuildCheckers = func(checker.CmdRunner, string) []checker.Checker { return []checker.Checker{counter} }
	start := time.Now()
	var offset atomic.Int64
	menubarNow = func() time.Time { return start.Add(time.Duration(offset.Load())) }
	t.Cleanup(func() { menubarNow = time.Now })
	m.refresh()

	tick := make(chan time.Time)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		m.runSchedule(ctx, tick)
	}()
	t.Cleanup(func() { cancel(); <-done })

	const wake = 25 * time.Hour
	offline := errors.New("offline")
	for _, step := range []struct {
		name  string
		after time.Duration
		err   error
		calls int32
		phase string
	}{
		{"before the interval", time.Hour, offline, 1, "upToDate"},
		{"wake without a network", wake, offline, 2, "checkFailed"},
		{"network back, retry not due", wake + time.Minute, nil, 2, "checkFailed"},
		{"first retry", wake + 2*time.Minute, nil, 3, "updates"},
		{"interval restarts at recovery", wake + 24*time.Hour + time.Minute, nil, 3, "updates"},
		{"next full check", wake + 24*time.Hour + 2*time.Minute, nil, 4, "updates"},
	} {
		source.set("2.0", step.err)
		offset.Store(int64(step.after))
		tick <- time.Time{}
		tick <- time.Time{}
		if snap := menubarSnapshot(m); snap.Phase != step.phase || counter.calls.Load() != step.calls {
			t.Fatalf("%s: phase=%s checks=%d, want %s and %d", step.name, snap.Phase, counter.calls.Load(), step.phase, step.calls)
		}
	}
}
