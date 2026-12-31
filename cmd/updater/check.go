package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/lu-zhengda/updater/internal/app"
	"github.com/lu-zhengda/updater/internal/checker"
	"github.com/lu-zhengda/updater/internal/config"
	"github.com/lu-zhengda/updater/internal/tui"
	"github.com/lu-zhengda/updater/internal/updater"
	"github.com/spf13/cobra"
)

var flagVerbose bool
var flagCheckJSON bool
var flagCheckShare bool

var checkCmd = &cobra.Command{
	Use:   "check",
	Short: "Check installed apps for available updates",
	RunE:  runCheck,
}

func init() {
	checkCmd.Flags().BoolVarP(&flagVerbose, "verbose", "v", false, "show release notes for available updates")
	checkCmd.Flags().BoolVar(&flagCheckJSON, "json", false, "output results as JSON")
	checkCmd.Flags().BoolVar(&flagCheckShare, "share", false, "copy a shareable update summary to clipboard")
	checkCmd.Flags().String("app", "", "diagnose one .app bundle without saving check state")
	checkCmd.SetFlagErrorFunc(func(cmd *cobra.Command, err error) error {
		flagErr, ok := err.(interface{ GetSpecifiedName() string })
		if !cmd.Flags().Changed("app") && (!ok || flagErr.GetSpecifiedName() != "app") {
			return err
		}
		return printAppCheck(cmd, checkEntry{Status: "error", Source: "unknown", Error: err.Error()}, 2, jsonOutputEnabled(flagCheckJSON))
	})
	rootCmd.AddCommand(checkCmd)
}

func runCheck(cmd *cobra.Command, args []string) error {
	ctx := cmd.Context()
	useJSON := jsonOutputEnabled(flagCheckJSON)
	if cmd.Flags().Changed("app") {
		path, _ := cmd.Flags().GetString("app")
		return runAppCheck(cmd, path, args, useJSON)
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

	checkers := buildCheckers(runner, cfg.ResolveGitHubToken())
	results := checkAll(ctx, apps, checkers, cfg.MaxConcurrentOrDefault())

	if useJSON {
		entries := toCheckEntries(results, cfg)
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		if err := enc.Encode(entries); err != nil {
			return fmt.Errorf("failed to encode JSON: %w", err)
		}
		updateCount := 0
		for _, e := range entries {
			if e.Status == "update_available" || e.Status == "major_update" {
				updateCount++
			}
		}
		fmt.Fprintf(os.Stderr, "%d apps checked, %d updates available\n", len(entries), updateCount)
	} else {
		printCheckResults(cmd, results, cfg)
	}
	maybeShareCheckResults(cmd, results, cfg, useJSON, flagCheckShare)
	if _, err := config.Update(config.DefaultPath(), func(current *config.Config) { current.LastChecked = time.Now() }); err != nil {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "Could not save check time: %v\n", err)
	}
	return nil
}

// Thin wrappers delegating to internal/updater for reuse by other binaries.
// newRunner and discoverAll are vars so tests can inject fakes and drive the
// full command paths without touching the real system.

var newRunner = func() checker.CmdRunner {
	return &checker.RealCmdRunner{}
}

func discoverApps() ([]*app.App, error) {
	return updater.DiscoverApps()
}

var discoverInstalled = func(ctx context.Context) ([]*app.App, error) {
	return updater.DiscoverInstalled(ctx, newRunner(), warnDiscovery)
}

// discoverAll runs the full shared discovery pipeline, printing non-fatal
// source warnings to stderr.
var discoverAll = func(ctx context.Context, cfg *config.Config, runner checker.CmdRunner) ([]*app.App, error) {
	return updater.DiscoverForCheck(ctx, cfg, runner, warnDiscovery)
}

func warnDiscovery(source string, err error) {
	fmt.Fprintf(os.Stderr, "warning: could not discover %s: %v\n", source, err)
}

func discoverBrewFormulae(ctx context.Context, runner checker.CmdRunner) ([]*app.App, error) {
	return updater.DiscoverBrewFormulae(ctx, runner)
}

func discoverNpmPackages(ctx context.Context, runner checker.CmdRunner) ([]*app.App, error) {
	return updater.DiscoverNpmPackages(ctx, runner)
}

func discoverPnpmPackages(ctx context.Context, runner checker.CmdRunner) ([]*app.App, error) {
	return updater.DiscoverPnpmPackages(ctx, runner)
}

func discoverPipxPackages(ctx context.Context, runner checker.CmdRunner) ([]*app.App, error) {
	return updater.DiscoverPipxPackages(ctx, runner)
}

func discoverUvTools(ctx context.Context, runner checker.CmdRunner) ([]*app.App, error) {
	return updater.DiscoverUvTools(ctx, runner)
}

func discoverCargoCrates(ctx context.Context, runner checker.CmdRunner) ([]*app.App, error) {
	return updater.DiscoverCargoCrates(ctx, runner)
}

func enrichApps(ctx context.Context, apps []*app.App, cfg *config.Config, runner checker.CmdRunner) ([]*app.App, error) {
	return updater.EnrichApps(ctx, apps, cfg, runner)
}

func filterIgnored(apps []*app.App, cfg *config.Config) []*app.App {
	return updater.FilterIgnored(apps, cfg)
}

func buildCheckers(runner checker.CmdRunner, githubToken string) []checker.Checker {
	return updater.BuildCheckers(runner, githubToken)
}

func checkAll(ctx context.Context, apps []*app.App, checkers []checker.Checker, maxConcurrency int) []*checker.UpdateResult {
	return updater.CheckAll(ctx, apps, checkers, maxConcurrency)
}

// printCheckResults prints a table of check results to stdout.
func printCheckResults(cmd *cobra.Command, results []*checker.UpdateResult, cfg *config.Config) {
	w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tCURRENT\tLATEST\tSOURCE\tSTATUS")

	updateCount := 0
	errCount := 0
	pinnedCount := 0
	for _, r := range results {
		r.ReleaseVendorFailure()
		src := checkSourceLabel(r.Source, r.SourceOverrideActive)
		if r.Error != nil {
			errCount++
			fmt.Fprintf(w, "%s\t%s\t-\t%s\tERROR: %v\n", r.App.Name, r.CurrentVersion, src, r.Error)
			continue
		}
		if r.Unverified {
			_, _ = fmt.Fprintf(w, "%s\t%s\t-\t%s\tUNVERIFIED\n", r.App.Name, r.CurrentVersion, src)
			continue
		}
		if r.HasUpdate && cfg.IsPinned(r.App.BundleID) {
			pinnedCount++
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\tPINNED\n", r.App.Name, r.CurrentVersion, r.LatestVersion, src)
		} else if r.HasUpdate && r.NativeUpgrade {
			updateCount++
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\tARM VERSION AVAILABLE\n", r.App.Name, r.CurrentVersion, r.LatestVersion, src)
		} else if r.HasUpdate && r.IsMajorUpdate {
			updateCount++
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\tMAJOR UPDATE\n", r.App.Name, r.CurrentVersion, r.LatestVersion, src)
		} else if r.HasUpdate {
			updateCount++
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\tUPDATE AVAILABLE\n", r.App.Name, r.CurrentVersion, r.LatestVersion, src)
		} else {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\tok\n", r.App.Name, r.CurrentVersion, r.LatestVersion, src)
		}
		// Show release notes inline when --verbose and an update is available.
		if flagVerbose && r.HasUpdate && r.ReleaseNotes != "" {
			notes := r.ReleaseNotes
			if r.Source == "sparkle" {
				notes = tui.StripHTML(notes)
			}
			for _, line := range strings.Split(notes, "\n") {
				fmt.Fprintf(w, "  \t \t \t \t%s\n", strings.TrimSpace(line))
			}
		}
	}
	w.Flush()

	fmt.Fprintf(os.Stderr, "\n%d apps checked, %d updates available", len(results), updateCount)
	if pinnedCount > 0 {
		fmt.Fprintf(os.Stderr, ", %d pinned", pinnedCount)
	}
	if errCount > 0 {
		fmt.Fprintf(os.Stderr, ", %d errors", errCount)
	}
	fmt.Fprintln(os.Stderr)
}

// cliSourceName returns a user-friendly display name for a source.
func cliSourceName(source string) string {
	switch source {
	case "mas":
		return "app store"
	case "brew", "brew-info":
		return "homebrew"
	default:
		return source
	}
}

// checkEntry is the JSON representation of a check result.
type checkEntry struct {
	sourceOverrideJSON
	Name           string `json:"name"`
	BundleID       string `json:"bundle_id"`
	CurrentVersion string `json:"current_version"`
	LatestVersion  string `json:"latest_version"`
	Source         string `json:"source"`
	Status         string `json:"status"`
	DownloadURL    string `json:"download_url,omitempty"`
	NativeUpgrade  bool   `json:"native_upgrade,omitempty"`
	ReleaseNotes   string `json:"release_notes,omitempty"`
	Error          string `json:"error,omitempty"`
}

func checkStatus(r *checker.UpdateResult, isPinned func(string) bool) (string, string) {
	switch {
	case r.Error != nil:
		return "error", r.Error.Error()
	case r.Unverified:
		return "unverified", ""
	case !r.HasUpdate:
		return "ok", ""
	case isPinned(r.App.BundleID):
		return "pinned", ""
	default:
		return "update_available", ""
	}
}

// toCheckEntries converts check results to JSON-serializable entries.
func toCheckEntries(results []*checker.UpdateResult, cfg *config.Config) []checkEntry {
	entries := make([]checkEntry, 0, len(results))
	for _, r := range results {
		r.ReleaseVendorFailure()
		entries = append(entries, makeCheckEntry(r, cfg))
	}
	return entries
}

func makeCheckEntry(r *checker.UpdateResult, cfg *config.Config) checkEntry {
	e := checkEntry{
		sourceOverrideJSON: sourceOverrideFieldsFromResult(r),
		Name:               r.App.Name,
		BundleID:           r.App.BundleID,
		CurrentVersion:     r.CurrentVersion,
		LatestVersion:      r.LatestVersion,
		Source:             r.Source,
		DownloadURL:        r.DownloadURL,
		ReleaseNotes:       r.ReleaseNotes,
		NativeUpgrade:      r.NativeUpgrade,
	}
	e.Status, e.Error = checkStatus(r, cfg.IsPinned)
	if e.Status == "update_available" && r.IsMajorUpdate {
		e.Status = "major_update"
	}
	return e
}
