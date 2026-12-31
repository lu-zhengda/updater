package updater

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/lu-zhengda/updater/internal/app"
	"github.com/lu-zhengda/updater/internal/architecture"
	"github.com/lu-zhengda/updater/internal/checker"
	"github.com/lu-zhengda/updater/internal/config"
	"github.com/lu-zhengda/updater/internal/installer"
	"github.com/lu-zhengda/updater/internal/version"
)

// DiscoverApps scans /Applications and ~/Applications for installed apps.
// It also adds a synthetic macOS system entry for system update checks.
func DiscoverApps() ([]*app.App, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("failed to get home directory: %w", err)
	}

	dirs := []string{
		"/Applications",
		filepath.Join(home, "Applications"),
		"/Applications/Setapp",
		filepath.Join(home, "Applications", "Setapp"),
	}

	apps, err := app.Discover(dirs...)
	if err != nil {
		return nil, fmt.Errorf("failed to discover apps: %w", err)
	}

	// Add synthetic macOS system entry.
	macOSApp := MacOSSystemApp()
	if macOSApp != nil {
		apps = append(apps, macOSApp)
	}

	return apps, nil
}

// MacOSSystemApp creates a synthetic App entry for macOS system updates.
func MacOSSystemApp() *app.App {
	runner := &checker.RealCmdRunner{}
	output, err := runner.Run(context.Background(), "sw_vers", "-productVersion")
	if err != nil {
		return nil
	}
	version := strings.TrimSpace(string(output))
	if version == "" {
		return nil
	}
	return &app.App{
		Name:     "macOS",
		BundleID: "com.apple.macOS",
		Version:  version,
		Source:   app.SourceSystem,
	}
}

const (
	BrewFormulaeInventory = "brew formulae"
	BrewCLICaskInventory  = "brew CLI casks"
	BrewAppCaskInventory  = "brew app casks"

	formulaIDPrefix = "homebrew.formula."
	uvIDPrefix      = "uv.tool."
	npmIDPrefix     = "npm.global."
	pnpmIDPrefix    = "pnpm.global."
	pipxIDPrefix    = "pipx.venv."
	cargoIDPrefix   = "cargo.crate."
)

var packageInventories = []struct {
	name, idPrefix string
	list           func(context.Context, checker.CmdRunner) ([]*app.App, error)
}{
	{BrewFormulaeInventory, formulaIDPrefix, DiscoverBrewFormulae},
	{BrewCLICaskInventory, app.BrewCaskIDPrefix, discoverBrewCLICasks},
	{"npm packages", npmIDPrefix, DiscoverNpmPackages},
	{"pnpm packages", pnpmIDPrefix, DiscoverPnpmPackages},
	{"pipx applications", pipxIDPrefix, DiscoverPipxPackages},
	{"uv tools", uvIDPrefix, DiscoverUvTools},
	{"cargo crates", cargoIDPrefix, DiscoverCargoCrates},
}

// PackageInventory names the inventory that lists a package ID, as passed to a
// discovery warning. It is empty for apps.
func PackageInventory(id string) string {
	for _, inventory := range packageInventories {
		if strings.HasPrefix(id, inventory.idPrefix) {
			return inventory.name
		}
	}
	return ""
}

// IsPackageID reports whether an ID belongs to a package manager's inventory.
func IsPackageID(id string) bool {
	return PackageInventory(id) != ""
}

// DiscoverBrewFormulae creates synthetic App entries for each installed Homebrew formula.
func DiscoverBrewFormulae(ctx context.Context, runner checker.CmdRunner) ([]*app.App, error) {
	formulae, err := checker.ListInstalledFormulae(ctx, runner)
	if err != nil {
		return nil, err
	}

	names := make([]string, 0, len(formulae))
	for name := range formulae {
		names = append(names, name)
	}
	sort.Strings(names)

	apps := make([]*app.App, 0, len(formulae))
	for _, fullName := range names {
		name := path.Base(fullName)
		apps = append(apps, &app.App{
			Name:             name,
			BundleID:         formulaIDPrefix + name,
			Version:          formulae[fullName],
			Source:           app.SourceBrewFormula,
			FormulaName:      fullName,
			InstalledViaBrew: true,
		})
	}
	return apps, nil
}

func discoverBrewCLICasks(ctx context.Context, runner checker.CmdRunner) ([]*app.App, error) {
	casks, err := checker.ListInstalledCLICasks(ctx, runner)
	if err != nil {
		return nil, err
	}
	tokens := make([]string, 0, len(casks))
	for token := range casks {
		tokens = append(tokens, token)
	}
	sort.Strings(tokens)
	apps := make([]*app.App, 0, len(tokens))
	for _, token := range tokens {
		apps = append(apps, &app.App{
			Name:             path.Base(token),
			BundleID:         app.BrewCaskIDPrefix + token,
			Version:          casks[token],
			Source:           app.SourceBrew,
			CaskName:         token,
			InstalledViaBrew: true,
		})
	}
	return apps, nil
}

// DiscoverUvTools creates synthetic App entries for each tool installed via `uv tool install`.
func DiscoverUvTools(ctx context.Context, runner checker.CmdRunner) ([]*app.App, error) {
	tools, err := checker.ListInstalledUvTools(ctx, runner)
	if err != nil {
		return nil, err
	}

	receipts := checker.UvToolReceipts(ctx, runner, tools)

	names := make([]string, 0, len(tools))
	for name := range tools {
		names = append(names, name)
	}
	sort.Strings(names)

	apps := make([]*app.App, 0, len(tools))
	for _, name := range names {
		apps = append(apps, &app.App{
			Name:          name,
			BundleID:      uvIDPrefix + name,
			Version:       tools[name],
			Source:        app.SourceUv,
			UvTool:        name,
			UvNonRegistry: receipts[name].NonRegistry,
			UvPinned:      receipts[name].Pinned,
		})
	}
	return apps, nil
}

// DiscoverNpmPackages creates synthetic App entries for each globally installed npm package.
func DiscoverNpmPackages(ctx context.Context, runner checker.CmdRunner) ([]*app.App, error) {
	packages, err := checker.ListInstalledNpmPackages(ctx, runner)
	if err != nil {
		return nil, err
	}

	names := make([]string, 0, len(packages))
	for name := range packages {
		names = append(names, name)
	}
	sort.Strings(names)

	apps := make([]*app.App, 0, len(packages))
	for _, name := range names {
		apps = append(apps, &app.App{
			Name:       name,
			BundleID:   npmIDPrefix + name,
			Version:    packages[name],
			Source:     app.SourceNpm,
			NpmPackage: name,
		})
	}
	return apps, nil
}

// DiscoverPnpmPackages creates synthetic App entries for each globally installed pnpm package.
func DiscoverPnpmPackages(ctx context.Context, runner checker.CmdRunner) ([]*app.App, error) {
	packages, err := checker.ListInstalledPnpmPackages(ctx, runner)
	if err != nil {
		return nil, err
	}

	names := make([]string, 0, len(packages))
	for name := range packages {
		names = append(names, name)
	}
	sort.Strings(names)

	apps := make([]*app.App, 0, len(packages))
	for _, name := range names {
		apps = append(apps, &app.App{
			Name:        name,
			BundleID:    pnpmIDPrefix + name,
			Version:     packages[name],
			Source:      app.SourcePnpm,
			PnpmPackage: name,
		})
	}
	return apps, nil
}

// DiscoverPipxPackages creates synthetic App entries for pipx-managed applications.
func DiscoverPipxPackages(ctx context.Context, runner checker.CmdRunner) ([]*app.App, error) {
	packages, err := checker.ListInstalledPipxPackages(ctx, runner)
	if err != nil {
		return nil, err
	}

	names := make([]string, 0, len(packages))
	for environment := range packages {
		names = append(names, environment)
	}
	sort.Strings(names)

	apps := make([]*app.App, 0, len(packages))
	for _, environment := range names {
		info := packages[environment]
		apps = append(apps, &app.App{
			Name:            environment,
			BundleID:        pipxIDPrefix + environment,
			Version:         info.Version,
			Source:          app.SourcePipx,
			PipxEnvironment: info.Environment,
			PipxPackage:     info.Package,
			PipxNonRegistry: info.NonRegistry,
			PipxPinned:      info.Pinned,
		})
	}
	return apps, nil
}

// DiscoverCargoCrates creates synthetic App entries for each crate installed via `cargo install`.
func DiscoverCargoCrates(ctx context.Context, runner checker.CmdRunner) ([]*app.App, error) {
	crates, err := checker.ListInstalledCargoCrates(ctx, runner)
	if err != nil {
		return nil, err
	}

	names := make([]string, 0, len(crates))
	for name := range crates {
		names = append(names, name)
	}
	sort.Strings(names)

	apps := make([]*app.App, 0, len(crates))
	for _, name := range names {
		apps = append(apps, &app.App{
			Name:       name,
			BundleID:   cargoIDPrefix + name,
			Version:    crates[name],
			Source:     app.SourceCargo,
			CargoCrate: name,
		})
	}
	return apps, nil
}

// DiscoverAll builds an inventory with locally resolved cask names for scans.
// Missing optional executables are skipped. Other discovery errors go to warn.
func DiscoverAll(ctx context.Context, cfg *config.Config, runner checker.CmdRunner, warn func(source string, err error)) ([]*app.App, error) {
	apps, err := DiscoverInstalled(ctx, runner, warn)
	if err != nil {
		return nil, err
	}
	return EnrichApps(ctx, apps, cfg, runner)
}

// DiscoverForCheck leaves heuristic cask matching to the version lookup, after
// Homebrew refreshes its taps. Inventory scans can still resolve local matches.
func DiscoverForCheck(ctx context.Context, cfg *config.Config, runner checker.CmdRunner, warn func(string, error)) ([]*app.App, error) {
	apps, err := DiscoverInstalled(ctx, runner, warn)
	if err != nil {
		return nil, err
	}
	return EnrichForCheck(ctx, apps, cfg, runner, warn)
}

// EnrichForCheck applies enrichment for an update check, deferring heuristic
// cask probes and reporting non-optional Homebrew Caskroom failures to warn.
func EnrichForCheck(ctx context.Context, apps []*app.App, cfg *config.Config, runner checker.CmdRunner, warn func(string, error)) ([]*app.App, error) {
	return enrichApps(ctx, apps, cfg, runner, true, warn)
}

// DiscoverInstalled lists installed apps and packages without probing update sources.
func DiscoverInstalled(ctx context.Context, runner checker.CmdRunner, warn func(source string, err error)) ([]*app.App, error) {
	if warn == nil {
		warn = func(string, error) {}
	}

	apps, err := DiscoverApps()
	if err != nil {
		return nil, err
	}

	return append(apps, discoverPackages(ctx, runner, warn)...), nil
}

func discoverPackages(ctx context.Context, runner checker.CmdRunner, warn func(string, error)) []*app.App {
	inventories := make([]struct {
		apps []*app.App
		err  error
	}, len(packageInventories))
	var wg sync.WaitGroup
	for i, s := range packageInventories {
		wg.Go(func() {
			inventories[i].apps, inventories[i].err = s.list(ctx, runner)
		})
	}
	wg.Wait()
	var apps []*app.App
	for i, s := range packageInventories {
		extra, err := inventories[i].apps, inventories[i].err
		if err != nil {
			if !errors.Is(err, exec.ErrNotFound) {
				warn(s.name, err)
			}
			continue
		}
		apps = append(apps, extra...)
	}

	return apps
}

// EnrichApps applies explicit source overrides, config mappings, and
// cross-references with brew casks to enrich app metadata. It sets CaskName and
// InstalledViaBrew, and probes brew info for eligible apps to discover
// available casks.
func EnrichApps(ctx context.Context, apps []*app.App, cfg *config.Config, runner checker.CmdRunner) ([]*app.App, error) {
	return enrichApps(ctx, apps, cfg, runner, false, nil)
}

func enrichApps(ctx context.Context, apps []*app.App, cfg *config.Config, runner checker.CmdRunner, deferCaskProbes bool, warn func(string, error)) ([]*app.App, error) {
	// Phase 0: Apply explicit source overrides before legacy mappings or brew heuristics.
	applyExplicitSourceOverrides(apps, cfg)
	if runner != nil {
		for _, a := range apps {
			if a.Source == app.SourceMAS && a.MASID == "" && a.Path != "" {
				a.MASID = checker.ReadMASID(ctx, runner, a.Path)
			}
		}
	}
	cliTokens := make(map[string]bool)
	for _, a := range apps {
		if a.IsBrewCLICask() {
			cliTokens[a.CaskName] = true
			cliTokens[path.Base(a.CaskName)] = true
		}
	}

	// Phase 1: Apply GitHub repo mappings from config.
	for _, a := range apps {
		if hasExplicitSourceOverride(a) || (a.Source == app.SourceGitHub && a.GitHubRepo != "") {
			continue
		}
		if repo := cfg.GitHubRepo(a.BundleID); repo != "" {
			a.GitHubRepo = repo
			if a.Source == app.SourceUnknown {
				a.Source = app.SourceGitHub
			}
		}
	}

	// Phase 2: Apply cask mappings from config (bundleID → cask token).
	for _, a := range apps {
		if a.IsBrewCLICask() {
			continue
		}
		if hasExplicitSourceOverride(a) {
			continue
		}
		if token := cfg.CaskToken(a.BundleID); token != "" {
			a.CaskName = token
		}
	}

	// Phase 3: Match bundles owned by Homebrew before probing for cask metadata.
	warnCaskroom := func(err error) {
		if warn != nil {
			warn(BrewAppCaskInventory, err)
			return
		}
		fmt.Fprintf(os.Stderr, "warning: could not inspect Homebrew app ownership: %v\n", err)
	}
	casks, err := checker.InstalledCaskApps(ctx, runner)
	if err != nil && !errors.Is(err, checker.ErrCaskroomIncomplete) {
		// Non-fatal: brew may not be installed. A failed lookup leaves ownership
		// unknown, so later phases must not guess a cask from the app's name.
		if !errors.Is(err, exec.ErrNotFound) {
			warnCaskroom(err)
		}
		return apps, nil
	}
	if errors.Is(err, checker.ErrCaskroomIncomplete) {
		// Keep the apps that were resolved. An unread entry is not a name match.
		warnCaskroom(err)
	}
	if casks == nil {
		casks = map[string]string{}
	}

	// appCandidates holds the ordered cask-token candidate lists for apps that
	// need Phase 4 probing (i.e. not resolved via the installed-cask list).
	appCandidates := map[*app.App][]string{}

	for _, a := range apps {
		if a.IsBrewCLICask() {
			continue
		}
		if cliTokens[a.CaskName] {
			a.CaskName = ""
			a.InstalledViaBrew = false
			updateExplicitBrewOverrideSource(a)
		}
		if a.Path != "" && len(casks) > 0 {
			resolved, err := filepath.EvalSymlinks(a.Path)
			if token, owned := casks[resolved]; err == nil && owned && !cliTokens[token] {
				switch {
				case !hasExplicitSourceOverride(a):
					if path.Base(a.CaskName) != token {
						a.CaskName = token
					}
					a.InstalledViaBrew = true
					if a.Source == app.SourceUnknown {
						a.Source = app.SourceBrew
					}
					continue
				case hasExplicitBrewOverride(a) && token != "" && token == path.Base(a.CaskName):
					a.InstalledViaBrew = true
					updateExplicitBrewOverrideSource(a)
				}
			}
		}

		if hasExplicitSourceOverride(a) {
			continue
		}

		// Compute cask-token candidates for apps that may need brew-info fallback:
		// - SourceUnknown apps
		// - SourceSparkle apps (Sparkle feeds can become stale)
		// - SourceElectron apps without a feed, or with a native protocol adapter
		//   that may need a fallback if its service is unavailable
		//
		// This keeps behavior explicit and avoids probing managed/system-only sources.
		needsCaskFallback := a.Source == app.SourceUnknown ||
			a.Source == app.SourceSparkle ||
			(a.Source == app.SourceElectron && (a.ElectronUpdateFormat != "" || (a.ElectronUpdateURL == "" && a.GitHubRepo == "")))
		if a.CaskName == "" && needsCaskFallback {
			candidates := slices.DeleteFunc(app.CaskCandidates(a), func(token string) bool { return cliTokens[token] })
			if len(candidates) > 0 {
				appCandidates[a] = candidates
			}
		}
	}

	// Phase 4: For apps still without a CaskName, probe brew info for each
	// candidate in priority order, stopping at the first confirmed cask.
	// Apps are probed concurrently; candidates within each app are tried
	// sequentially to preserve priority ordering.
	// Skip apps whose CaskName was set by a config mapping (user's explicit choice).
	type probeItem struct {
		app        *app.App
		candidates []string
	}
	type probeResult struct {
		app      *app.App
		caskName string // empty if no candidate was found
	}

	var toProbe []probeItem
	for a, candidates := range appCandidates {
		if cfg.CaskToken(a.BundleID) != "" {
			continue // preserve user-configured cask mapping, no probe needed
		}
		if deferCaskProbes {
			a.PendingCaskTokens = candidates
			continue
		}
		toProbe = append(toProbe, probeItem{app: a, candidates: candidates})
	}

	if len(toProbe) > 0 {
		results := make(chan probeResult, len(toProbe))
		sem := make(chan struct{}, 8) // limit concurrent brew info calls
		for _, item := range toProbe {
			sem <- struct{}{}
			go func(item probeItem) {
				defer func() { <-sem }()
				found := ""
				for _, cand := range item.candidates {
					if checker.AppCaskMatches(ctx, runner, cand, item.app) {
						found = cand
						break
					}
				}
				results <- probeResult{app: item.app, caskName: found}
			}(item)
		}
		for range toProbe {
			r := <-results
			r.app.CaskName = r.caskName
		}
	}

	return apps, nil
}

// FilterIgnored removes apps that are in the config's ignore list.
func FilterIgnored(apps []*app.App, cfg *config.Config) []*app.App {
	var filtered []*app.App
	for _, a := range apps {
		if !cfg.IsIgnored(a.BundleID) {
			filtered = append(filtered, a)
		}
	}
	return filtered
}

// checkSlots bounds active checks. A nil limit is used for individual checks.
type checkSlots chan struct{}

func (slots checkSlots) acquire() func() {
	if slots == nil {
		return func() {}
	}
	slots <- struct{}{}
	return func() { <-slots }
}

func sharedLookup(ctx context.Context, slots checkSlots, load func(context.Context)) func() {
	start := make(chan struct{}, 1)
	start <- struct{}{}
	return func() {
		if _, ok := <-start; !ok {
			return
		}
		defer close(start)
		release := slots.acquire()
		defer release()
		if ctx.Err() == nil {
			load(ctx)
		}
	}
}

type runChecker struct {
	checker.Checker
	slots   checkSlots
	prepare func()
	refresh func(context.Context, checkSlots) error
}

func (c runChecker) Check(ctx context.Context, a *app.App) (*checker.UpdateResult, error) {
	var refreshErr error
	if c.refresh != nil && !checker.Diagnostic(ctx) {
		refreshErr = c.refresh(ctx, c.slots)
	}
	if c.prepare != nil {
		c.prepare()
	}
	release := c.slots.acquire()
	defer release()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	result, err := c.Checker.Check(ctx, a)
	// Homebrew can refresh some taps successfully before another tap fails.
	// Keep known upgrades, but don't claim a package is current on stale data.
	if refreshErr != nil && (err != nil || !result.HasUpdate) {
		return nil, errors.Join(refreshErr, err)
	}
	return result, err
}

// Homebrew exits immediately if another process holds its update lock. Retry
// only that diagnostic, leaving other failures available for partial results.
func refreshBrewMetadata(ctx context.Context, runner checker.CmdRunner) error {
	const lockMessage = "Another `brew update` process is already running."
	deadline := time.Now().Add(2 * time.Minute)
	for {
		_, err := runner.Run(ctx, "brew", "update", "--quiet")
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			return err
		}
		diagnostic := string(exitErr.Stderr)
		if !strings.Contains(diagnostic, lockMessage) {
			// Homebrew summarizes failed taps separately from raw Git output.
			for line := range strings.SplitSeq(diagnostic, "\n") {
				if detail, ok := strings.CutPrefix(line, "Error: "); ok && detail != "" {
					return fmt.Errorf("%s: %w", detail, err)
				}
			}
			return err
		}
		if time.Now().After(deadline) {
			return errors.New("timed out waiting for the Homebrew update lock")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

// BuildCheckers creates a fresh set of checkers for one update check.
// Order matters for fallthrough: most accurate first, broadest fallback last.
func BuildCheckers(runner checker.CmdRunner, githubToken string) []checker.Checker {
	// A shared client with a timeout so one hung feed server cannot stall an
	// entire check run (http.DefaultClient never times out). Checkers wrap this
	// with hardenedHTTPClient, which also sets the outbound User-Agent.
	httpClient := &http.Client{Timeout: 30 * time.Second}
	githubChecker := checker.NewGitHubChecker(httpClient, "", githubToken)
	if runner == nil {
		runner = &checker.RealCmdRunner{}
	}
	githubChecker.ReadBundleVersion = installer.New(runner, nil).ReadBundleVersion
	var refreshOnce sync.Once
	var refreshErr error
	refresh := func(ctx context.Context, slots checkSlots) error {
		refreshOnce.Do(func() {
			if os.Getenv("HOMEBREW_NO_AUTO_UPDATE") != "" {
				return
			}
			release := slots.acquire()
			defer release()
			if err := refreshBrewMetadata(ctx, runner); err != nil {
				refreshErr = fmt.Errorf("Homebrew metadata may be stale (run brew update for details): %w", err)
			}
		})
		return refreshErr
	}
	return []checker.Checker{
		checker.NewSparkleChecker(httpClient),
		checker.NewVendorChecker(httpClient).WithCask(runner),
		runChecker{Checker: checker.NewBrewChecker(runner), refresh: refresh},
		checker.NewMASChecker(runner).WithHTTPClient(httpClient),
		githubChecker,
		checker.NewSystemChecker(runner),
		runChecker{Checker: checker.NewBrewFormulaChecker(runner), refresh: refresh},
		checker.NewElectronChecker(httpClient),
		checker.NewNpmChecker(runner),
		checker.NewPnpmChecker(runner),
		checker.NewPipxChecker(nil, ""),
		checker.NewUvChecker(nil, ""),
		checker.NewCargoChecker(nil, ""),
		checker.NewManagedChecker(),
		runChecker{Checker: checker.NewBrewInfoChecker(runner), refresh: refresh}, // fallback: any app with a CaskName
	}
}

func requiredChecker(a *app.App) string {
	if a == nil {
		return ""
	}
	if a.SourceOverrideActive {
		return a.SourceOverrideKind
	}
	switch a.Source {
	case app.SourceMAS, app.SourceSystem, app.SourceBrewFormula, app.SourceNpm, app.SourcePnpm,
		app.SourcePipx, app.SourceUv, app.SourceCargo:
		return string(a.Source)
	case app.SourceSetapp, app.SourceToolbox, app.SourceAdobe:
		return "managed"
	}
	// The self-upgrade helper chooses how to install Updater after it checks the release.
	if a.BundleID == app.UpdaterBundleID {
		return string(app.SourceGitHub)
	}
	if a.InstalledViaBrew {
		return string(app.SourceBrew)
	}
	switch a.Source {
	case app.SourceSparkle:
		return string(app.SourceSparkle)
	case app.SourceGitHub:
		if a.DiscoveredSource() == app.SourceGitHub {
			return string(app.SourceGitHub)
		}
	case app.SourceElectron:
		if a.ElectronUpdateURL != "" {
			if a.ElectronUpdateFormat != "" {
				return "vendor"
			}
			return string(app.SourceElectron)
		}
	}
	return ""
}

func checkersForApp(a *app.App, all []checker.Checker) []checker.Checker {
	required := requiredChecker(a)
	if required == "" {
		return all
	}

	var filtered []checker.Checker
	for _, c := range all {
		name := c.Name()
		if name == required ||
			(required == string(app.SourceBrew) && name == string(app.SourceBrewInfo)) ||
			(required == "vendor" && name == string(app.SourceBrewInfo)) {
			filtered = append(filtered, c)
		}
	}
	if required == string(app.SourceGitHub) && a.HasGitHubFeedFallback() {
		return withFeedFallback(filtered, all)
	}

	return filtered
}

type feedFallbackChecker struct {
	checker.Checker
	feed checker.Checker
}

func withFeedFallback(github, all []checker.Checker) []checker.Checker {
	feed := slices.IndexFunc(all, func(c checker.Checker) bool { return c.Name() == string(app.SourceSparkle) })
	if feed < 0 {
		return github
	}
	wrapped := make([]checker.Checker, 0, len(github))
	for _, c := range github {
		wrapped = append(wrapped, feedFallbackChecker{Checker: c, feed: all[feed]})
	}
	return wrapped
}

func (c feedFallbackChecker) Check(ctx context.Context, a *app.App) (*checker.UpdateResult, error) {
	result, err := c.Checker.Check(ctx, a)
	if !errors.Is(err, checker.ErrGitHubReleaseNotFound) {
		return result, err
	}
	fromFeed, feedErr := c.feed.Check(ctx, a)
	if feedErr != nil {
		return nil, fmt.Errorf("%w; %w", err, feedErr)
	}
	if fromFeed.StaleSource {
		return nil, err
	}
	return fromFeed, nil
}

func effectiveResultSource(a *app.App, fallback string) string {
	if fallback != "" {
		return fallback
	}
	if a == nil {
		return "unknown"
	}
	if a.Source != "" && a.Source != app.SourceUnknown {
		return string(a.Source)
	}
	if a.SourceOverrideKind != "" {
		return a.SourceOverrideKind
	}
	return "unknown"
}

func withOverrideProvenance(result *checker.UpdateResult, a *app.App) *checker.UpdateResult {
	if result == nil || a == nil {
		return result
	}

	// Checkers may reuse result structs across calls in tests or callers; copy
	// before stamping app-specific provenance to avoid cross-call mutation.
	resultCopy := *result
	if resultCopy.App == nil {
		resultCopy.App = a
	}
	resultCopy.SourceOverrideActive = a.SourceOverrideActive
	resultCopy.SourceOverrideKind = a.SourceOverrideKind
	return &resultCopy
}

func noCheckerResult(a *app.App) *checker.UpdateResult {
	source := requiredChecker(a)
	if a.SourceOverrideActive || source == "managed" {
		source = effectiveResultSource(a, "")
	}
	if source == "" {
		source = "unknown"
	}

	return withOverrideProvenance(&checker.UpdateResult{
		App:            a,
		Source:         source,
		CurrentVersion: a.Version,
		Error:          fmt.Errorf("no checker could provide a result for %s", a.Name),
	}, a)
}

// CheckAll runs update checks on all apps concurrently.
// It limits concurrent source checks and metadata refreshes to maxConcurrency.
// If a checker returns a stale result or an error, the next compatible checker is tried.
func CheckAll(ctx context.Context, apps []*app.App, checkers []checker.Checker, maxConcurrency int) []*checker.UpdateResult {
	return CheckAllProgress(ctx, apps, checkers, maxConcurrency, nil)
}

type batchAppPreparer interface {
	PrepareApps(apps []*app.App)
}

// CheckAllProgress is CheckAll with a progress callback: onResult is invoked
// once per completed app check, from checker goroutines (calls are serialized,
// but not on the caller's goroutine). onResult may be nil.
func CheckAllProgress(ctx context.Context, apps []*app.App, checkers []checker.Checker, maxConcurrency int, onResult func(*checker.UpdateResult)) []*checker.UpdateResult {
	if maxConcurrency <= 0 {
		maxConcurrency = 10
	}

	for _, c := range checkers {
		target := c
		if scoped, ok := c.(runChecker); ok {
			target = scoped.Checker
		}
		if preparer, ok := target.(batchAppPreparer); ok {
			preparer.PrepareApps(apps)
		}
	}

	var (
		mu      sync.Mutex
		results []*checker.UpdateResult
		wg      sync.WaitGroup
		slots   = make(checkSlots, maxConcurrency)
	)

	// Waiters for the same refresh use no slots. Only the refresh itself and
	// the ensuing version lookups compete with other sources for capacity.
	limited := make([]checker.Checker, 0, len(checkers))
	for _, c := range checkers {
		scoped, ok := c.(runChecker)
		if !ok {
			scoped = runChecker{Checker: c}
		}
		scoped.slots = slots
		if loader, ok := scoped.Checker.(interface{ LoadOutdated(context.Context) }); ok {
			scoped.prepare = sharedLookup(ctx, slots, loader.LoadOutdated)
		}
		limited = append(limited, scoped)
	}

	for _, a := range apps {
		appCheckers := checkersForApp(a, limited)

		// Check if any checker can handle this app.
		hasChecker := false
		for _, c := range appCheckers {
			if c.CanCheck(a) {
				hasChecker = true
				break
			}
		}
		if !hasChecker {
			if requiredChecker(a) != "" {
				r := noCheckerResult(a)
				mu.Lock()
				results = append(results, r)
				if onResult != nil {
					onResult(r)
				}
				mu.Unlock()
			}
			continue
		}

		wg.Add(1)

		go func(a *app.App) {
			defer wg.Done()

			result := checkSelected(ctx, a, appCheckers)
			if result.Error == checker.ErrNoMatchingCask {
				return
			}

			mu.Lock()
			results = append(results, result)
			if onResult != nil {
				onResult(result)
			}
			mu.Unlock()
		}(a)
	}

	wg.Wait()
	return results
}

// CheckWithFallthrough tries checkers in order, falling through on stale results or errors.
func CheckWithFallthrough(ctx context.Context, a *app.App, checkers []checker.Checker) *checker.UpdateResult {
	return checkSelected(ctx, a, checkersForApp(a, checkers))
}

func checkSelected(ctx context.Context, a *app.App, checkers []checker.Checker) *checker.UpdateResult {
	result := resolveSelected(ctx, a, checkers)
	if !checker.Diagnostic(ctx) {
		result.ReleaseVendorFailure()
	}
	return result
}

func resolveSelected(ctx context.Context, a *app.App, checkers []checker.Checker) *checker.UpdateResult {
	var lastErr error
	var lastSource string
	var staleCount int
	var fallback *checker.UpdateResult
	seekNative := a.IntelOnly && architecture.Native() == "arm64"

	for _, c := range checkers {
		if !c.CanCheck(a) {
			continue
		}

		result, err := c.Check(ctx, a)
		if err != nil {
			if err == checker.ErrNoMatchingCask && (lastErr != nil || staleCount > 0) {
				continue
			}
			if checker.Diagnostic(ctx) && lastErr != nil {
				lastErr = fmt.Errorf("%w; %s: %w", lastErr, c.Name(), err)
				continue
			}
			lastErr = err
			lastSource = c.Name()
			continue // try next checker
		}

		if result.StaleSource {
			if lastErr == nil {
				lastSource = result.Source
			}
			staleCount++
			continue // stale feed, try next checker
		}

		result = withOverrideProvenance(result, a)
		if a.BundleID == app.UpdaterBundleID {
			result.HasUpdate = version.IsNewer(version.ReleaseVersion(result.CurrentVersion), result.LatestVersion)
		}
		// Repositories such as microsoft/vscode publish release versions but
		// no macOS artifacts. Let an installable source answer before keeping
		// that version-only result when the install channel is unknown.
		if result.Source == "github" && result.DownloadURL == "" && requiredChecker(a) == "" {
			if fallback == nil {
				fallback = result
			}
			continue
		}
		if seekNative && result.Error == nil {
			download, parseErr := url.Parse(result.DownloadURL)
			if parseErr == nil && result.DownloadURL != "" && architecture.Score(download.Path, "arm64") >= 2 &&
				result.CurrentVersion != "" && result.LatestVersion != "" && version.IsNewerOrEqual(result.CurrentVersion, result.LatestVersion) {
				result.NativeUpgrade = true
				result.HasUpdate = true
			}
			// A version-only source (notably brew outdated) may miss a same-version
			// native replacement. Keep its result if later sources have none.
			if !result.HasUpdate {
				if fallback == nil {
					fallback = result
				}
				continue
			}
		}
		return result
	}
	if fallback != nil {
		return fallback
	}

	// All checkers failed or were stale — return error result from last attempt.
	if lastErr != nil {
		result := withOverrideProvenance(&checker.UpdateResult{
			App:            a,
			Source:         effectiveResultSource(a, lastSource),
			CurrentVersion: a.Version,
			Error:          lastErr,
		}, a)
		return result
	}

	if len(checkers) == 0 {
		return noCheckerResult(a)
	}

	msg := fmt.Sprintf("no checker could provide a result for %s", a.Name)
	if staleCount > 0 {
		msg = fmt.Sprintf("all %d source(s) returned stale data for %s", staleCount, a.Name)
	}
	result := noCheckerResult(a)
	if staleCount > 0 && requiredChecker(a) != "" {
		result.Source = effectiveResultSource(a, lastSource)
	}
	result.Error = fmt.Errorf("%s", msg)
	return result
}
