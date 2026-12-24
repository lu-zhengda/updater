//go:build darwin

package main

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lu-zhengda/updater/internal/app"
	"github.com/lu-zhengda/updater/internal/checker"
	"github.com/lu-zhengda/updater/internal/config"
	"github.com/lu-zhengda/updater/internal/updater"
)

type perAppChecker struct {
	name   string
	accept func(*app.App) bool
	latest map[string]string
	fail   map[string]bool
}

func (c *perAppChecker) Name() string { return c.name }

func (c *perAppChecker) CanCheck(a *app.App) bool { return c.accept == nil || c.accept(a) }

func (c *perAppChecker) Check(_ context.Context, a *app.App) (*checker.UpdateResult, error) {
	if c.fail[a.BundleID] {
		return nil, errors.New("rate limited")
	}
	latest := c.latest[a.BundleID]
	if latest == "" {
		latest = a.Version
	}
	return &checker.UpdateResult{App: a, Source: c.name, CurrentVersion: a.Version, LatestVersion: latest, HasUpdate: a.Version != latest}, nil
}

func useCheckers(m *menubarApp, checkers ...checker.Checker) *menubarApp {
	menubarBuildCheckers = func(checker.CmdRunner, string) []checker.Checker { return checkers }
	return m
}

func pendingRows(snap panelSnapshot) string {
	var pending []string
	for _, row := range snap.Rows {
		if row.Outcome == "pending" {
			pending = append(pending, row.ID+"="+row.Latest)
		}
	}
	slices.Sort(pending)
	return strings.Join(pending, " ")
}

func newFleet(t *testing.T, size int) (*menubarApp, *perAppChecker) {
	t.Helper()
	m, _, apps := newScheduleHarness(t)
	*apps = nil
	for i := range size {
		*apps = append(*apps, &app.App{Name: fmt.Sprintf("App %d", i), BundleID: fmt.Sprintf("org.example.app%d", i), Version: "1.0"})
	}
	source := &perAppChecker{name: "github", latest: map[string]string{"org.example.app0": "2.0"}, fail: map[string]bool{}}
	return useCheckers(m, source), source
}

func TestMenubarKeepsKnownUpdateWhenItsCheckFails(t *testing.T) {
	const known = "org.example.app0=2.0"
	for _, tc := range []struct{ apps, failing int }{{1, 1}, {3, 1}, {43, 21}, {43, 22}, {43, 43}} {
		t.Run(fmt.Sprintf("%d of %d", tc.failing, tc.apps), func(t *testing.T) {
			m, source := newFleet(t, tc.apps)
			start := time.Now()
			menubarNow = func() time.Time { return start }
			t.Cleanup(func() { menubarNow = time.Now })
			m.refresh()
			if snap := menubarSnapshot(m); snap.CheckFailed || pendingRows(snap) != known {
				t.Fatalf("seed: %+v", snap)
			}
			for i := range tc.failing {
				source.fail[fmt.Sprintf("org.example.app%d", i)] = true
			}
			menubarNow = func() time.Time { return start.Add(time.Hour) }
			for _, kind := range []checkKind{fullCheck, retryCheck, fullCheck} {
				m.refreshAs(kind)
				snap := menubarSnapshot(m)
				if snap.Phase != "updates" || pendingRows(snap) != known || !snap.CheckFailed || snap.UncheckedApps != tc.failing || snap.LastChecked != start.Unix() {
					t.Fatalf("phase=%s pending=%q failed=%t unchecked=%d", snap.Phase, pendingRows(snap), snap.CheckFailed, snap.UncheckedApps)
				}
			}
			clear(source.fail)
			clear(source.latest)
			m.refreshAs(retryCheck)
			if snap := menubarSnapshot(m); snap.Phase != "upToDate" || snap.LastChecked != start.Add(time.Hour).Unix() {
				t.Fatalf("recovery: %+v", snap)
			}
		})
	}
}

func TestMenubarRecoveryRetryKeepsUpdateItCouldNotCheck(t *testing.T) {
	m, source := newFleet(t, 3)
	m.refresh()
	for i := range 3 {
		source.fail[fmt.Sprintf("org.example.app%d", i)] = true
	}
	m.refresh()
	source.fail = map[string]bool{"org.example.app0": true}
	m.refreshAs(retryCheck)
	if snap := menubarSnapshot(m); snap.Phase != "updates" || pendingRows(snap) != "org.example.app0=2.0" || snap.UncheckedApps != 1 {
		t.Fatalf("retry after the outage: %+v", snap)
	}
}

func packageFixtures() map[string]*app.App {
	return map[string]*app.App{
		"brew formulae":     {Name: "tool", BundleID: "homebrew.formula.tool", FormulaName: "tool", Source: app.SourceBrewFormula, InstalledViaBrew: true},
		"brew CLI casks":    {Name: "tool", BundleID: app.BrewCaskIDPrefix + "tool", CaskName: "tool", Source: app.SourceBrew, InstalledViaBrew: true},
		"npm packages":      {Name: "tool", BundleID: "npm.global.tool", NpmPackage: "tool", Source: app.SourceNpm},
		"pnpm packages":     {Name: "tool", BundleID: "pnpm.global.tool", PnpmPackage: "tool", Source: app.SourcePnpm},
		"pipx applications": {Name: "tool", BundleID: "pipx.venv.tool", PipxEnvironment: "tool", Source: app.SourcePipx},
		"uv tools":          {Name: "tool", BundleID: "uv.tool.tool", UvTool: "tool", Source: app.SourceUv},
		"cargo crates":      {Name: "tool", BundleID: "cargo.crate.tool", CargoCrate: "tool", Source: app.SourceCargo},
	}
}

func newPackageHarness(t *testing.T, source string, item *app.App) (m *menubarApp, fail map[string]bool, installed *string, listErr *error) {
	t.Helper()
	m, _, apps := newScheduleHarness(t)
	fail = map[string]bool{}
	useCheckers(m,
		&perAppChecker{name: string(item.Source), accept: func(a *app.App) bool { return a.Source == item.Source }, latest: map[string]string{item.BundleID: "2.0"}, fail: fail},
		&perAppChecker{name: "github", fail: fail})
	version, listing := "1.0", error(nil)
	menubarDiscover = func(_ context.Context, _ *config.Config, _ checker.CmdRunner, warn func(string, error)) ([]*app.App, error) {
		items := slices.Clone(*apps)
		if listing != nil {
			warn(source, listing)
		} else if version != "" {
			copied := *item
			copied.Version = version
			items = append(items, &copied)
		}
		return items, nil
	}
	return m, fail, &version, &listing
}

func TestMenubarFailedRetryUsesTheFreshPackageList(t *testing.T) {
	for source, item := range packageFixtures() {
		for name, version := range map[string]string{"removed": "", "upgraded": "2.0", "replaced": "1.5"} {
			t.Run(source+" "+name, func(t *testing.T) {
				m, fail, installed, _ := newPackageHarness(t, source, item)
				m.refresh()
				if got := pendingRows(menubarSnapshot(m)); got != item.BundleID+"=2.0" {
					t.Fatalf("seed: %q", got)
				}
				for _, id := range []string{item.BundleID, "org.example.one", "org.example.two"} {
					fail[id] = true
				}
				*installed = version
				m.refreshAs(retryCheck)
				snap := menubarSnapshot(m)
				if pendingRows(snap) != "" || len(m.pendingIDs()) != 0 || snap.Phase != "checkFailed" {
					t.Fatalf("stale package still pending: %+v", snap)
				}
				row := slices.IndexFunc(snap.Rows, func(row panelRow) bool { return row.ID == item.BundleID })
				if (row >= 0) != (version != "") || row >= 0 && snap.Rows[row].Current != version {
					t.Fatalf("fresh list was thrown away: %+v", snap.Rows)
				}
			})
		}
	}
}

func TestMenubarFailedListingKeepsItsPackages(t *testing.T) {
	for source, item := range packageFixtures() {
		t.Run(source, func(t *testing.T) {
			m, fail, installed, listErr := newPackageHarness(t, source, item)
			m.refresh()
			*listErr = errors.New("exit status 1")
			for _, kind := range []checkKind{fullCheck, retryCheck} {
				m.refreshAs(kind)
				if snap := menubarSnapshot(m); pendingRows(snap) != item.BundleID+"=2.0" || snap.Phase != "updates" || snap.UncheckedApps != 1 {
					t.Fatalf("lost packages: %+v", snap)
				}
			}
			fail["org.example.one"], fail["org.example.two"] = true, true
			m.refresh()
			if snap := menubarSnapshot(m); pendingRows(snap) != item.BundleID+"=2.0" || snap.UncheckedApps != 3 {
				t.Fatalf("lost packages when other checks failed too: %+v", snap)
			}
			clear(fail)
			*listErr, *installed = nil, ""
			m.refreshAs(retryCheck)
			if snap := menubarSnapshot(m); snap.Phase != "upToDate" || len(snap.Rows) != 2 {
				t.Fatalf("package removed while the listing failed: %+v", snap)
			}
		})
	}
}

func TestMenubarScansOverThreeDays(t *testing.T) {
	loop := filepath.Join(t.TempDir(), "Caskroom")
	link := filepath.Join(loop, "broken", "1.0", "Broken.app")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(link, link); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name     string
		caskroom string
		failing  int
		listing  string
		scans    int
		phase    string
	}{
		{"healthy", "", 0, "", 4, "upToDate"},
		{"one unreadable Caskroom link", loop, 0, "", 4, "upToDate"},
		{"one app always fails", "", 1, "", 4, "checkFailed"},
		{"npm cannot be listed", "", 0, "npm packages", 4, "checkFailed"},
		{"offline", "", 40, "", 76, "checkFailed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, source := newFleet(t, 40)
			clear(source.latest)
			for i := range tc.failing {
				source.fail[fmt.Sprintf("org.example.app%d", i)] = true
			}
			newRunner = func() checker.CmdRunner {
				return &checker.MultiMockCmdRunner{Responses: map[string]checker.MockResponse{"brew --caskroom": {Output: []byte(tc.caskroom)}}}
			}
			scans := 0
			menubarDiscover = func(ctx context.Context, cfg *config.Config, runner checker.CmdRunner, warn func(string, error)) ([]*app.App, error) {
				scans++
				items, err := discoverAll(ctx, cfg, runner)
				if err != nil {
					return nil, err
				}
				if tc.listing != "" {
					warn(tc.listing, errors.New("exit status 1"))
				}
				return updater.EnrichForCheck(ctx, items, cfg, runner, warn)
			}
			start := time.Now()
			now := start
			menubarNow = func() time.Time { return now }
			t.Cleanup(func() { menubarNow = time.Now })
			m.refresh()
			for ; !now.After(start.Add(72 * time.Hour)); now = now.Add(time.Minute) {
				if kind, due := m.schedule.next(now, 24*time.Hour); due {
					m.refreshAs(kind)
				}
			}
			if snap := menubarSnapshot(m); scans != tc.scans || snap.Phase != tc.phase || snap.UncheckedApps != tc.failing {
				t.Fatalf("scans=%d phase=%s unchecked=%d, want %d %s %d", scans, snap.Phase, snap.UncheckedApps, tc.scans, tc.phase, tc.failing)
			}
		})
	}
}

func TestMenubarQuietVendorFailureIsNotAnAnswer(t *testing.T) {
	m, _, apps := newScheduleHarness(t)
	*apps = []*app.App{{Name: "Editor", BundleID: "org.example.editor", Version: "1.0", Source: app.SourceElectron,
		ElectronUpdateURL: "https://updates.example.invalid", ElectronUpdateFormat: "vscode"}}
	vendor := &perAppChecker{name: "vendor", latest: map[string]string{"org.example.editor": "2.0"}, fail: map[string]bool{}}
	useCheckers(m, vendor)
	m.refresh()
	vendor.fail["org.example.editor"] = true
	m.refresh()
	if snap := menubarSnapshot(m); pendingRows(snap) != "org.example.editor=2.0" || snap.UncheckedApps != 1 {
		t.Fatalf("vendor failure read as current: %+v", snap)
	}
}

func TestMenubarFailedMASCommandKeepsTheKnownUpdate(t *testing.T) {
	m, _, apps := newScheduleHarness(t)
	*apps = nil
	discover := menubarDiscover
	menubarDiscover = func(ctx context.Context, cfg *config.Config, runner checker.CmdRunner, warn func(string, error)) ([]*app.App, error) {
		*apps = []*app.App{{Name: "Store App", BundleID: "org.example.store", Version: "1.0", Source: app.SourceMAS, Path: "/Applications/Store App.app"}}
		return discover(ctx, cfg, runner, warn)
	}
	response := checker.MockResponse{Output: []byte("100000001 Store App (1.0 -> 2.0)\n")}
	menubarBuildCheckers = func(checker.CmdRunner, string) []checker.Checker {
		return []checker.Checker{checker.NewMASChecker(&checker.MultiMockCmdRunner{Responses: map[string]checker.MockResponse{
			"mas outdated": response,
			"mdls -raw -name kMDItemAppStoreAdamID /Applications/Store App.app": {Output: []byte("(null)")},
		}})}
	}
	m.refresh()
	if got := pendingRows(menubarSnapshot(m)); got != "org.example.store=2.0" {
		t.Fatalf("seed: %q", got)
	}
	response = checker.MockResponse{Err: errors.New("exit status 1")}
	m.refresh()
	if snap := menubarSnapshot(m); pendingRows(snap) != "org.example.store=2.0" || snap.UncheckedApps != 1 {
		t.Fatalf("a failed command read as current: %+v", snap)
	}
	response = checker.MockResponse{}
	m.refresh()
	if snap := menubarSnapshot(m); snap.Phase != "upToDate" {
		t.Fatalf("recovery: %+v", snap)
	}
}

type noCaskChecker struct{ perAppChecker }

func (*noCaskChecker) Check(context.Context, *app.App) (*checker.UpdateResult, error) {
	return nil, checker.ErrNoMatchingCask
}

func TestMenubarNoAnswerKeepsTheKnownUpdate(t *testing.T) {
	m, _ := newFleet(t, 3)
	m.refresh()
	useCheckers(m, &noCaskChecker{})
	m.refresh()
	if snap := menubarSnapshot(m); pendingRows(snap) != "org.example.app0=2.0" || snap.UncheckedApps != 1 {
		t.Fatalf("no answer read as current: %+v", snap)
	}
}

func TestMenubarMostlyFailedRetryShowsButDoesNotActOnNewUpdates(t *testing.T) {
	m, source := newFleet(t, 3)
	source.fail["org.example.app1"], source.fail["org.example.app2"] = true, true
	for kind, want := range map[checkKind]int{retryCheck: 0, fullCheck: 1} {
		updates, err := m.checkAs(t.Context(), kind)
		if err != nil || len(updates) != want {
			t.Fatalf("check %d acts on %d updates, want %d (%v)", kind, len(updates), want, err)
		}
		if got := pendingRows(menubarSnapshot(m)); got != "org.example.app0=2.0" {
			t.Fatalf("check %d shows %q", kind, got)
		}
	}
}

func TestMenubarIgnoringAndUnignoringFollowsTheRule(t *testing.T) {
	m, source := newFleet(t, 3)
	source.fail["org.example.app1"] = true
	m.refresh()
	m.mutate(func(cfg *config.Config) { cfg.Ignore("org.example.app0"); cfg.Ignore("org.example.app1") })
	if snap := menubarSnapshot(m); snap.Phase != "upToDate" {
		t.Fatalf("ignored apps still counted: %+v", snap)
	}
	m.refresh()
	m.mutate(func(cfg *config.Config) { cfg.Unignore("org.example.app0"); cfg.Unignore("org.example.app1") })
	if snap := menubarSnapshot(m); pendingRows(snap) != "org.example.app0=2.0" || snap.UncheckedApps != 2 {
		t.Fatalf("apps that were not checked read as current: %+v", snap)
	}
}

func TestMenubarAppEnabledDuringACheckIsNotUpToDate(t *testing.T) {
	m, source := newFleet(t, 2)
	clear(source.latest)
	m.mutate(func(cfg *config.Config) { cfg.Ignore("org.example.app1") })
	discover := menubarDiscover
	menubarDiscover = func(ctx context.Context, cfg *config.Config, runner checker.CmdRunner, warn func(string, error)) ([]*app.App, error) {
		m.mutate(func(cfg *config.Config) { cfg.Unignore("org.example.app1") })
		return discover(ctx, cfg, runner, warn)
	}
	m.refresh()
	if snap := menubarSnapshot(m); snap.Phase != "checkFailed" || snap.UncheckedApps != 1 || snap.LastChecked != 0 {
		t.Fatalf("an app the check skipped read as current: %+v", snap)
	}
	m.refresh()
	if snap := menubarSnapshot(m); snap.Phase != "upToDate" {
		t.Fatalf("next check: %+v", snap)
	}
}

func TestMenubarChecksAnAppEnabledWhileBusy(t *testing.T) {
	const enabled = "org.example.app0"
	start := func(t *testing.T) *menubarApp {
		m, _ := newFleet(t, 2)
		m.mutate(func(cfg *config.Config) { cfg.Ignore(enabled) })
		return m
	}
	unignore := func(t *testing.T, m *menubarApp) {
		t.Helper()
		done := make(chan struct{})
		go func() { defer close(done); m.handleActions() }()
		panelActions <- panelAction{kind: "unignore", arg: enabled}
		waitCondition(t, 5*time.Second, func() bool {
			m.mu.Lock()
			defer m.mu.Unlock()
			return m.recheckWanted
		})
		t.Cleanup(func() {
			enqueuePanelAction("quit", "")
			<-done
			menubarStopRequested.Store(false)
		})
	}
	checked := func(t *testing.T, m *menubarApp) {
		t.Helper()
		if snap := menubarSnapshot(m); pendingRows(snap) != enabled+"=2.0" || snap.CheckFailed {
			t.Fatalf("the enabled app was not checked: %+v", snap)
		}
	}
	t.Run("check", func(t *testing.T) {
		m := start(t)
		discover, scans := menubarDiscover, 0
		menubarDiscover = func(ctx context.Context, cfg *config.Config, runner checker.CmdRunner, warn func(string, error)) ([]*app.App, error) {
			if scans++; scans == 1 {
				unignore(t, m)
			}
			return discover(ctx, cfg, runner, warn)
		}
		m.refresh()
		checked(t, m)
		if scans != 2 {
			t.Fatalf("scans = %d, want the running check and one more", scans)
		}
	})
	t.Run("update that cannot start", func(t *testing.T) {
		m := start(t)
		if err := os.Mkdir(filepath.Join(filepath.Dir(config.DefaultPath()), "update.lock"), 0o755); err != nil {
			t.Fatal(err)
		}
		m.retryID, m.retryDone = "org.example.app1", make(chan struct{})
		finished := make(chan struct{})
		go func() { defer close(finished); m.runUpdates([]string{m.retryID}) }()
		waitCondition(t, 5*time.Second, func() bool {
			m.mu.Lock()
			defer m.mu.Unlock()
			return m.updating
		})
		unignore(t, m)
		close(m.retryDone)
		<-finished
		checked(t, m)
	})
	t.Run("deferred update", func(t *testing.T) {
		m := start(t)
		m.mutate(func(cfg *config.Config) { cfg.YOLOMode = true })
		path := filepath.Join(t.TempDir(), "Waiting.app")
		writeFakeAppPlist(t, path, "org.example.waiting", "1.0")
		waiting := &app.App{Name: "Waiting", BundleID: "org.example.waiting", Path: path, Version: "1.0"}
		m.deferred = deferredUpdates{{App: waiting, Source: "github"}: {pid: 1 << 30, cfg: m.cfg}}
		build, builds := menubarBuildCheckers, 0
		menubarBuildCheckers = func(runner checker.CmdRunner, token string) []checker.Checker {
			if builds++; builds == 1 {
				m.mutate(func(cfg *config.Config) { cfg.YOLOMode = false })
				unignore(t, m)
			}
			return build(runner, token)
		}
		m.retryExited(t.Context())
		checked(t, m)
		if builds != 2 {
			t.Fatalf("checker builds = %d, want the retry and one check", builds)
		}
	})
}

type worldItem struct {
	id, kind  string
	path      string
	installed bool
	version   int
	latest    int
	failing   bool
}

type seenItem struct {
	version   int
	known     int
	unchecked bool
	owned     bool
}

func TestMenubarRuleHoldsOverRandomSequences(t *testing.T) {
	inventories := map[string]string{"formula": "brew formulae", "cli": "brew CLI casks", "npm": "npm packages", "cask": "brew app casks", "app": "", "macos": ""}
	for seed := range uint64(80) {
		m, _, _ := newScheduleHarness(t)
		random := rand.New(rand.NewPCG(seed, 84))
		appsDir := filepath.Join(t.TempDir(), "Applications")
		if err := os.MkdirAll(appsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		world := []*worldItem{
			{id: "org.example.one", kind: "app"}, {id: "org.example.two", kind: "app"}, {id: "org.example.owned", kind: "cask"},
			{id: "homebrew.formula.tool", kind: "formula"}, {id: "homebrew.formula.other", kind: "formula"},
			{id: app.BrewCaskIDPrefix + "tool", kind: "cli"}, {id: "npm.global.tool", kind: "npm"}, {id: "com.apple.macOS", kind: "macos"},
		}
		write := func(item *worldItem) {
			if item.path == "" {
				return
			}
			if err := os.RemoveAll(item.path); err != nil {
				t.Fatal(err)
			}
			if item.installed {
				writeFakeAppPlist(t, item.path, item.id, fmt.Sprintf("%d.0", item.version))
			}
		}
		for _, item := range world {
			item.installed, item.version, item.latest = true, 1, 1+random.IntN(2)
			if item.kind == "app" || item.kind == "cask" {
				item.path = filepath.Join(appsDir, item.id+".app")
			}
			write(item)
		}

		broken := map[string]bool{}
		scanBroken, nothingListed, linkBroken, macOSMissing := false, false, false, false
		duringCheck := func() {}
		menubarDiscover = func(_ context.Context, _ *config.Config, _ checker.CmdRunner, warn func(string, error)) ([]*app.App, error) {
			duringCheck()
			if scanBroken {
				return nil, errors.New("applications folder unavailable")
			}
			found, err := app.Discover(appsDir)
			if err != nil {
				return nil, err
			}
			for _, item := range found {
				if item.BundleID == "org.example.owned" && !broken["cask"] && !linkBroken {
					item.InstalledViaBrew, item.CaskName, item.Source = true, "owned", app.SourceBrew
				}
			}
			for kind, name := range inventories {
				if broken[kind] {
					warn(name, errors.New("exit status 1"))
				}
			}
			if linkBroken && !broken["cask"] {
				warn("brew app casks", checker.ErrCaskroomIncomplete)
			}
			for _, item := range world {
				if !item.installed || item.path != "" || broken[item.kind] || item.kind == "macos" && macOSMissing {
					continue
				}
				listed := &app.App{Name: item.id, BundleID: item.id, Version: fmt.Sprintf("%d.0", item.version)}
				switch item.kind {
				case "formula":
					listed.FormulaName, listed.Source, listed.InstalledViaBrew = "tool", app.SourceBrewFormula, true
				case "cli":
					listed.CaskName, listed.Source, listed.InstalledViaBrew = "tool", app.SourceBrew, true
				case "npm":
					listed.NpmPackage, listed.Source = "tool", app.SourceNpm
				case "macos":
					listed.Source = app.SourceSystem
				}
				found = append(found, listed)
			}
			nothingListed = len(found) == 0
			return found, nil
		}
		latest, failing := map[string]string{}, map[string]bool{}
		var checkers []checker.Checker
		for name, accept := range map[string]func(*app.App) bool{
			"formula": func(a *app.App) bool { return a.Source == app.SourceBrewFormula },
			"brew":    func(a *app.App) bool { return a.Source == app.SourceBrew && a.InstalledViaBrew },
			"npm":     func(a *app.App) bool { return a.Source == app.SourceNpm },
			"system":  func(a *app.App) bool { return a.Source == app.SourceSystem },
			"github":  func(a *app.App) bool { return a.Source == app.SourceUnknown },
		} {
			checkers = append(checkers, &perAppChecker{name: name, accept: accept, latest: latest, fail: failing})
		}
		useCheckers(m, checkers...)

		seen := map[string]*seenItem{}
		ignored := map[string]bool{}
		failedKinds := map[string]bool{}
		start := time.Unix(1_800_000_000, 0)
		now, complete := start, int64(0)
		menubarNow = func() time.Time { return now }
		t.Cleanup(func() { menubarNow = time.Now })
		var history []string
		verify := func() bool {
			t.Helper()
			var rows, pending []string
			unchecked, counted := 0, map[string]bool{}
			for id, item := range seen {
				rows = append(rows, id)
				if ignored[id] {
					continue
				}
				if item.unchecked {
					unchecked++
					kind := world[slices.IndexFunc(world, func(w *worldItem) bool { return w.id == id })].kind
					if kind == "cask" && !item.owned {
						kind = "app"
					}
					counted[inventories[kind]] = true
				}
				if item.known > 0 {
					pending = append(pending, fmt.Sprintf("%s=%d.0", id, item.known))
				}
			}
			uncounted := false
			for kind := range failedKinds {
				uncounted = uncounted || !counted[inventories[kind]]
			}
			failed := unchecked > 0 || uncounted
			if uncounted {
				unchecked = 0
			}
			phase := "upToDate"
			if len(pending) > 0 {
				phase = "updates"
			} else if failed {
				phase = "checkFailed"
			}
			slices.Sort(rows)
			slices.Sort(pending)
			snap := menubarSnapshot(m)
			var got []string
			for _, row := range snap.Rows {
				got = append(got, row.ID)
			}
			slices.Sort(got)
			if !slices.Equal(got, rows) || pendingRows(snap) != strings.Join(pending, " ") || snap.Phase != phase || snap.CheckFailed != failed || snap.UncheckedApps != unchecked {
				t.Fatalf("seed %d\n%s\nwant rows=%v pending=%v phase=%s failed=%t unchecked=%d\n got rows=%v pending=%s phase=%s failed=%t unchecked=%d",
					seed, strings.Join(history, "\n"), rows, pending, phase, failed, unchecked, got, pendingRows(snap), snap.Phase, snap.CheckFailed, snap.UncheckedApps)
			}
			return failed
		}

		toggle := func(step int, item *worldItem, when string) {
			ignored[item.id] = !ignored[item.id]
			m.mutate(func(cfg *config.Config) {
				cfg.Unignore(item.id)
				if ignored[item.id] {
					cfg.Ignore(item.id)
				}
			})
			history = append(history, fmt.Sprintf("step %d: %s ignored=%t %s", step, item.id, ignored[item.id], when))
		}

		for step := range 40 {
			for range 1 + random.IntN(3) {
				item := world[random.IntN(len(world))]
				switch random.IntN(6) {
				case 0:
					item.latest++
				case 1:
					item.version = item.latest
				case 2:
					item.installed = item.kind == "macos" || !item.installed
				case 3, 4:
					item.failing = !item.failing
				case 5:
					toggle(step, item, "before the check")
					verify()
				}
				write(item)
				latest[item.id], failing[item.id] = fmt.Sprintf("%d.0", item.latest), item.failing
			}
			for _, item := range world {
				latest[item.id] = fmt.Sprintf("%d.0", item.latest)
			}
			for _, kind := range []string{"formula", "cli", "npm", "cask"} {
				broken[kind] = random.IntN(4) == 0
			}
			scanBroken, linkBroken, macOSMissing = random.IntN(8) == 0, random.IntN(4) == 0, random.IntN(8) == 0
			kind := checkKind(random.IntN(2))
			now = now.Add(time.Minute)
			history = append(history, fmt.Sprintf("step %d: check=%d scanBroken=%t linkBroken=%t macOSMissing=%t broken=%v", step, kind, scanBroken, linkBroken, macOSMissing, broken))
			for _, item := range world {
				history = append(history, fmt.Sprintf("  %+v", *item))
			}
			nothingListed = false
			skipped := maps.Clone(ignored)
			duringCheck = func() {
				if random.IntN(3) == 0 {
					toggle(step, world[random.IntN(len(world))], "during the check")
				}
			}
			m.refreshAs(kind)

			failedKinds = map[string]bool{}
			for kind, failed := range broken {
				if failed && !scanBroken {
					failedKinds[kind] = true
				}
			}
			if scanBroken = scanBroken || nothingListed; scanBroken {
				failedKinds["app"] = true
			}
			for _, item := range world {
				old := seen[item.id]
				unlisted := scanBroken || broken[item.kind] && item.path == "" || item.kind == "macos" && macOSMissing
				present, version := item.installed, item.version
				if unlisted && item.path == "" {
					present = old != nil
					if present {
						version = old.version
					}
				}
				if !present || old == nil && unlisted {
					delete(seen, item.id)
					continue
				}
				next := &seenItem{version: version}
				if old != nil {
					next.owned = old.owned
					if old.version == version {
						next.known = old.known
					}
				}
				if item.kind == "cask" && !scanBroken && !broken["cask"] && !linkBroken {
					next.owned = true
				}
				next.unchecked = unlisted || item.failing || skipped[item.id] || next.owned && broken["cask"]
				if !next.unchecked {
					next.known = 0
					if item.latest != version {
						next.known = item.latest
					}
				}
				seen[item.id] = next
			}
			if !verify() {
				complete = now.Unix()
			}
			if got := menubarSnapshot(m).LastChecked; got != complete {
				t.Fatalf("seed %d\n%s\nlast complete check = %d, want %d", seed, strings.Join(history, "\n"), got, complete)
			}
		}
	}
}
