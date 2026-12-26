package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/lu-zhengda/updater/internal/app"
	"github.com/lu-zhengda/updater/internal/backup"
	"github.com/lu-zhengda/updater/internal/checker"
	"github.com/lu-zhengda/updater/internal/config"
	"github.com/lu-zhengda/updater/internal/history"
	"github.com/lu-zhengda/updater/internal/installer"
	versionpkg "github.com/lu-zhengda/updater/internal/version"
	"github.com/spf13/cobra"
)

var (
	flagAll        bool
	flagAuto       bool
	flagDryRun     bool
	flagDryRunJSON bool
	flagBundleID   string
)

var updateCmd = &cobra.Command{
	Use:   "update [app-name]",
	Short: "Update apps with available updates",
	RunE:  runUpdate,
}

func init() {
	updateCmd.Flags().BoolVar(&flagAll, "all", false, "update all apps with available updates")
	updateCmd.Flags().BoolVar(&flagAuto, "auto", false, "unattended mode (no prompts; skip unsafe updates, preserving any app selector)")
	updateCmd.Flags().BoolVar(&flagDryRun, "dry-run", false, "show what would be updated without making changes")
	updateCmd.Flags().BoolVar(&flagDryRunJSON, "json", false, "output dry run results as JSON (requires --dry-run)")
	updateCmd.Flags().StringVar(&flagBundleID, "bundle-id", "", "select the app to update by exact bundle ID instead of name")
	rootCmd.AddCommand(updateCmd)
}

func runUpdate(cmd *cobra.Command, args []string) error {
	if flagDryRunJSON && !flagDryRun {
		return fmt.Errorf("--json requires --dry-run flag")
	}

	ctx := cmd.Context()
	if !flagDryRun {
		recoverInstalls(ctx)
	}

	cfg, err := config.Load(config.DefaultPath())
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}

	runner := newRunner()

	apps, err := discoverAll(ctx, cfg, runner)
	if err != nil {
		return err
	}

	apps = filterIgnored(apps, cfg)

	// If a specific app selector was given, resolve it before checking.
	// --bundle-id is an exact, unambiguous selector (names can collide);
	// it takes precedence over a name argument.
	var targetApp *app.App
	if flagBundleID != "" && !flagAll {
		for _, a := range apps {
			if a.BundleID == flagBundleID {
				targetApp = a
				break
			}
		}
		if targetApp == nil {
			return fmt.Errorf("no app with bundle ID %q found. Run 'updater scan' to see available apps", flagBundleID)
		}
	} else if len(args) > 0 && !flagAll {
		query := joinAppNameArgs(args)
		targetApp, err = resolveAppSelection(apps, query)
		if err != nil {
			return fmt.Errorf("%w. Run 'updater scan' to see available apps", err)
		}
	}
	// Scope checks and installs to the resolved app before applying auto filters.
	// Keep the resolved identity: another app may have the same display name.
	if targetApp != nil {
		apps = []*app.App{targetApp}
	}

	checkers := buildCheckers(runner, cfg.ResolveGitHubToken())
	results := checkAll(ctx, apps, checkers, cfg.MaxConcurrentOrDefault())

	// Filter to apps with updates.
	var updatable []*checker.UpdateResult
	var checkFailed bool
	for _, r := range results {
		if r.Error != nil {
			checkFailed = true
			if targetApp != nil {
				return fmt.Errorf("could not check %s for updates: %w", r.App.Name, r.Error)
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "warning: could not check %s for updates: %v\n", r.App.Name, r.Error)
		} else if r.Unverified {
			checkFailed = true
			if targetApp != nil {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Could not verify updates for %s.\n", targetApp.Name)
				return nil
			}
		} else if r.HasUpdate {
			updatable = append(updatable, r)
		}
	}

	// Auto mode: filter to safe, unattended updates only.
	var targetSkipReason string
	var deferred bool
	if flagAuto {
		var autoUpdatable []*checker.UpdateResult
		for _, r := range updatable {
			if reason := autoUpdateSkipReason(r, cfg); reason != "" {
				if targetApp != nil {
					targetSkipReason = reason
				}
				continue
			}
			if runningUpdate(r.App) != 0 {
				deferred = true
				continue
			}
			autoUpdatable = append(autoUpdatable, r)
		}
		updatable = autoUpdatable
	}

	if len(updatable) == 0 {
		if deferred {
			if flagDryRun && jsonOutputEnabled(flagDryRunJSON) {
				return printDryRunJSON(cmd, nil)
			}
			return nil
		}
		if targetSkipReason != "" {
			out := cmd.OutOrStdout()
			if flagDryRun && jsonOutputEnabled(flagDryRunJSON) {
				out = cmd.ErrOrStderr()
			}
			fmt.Fprintf(out, "Skipping %s (%s; --auto).\n", targetApp.Name, targetSkipReason)
			if flagDryRun && jsonOutputEnabled(flagDryRunJSON) {
				return printDryRunJSON(cmd, nil)
			}
		} else if targetApp != nil {
			fmt.Fprintf(cmd.OutOrStdout(), "%s is up to date.\n", targetApp.Name)
		} else if checkFailed {
			fmt.Fprintln(cmd.OutOrStdout(), "No updates available from apps checked successfully.")
		} else {
			fmt.Fprintln(cmd.OutOrStdout(), "All apps are up to date.")
		}
		return nil
	} else if targetApp == nil && !flagAll && !flagAuto {
		// Without --all/--auto and without a specific app name, show what's available.
		fmt.Fprintf(cmd.OutOrStdout(), "%d updates available. Use --all to update all, or specify an app name.\n", len(updatable))
		printCheckResults(cmd, updatable, cfg)
		return nil
	}

	// Backups are opt-in because app bundles can consume substantial disk space.
	bm := backupManagerForConfig(cfg, runner)
	inst := installer.New(runner, nil)
	inst.AllowAuthorizationPrompt = !flagAuto

	// Execute updates. When using --all, skip pinned apps unless explicitly named.
	isExplicit := targetApp != nil && !flagAll

	if flagDryRun {
		return printDryRun(cmd, updatable, isExplicit, cfg, jsonOutputEnabled(flagDryRunJSON))
	}
	activity, err := updateActivityLock(ctx, false)
	if err != nil {
		return err
	}
	defer activity.Close()
	install := func(r *checker.UpdateResult) error {
		target := inst
		if flagAuto {
			target = automaticInstaller(inst, r.App, cfg, true)
			if target == nil {
				return nil
			}
		}
		return performUpdate(cmd, ctx, r, runner, bm, target)
	}
	if isExplicit {
		return install(updatable[0])
	}

	// Split updates into sequential and parallel groups.
	sequentialSources := map[string]bool{
		"brew": true, "brew-info": true, "mas": true, "formula": true,
	}
	instantSources := map[string]bool{
		"system": true, "setapp": true, "toolbox": true, "adobe": true,
	}

	var sequential, parallel, instant []*checker.UpdateResult
	for _, r := range updatable {
		if cfg.IsPinned(r.App.BundleID) {
			fmt.Fprintf(cmd.OutOrStdout(), "Skipping %s (pinned)\n", r.App.Name)
			continue
		}
		if cfg.Policy(r.App.BundleID) == config.PolicyNotifyOnly {
			fmt.Fprintf(cmd.OutOrStdout(), "Skipping %s (notify-only)\n", r.App.Name)
			continue
		}
		switch {
		// Direct cask installs never invoke brew, so they don't need the
		// sequential phase that guards brew's shared locks.
		case sequentialSources[r.Source] && !caskDirectInstall(r):
			sequential = append(sequential, r)
		case instantSources[r.Source]:
			instant = append(instant, r)
		default:
			parallel = append(parallel, r)
		}
	}

	update := func(r *checker.UpdateResult) {
		if err := install(r); err != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "  error: %v\n", err)
		}
	}
	// Phase 1: Sequential updates (brew, mas, formula — shared locks).
	for _, r := range sequential {
		update(r)
	}

	// Phase 2: Parallel updates (sparkle, github, electron — independent).
	if len(parallel) > 0 {
		var wg sync.WaitGroup
		sem := make(chan struct{}, 3) // limit concurrent installs
		for _, r := range parallel {
			wg.Add(1)
			sem <- struct{}{}
			go func(r *checker.UpdateResult) {
				defer wg.Done()
				defer func() { <-sem }()
				update(r)
			}(r)
		}
		wg.Wait()
	}

	// Phase 3: Instant actions (system, setapp, toolbox, adobe — just open).
	for _, r := range instant {
		update(r)
	}

	return nil
}

// autoUpdateSkipReason describes why an available update cannot run with --auto.
func autoUpdateSkipReason(r *checker.UpdateResult, cfg *config.Config) string {
	if cfg.IsPinned(r.App.BundleID) {
		return "pinned"
	}
	if r.IsMajorUpdate {
		return "major update"
	}
	if r.NativeUpgrade {
		return "ARM migration requires manual approval"
	}
	switch r.Source {
	case "system", "setapp", "toolbox", "adobe":
		return r.Source + " source requires an external updater"
	case "sparkle", "github":
		if r.DownloadURL == "" {
			return "no installable download"
		}
	}
	policy := cfg.Policy(r.App.BundleID)
	if policy == config.PolicyManual || policy == config.PolicyNotifyOnly {
		return policy + " policy"
	}
	if shouldSkipBackgroundAdminPkg(r, backgroundAdminPkgCache) {
		return "package requires administrator authorization"
	}
	return ""
}

// backupManagerForConfig returns a manager only when automatic backups are
// explicitly enabled. Manual rollback commands construct their own manager so
// disabling new backups does not hide or invalidate existing recovery data.
func backupManagerForConfig(cfg *config.Config, runner checker.CmdRunner) *backup.Manager {
	if cfg == nil {
		return nil
	}
	limit := cfg.MaxBackupsLimit()
	if limit == 0 {
		return nil
	}
	return backup.NewManager(backup.DefaultBaseDir(), limit, runner)
}

var executeUpdateFn = executeUpdate

// executeUpdate performs the actual update for a single app.
// It backs up the current version before updating when a manager is provided.
// Returns the error (if any) and whether a rollback was performed.
func executeUpdate(ctx context.Context, r *checker.UpdateResult, runner checker.CmdRunner, bm *backup.Manager, inst *installer.Installer) (err error, rolledBack bool) {
	// Every entry point routes self-updates to a helper outside the app bundle.
	if r.App.BundleID == app.UpdaterBundleID {
		if err := startSelfUpgrade(ctx, r.App.Path); err != nil {
			return err, false
		}
		return checker.ErrUpdateScheduled, false
	}
	activity, err := updateActivityLock(ctx, false)
	if err != nil {
		return err, false
	}
	defer activity.Close()
	if inst != nil && inst.BeforeInstall != nil {
		defer func() {
			if errors.Is(err, installer.ErrInstallBusy) {
				err = &deferredUpdate{}
			}
		}()
		bundle, err := os.Open(r.App.Path)
		if err != nil {
			return &deferredUpdate{}, false
		}
		defer func() { _ = bundle.Close() }()
		if err := syscall.Flock(int(bundle.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			return &deferredUpdate{}, false
		}
		if err := inst.BeforeInstall(); err != nil {
			return err, false
		}
	}
	// Backup before update (non-fatal on failure).
	if bm != nil && r.App.Path != "" {
		if err := bm.Backup(ctx, r.App.Name, r.App.BundleID, r.CurrentVersion, r.App.Path); err != nil {
			fmt.Fprintf(os.Stderr, "  warning: backup failed: %v\n", err)
		} else {
			fmt.Printf("  Backed up %s %s\n", r.App.Name, r.CurrentVersion)
		}
	}

	switch r.Source {
	case "brew":
		if r.App.CaskName == "" {
			return fmt.Errorf("no cask name for %s", r.App.Name), false
		}
		if !r.App.InstalledViaBrew {
			openForSelfUpdate(ctx, r.App, runner)
			return checker.ErrOpenedExternally, false
		}
		err := brewUpgrade(ctx, r.App, runner, r.NativeUpgrade, inst)
		return err, errors.Is(err, installer.ErrRestored)

	case "brew-info":
		if r.App.InstalledViaBrew && r.App.CaskName != "" {
			err := brewUpgrade(ctx, r.App, runner, r.NativeUpgrade, inst)
			return err, errors.Is(err, installer.ErrRestored)
		}
		// Not brew-managed: install the cask's artifact directly instead of
		// relying on the app's own updater.
		if r.DownloadURL != "" && inst != nil && r.App.Path != "" {
			return tryDirectInstall(ctx, r, runner, bm, inst)
		}
		openForSelfUpdate(ctx, r.App, runner)
		return checker.ErrOpenedExternally, false

	case "mas":
		if inst != nil && inst.AllowAuthorizationPrompt {
			installed, err := inst.UpdateAppStoreApp(ctx, r.App, r.LatestVersion)
			if err == nil {
				_, _ = fmt.Printf("  Updated %s to %s\n", r.App.Name, installed)
				return nil, false
			}
			if ctx.Err() != nil || errors.Is(err, installer.ErrMASUpdateCancelled) || blocksHandoff(err) {
				return err, errors.Is(err, installer.ErrRestored)
			}
			return openAppStoreUpdates(ctx, runner), false
		}
		if r.App.MASID != "" {
			before, beforeErr := r.App.InstalledVersion()
			var output []byte
			err := inst.KeepCopy(ctx, installer.AppBundle{Path: r.App.Path, Name: r.App.Name}, func(toolCtx context.Context) error {
				if inst != nil && inst.BeforeInstall != nil {
					if err := inst.BeforeInstall(); err != nil {
						return err
					}
				}
				var err error
				output, err = runner.Run(toolCtx, "mas", "upgrade", r.App.MASID)
				return err
			})
			if _, ok := errors.AsType[*deferredUpdate](err); ok || blocksHandoff(err) {
				return err, errors.Is(err, installer.ErrRestored)
			}
			if err != nil {
				if ctx.Err() != nil || (inst != nil && inst.RetryAfterQuit) {
					return err, false
				}
				return openAppStoreUpdates(ctx, runner), false
			}
			if beforeErr == nil {
				after, afterErr := r.App.InstalledVersion()
				if inst != nil && inst.RetryAfterQuit && (afterErr != nil || !versionpkg.IsNewer(before, after)) {
					return &deferredUpdate{}, false
				}
				if afterErr == nil && !versionpkg.IsNewer(before, after) {
					return openAppStoreUpdates(ctx, runner), false
				}
			}
			_, _ = fmt.Println(string(output))
			return nil, false
		}
		return openAppStoreUpdates(ctx, runner), false

	case "formula":
		if r.App.FormulaName == "" {
			return fmt.Errorf("no formula name for %s", r.App.Name), false
		}
		output, err := runner.Run(ctx, "brew", "upgrade", "--formula", r.App.FormulaName)
		if err != nil {
			return fmt.Errorf("failed to upgrade formula %s: %w", r.App.FormulaName, err), false
		}
		fmt.Println(string(output))
		return nil, false

	case "npm":
		if r.App.NpmPackage == "" {
			return fmt.Errorf("no npm package name for %s", r.App.Name), false
		}
		output, err := runner.Run(ctx, "npm", "install", "-g", r.App.NpmPackage+"@latest")
		if err != nil {
			return fmt.Errorf("failed to update npm package %s: %w", r.App.NpmPackage, err), false
		}
		fmt.Println(string(output))
		return nil, false

	case "pnpm":
		if r.App.PnpmPackage == "" {
			return fmt.Errorf("no pnpm package name for %s", r.App.Name), false
		}
		output, err := runner.Run(ctx, "pnpm", "update", "-g", "--latest", r.App.PnpmPackage)
		if err != nil {
			return fmt.Errorf("failed to update pnpm package %s: %w", r.App.PnpmPackage, err), false
		}
		fmt.Println(string(output))
		return nil, false

	case "pipx":
		if r.App.PipxEnvironment == "" {
			return fmt.Errorf("no pipx environment name for %s", r.App.Name), false
		}
		if r.App.PipxPinned || r.App.PipxNonRegistry {
			return fmt.Errorf("pipx environment %s is pinned or not a plain PyPI install", r.App.PipxEnvironment), false
		}
		output, err := runner.Run(ctx, "pipx", "upgrade", r.App.PipxEnvironment)
		if err != nil {
			return fmt.Errorf("failed to update pipx environment %s: %w", r.App.PipxEnvironment, err), false
		}
		fmt.Println(string(output))
		return nil, false

	case "uv":
		if r.App.UvTool == "" {
			return fmt.Errorf("no uv tool name for %s", r.App.Name), false
		}
		// `uv tool upgrade` honors the version constraint from install time.
		// A receipt pinned to an exact version would silently no-op, so
		// reinstall at the target version instead.
		uvArgs := []string{"tool", "upgrade", r.App.UvTool}
		if r.App.UvPinned && r.LatestVersion != "" {
			uvArgs = []string{"tool", "install", fmt.Sprintf("%s==%s", r.App.UvTool, r.LatestVersion)}
		}
		output, err := runner.Run(ctx, "uv", uvArgs...)
		if err != nil {
			return fmt.Errorf("failed to upgrade uv tool %s: %w", r.App.UvTool, err), false
		}
		fmt.Println(string(output))
		return nil, false

	case "cargo":
		if r.App.CargoCrate == "" {
			return fmt.Errorf("no cargo crate name for %s", r.App.Name), false
		}
		// `cargo install <crate>` upgrades in place when a newer version exists.
		output, err := runner.Run(ctx, "cargo", "install", r.App.CargoCrate)
		if err != nil {
			return fmt.Errorf("failed to upgrade cargo crate %s: %w", r.App.CargoCrate, err), false
		}
		fmt.Println(string(output))
		return nil, false

	case "system":
		_, err := runner.Run(ctx, "open", "x-apple.systempreferences:com.apple.Software-Update-Settings.extension")
		if err != nil {
			return fmt.Errorf("failed to open Software Update settings: %w", err), false
		}
		return checker.ErrOpenedExternally, false

	case "sparkle", "github":
		if r.DownloadURL == "" && app.HasBuiltInUpdater(r.App.Path) {
			if _, err := runner.Run(ctx, "open", "-a", r.App.Path); err != nil {
				return fmt.Errorf("failed to open %s for self-update: %w", r.App.Name, err), false
			}
			return checker.ErrOpenedExternally, false
		}
		if r.DownloadURL == "" {
			return fmt.Errorf("no installable download available for %s from %s", r.App.Name, r.Source), false
		}

		// Try direct install if installer is available.
		if inst != nil && r.App.Path != "" {
			return tryDirectInstall(ctx, r, runner, bm, inst)
		}

		// Fallback: open in browser.
		_, err := runner.Run(ctx, "open", r.DownloadURL)
		if err != nil {
			return fmt.Errorf("failed to open download URL: %w", err), false
		}
		return checker.ErrOpenedExternally, false

	case "electron", "vendor":
		// Try direct install from ElectronUpdateURL if available.
		if r.DownloadURL != "" && inst != nil && r.App.Path != "" {
			return tryDirectInstall(ctx, r, runner, bm, inst)
		}
		// Fallback: open app for self-update.
		_, _ = runner.Run(ctx, "open", "-a", r.App.Path)
		return checker.ErrOpenedExternally, false

	case "setapp":
		_, _ = runner.Run(ctx, "open", "-a", "/Applications/Setapp.app")
		return checker.ErrOpenedExternally, false

	case "toolbox":
		_, _ = runner.Run(ctx, "open", "-a", "JetBrains Toolbox")
		return checker.ErrOpenedExternally, false

	case "adobe":
		_, _ = runner.Run(ctx, "open", "-a", "/Applications/Adobe Creative Cloud/Adobe Creative Cloud.app")
		return checker.ErrOpenedExternally, false

	default:
		return fmt.Errorf("unsupported update source: %s", r.Source), false
	}
}

// performUpdate prints the update status, executes the update, and records the result in history.
func performUpdate(cmd *cobra.Command, ctx context.Context, r *checker.UpdateResult, runner checker.CmdRunner, bm *backup.Manager, inst *installer.Installer) error {
	fmt.Fprintf(cmd.OutOrStdout(), "Updating %s (%s -> %s) via %s...\n",
		r.App.Name, r.CurrentVersion, r.LatestVersion, canonicalSourceLabel(r.Source, r.SourceOverrideActive))

	updateErr, rolledBack := executeUpdateFn(ctx, r, runner, bm, inst)
	if _, ok := errors.AsType[*deferredUpdate](updateErr); ok {
		return nil
	}
	if errors.Is(updateErr, checker.ErrUpdateScheduled) {
		fmt.Fprintln(cmd.OutOrStdout(), checker.ErrUpdateScheduled)
		return nil
	}
	if inst != nil && !inst.AllowAuthorizationPrompt && errors.Is(updateErr, installer.ErrPackageAuthorization) {
		if backgroundAdminPkgCache.record(r.App.BundleID, r.LatestVersion) {
			_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Skipping %s: requires administrator authorization\n", r.App.Name)
		}
		return nil
	}

	_ = history.Append(history.DefaultPath(), history.Entry{
		AppName:     r.App.Name,
		BundleID:    r.App.BundleID,
		FromVersion: r.CurrentVersion,
		ToVersion:   r.LatestVersion,
		Source:      r.Source,
		Timestamp:   time.Now(),
		Success:     updateErr == nil || errors.Is(updateErr, checker.ErrOpenedExternally),
		RolledBack:  rolledBack,
	})
	if errors.Is(updateErr, checker.ErrOpenedExternally) {
		return nil
	}
	return updateErr
}

func blocksHandoff(err error) bool {
	return errors.Is(err, installer.ErrRecordUnreadable) || errors.Is(err, installer.ErrInstallBusy) || errors.Is(err, installer.ErrAppOpened) ||
		errors.Is(err, installer.ErrRestored) || errors.Is(err, installer.ErrAppDamaged) || errors.Is(err, installer.ErrDiskSpace)
}

// tryDirectInstall downloads r.DownloadURL and installs it over r.App.Path,
// quitting and reopening it only for manual replacements. If installation fails,
// hand off to the app or download page while preserving the failure so callers
// do not record the manual handoff as a completed installation.
func tryDirectInstall(ctx context.Context, r *checker.UpdateResult, runner checker.CmdRunner, bm *backup.Manager, inst *installer.Installer) (err error, rolledBack bool) {
	var wasRunning bool
	err = inst.InstallWithPackageHint(ctx, r.DownloadURL, r.App.Path, r.App.Name, r.DownloadDigest, r.InstallerPackage, func() {
		wasRunning = quitAppIfRunning(ctx, r.App, runner)
	})
	if err == nil {
		if wasRunning {
			fmt.Printf("  Reopening %s...\n", r.App.Name)
			_, _ = runner.Run(ctx, "open", "-a", r.App.Path)
		}
		return nil, false
	}
	if _, ok := errors.AsType[*deferredUpdate](err); ok {
		return err, false
	}
	if blocksHandoff(err) {
		if wasRunning && !errors.Is(err, installer.ErrAppDamaged) {
			_, _ = runner.Run(ctx, "open", "-a", r.App.Path)
		}
		return err, errors.Is(err, installer.ErrRestored)
	}
	mayRequireRollback := installer.MayRequireRollback(err)
	if mayRequireRollback {
		rolledBack = rollbackAfterFailedInstall(ctx, bm, r.App.Name)
	}
	if mayRequireRollback && !rolledBack {
		return err, false // do not launch a possibly damaged app
	}
	if !mayRequireRollback && inst.BeforeInstall != nil {
		if blocked := inst.BeforeInstall(); blocked != nil {
			return blocked, false
		}
	}
	if inst.RetryAfterQuit || ctx.Err() != nil || errors.Is(err, installer.ErrPackageAuthorization) {
		return err, rolledBack // cancellation is not a request for manual handoff
	}
	if errors.Is(err, installer.ErrAppManagement) {
		if wasRunning {
			_, _ = runner.Run(ctx, "open", "-a", r.App.Path)
		}
		return err, false
	}
	// Sparkle/GitHub fall back to the download page; other desktop sources
	// open the installed app so its own updater can take over.
	openArgs := []string{"-a", r.App.Path}
	target := "app"
	if r.Source == "sparkle" || r.Source == "github" {
		openArgs = []string{r.DownloadURL}
		target = "download page"
	}
	if wasRunning && target == "download page" {
		_, _ = runner.Run(ctx, "open", "-a", r.App.Path)
	}
	if _, openErr := runner.Run(ctx, "open", openArgs...); openErr != nil {
		return fmt.Errorf("automatic update failed: %w; could not open %s: %v", err, target, openErr), rolledBack
	}
	return fmt.Errorf("automatic update failed: %w; opened %s for manual update", err, target), rolledBack
}

// rollbackAfterFailedInstall attempts to restore an app from backup after a failed install.
func rollbackAfterFailedInstall(ctx context.Context, bm *backup.Manager, appName string) bool {
	if bm == nil || !bm.HasBackup(appName) {
		return false
	}
	fmt.Fprintf(os.Stderr, "  Attempting rollback for %s...\n", appName)
	if err := bm.Restore(ctx, appName); err != nil {
		fmt.Fprintf(os.Stderr, "  Rollback failed: %v\n", err)
		return false
	}
	fmt.Printf("  Rolled back %s to previous version\n", appName)
	return true
}

// brewUpgrade only quits and reopens an app for a manual upgrade or ARM migration.
func brewUpgrade(ctx context.Context, a *app.App, runner checker.CmdRunner, reinstall bool, inst *installer.Installer) error {
	action := "upgrade"
	if reinstall {
		action = "reinstall"
	}
	args := []string{action, "--cask"}
	var wasRunning bool
	var output []byte
	target := installer.AppBundle{Path: a.Path, Name: a.Name, Cask: a.CaskName}
	err := inst.KeepCopy(ctx, target, func(toolCtx context.Context) error {
		if inst != nil && inst.BeforeInstall != nil {
			if err := inst.BeforeInstall(); err != nil {
				return err
			}
			args = append(args, "--no-quit")
		} else {
			wasRunning = quitAppIfRunning(ctx, a, runner)
		}
		var err error
		output, err = runner.Run(toolCtx, "brew", append(args, a.CaskName)...)
		return err
	})
	if _, ok := errors.AsType[*deferredUpdate](err); ok || errors.Is(err, installer.ErrInstallBusy) {
		return err
	}
	if err != nil {
		// Reopen if we quit it but upgrade failed.
		if wasRunning && !errors.Is(err, installer.ErrAppDamaged) {
			_, _ = runner.Run(ctx, "open", "-a", a.Path)
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) && (strings.Contains(string(exit.Stderr), "sudo: a password is required") || strings.Contains(string(exit.Stderr), "sudo is disabled by HOMEBREW_NO_SUDO")) {
			return fmt.Errorf("Homebrew needs administrator approval; run 'brew %s --cask %s' in Terminal: %w", action, a.CaskName, err)
		}
		if errors.Is(err, installer.ErrRestored) || errors.Is(err, installer.ErrAppDamaged) {
			return fmt.Errorf("failed to run brew %s: %w; to fix Homebrew's copy, run 'brew reinstall --cask %s'", action, err, a.CaskName)
		}
		return fmt.Errorf("failed to run brew %s: %w", action, err)
	}
	fmt.Println(string(output))

	if wasRunning {
		fmt.Printf("  Reopening %s...\n", a.Name)
		_, _ = runner.Run(ctx, "open", "-a", a.Path)
	}
	return nil
}

// quitAppIfRunning checks if an app is running and gracefully quits it.
// Returns true if the app was running and was quit.
func quitAppIfRunning(ctx context.Context, a *app.App, runner checker.CmdRunner) bool {
	if a.Path == "" {
		return false
	}
	// Check if the app process is running by matching its bundle path.
	if _, err := runner.Run(ctx, "pgrep", "-f", a.Path); err != nil {
		return false // not running
	}

	fmt.Printf("  Quitting %s...\n", a.Name)
	_, _ = runner.Run(ctx, "osascript", "-e",
		fmt.Sprintf(`tell application "%s" to quit`, a.Name))

	// Wait for the process to exit (poll up to 5 seconds).
	for i := 0; i < 10; i++ {
		time.Sleep(500 * time.Millisecond)
		if _, err := runner.Run(ctx, "pgrep", "-f", a.Path); err != nil {
			return true // process exited
		}
	}

	// Still running after 5s — force kill as last resort.
	fmt.Printf("  Force quitting %s...\n", a.Name)
	_, _ = runner.Run(ctx, "pkill", "-f", a.Path)
	time.Sleep(1 * time.Second)
	return true
}

// caskDirectInstall reports whether a cask-sourced update will be applied by
// downloading the cask's artifact directly rather than via brew or self-update.
func caskDirectInstall(r *checker.UpdateResult) bool {
	return r.Source == "brew-info" && !r.App.InstalledViaBrew &&
		r.DownloadURL != "" && r.App.Path != ""
}

// openForSelfUpdate opens an app so it can self-update via its built-in updater.
func openForSelfUpdate(ctx context.Context, a *app.App, runner checker.CmdRunner) {
	_, _ = runner.Run(ctx, "open", "-a", a.Path)
}

func openAppStoreUpdates(ctx context.Context, runner checker.CmdRunner) error {
	if _, err := runner.Run(ctx, "open", "macappstore://showUpdatesPage"); err != nil {
		return fmt.Errorf("failed to open App Store updates page: %w", err)
	}
	return checker.ErrOpenedExternally
}

// describeAction returns a human-readable action string for each update source.
func describeAction(r *checker.UpdateResult) string {
	if r.App.BundleID == app.UpdaterBundleID {
		return "update Updater and restart"
	}
	if r.NativeUpgrade {
		return "Install ARM version"
	}
	switch r.Source {
	case "brew", "brew-info":
		if r.App.InstalledViaBrew && r.App.CaskName != "" {
			if flagAuto && desktopUpdate(r.App) {
				return fmt.Sprintf("brew upgrade --cask --no-quit %s", r.App.CaskName)
			}
			return fmt.Sprintf("brew upgrade --cask %s", r.App.CaskName)
		}
		if caskDirectInstall(r) {
			return "direct install"
		}
		return "open app for self-update"
	case "mas":
		if r.App.MASID != "" {
			return fmt.Sprintf("mas upgrade %s", r.App.MASID)
		}
		return "open App Store"
	case "formula":
		return fmt.Sprintf("brew upgrade --formula %s", r.App.FormulaName)
	case "npm":
		return fmt.Sprintf("npm install -g %s@latest", r.App.NpmPackage)
	case "pnpm":
		return fmt.Sprintf("pnpm update -g --latest %s", r.App.PnpmPackage)
	case "pipx":
		return fmt.Sprintf("pipx upgrade %s", r.App.PipxEnvironment)
	case "uv":
		if r.App.UvPinned && r.LatestVersion != "" {
			return fmt.Sprintf("uv tool install %s==%s (pinned install)", r.App.UvTool, r.LatestVersion)
		}
		return fmt.Sprintf("uv tool upgrade %s", r.App.UvTool)
	case "cargo":
		return fmt.Sprintf("cargo install %s", r.App.CargoCrate)
	case "system":
		return "open Software Update"
	case "sparkle", "github":
		if r.DownloadURL != "" && r.App.Path != "" {
			return "direct install"
		}
		if r.DownloadURL == "" && app.HasBuiltInUpdater(r.App.Path) {
			return "open app for self-update"
		}
		return "open download URL"
	case "electron", "vendor":
		if r.DownloadURL != "" && r.App.Path != "" {
			return "direct install"
		}
		return "open app for self-update"
	case "setapp":
		return "open Setapp"
	case "toolbox":
		return "open JetBrains Toolbox"
	case "adobe":
		return "open Adobe Creative Cloud"
	default:
		return "unsupported source"
	}
}

// printDryRun displays what updates would be applied without making changes.
func printDryRun(cmd *cobra.Command, updatable []*checker.UpdateResult, isExplicit bool, cfg *config.Config, asJSON bool) error {
	var planned []*checker.UpdateResult
	for _, r := range updatable {
		if !isExplicit && cfg.IsPinned(r.App.BundleID) {
			continue
		}
		if !isExplicit && cfg.Policy(r.App.BundleID) == config.PolicyNotifyOnly {
			continue
		}
		planned = append(planned, r)
	}

	if len(planned) == 0 {
		fmt.Fprintln(cmd.OutOrStdout(), "DRY RUN — nothing to update.")
		return nil
	}

	if asJSON {
		return printDryRunJSON(cmd, planned)
	}

	fmt.Fprintf(cmd.OutOrStdout(), "DRY RUN — no changes will be made\n\n")
	w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "APP\tFROM\tTO\tSOURCE\tACTION")
	for _, r := range planned {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n",
			r.App.Name, r.CurrentVersion, r.LatestVersion, canonicalSourceLabel(r.Source, r.SourceOverrideActive), describeAction(r))
	}
	w.Flush()
	fmt.Fprintf(cmd.OutOrStdout(), "\n%d update(s) would be applied.\n", len(planned))
	return nil
}

// dryRunEntry represents a single entry in the JSON dry-run output.
type dryRunEntry struct {
	sourceOverrideJSON
	App    string `json:"app"`
	From   string `json:"from"`
	To     string `json:"to"`
	Source string `json:"source"`
	Action string `json:"action"`
}

// printDryRunJSON outputs planned updates as a JSON array.
func printDryRunJSON(cmd *cobra.Command, planned []*checker.UpdateResult) error {
	entries := make([]dryRunEntry, len(planned))
	for i, r := range planned {
		entries[i] = dryRunEntry{
			sourceOverrideJSON: sourceOverrideFieldsFromResult(r),
			App:                r.App.Name,
			From:               r.CurrentVersion,
			To:                 r.LatestVersion,
			Source:             r.Source,
			Action:             describeAction(r),
		}
	}
	enc := json.NewEncoder(cmd.OutOrStdout())
	enc.SetIndent("", "  ")
	return enc.Encode(entries)
}
