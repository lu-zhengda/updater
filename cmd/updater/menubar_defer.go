package main

import (
	"context"
	"time"

	"github.com/lu-zhengda/updater/internal/app"
	"github.com/lu-zhengda/updater/internal/checker"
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
	}()

	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	fresh, next := retryDeferred(ctx, target, wait)
	m.mu.Lock()
	if m.deferred[target] != wait {
		m.mu.Unlock()
		return
	}
	delete(m.deferred, target)
	if next != nil && next.pid > 0 {
		m.deferred[target] = next
	}
	if fresh == nil || fresh.Error != nil || fresh.HasUpdate {
		m.mu.Unlock()
		return
	}
	for i, row := range m.results {
		if row == target {
			m.results[i] = fresh
			break
		}
	}
	entries := cacheEntriesFromResults(m.results, m.cfg.IsPinned)
	m.mu.Unlock()
	writeCheckCache(entries)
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
	if len(results) != 1 || results[0].Error != nil || results[0].Source != target.Source || ctx.Err() != nil {
		return nil, nil
	}
	fresh := results[0]
	waiting := make(deferredUpdates)
	backgroundBatch{waiting: waiting, retryAfterQuit: true}.apply(ctx, cfg, results)
	return fresh, waiting[fresh]
}
