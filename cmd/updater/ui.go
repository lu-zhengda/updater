package main

import (
	"context"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/lu-zhengda/updater/internal/app"
	"github.com/lu-zhengda/updater/internal/backup"
	"github.com/lu-zhengda/updater/internal/checker"
	"github.com/lu-zhengda/updater/internal/config"
	"github.com/lu-zhengda/updater/internal/history"
	"github.com/lu-zhengda/updater/internal/installer"
	"github.com/lu-zhengda/updater/internal/tui"
	"github.com/lu-zhengda/updater/internal/updater"
	"github.com/spf13/cobra"
)

var uiCmd = &cobra.Command{
	Use:   "ui",
	Short: "Launch interactive TUI",
	RunE:  runUI,
}

var flagUIJSON bool

func init() {
	uiCmd.Flags().BoolVar(&flagUIJSON, "json", false, "output as JSON")
	rootCmd.AddCommand(uiCmd)
}

func runUI(cmd *cobra.Command, _ []string) error {
	if jsonOutputEnabled(flagUIJSON) {
		return writeJSON(cmd, map[string]any{
			"status":  "unsupported",
			"command": "ui",
			"message": "interactive TUI is not available in JSON mode",
		})
	}

	recoverInstalls(cmd.Context())
	cfgPath := config.DefaultPath()
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}

	runner := newRunner()
	maxConc := cfg.MaxConcurrentOrDefault()
	rollbackManager := backup.NewManager(backup.DefaultBaseDir(), cfg.MaxBackupsLimit(), runner)
	updateBackupManager := backupManagerForConfig(cfg, runner)
	inst := installer.New(runner, nil)
	inst.AllowAuthorizationPrompt = true

	loadFn := uiLoader(cfgPath, runner)
	checkFn := func(ctx context.Context, apps []*app.App, onResult func(*checker.UpdateResult)) []*checker.UpdateResult {
		checkers := buildCheckers(runner, cfg.ResolveGitHubToken())
		return updater.CheckAllProgress(ctx, apps, checkers, maxConc, onResult)
	}

	updateFn := func(ctx context.Context, result *checker.UpdateResult) error {
		err, _ := executeUpdate(ctx, result, runner, updateBackupManager, inst)
		return err
	}

	scheduleFns := &tui.ScheduleFuncs{
		Check: func() tui.ScheduleStatus {
			current, err := config.Load(cfgPath)
			if err != nil {
				current = cfg
			}
			return tui.ScheduleStatus{
				Enabled:       scheduleExists(),
				IntervalHours: current.ScheduleIntervalOrDefault(),
			}
		},
		Install: func(ctx context.Context, hours int) error {
			if err := installScheduleCore(ctx, runner, hours, false); err != nil {
				return err
			}
			_, err := config.Update(cfgPath, func(current *config.Config) {
				current.ScheduleInterval = hours
				current.ScheduledAutoUpdate = false
			})
			return err
		},
		Remove: func(ctx context.Context) error {
			if err := removeScheduleCore(ctx, runner); err != nil {
				return err
			}
			return saveScheduledAutoUpdateConsent(false)
		},
	}

	rollbackFn := func(ctx context.Context, appName string) error {
		// Quit app if running.
		apps, _ := discoverApps()
		for _, a := range apps {
			if strings.EqualFold(a.Name, appName) {
				quitAppIfRunning(ctx, a, runner)
				break
			}
		}
		return rollbackManager.Restore(ctx, appName)
	}

	hasBackupFn := func(appName string) bool {
		return rollbackManager.HasBackup(appName)
	}

	historyFn := func() ([]history.Entry, error) {
		return history.List(history.DefaultPath())
	}
	model := tui.NewModel(loadFn, checkFn, updateFn, scheduleFns, cfg, cfgPath, rollbackFn, hasBackupFn, historyFn)
	p := tea.NewProgram(model, tea.WithAltScreen())

	if _, err := p.Run(); err != nil {
		return fmt.Errorf("failed to run TUI: %w", err)
	}

	return nil
}

func uiLoader(path string, runner checker.CmdRunner) tui.LoadFunc {
	return func(ctx context.Context) (*tui.LoadResult, error) {
		cfg, err := config.Load(path)
		if err != nil {
			return nil, err
		}
		apps, err := discoverAll(ctx, cfg, runner)
		if err != nil {
			return nil, err
		}
		result := &tui.LoadResult{PinnedIDs: make(map[string]bool, len(cfg.PinnedApps))}
		for _, id := range cfg.PinnedApps {
			result.PinnedIDs[id] = true
		}
		for _, a := range filterIgnored(apps, cfg) {
			if a.Source != app.SourceUnknown || a.CaskName != "" || len(a.PendingCaskTokens) > 0 {
				result.Apps = append(result.Apps, a)
			}
		}
		return result, nil
	}
}
