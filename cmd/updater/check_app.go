package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/lu-zhengda/updater/internal/app"
	"github.com/lu-zhengda/updater/internal/checker"
	"github.com/lu-zhengda/updater/internal/config"
	"github.com/lu-zhengda/updater/internal/tui"
	"github.com/lu-zhengda/updater/internal/updater"
	"github.com/spf13/cobra"
)

type appCheckFailure struct {
	error
	code int
}

func checkFlagError(cmd *cobra.Command, err error) error {
	diagnostic, useJSON := cmd.Flags().Changed("app"), flagCheckJSON
	for _, arg := range os.Args[1:] {
		if arg == "--" {
			break
		}
		name, value, hasValue := strings.Cut(arg, "=")
		switch name {
		case "--app":
			diagnostic = true
		case "--json":
			enabled, _ := strconv.ParseBool(value)
			useJSON = !hasValue || enabled
		}
	}
	if !diagnostic {
		return err
	}
	return printAppCheck(cmd, checkEntry{Status: "error", Source: "unknown", Error: err.Error()}, 2, jsonOutputEnabled(useJSON))
}

func runAppCheck(cmd *cobra.Command, path string, args []string, useJSON bool) error {
	if path == "--json" {
		return checkFlagError(cmd, fmt.Errorf("flag needs an argument: --app"))
	}
	entry, code := diagnoseApp(cmd.Context(), path, args, func(source string, err error) {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "warning: could not discover %s: %v\n", source, err)
	})
	return printAppCheck(cmd, entry, code, useJSON)
}

func printAppCheck(cmd *cobra.Command, entry checkEntry, code int, useJSON bool) error {
	cmd.SilenceErrors, cmd.SilenceUsage = true, true
	var err error
	switch {
	case useJSON:
		err = writeJSON(cmd, entry)
	case code != 0:
		_, err = fmt.Fprintf(cmd.ErrOrStderr(), "%s: %s\n", entry.Source, entry.Error)
	default:
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s: current %s, latest %s (%s)\n", entry.Name, entry.CurrentVersion, entry.LatestVersion, entry.Source)
		if err == nil && flagVerbose && entry.ReleaseNotes != "" && entry.Status != "ok" {
			notes := entry.ReleaseNotes
			if entry.Source == "sparkle" {
				notes = tui.StripHTML(notes)
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), notes)
		}
	}
	if err != nil {
		return err
	}
	if code != 0 {
		return &appCheckFailure{errors.New(entry.Error), code}
	}
	return nil
}

func diagnoseApp(ctx context.Context, path string, args []string, warn func(string, error)) (checkEntry, int) {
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
	if _, err := updater.EnrichForCheck(ctx, []*app.App{a}, cfg, runner, warn); err != nil {
		entry.Error = err.Error()
		return entry, 1
	}
	result := updater.CheckWithFallthrough(ctx, a, buildCheckers(runner, cfg.ResolveGitHubToken()))
	entry = makeCheckEntry(result, cfg)
	if result.Error != nil {
		return entry, 1
	}
	if result.Unverified || result.LatestVersion == "" {
		entry.Status, entry.Error, entry.LatestVersion = "unverified", result.FailureReason(), ""
		return entry, 1
	}
	return entry, 0
}
