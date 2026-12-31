package main

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/lu-zhengda/updater/internal/app"
	"github.com/lu-zhengda/updater/internal/checker"
	"github.com/lu-zhengda/updater/internal/config"
	"github.com/lu-zhengda/updater/internal/updater"
	"github.com/spf13/cobra"
)

type appCheckFailure struct {
	error
	code int
}

func runAppCheck(cmd *cobra.Command, path string, args []string, useJSON bool) error {
	cmd.SilenceErrors, cmd.SilenceUsage = true, true
	entry, code := diagnoseApp(cmd.Context(), path, args)
	if useJSON {
		if err := writeJSON(cmd, entry); err != nil {
			return err
		}
	} else if code != 0 {
		fmt.Fprintf(cmd.ErrOrStderr(), "%s: %s\n", entry.Source, entry.Error)
	} else {
		fmt.Fprintf(cmd.OutOrStdout(), "%s: current %s, latest %s (%s)\n", entry.Name, entry.CurrentVersion, entry.LatestVersion, entry.Source)
	}
	if code != 0 {
		return &appCheckFailure{fmt.Errorf("%s", entry.Error), code}
	}
	return nil
}

func diagnoseApp(ctx context.Context, path string, args []string) (checkEntry, int) {
	entry := checkEntry{Status: "error", Source: "unknown"}
	if len(args) != 0 || flagCheckShare || !strings.EqualFold(filepath.Ext(filepath.Clean(path)), ".app") {
		entry.Error = "expected check --app <path.app> [--json]"
		return entry, 2
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		entry.Error = err.Error()
		return entry, 2
	}
	a, err := app.ParseApp(absolute)
	if err != nil {
		entry.Error = err.Error()
		return entry, 2
	}
	if a.Version == "" {
		a.Version = a.Build
	}
	entry.Name, entry.BundleID, entry.CurrentVersion = a.Name, a.BundleID, a.Version
	if a.Version == "" {
		entry.Error = "missing bundle version"
		return entry, 2
	}
	cfg, err := config.LoadReadOnly(config.DefaultPath())
	if err != nil {
		entry.Error = err.Error()
		return entry, 2
	}
	ctx, cancel := context.WithTimeout(checker.WithDiagnostics(ctx), 2*time.Minute)
	defer cancel()
	runner := newRunner()
	if _, err := updater.EnrichForCheck(ctx, []*app.App{a}, cfg, runner, warnDiscovery); err != nil {
		entry.Error = err.Error()
		return entry, 1
	}
	result := updater.CheckWithFallthrough(ctx, a, buildCheckers(runner, cfg.ResolveGitHubToken()))
	entry.Source = result.Source
	entry.sourceOverrideJSON = sourceOverrideFieldsFromResult(result)
	entry.Status, entry.Error = checkStatus(result, cfg.IsPinned)
	if result.Error != nil {
		return entry, 1
	}
	if result.Unverified || result.LatestVersion == "" {
		entry.Status, entry.Error = "unverified", result.FailureReason()
		return entry, 1
	}
	entry.CurrentVersion, entry.LatestVersion = result.CurrentVersion, result.LatestVersion
	return entry, 0
}
