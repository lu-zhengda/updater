package main

import (
	"context"
	"maps"
	"path/filepath"
	"time"

	"github.com/lu-zhengda/updater/internal/app"
	"github.com/lu-zhengda/updater/internal/checker"
	"github.com/lu-zhengda/updater/internal/config"
	"github.com/lu-zhengda/updater/internal/updater"
)

func (m *menubarApp) watchDeferred(ctx context.Context, interval time.Duration) {
	var tick <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-m.quitWake:
		case <-tick:
			m.retryExited(ctx)
		}
		m.mu.Lock()
		tick = nil
		if len(m.deferred) > 0 {
			tick = time.After(interval)
		}
		m.mu.Unlock()
	}
}

func (m *menubarApp) retryExited(ctx context.Context) {
	m.mu.Lock()
	if m.refreshing || m.updating {
		m.mu.Unlock()
		return
	}
	var target *checker.UpdateResult
	var wait *deferredUpdate
	for r, d := range m.deferred {
		if d.pid <= 0 {
			delete(m.deferred, r)
		} else if runningBundlePID(r.App.Path, d.pid) != d.pid {
			target, wait = r, d
			break
		}
	}
	if target == nil {
		m.mu.Unlock()
		return
	}
	m.refreshing = true
	m.retryID = target.App.BundleID
	m.retryDone = make(chan struct{})
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		close(m.retryDone)
		m.retryID = ""
		m.retryDone = nil
		m.refreshing = false
		m.mu.Unlock()
		m.runWantedRecheck()
	}()

	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	fresh, next := retryDeferred(ctx, target, wait)
	m.mu.Lock()
	held := m.deferred[target] == wait
	if held {
		delete(m.deferred, target)
		if next != nil && next.pid > 0 {
			queued := target
			if fresh != nil {
				queued = fresh
			}
			m.deferred[queued] = next
		}
	}
	if fresh == nil {
		m.mu.Unlock()
		return
	}
	if fresh.Failed() {
		if !held || ctx.Err() != nil {
			m.mu.Unlock()
			return
		}
		if m.visuals == nil {
			m.visuals = make(map[string]panelVisual)
		}
		m.visuals[panelRowID(target.App)] = panelVisual{recheckFailed: true}
		m.unchecked[keyOf(target.App)] = true
		m.mu.Unlock()
		m.publish("", 0)
		if ctx.Err() == nil {
			notifyUser(ctx, "Couldn’t recheck update", "", "To retry the update for "+target.App.Name+", select Check Now in Updater.")
		}
		return
	}
	delete(m.unchecked, keyOf(target.App))
	updated := false
	for i, row := range m.results {
		if row == target || sameDeferredApp(row.App, target.App) {
			m.results[i] = fresh
			updated = true
			break
		}
	}
	var entries []cacheEntry
	writeCache := updated && m.cfg != nil
	if writeCache {
		entries = cacheEntriesFromResults(m.results, m.cfg.IsPinned)
	}
	m.mu.Unlock()
	if writeCache {
		writeCheckCache(entries)
	}
	m.publish("", 0)
}

func retryDeferred(ctx context.Context, target *checker.UpdateResult, wait *deferredUpdate) (*checker.UpdateResult, *deferredUpdate) {
	a := *target.App
	cfg := wait.currentConfig(&a, false)
	if cfg == nil || ctx.Err() != nil {
		return nil, nil
	}
	if pid := runningUpdate(&a); pid != 0 {
		return nil, &deferredUpdate{pid: pid, cfg: cfg}
	}
	checkers := menubarBuildCheckers(newRunner(), cfg.ResolveGitHubToken())
	results := updater.CheckAll(ctx, []*app.App{&a}, checkers, 1)
	if len(results) != 1 || ctx.Err() != nil {
		return nil, nil
	}
	fresh := results[0]
	if fresh.Source != target.Source && !feedFallbackSwitched(target, fresh) {
		if fresh.Error == nil || target.Source != "brew" || fresh.Source != "brew-info" ||
			!target.App.InstalledViaBrew || !sameDeferredApp(target.App, fresh.App) ||
			fresh.App.Version != target.App.Version || fresh.App.Build != target.App.Build {
			return nil, nil
		}
	}
	cfg = wait.currentConfig(&a, false)
	if cfg == nil || ctx.Err() != nil {
		return nil, nil
	}
	if fresh.Failed() {
		return fresh, nil
	}
	waiting := make(deferredUpdates)
	backgroundBatch{waiting: waiting, checkedWith: cfg, retryAfterQuit: true}.apply(ctx, cfg, results)
	return fresh, waiting[fresh]
}

func feedFallbackSwitched(target, fresh *checker.UpdateResult) bool {
	a := target.App
	if a.SourceOverrideActive || a.FeedURL == "" || a.DiscoveredSource() != app.SourceGitHub {
		return false
	}
	return target.Source == "github" && fresh.Source == "sparkle" || target.Source == "sparkle" && fresh.Source == "github"
}

func (m *menubarApp) snapshotDeferred() deferredUpdates {
	m.mu.Lock()
	defer m.mu.Unlock()
	return maps.Clone(m.deferred)
}

func preservedDeferredAfterRefresh(prev, waiting deferredUpdates, results []*checker.UpdateResult, cfg *config.Config) deferredUpdates {
	if len(prev) == 0 || cfg == nil || !cfg.YOLOMode {
		return nil
	}
	kept := make(deferredUpdates)
	for oldRes, oldWait := range prev {
		if !deferredStillValid(oldRes, oldWait, cfg) || hasDeferredMatch(waiting, oldRes.App) {
			continue
		}
		if match := findDeferredResult(results, oldRes.App); match != nil && !match.Failed() {
			continue
		}
		kept[oldRes] = oldWait
	}
	if len(kept) == 0 {
		return nil
	}
	return kept
}

func pruneDeferredOnCheckError(prev deferredUpdates) deferredUpdates {
	if len(prev) == 0 {
		return nil
	}
	cfg, err := config.Load(config.DefaultPath())
	if err != nil {
		cfg = nil
	}
	kept := make(deferredUpdates, len(prev))
	for oldRes, oldWait := range prev {
		if oldRes == nil || oldRes.App == nil || oldWait == nil || oldWait.pid <= 0 {
			continue
		}
		if cfg != nil {
			if !deferredStillValid(oldRes, oldWait, cfg) {
				continue
			}
		} else if !oldRes.App.MatchesInstallation() {
			continue
		}
		kept[oldRes] = oldWait
	}
	if len(kept) == 0 {
		return nil
	}
	return kept
}

func deferredStillValid(r *checker.UpdateResult, d *deferredUpdate, cfg *config.Config) bool {
	if r == nil || r.App == nil || d == nil || d.pid <= 0 || d.cfg == nil || cfg == nil || !cfg.YOLOMode {
		return false
	}
	if cfg.IsPinned(r.App.BundleID) || cfg.IsIgnored(r.App.BundleID) || !sameUpdateSource(d.cfg, cfg, r.App.BundleID) {
		return false
	}
	policy := cfg.Policy(r.App.BundleID)
	if policy == config.PolicyManual || policy == config.PolicyNotifyOnly {
		return false
	}
	return backgroundEligible(cfg, r) && r.App.MatchesInstallation()
}

func hasDeferredMatch(m deferredUpdates, target *app.App) bool {
	for r := range m {
		if sameDeferredApp(r.App, target) {
			return true
		}
	}
	return false
}

func findDeferredResult(results []*checker.UpdateResult, target *app.App) *checker.UpdateResult {
	for _, r := range results {
		if r != nil && sameDeferredApp(r.App, target) {
			return r
		}
	}
	return nil
}

func sameDeferredApp(a, b *app.App) bool {
	if a == nil || b == nil || a.BundleID == "" || a.BundleID != b.BundleID {
		return false
	}
	return canonicalBundlePath(a.Path) == canonicalBundlePath(b.Path)
}

func canonicalBundlePath(path string) string {
	if path == "" {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return filepath.Clean(resolved)
	}
	return filepath.Clean(path)
}
