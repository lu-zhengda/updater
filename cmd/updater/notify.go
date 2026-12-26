package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/lu-zhengda/updater/internal/checker"
	"github.com/lu-zhengda/updater/internal/config"
	"github.com/lu-zhengda/updater/internal/history"
	"github.com/lu-zhengda/updater/internal/installer"
	"github.com/lu-zhengda/updater/internal/updater"
	"github.com/spf13/cobra"
)

var (
	flagInteractive bool
	flagAutoUpdate  bool
	flagNotifyJSON  bool
)

var notifyCmd = &cobra.Command{
	Use:    "notify",
	Short:  "Check for updates and send a macOS notification",
	Hidden: true, // Called by launchd, not directly by users
	RunE:   runNotify,
}

func init() {
	notifyCmd.Flags().BoolVar(&flagInteractive, "interactive", false, "show dialog with action buttons")
	notifyCmd.Flags().BoolVar(&flagAutoUpdate, "auto-update", false, "automatically install safe updates after notification")
	notifyCmd.Flags().BoolVar(&flagNotifyJSON, "json", false, "output as JSON")
	rootCmd.AddCommand(notifyCmd)
}

func runNotify(cmd *cobra.Command, _ []string) error {
	ctx := cmd.Context()
	recoverInstalls(ctx)
	useJSON := jsonOutputEnabled(flagNotifyJSON)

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

	checkedWith := cfg
	cfg, err = config.Load(config.DefaultPath())
	if err != nil {
		return fmt.Errorf("failed to reload config: %w", err)
	}
	var updatable []*checker.UpdateResult
	for _, r := range results {
		id := r.App.BundleID
		if r.HasUpdate && !r.Failed() && !cfg.IsPinned(id) && !cfg.IsIgnored(id) && sameUpdateSource(checkedWith, cfg, id) {
			updatable = append(updatable, r)
		}
	}

	if len(updatable) == 0 {
		if useJSON {
			return writeJSON(cmd, map[string]any{
				"updates_available": 0,
				"notified":          false,
			})
		}
		return nil // silent exit
	}

	autoUpdateEnabled := cfg.YOLOMode || (flagAutoUpdate && cfg.ScheduledAutoUpdate)
	available := len(updatable)
	if autoUpdateEnabled {
		ready := updatable[:0]
		for _, r := range updatable {
			if !backgroundEligible(cfg, r) || runningUpdate(r.App) == 0 {
				ready = append(ready, r)
			}
		}
		updatable = ready
	}
	interactive := (flagInteractive || cfg.InteractiveNotifications) && !cfg.YOLOMode
	var notifyErr error
	if len(updatable) != 0 {
		body := buildNotificationBody(updatable)
		if interactive {
			notifyErr = sendInteractiveNotification(ctx, runner, len(updatable), body)
		} else {
			notifyErr = sendNotification(ctx, len(updatable), body, buildNotificationSubtitle(updatable))
		}
	}

	updated, failed := []string{}, []string{}
	if autoUpdateEnabled {
		updated, failed = autoUpdateAfterNotify(ctx, cfg, updatable)
	}
	if notifyErr != nil {
		return notifyErr
	}

	if useJSON {
		return writeJSON(cmd, map[string]any{
			"updates_available": available,
			"interactive":       interactive,
			"auto_update":       autoUpdateEnabled,
			"updated":           updated,
			"failed":            failed,
			"notified":          len(updatable) > 0,
		})
	}
	return nil
}

// autoUpdateAfterNotify applies available unattended updates for the menu bar
// and scheduled checks. YOLO Mode also includes major versions. Successful
// installs clear HasUpdate so callers display and cache the remaining updates.
func autoUpdateAfterNotify(ctx context.Context, cfg *config.Config, updatable []*checker.UpdateResult) ([]string, []string) {
	return backgroundBatch{}.apply(ctx, cfg, updatable)
}

func backgroundEligible(cfg *config.Config, r *checker.UpdateResult) bool {
	if !r.HasUpdate || r.Failed() || cfg.IsIgnored(r.App.BundleID) || cfg.IsPinned(r.App.BundleID) ||
		(r.IsMajorUpdate && !cfg.YOLOMode) || r.NativeUpgrade {
		return false
	}
	policy := cfg.Policy(r.App.BundleID)
	if policy == config.PolicyManual || policy == config.PolicyNotifyOnly {
		return false
	}
	// Only attempt actions that can install an update without user input.
	action := describeAction(r)
	return !strings.HasPrefix(action, "open ") && action != "unsupported source" &&
		!shouldSkipBackgroundAdminPkg(r, backgroundAdminPkgCache)
}

func (batch backgroundBatch) apply(ctx context.Context, cfg *config.Config, updatable []*checker.UpdateResult) ([]string, []string) {
	activity, err := updateActivityLock(ctx, false)
	if err != nil {
		fmt.Fprintf(os.Stderr, "cannot start automatic updates: %v\n", err)
		return nil, nil
	}
	defer activity.Close()
	runner := newRunner()
	bm := backupManagerForConfig(cfg, runner)
	inst := installer.New(runner, nil)
	inst.RetryAfterQuit = batch.retryAfterQuit

	var updated, failed []string
	for _, r := range updatable {
		if ctx.Err() != nil {
			break
		}
		if !backgroundEligible(cfg, r) {
			continue
		}
		if batch.checkedWith != nil && !sameUpdateSource(batch.checkedWith, cfg, r.App.BundleID) {
			continue
		}
		if updater.IsPackageID(r.App.BundleID) && automaticPreferences(cfg, r.App.BundleID, false) == nil {
			continue
		}
		target := automaticInstaller(inst, r.App, cfg, false)
		updateErr, rolledBack := executeUpdateFn(ctx, r, runner, bm, target)
		if d, ok := errors.AsType[*deferredUpdate](updateErr); ok {
			if batch.waiting != nil {
				batch.waiting[r] = d
			}
			continue
		}
		if errors.Is(updateErr, checker.ErrUpdateScheduled) {
			continue // The helper records and announces the actual result.
		}
		if !inst.AllowAuthorizationPrompt && errors.Is(updateErr, installer.ErrPackageAuthorization) {
			if backgroundAdminPkgCache.record(r.App.BundleID, r.LatestVersion) {
				_, _ = fmt.Fprintf(os.Stderr, "auto-update %s skipped: requires administrator authorization\n", r.App.Name)
			}
			continue
		}
		if updateErr != nil && ctx.Err() != nil {
			continue
		}
		_ = history.Append(history.DefaultPath(), history.Entry{
			AppName:     r.App.Name,
			BundleID:    r.App.BundleID,
			FromVersion: r.CurrentVersion,
			ToVersion:   r.LatestVersion,
			Source:      r.Source,
			Timestamp:   time.Now(),
			Success:     updateErr == nil,
			RolledBack:  rolledBack,
		})
		if updateErr == nil {
			updated = append(updated, r.App.Name)
			r.HasUpdate = false
			r.CurrentVersion = r.LatestVersion
		} else {
			failed = append(failed, r.App.Name)
			if !errors.Is(updateErr, checker.ErrOpenedExternally) {
				fmt.Fprintf(os.Stderr, "auto-update %s failed: %v\n", r.App.Name, updateErr)
			}
		}
	}

	if notice, ok := updateResultNotice(updated, failed); ok {
		notifyUser(ctx, notice.title, notice.subtitle, notice.body)
	}
	return updated, failed
}

// buildNotificationBody creates the notification body text showing version transitions,
// truncating at 200 chars.
func buildNotificationBody(results []*checker.UpdateResult) string {
	parts := make([]string, 0, len(results))
	for _, r := range results {
		if r.NativeUpgrade {
			parts = append(parts, r.App.Name+" (ARM version available)")
		} else {
			parts = append(parts, fmt.Sprintf("%s (%s\u2192%s)", r.App.Name, r.CurrentVersion, r.LatestVersion))
		}
	}
	body := strings.Join(parts, ", ")
	if len(body) > 200 {
		end := 197
		for end > 0 && !utf8.RuneStart(body[end]) {
			end--
		}
		body = body[:end] + "..."
	}
	return body
}

// buildNotificationSubtitle returns a subtitle highlighting major updates.
// Returns empty string if no major updates are present.
func buildNotificationSubtitle(results []*checker.UpdateResult) string {
	var majorCount int
	for _, r := range results {
		if r.IsMajorUpdate {
			majorCount++
		}
	}
	switch majorCount {
	case 0:
		return ""
	case 1:
		return "1 major update"
	default:
		return fmt.Sprintf("%d major updates", majorCount)
	}
}

// sendNotification posts a banner for available updates.
// subtitle is optional; if non-empty it is included in the notification.
func sendNotification(ctx context.Context, count int, body, subtitle string) error {
	title := fmt.Sprintf("%d app update(s) available", count)
	if appNotifier == nil {
		return nil
	}
	if err := appNotifier.Notify(ctx, userNotice{title: title, subtitle: subtitle, body: body}); err != nil {
		return fmt.Errorf("failed to send notification: %w", err)
	}
	return nil
}

// sendInteractiveNotification shows a dialog with action buttons via osascript.
func sendInteractiveNotification(ctx context.Context, runner checker.CmdRunner, count int, body string) error {
	title := fmt.Sprintf("%d update(s) available", count)

	binaryPath, err := os.Executable()
	if err != nil {
		binaryPath = "updater"
	}

	script := fmt.Sprintf(
		`set answer to display dialog "%s" with title "%s" buttons {"Dismiss", "Open Updater"} default button "Dismiss" giving up after 30
if button returned of answer is "Open Updater" then
    do shell script "%s ui &>/dev/null &"
end if`,
		escapeAppleScript(body),
		escapeAppleScript(title),
		escapeAppleScript(binaryPath),
	)

	_, err = runner.Run(ctx, "osascript", "-e", script)
	if err != nil {
		return fmt.Errorf("failed to show interactive notification: %w", err)
	}
	return nil
}

// escapeAppleScript escapes double quotes and backslashes for AppleScript strings.
func escapeAppleScript(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return s
}
