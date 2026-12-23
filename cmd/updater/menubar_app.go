package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/lu-zhengda/updater/internal/app"
	"github.com/lu-zhengda/updater/internal/checker"
	"github.com/lu-zhengda/updater/internal/config"
	"github.com/lu-zhengda/updater/internal/updater"
)

var extraPathDirs = []string{"/opt/homebrew/bin", "/usr/local/bin"}

var menubarStopRequested atomic.Bool

func runMenubarApp() error {
	useCgoPanel()
	ensurePath()
	watchMenubarStopSignals()
	pids, err := ensureSingleMenubarInstance()
	if err != nil {
		if errors.Is(err, errMenubarAlreadyRunning) || errors.Is(err, errMenubarStaleQuit) {
			return nil
		}
		return err
	}
	var startErr error
	startMenubarAfterTakeover(pids, menubarTerminateTimeout, menubarPeers(), realMenubarClock{}, func() {
		if menubarStopRequested.Load() {
			return
		}
		requestNotificationPermission()
		menu := &menubarApp{notified: map[string]string{}, quitWake: make(chan struct{}, 1)}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go menu.watchDeferred(ctx, 2*time.Second)
		go menu.handleActions()
		go menu.refresh()
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		go menu.runSchedule(ctx, ticker.C)
		startErr = panelUI.start()
	})
	return startErr
}

func watchMenubarStopSignals() {
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGTERM, syscall.SIGINT)
	go func() {
		<-sigs
		signal.Stop(sigs)
		requestMenubarStop()
	}()
}

func requestMenubarStop() {
	menubarStopRequested.Store(true)
	panelUI.stop()
}

func ensurePath() {
	path := os.Getenv("PATH")
	dirs := append([]string{}, extraPathDirs...)
	if home, err := os.UserHomeDir(); err == nil {
		dirs = append(dirs,
			filepath.Join(home, ".local", "bin"),
			filepath.Join(home, "Library", "pnpm"),
			filepath.Join(home, "Library", "pnpm", "bin"),
			filepath.Join(home, ".local", "share", "pnpm"),
		)
		pythonUserBins, err := filepath.Glob(filepath.Join(home, "Library", "Python", "*", "bin"))
		if err != nil {
			pythonUserBins = nil
		}
		dirs = append(dirs, pythonUserBins...)
	}
	parts := filepath.SplitList(path)
	present := make(map[string]bool, len(parts))
	for _, part := range parts {
		present[part] = true
	}
	var prepend []string
	for _, dir := range dirs {
		if !present[dir] {
			prepend = append(prepend, dir)
		}
	}
	if len(prepend) == 0 {
		return
	}
	if err := os.Setenv("PATH", strings.Join(prepend, string(os.PathListSeparator))+string(os.PathListSeparator)+path); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "PATH: %v\n", err)
	}
}

var (
	menubarDiscover      = updater.DiscoverForCheck
	menubarBuildCheckers = updater.BuildCheckers
	menubarExecUpdate    = (*menubarApp).execUpdate
)

type menubarApp struct {
	mu          sync.Mutex
	refreshing  bool
	updating    bool
	appCount    int
	openAtLogin bool
	cfg         *config.Config
	discovered  []*app.App
	results     []*checker.UpdateResult
	visuals     map[string]panelVisual
	notified    map[string]string
	deferred    deferredUpdates
	quitWake    chan struct{}
	retryID     string
	retryDone   chan struct{}
	schedule    checkSchedule
}

func menubarCheckInterval() time.Duration {
	cfg, err := config.Load(config.DefaultPath())
	if err != nil {
		return 6 * time.Hour
	}
	return time.Duration(cfg.ScheduleIntervalOrDefault()) * time.Hour
}

func (m *menubarApp) refresh() { m.refreshAs(fullCheck) }

func (m *menubarApp) refreshAs(kind checkKind) {
	m.mu.Lock()
	if m.refreshing || m.updating {
		m.mu.Unlock()
		return
	}
	m.refreshing = true
	m.openAtLogin = loginItemInstalled()
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.refreshing = false
		m.mu.Unlock()
	}()

	if err := reclaimOrYieldMenubar(); err != nil {
		if errors.Is(err, errMenubarAlreadyRunning) || errors.Is(err, errMenubarStaleQuit) {
			requestMenubarStop()
			return
		}
		_, _ = fmt.Fprintf(os.Stderr, "menubar reclaim: %v\n", err)
	}

	m.publish("checking", 0)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	updatable, err := m.checkAs(ctx, kind)
	if errors.Is(err, errCheckInconclusive) {
		m.publish("", 0)
		return
	}
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "check: %v\n", err)
		prev := m.snapshotDeferred()
		kept := pruneDeferredOnCheckError(prev)
		m.mu.Lock()
		m.discovered, m.results, m.appCount = pruneStaleDesktopState(m.discovered, m.results, m.cfg)
		m.schedule.record(kind, menubarNow(), 0, 0, err)
		nextDeferred := make(deferredUpdates, len(kept))
		for oldRes, oldWait := range kept {
			if m.deferred[oldRes] == oldWait {
				nextDeferred[oldRes] = oldWait
			}
		}
		if len(nextDeferred) == 0 {
			m.deferred = nil
		} else {
			m.deferred = nextDeferred
			select {
			case m.quitWake <- struct{}{}:
			default:
			}
		}
		m.mu.Unlock()
		m.publish("", 0)
		return
	}
	m.mu.Lock()
	updating := m.updating
	m.mu.Unlock()
	if updating {
		return
	}
	m.notifyNewUpdates(updatable)
	m.publish("", 0)
}

func (m *menubarApp) runCheck(ctx context.Context) ([]*checker.UpdateResult, error) {
	return m.checkAs(ctx, fullCheck)
}

func (m *menubarApp) checkAs(ctx context.Context, kind checkKind) ([]*checker.UpdateResult, error) {
	cfg, err := config.Load(config.DefaultPath())
	if err != nil {
		return nil, fmt.Errorf("failed to load config: %w", err)
	}
	runner := newRunner()
	var brew brewInventoryFailure
	discovered, err := menubarDiscover(ctx, cfg, runner, brew.warn)
	if err != nil {
		return nil, err
	}
	apps := updater.FilterIgnored(discovered, cfg)
	m.mu.Lock()
	m.cfg = cfg
	previous, previousCount := m.discovered, m.appCount
	m.discovered, m.appCount = discovered, len(apps)
	m.openAtLogin = loginItemInstalled()
	m.mu.Unlock()
	m.publish("checking", 0)

	checkers := menubarBuildCheckers(runner, cfg.ResolveGitHubToken())
	var done int
	results := updater.CheckAllProgress(ctx, apps, checkers, cfg.MaxConcurrentOrDefault(), func(*checker.UpdateResult) {
		done++
		if done%5 == 0 || done == len(apps) {
			m.publish("checking", done)
		}
	})

	unchecked, attempted := countUnchecked(results), len(results)
	failed := brew.err != nil || inconclusive(unchecked, attempted)
	var summary brewInventorySummary
	summary.knownCount = true
	if failed {
		summary = brew.reconcile(previous, discovered, results, cfg)
		unchecked += summary.extraUnchecked
		attempted += summary.extraUnchecked
		if !summary.knownCount {
			unchecked, attempted = 0, 0
		}
	}
	if kind == retryCheck && failed {
		m.mu.Lock()
		m.discovered, m.results, m.appCount = pruneStaleDesktopState(previous, m.results, m.cfg)
		m.schedule.record(kind, menubarNow(), unchecked, attempted, brew.err)
		m.mu.Unlock()
		return nil, errCheckInconclusive
	}

	checkedWith := cfg
	cfg, err = config.Load(config.DefaultPath())
	if err != nil {
		m.mu.Lock()
		m.discovered, m.appCount = previous, previousCount
		m.mu.Unlock()
		return nil, fmt.Errorf("failed to load config: %w", err)
	}
	waiting := make(deferredUpdates)
	if cfg.YOLOMode {
		backgroundBatch{waiting: waiting, checkedWith: checkedWith}.apply(ctx, cfg, results)
	}

	var updatable []*checker.UpdateResult
	for _, result := range results {
		result.ReleaseVendorFailure()
		if result.HasUpdate && result.Error == nil && !cfg.IsPinned(result.App.BundleID) && !cfg.IsIgnored(result.App.BundleID) {
			updatable = append(updatable, result)
		}
	}
	prev := m.snapshotDeferred()
	preserved := preservedDeferredAfterRefresh(prev, waiting, results, cfg)
	m.mu.Lock()
	m.cfg = cfg
	if failed {
		m.discovered = slices.Concat(summary.discovered, summary.missing)
		m.appCount += len(summary.missing)
		results = retainKnownUpdates(m.results, results, m.discovered)
	}
	m.results = results
	cacheEntries := cacheEntriesFromResults(results, cfg.IsPinned)
	m.schedule.record(kind, menubarNow(), unchecked, attempted, brew.err)
	for id, visual := range m.visuals {
		if visual.recheckFailed {
			delete(m.visuals, id)
		}
	}
	for oldRes, oldWait := range preserved {
		if m.deferred[oldRes] == oldWait && !hasDeferredMatch(waiting, oldRes.App) {
			waiting[oldRes] = oldWait
		}
	}
	m.deferred = waiting
	if len(waiting) > 0 {
		select {
		case m.quitWake <- struct{}{}:
		default:
		}
	}
	m.mu.Unlock()
	writeCheckCache(cacheEntries)
	return updatable, nil
}

func (m *menubarApp) notifyNewUpdates(updatable []*checker.UpdateResult) {
	m.mu.Lock()
	var fresh []string
	for _, result := range updatable {
		if m.deferred[result] != nil {
			continue
		}
		if m.notified[result.App.BundleID] != result.LatestVersion {
			m.notified[result.App.BundleID] = result.LatestVersion
			fresh = append(fresh, result.App.Name)
		}
	}
	m.mu.Unlock()
	if len(fresh) == 0 {
		return
	}
	msg := strings.Join(fresh, ", ")
	if len(fresh) > 3 {
		msg = fmt.Sprintf("%s and %d more", strings.Join(fresh[:3], ", "), len(fresh)-3)
	}
	notifyUser(context.Background(), fmt.Sprintf("%d update(s) available", len(fresh)), "", msg)
}

func (m *menubarApp) publish(phase string, checked int) {
	m.mu.Lock()
	if m.updating && phase != "updating" {
		m.mu.Unlock()
		return
	}
	snap := buildPanelSnapshot(m.panelBuild(phase, checked))
	m.mu.Unlock()
	panelUI.publish(snap)
}

func (m *menubarApp) panelBuild(phase string, checked int) panelBuild {
	return panelBuild{
		cfg:         m.cfg,
		discovered:  m.discovered,
		results:     m.results,
		phase:       phase,
		checked:     checked,
		openAtLogin: m.openAtLogin,
		visuals:     m.visuals,
		schedule:    m.schedule,
	}
}

func (m *menubarApp) handleActions() {
	for action := range panelActions {
		switch action.kind {
		case "check":
			go m.refresh()
		case "update":
			if action.arg != "" {
				go m.runUpdates([]string{action.arg})
			}
		case "updateAll":
			go m.runUpdates(m.pendingIDs())
		case "pin":
			m.mutate(func(cfg *config.Config) { cfg.Pin(action.arg) })
		case "unpin":
			m.mutate(func(cfg *config.Config) { cfg.Unpin(action.arg) })
		case "ignore":
			m.mutate(func(cfg *config.Config) { cfg.Ignore(action.arg) })
		case "unignore":
			m.mutate(func(cfg *config.Config) { cfg.Unignore(action.arg) })
		case "auto":
			enable := action.arg == "1"
			m.mutate(func(cfg *config.Config) { cfg.YOLOMode = enable })
			if enable {
				go m.refresh()
			}
		case "interval":
			hours := panelHours(action.arg)
			if hours == 0 {
				continue
			}
			m.mutate(func(cfg *config.Config) { cfg.ScheduleInterval = hours })
		case "login":
			m.setLogin(action.arg == "1")
		case "quit":
			requestMenubarStop()
			return
		}
	}
}

func (m *menubarApp) pendingIDs() []string {
	m.mu.Lock()
	snap := buildPanelSnapshot(m.panelBuild("", 0))
	m.mu.Unlock()
	var ids []string
	for _, row := range snap.Rows {
		if row.Outcome == "pending" {
			ids = append(ids, row.ID)
		}
	}
	return ids
}

func (m *menubarApp) mutate(fn func(*config.Config)) {
	path := config.DefaultPath()
	cfg, err := config.Load(path)
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "config: %v\n", err)
		return
	}
	fn(cfg)
	if err := cfg.Save(path); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "config: %v\n", err)
		return
	}
	m.mu.Lock()
	m.cfg = cfg
	for r := range m.deferred {
		if !cfg.YOLOMode || !backgroundEligible(cfg, r) {
			delete(m.deferred, r)
		}
	}
	m.mu.Unlock()
	m.publish("", 0)
}

func (m *menubarApp) setLogin(enabled bool) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	runner := newRunner()
	installed := loginItemInstalled()
	if enabled && !installed {
		if err := installMenubarAgent(ctx, runner, false); err != nil {
			_, _ = fmt.Fprintf(os.Stderr, "login item: %v\n", err)
		}
	}
	if !enabled && installed {
		if err := removeMenubarAgent(ctx, runner); err != nil {
			_, _ = fmt.Fprintf(os.Stderr, "login item: %v\n", err)
		}
	}
	m.mu.Lock()
	m.openAtLogin = loginItemInstalled()
	m.mu.Unlock()
	m.publish("", 0)
}

func (m *menubarApp) runUpdates(ids []string) {
	if len(ids) == 0 || !m.beginUpdate(ids) {
		return
	}
	finished := false
	defer func() {
		if !finished {
			m.finishUpdate()
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	activity, err := updateActivityLock(ctx, false)
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "cannot start updates: %v\n", err)
		return
	}
	defer func() {
		if err := activity.Close(); err != nil {
			_, _ = fmt.Fprintf(os.Stderr, "update lock: %v\n", err)
		}
	}()

	for index, id := range ids {
		m.mu.Lock()
		if m.visuals == nil {
			m.visuals = map[string]panelVisual{}
		}
		for otherIndex, other := range ids {
			switch {
			case otherIndex < index:
				m.visuals[other] = panelVisual{outcome: "done"}
			case otherIndex == index:
				m.visuals[other] = panelVisual{outcome: "active"}
			default:
				m.visuals[other] = panelVisual{outcome: "queued"}
			}
		}
		m.mu.Unlock()
		m.publish("updating", 0)
		if err := menubarExecUpdate(m, ctx, id); err != nil {
			_, _ = fmt.Fprintf(os.Stderr, "update %s failed: %v\n", id, err)
			m.mu.Lock()
			m.visuals[id] = panelVisual{outcome: "pending"}
			m.mu.Unlock()
			m.publish("updating", 0)
		}
	}
	m.waitUntilIdle()
	m.finishUpdate()
	finished = true
	m.refresh()
}

func (m *menubarApp) beginUpdate(ids []string) bool {
	m.mu.Lock()
	if m.updating {
		m.mu.Unlock()
		return false
	}
	m.updating = true
	id, done := m.retryID, m.retryDone
	m.mu.Unlock()
	if done != nil && slices.Contains(ids, id) {
		<-done
	}
	return true
}

func (m *menubarApp) finishUpdate() {
	m.mu.Lock()
	m.updating = false
	m.visuals = nil
	m.mu.Unlock()
}

func (m *menubarApp) waitUntilIdle() {
	deadline := time.Now().Add(30 * time.Minute)
	for time.Now().Before(deadline) {
		m.mu.Lock()
		busy := m.refreshing
		m.mu.Unlock()
		if !busy {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (m *menubarApp) execUpdate(ctx context.Context, id string) error {
	name := m.rowName(id)
	self, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, self, "update", "--bundle-id", id)
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

func (m *menubarApp) rowName(id string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, item := range m.discovered {
		if panelRowID(item) == id && item.Name != "" {
			return item.Name
		}
	}
	return id
}

func loginItemInstalled() bool {
	path, err := menubarPlistPath()
	if err != nil {
		return false
	}
	_, err = os.Stat(path)
	return err == nil
}
