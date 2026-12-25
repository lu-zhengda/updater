package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lu-zhengda/updater/internal/app"
	"github.com/lu-zhengda/updater/internal/backup"
	"github.com/lu-zhengda/updater/internal/checker"
	"github.com/lu-zhengda/updater/internal/config"
	"github.com/lu-zhengda/updater/internal/history"
	"github.com/lu-zhengda/updater/internal/installer"
	"github.com/spf13/cobra"
)

type captureUpdateRunner struct {
	name string
	args []string
}

func TestExecuteUpdate_CLICaskOnlyRunsBrew(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	const upgrade = "brew upgrade --cask owner/tap/codex"
	runner := &yoloRunner{MultiMockCmdRunner: checker.MultiMockCmdRunner{Responses: map[string]checker.MockResponse{
		upgrade: {Output: []byte("updated")},
	}}}
	result := &checker.UpdateResult{
		App:    &app.App{Name: "codex", CaskName: "owner/tap/codex", InstalledViaBrew: true},
		Source: "brew",
	}
	if err, rolledBack := executeUpdate(context.Background(), result, runner, nil, nil); err != nil || rolledBack {
		t.Fatalf("executeUpdate = %v, rolled back %v", err, rolledBack)
	}
	if !slices.Equal(runner.calls, []string{upgrade}) {
		t.Fatalf("commands = %v, want only %q", runner.calls, upgrade)
	}
}

func TestBackupManagerForConfigIsOptIn(t *testing.T) {
	runner := &checker.MockCmdRunner{}
	if got := backupManagerForConfig(&config.Config{}, runner); got != nil {
		t.Fatal("backupManagerForConfig() returned a manager for max_backups 0")
	}
	if got := backupManagerForConfig(&config.Config{MaxBackups: 1}, runner); got == nil {
		t.Fatal("backupManagerForConfig() returned nil for positive max_backups")
	}
}

func (r *captureUpdateRunner) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	r.name = name
	r.args = append([]string(nil), args...)
	return []byte("updated"), nil
}

// createFakeBackup manually creates a backup directory structure that
// backup.Manager.HasBackup/Restore can find.
func createFakeBackup(t *testing.T, baseDir, appName, appPath string) {
	t.Helper()
	safeName := appName // backup uses sanitizeName (lowercase)
	timestamp := time.Now().Format("20060102-150405")
	backupDir := filepath.Join(baseDir, safeName, timestamp)
	os.MkdirAll(backupDir, 0o755)

	// Create fake backup app directory.
	backupApp := filepath.Join(backupDir, filepath.Base(appPath))
	name := strings.TrimSuffix(filepath.Base(appPath), ".app")
	info := `<plist version="1.0"><dict><key>CFBundleIdentifier</key><string>com.test.app</string></dict></plist>`
	if err := errors.Join(
		os.MkdirAll(filepath.Join(backupApp, "Contents", "MacOS"), 0o755),
		os.WriteFile(filepath.Join(backupApp, "Contents", "Info.plist"), []byte(info), 0o644),
		os.WriteFile(filepath.Join(backupApp, "Contents", "MacOS", name), []byte("binary"), 0o755),
	); err != nil {
		t.Fatal(err)
	}

	// Write metadata.
	meta := backup.Metadata{
		AppName:    appName,
		BundleID:   "com.test.app",
		Version:    "1.0",
		BackupPath: backupApp,
		BackupDate: time.Now(),
		OrigPath:   appPath,
	}
	data, _ := json.MarshalIndent(meta, "", "  ")
	os.WriteFile(filepath.Join(backupDir, "metadata.json"), data, 0o644)
}

func TestRollback_SparkleInstallFails(t *testing.T) {
	tmpDir := t.TempDir()
	backupDir := filepath.Join(tmpDir, "backups")
	appPath := filepath.Join(tmpDir, "TestApp.app")
	runner := &checker.RealCmdRunner{}
	bm := backup.NewManager(backupDir, 1, runner)

	// Create fake backup structure.
	createFakeBackup(t, backupDir, "testapp", appPath)

	if !bm.HasBackup("TestApp") {
		t.Fatal("expected HasBackup=true after creating backup")
	}

	rolledBack := rollbackAfterFailedInstall(context.Background(), bm, "TestApp")
	if !rolledBack {
		t.Error("expected rollback to succeed")
	}
	if _, err := os.Stat(filepath.Join(appPath, "Contents", "Info.plist")); err != nil {
		t.Errorf("rollback reported success without the app: %v", err)
	}
}

func TestRollback_NotTriggeredForBrew(t *testing.T) {
	tmpDir := t.TempDir()
	backupDir := filepath.Join(tmpDir, "backups")
	runner := &checker.MockCmdRunner{
		Err: fmt.Errorf("brew upgrade failed"),
	}
	bm := backup.NewManager(backupDir, 1, runner)

	result := &checker.UpdateResult{
		App: &app.App{
			Name:             "Firefox",
			BundleID:         "org.mozilla.firefox",
			CaskName:         "firefox",
			InstalledViaBrew: true,
			Path:             "/Applications/Firefox.app",
		},
		Source:         "brew",
		CurrentVersion: "120.0",
		LatestVersion:  "121.0",
	}

	err, rolledBack := executeUpdate(context.Background(), result, runner, bm, nil)
	if err == nil {
		t.Error("expected error from brew upgrade")
	}
	if rolledBack {
		t.Error("brew failures should NOT trigger rollback")
	}
}

func TestExecuteUpdate_PnpmGlobalPackage(t *testing.T) {
	runner := &captureUpdateRunner{}
	result := &checker.UpdateResult{
		App: &app.App{
			Name:        "typescript",
			Source:      app.SourcePnpm,
			PnpmPackage: "typescript",
		},
		Source:         "pnpm",
		CurrentVersion: "5.0.0",
		LatestVersion:  "5.7.3",
	}

	err, rolledBack := executeUpdate(context.Background(), result, runner, nil, nil)
	if err != nil {
		t.Fatalf("executeUpdate() error = %v", err)
	}
	if rolledBack {
		t.Fatal("executeUpdate() rolledBack = true, want false")
	}
	if runner.name != "pnpm" || strings.Join(runner.args, " ") != "update -g --latest typescript" {
		t.Fatalf("command = %s %s, want pnpm update -g --latest typescript", runner.name, strings.Join(runner.args, " "))
	}
}

func TestExecuteUpdate_PipxApplication(t *testing.T) {
	runner := &captureUpdateRunner{}
	result := &checker.UpdateResult{
		App: &app.App{
			Name:            "black",
			Source:          app.SourcePipx,
			PipxEnvironment: "black",
			PipxPackage:     "black",
		},
		Source:         "pipx",
		CurrentVersion: "24.10.0",
		LatestVersion:  "25.1.0",
	}

	err, rolledBack := executeUpdate(context.Background(), result, runner, nil, nil)
	if err != nil {
		t.Fatalf("executeUpdate() error = %v", err)
	}
	if rolledBack {
		t.Fatal("executeUpdate() rolledBack = true, want false")
	}
	if runner.name != "pipx" || strings.Join(runner.args, " ") != "upgrade black" {
		t.Fatalf("command = %s %s, want pipx upgrade black", runner.name, strings.Join(runner.args, " "))
	}
}

func TestRollback_RestoreFails(t *testing.T) {
	tmpDir := t.TempDir()
	backupDir := filepath.Join(tmpDir, "backups")
	appPath := filepath.Join(tmpDir, "TestApp.app")
	runner := &checker.MockCmdRunner{
		Err: fmt.Errorf("cp failed"),
	}
	bm := backup.NewManager(backupDir, 1, runner)

	// Create backup structure, but runner will fail on Restore's cp.
	createFakeBackup(t, backupDir, "testapp", appPath)

	rolledBack := rollbackAfterFailedInstall(context.Background(), bm, "TestApp")
	if rolledBack {
		t.Error("expected rollback to fail when restore cp fails")
	}
}

func TestRollback_NoBackup(t *testing.T) {
	tmpDir := t.TempDir()
	backupDir := filepath.Join(tmpDir, "backups")
	runner := &checker.MockCmdRunner{Output: nil}
	bm := backup.NewManager(backupDir, 1, runner)

	rolledBack := rollbackAfterFailedInstall(context.Background(), bm, "NonExistentApp")
	if rolledBack {
		t.Error("expected rollback to return false when no backup exists")
	}
}

func TestExecuteUpdate_VendorWithoutInstallerOpensApp(t *testing.T) {
	runner := &captureUpdateRunner{}
	const appPath = "/Applications/Cursor.app"
	result := &checker.UpdateResult{
		App:    &app.App{Name: "Cursor", Path: appPath, BundleID: app.CursorBundleID},
		Source: "vendor",
	}
	err, rolledBack := executeUpdate(context.Background(), result, runner, nil, nil)
	if !errors.Is(err, checker.ErrOpenedExternally) || rolledBack {
		t.Fatalf("err=%v rolledBack=%v", err, rolledBack)
	}
	if runner.name != "open" || len(runner.args) != 2 || runner.args[0] != "-a" || runner.args[1] != appPath {
		t.Fatalf("open = %s %v", runner.name, runner.args)
	}
}

func TestRollback_NilManager(t *testing.T) {
	rolledBack := rollbackAfterFailedInstall(context.Background(), nil, "TestApp")
	if rolledBack {
		t.Error("expected rollback to return false with nil manager")
	}
}

func TestExecuteUpdate_BrewInfoFallsBackToSelfUpdateWithoutInstaller(t *testing.T) {
	runner := &checker.MockCmdRunner{}
	result := &checker.UpdateResult{
		App: &app.App{
			Name:     "Visual Studio Code",
			CaskName: "visual-studio-code",
			Path:     "/Applications/Visual Studio Code.app",
		},
		Source:         "brew-info",
		CurrentVersion: "1.129.0",
		LatestVersion:  "1.130.0",
		DownloadURL:    "https://example.com/vscode.zip",
	}

	err, rolledBack := executeUpdate(context.Background(), result, runner, nil, nil)
	if !errors.Is(err, checker.ErrOpenedExternally) {
		t.Errorf("expected ErrOpenedExternally fallback, got %v", err)
	}
	if rolledBack {
		t.Error("fallback to self-update should not report a rollback")
	}
}

func TestCaskDirectInstall(t *testing.T) {
	tests := []struct {
		name   string
		result *checker.UpdateResult
		want   bool
	}{
		{
			name: "brew-info app not managed by brew with URL and path",
			result: &checker.UpdateResult{
				App:         &app.App{CaskName: "vscode", Path: "/Applications/Code.app"},
				Source:      "brew-info",
				DownloadURL: "https://example.com/code.zip",
			},
			want: true,
		},
		{
			name: "brew-managed app uses brew upgrade",
			result: &checker.UpdateResult{
				App:         &app.App{CaskName: "vscode", InstalledViaBrew: true, Path: "/Applications/Code.app"},
				Source:      "brew-info",
				DownloadURL: "https://example.com/code.zip",
			},
			want: false,
		},
		{
			name: "no download URL",
			result: &checker.UpdateResult{
				App:    &app.App{CaskName: "vscode", Path: "/Applications/Code.app"},
				Source: "brew-info",
			},
			want: false,
		},
		{
			name: "other source",
			result: &checker.UpdateResult{
				App:         &app.App{Path: "/Applications/Code.app"},
				Source:      "sparkle",
				DownloadURL: "https://example.com/code.zip",
			},
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := caskDirectInstall(tt.result); got != tt.want {
				t.Errorf("caskDirectInstall() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestDescribeAction(t *testing.T) {
	tests := []struct {
		name   string
		result *checker.UpdateResult
		want   string
	}{
		{
			name: "brew cask installed via brew",
			result: &checker.UpdateResult{
				App:    &app.App{CaskName: "firefox", InstalledViaBrew: true},
				Source: "brew",
			},
			want: "brew upgrade --cask firefox",
		},
		{
			name: "brew not installed via brew",
			result: &checker.UpdateResult{
				App:    &app.App{CaskName: "firefox", InstalledViaBrew: false},
				Source: "brew",
			},
			want: "open app for self-update",
		},
		{
			name: "brew-info installed via brew",
			result: &checker.UpdateResult{
				App:    &app.App{CaskName: "iterm2", InstalledViaBrew: true},
				Source: "brew-info",
			},
			want: "brew upgrade --cask iterm2",
		},
		{
			name: "brew-info not installed via brew",
			result: &checker.UpdateResult{
				App:    &app.App{InstalledViaBrew: false},
				Source: "brew-info",
			},
			want: "open app for self-update",
		},
		{
			name: "brew-info not installed via brew with download URL",
			result: &checker.UpdateResult{
				App:         &app.App{CaskName: "visual-studio-code", InstalledViaBrew: false, Path: "/Applications/Visual Studio Code.app"},
				Source:      "brew-info",
				DownloadURL: "https://example.com/vscode.zip",
			},
			want: "direct install",
		},
		{
			name: "mas with MASID",
			result: &checker.UpdateResult{
				App:    &app.App{MASID: "441258766"},
				Source: "mas",
			},
			want: "mas upgrade 441258766",
		},
		{
			name: "mas without MASID",
			result: &checker.UpdateResult{
				App:    &app.App{},
				Source: "mas",
			},
			want: "open App Store",
		},
		{
			name: "formula",
			result: &checker.UpdateResult{
				App:    &app.App{FormulaName: "node"},
				Source: "formula",
			},
			want: "brew upgrade --formula node",
		},
		{
			name: "pnpm",
			result: &checker.UpdateResult{
				App:    &app.App{PnpmPackage: "typescript"},
				Source: "pnpm",
			},
			want: "pnpm update -g --latest typescript",
		},
		{
			name: "pipx",
			result: &checker.UpdateResult{
				App:    &app.App{PipxEnvironment: "black"},
				Source: "pipx",
			},
			want: "pipx upgrade black",
		},
		{
			name: "system",
			result: &checker.UpdateResult{
				App:    &app.App{},
				Source: "system",
			},
			want: "open Software Update",
		},
		{
			name: "sparkle with download URL and path",
			result: &checker.UpdateResult{
				App:         &app.App{Path: "/Applications/App.app"},
				Source:      "sparkle",
				DownloadURL: "https://example.com/app.dmg",
			},
			want: "direct install",
		},
		{
			name: "sparkle without download URL",
			result: &checker.UpdateResult{
				App:    &app.App{Path: "/Applications/App.app"},
				Source: "sparkle",
			},
			want: "open download URL",
		},
		{
			name: "github with download URL and path",
			result: &checker.UpdateResult{
				App:         &app.App{Path: "/Applications/App.app"},
				Source:      "github",
				DownloadURL: "https://github.com/owner/repo/releases/download/v1.0/app.dmg",
			},
			want: "direct install",
		},
		{
			name: "github without download URL",
			result: &checker.UpdateResult{
				App:    &app.App{},
				Source: "github",
			},
			want: "open download URL",
		},
		{
			name: "electron with download URL and path",
			result: &checker.UpdateResult{
				App:         &app.App{Path: "/Applications/App.app"},
				Source:      "electron",
				DownloadURL: "https://example.com/app.dmg",
			},
			want: "direct install",
		},
		{
			name: "electron without download URL",
			result: &checker.UpdateResult{
				App:    &app.App{},
				Source: "electron",
			},
			want: "open app for self-update",
		},
		{
			name: "setapp",
			result: &checker.UpdateResult{
				App:    &app.App{},
				Source: "setapp",
			},
			want: "open Setapp",
		},
		{
			name: "toolbox",
			result: &checker.UpdateResult{
				App:    &app.App{},
				Source: "toolbox",
			},
			want: "open JetBrains Toolbox",
		},
		{
			name: "adobe",
			result: &checker.UpdateResult{
				App:    &app.App{},
				Source: "adobe",
			},
			want: "open Adobe Creative Cloud",
		},
		{
			name: "unknown source",
			result: &checker.UpdateResult{
				App:    &app.App{},
				Source: "something-else",
			},
			want: "unsupported source",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := describeAction(tt.result)
			if got != tt.want {
				t.Errorf("describeAction() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestPrintDryRun_Table(t *testing.T) {
	cmd := &cobra.Command{}
	buf := &bytes.Buffer{}
	cmd.SetOut(buf)

	cfg := &config.Config{}

	updatable := []*checker.UpdateResult{
		{
			App:            &app.App{Name: "Firefox", BundleID: "org.mozilla.firefox", CaskName: "firefox", InstalledViaBrew: true},
			Source:         "brew",
			CurrentVersion: "120.0",
			LatestVersion:  "121.0",
		},
		{
			App:            &app.App{Name: "Keynote", BundleID: "com.apple.iWork.Keynote", MASID: "409183694"},
			Source:         "mas",
			CurrentVersion: "13.0",
			LatestVersion:  "14.0",
		},
	}

	err := printDryRun(cmd, updatable, false, cfg, false)
	if err != nil {
		t.Fatalf("printDryRun() error = %v", err)
	}

	out := buf.String()

	// Verify header columns.
	for _, header := range []string{"APP", "FROM", "TO", "SOURCE", "ACTION"} {
		if !strings.Contains(out, header) {
			t.Errorf("output missing header %q", header)
		}
	}

	// Verify content rows.
	if !strings.Contains(out, "Firefox") {
		t.Error("output missing Firefox")
	}
	if !strings.Contains(out, "120.0") {
		t.Error("output missing version 120.0")
	}
	if !strings.Contains(out, "121.0") {
		t.Error("output missing version 121.0")
	}
	if !strings.Contains(out, "brew upgrade --cask firefox") {
		t.Error("output missing brew upgrade action")
	}
	if !strings.Contains(out, "Keynote") {
		t.Error("output missing Keynote")
	}
	if !strings.Contains(out, "mas upgrade 409183694") {
		t.Error("output missing mas upgrade action")
	}
	if !strings.Contains(out, "DRY RUN") {
		t.Error("output missing DRY RUN header")
	}
	if !strings.Contains(out, "2 update(s) would be applied") {
		t.Error("output missing update count summary")
	}
}

func TestPrintDryRun_JSON(t *testing.T) {
	cmd := &cobra.Command{}
	buf := &bytes.Buffer{}
	cmd.SetOut(buf)

	cfg := &config.Config{}

	updatable := []*checker.UpdateResult{
		{
			App:            &app.App{Name: "Firefox", BundleID: "org.mozilla.firefox", CaskName: "firefox", InstalledViaBrew: true},
			Source:         "brew",
			CurrentVersion: "120.0",
			LatestVersion:  "121.0",
		},
	}

	err := printDryRun(cmd, updatable, false, cfg, true)
	if err != nil {
		t.Fatalf("printDryRun() error = %v", err)
	}

	var entries []dryRunEntry
	if err := json.Unmarshal(buf.Bytes(), &entries); err != nil {
		t.Fatalf("failed to parse JSON output: %v\n%s", err, buf.String())
	}

	if len(entries) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(entries))
	}

	e := entries[0]
	if e.App != "Firefox" {
		t.Errorf("App = %q, want %q", e.App, "Firefox")
	}
	if e.From != "120.0" {
		t.Errorf("From = %q, want %q", e.From, "120.0")
	}
	if e.To != "121.0" {
		t.Errorf("To = %q, want %q", e.To, "121.0")
	}
	if e.Source != "brew" {
		t.Errorf("Source = %q, want %q", e.Source, "brew")
	}
	if e.Action != "brew upgrade --cask firefox" {
		t.Errorf("Action = %q, want %q", e.Action, "brew upgrade --cask firefox")
	}
}

func TestPrintDryRunJSON_ExplicitOverrideSerializesProvenance(t *testing.T) {
	cmd := &cobra.Command{}
	buf := &bytes.Buffer{}
	cmd.SetOut(buf)

	if err := printDryRunJSON(cmd, []*checker.UpdateResult{{
		App:                  &app.App{Name: "Example"},
		Source:               "github",
		CurrentVersion:       "1.0.0",
		LatestVersion:        "1.1.0",
		HasUpdate:            true,
		SourceOverrideActive: true,
		SourceOverrideKind:   "github",
	}}); err != nil {
		t.Fatal(err)
	}

	var entries []dryRunEntry
	if err := json.Unmarshal(buf.Bytes(), &entries); err != nil {
		t.Fatalf("failed to parse JSON output: %v\n%s", err, buf.String())
	}
	if len(entries) != 1 {
		t.Fatalf("expected 1 entry, got %d", len(entries))
	}
	if !entries[0].SourceOverride || entries[0].SourceOverrideKind != "github" {
		t.Fatalf("expected override metadata in dry-run json, got %#v", entries[0])
	}
}

func TestPrintDryRun_Empty(t *testing.T) {
	cmd := &cobra.Command{}
	buf := &bytes.Buffer{}
	cmd.SetOut(buf)

	cfg := &config.Config{}
	cfg.Pin("com.test.pinned")

	// All apps are pinned — nothing to update.
	updatable := []*checker.UpdateResult{
		{
			App:            &app.App{Name: "PinnedApp", BundleID: "com.test.pinned"},
			Source:         "brew",
			CurrentVersion: "1.0",
			LatestVersion:  "2.0",
		},
	}

	err := printDryRun(cmd, updatable, false, cfg, false)
	if err != nil {
		t.Fatalf("printDryRun() error = %v", err)
	}

	out := buf.String()
	if !strings.Contains(out, "nothing to update") {
		t.Errorf("expected 'nothing to update' message, got: %s", out)
	}
}

func TestPrintDryRun_SkipsPinned(t *testing.T) {
	cmd := &cobra.Command{}
	buf := &bytes.Buffer{}
	cmd.SetOut(buf)

	cfg := &config.Config{}
	cfg.Pin("com.test.pinned")

	updatable := []*checker.UpdateResult{
		{
			App:            &app.App{Name: "PinnedApp", BundleID: "com.test.pinned", CaskName: "pinned", InstalledViaBrew: true},
			Source:         "brew",
			CurrentVersion: "1.0",
			LatestVersion:  "2.0",
		},
		{
			App:            &app.App{Name: "NormalApp", BundleID: "com.test.normal", CaskName: "normal", InstalledViaBrew: true},
			Source:         "brew",
			CurrentVersion: "3.0",
			LatestVersion:  "4.0",
		},
	}

	err := printDryRun(cmd, updatable, false, cfg, false)
	if err != nil {
		t.Fatalf("printDryRun() error = %v", err)
	}

	out := buf.String()
	if strings.Contains(out, "PinnedApp") {
		t.Error("pinned app should be excluded from dry run output")
	}
	if !strings.Contains(out, "NormalApp") {
		t.Error("normal app should be included in dry run output")
	}
	if !strings.Contains(out, "1 update(s) would be applied") {
		t.Errorf("expected 1 update count, got: %s", out)
	}
}

func TestPrintDryRun_SkipsNotifyOnly(t *testing.T) {
	cmd := &cobra.Command{}
	buf := &bytes.Buffer{}
	cmd.SetOut(buf)

	cfg := &config.Config{}
	cfg.SetPolicy("com.test.notify", config.PolicyNotifyOnly)

	updatable := []*checker.UpdateResult{
		{
			App:            &app.App{Name: "NotifyApp", BundleID: "com.test.notify", CaskName: "notify", InstalledViaBrew: true},
			Source:         "brew",
			CurrentVersion: "1.0",
			LatestVersion:  "2.0",
		},
		{
			App:            &app.App{Name: "AutoApp", BundleID: "com.test.auto", CaskName: "auto", InstalledViaBrew: true},
			Source:         "brew",
			CurrentVersion: "5.0",
			LatestVersion:  "6.0",
		},
	}

	err := printDryRun(cmd, updatable, false, cfg, false)
	if err != nil {
		t.Fatalf("printDryRun() error = %v", err)
	}

	out := buf.String()
	if strings.Contains(out, "NotifyApp") {
		t.Error("notify-only app should be excluded from dry run output")
	}
	if !strings.Contains(out, "AutoApp") {
		t.Error("auto app should be included in dry run output")
	}
}

func TestRunUpdate_JSONRequiresDryRun(t *testing.T) {
	// Save and restore global flags.
	origJSON := flagDryRunJSON
	origDryRun := flagDryRun
	defer func() {
		flagDryRunJSON = origJSON
		flagDryRun = origDryRun
	}()

	flagDryRunJSON = true
	flagDryRun = false

	cmd := &cobra.Command{
		RunE: runUpdate,
	}
	buf := &bytes.Buffer{}
	cmd.SetOut(buf)

	err := cmd.RunE(cmd, nil)
	if err == nil {
		t.Fatal("expected error when --json used without --dry-run")
	}
	if !strings.Contains(err.Error(), "--json requires --dry-run") {
		t.Errorf("unexpected error message: %v", err)
	}
}

func TestPerformUpdate_ExplicitOverridePrintsCanonicalSourceLabel(t *testing.T) {
	cmd := &cobra.Command{}
	buf := &bytes.Buffer{}
	cmd.SetOut(buf)

	origHistoryPath := history.DefaultPath
	history.DefaultPath = func() string { return filepath.Join(t.TempDir(), "history.json") }
	defer func() { history.DefaultPath = origHistoryPath }()

	performUpdate(cmd, context.Background(), &checker.UpdateResult{
		App:                  &app.App{Name: "Example"},
		Source:               "github",
		CurrentVersion:       "1.0.0",
		LatestVersion:        "1.1.0",
		SourceOverrideActive: true,
		SourceOverrideKind:   "github",
	}, &checker.MockCmdRunner{}, nil, nil)

	if !strings.Contains(buf.String(), "Updating Example (1.0.0 -> 1.1.0) via github (override)...") {
		t.Fatalf("expected live update line to show canonical override source, got %q", buf.String())
	}
}

func TestExecuteUpdate_GitHubWithoutAssetHandsOffToBuiltInUpdater(t *testing.T) {
	bundle := filepath.Join(t.TempDir(), "T3 Code (Beta).app")
	if err := os.MkdirAll(filepath.Join(bundle, "Contents", "Resources"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bundle, "Contents", "Resources", "app-update.yml"), []byte("provider: github\nowner: pingdotgg\nrepo: t3code\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	result := &checker.UpdateResult{
		App:    &app.App{Name: "T3 Code (Beta)", Path: bundle, GitHubRepo: "pingdotgg/t3code"},
		Source: "github", CurrentVersion: "0.1.12", LatestVersion: "0.1.13", HasUpdate: true,
	}
	if got := describeAction(result); got != "open app for self-update" {
		t.Fatalf("describeAction() = %q, want open app for self-update", got)
	}
	runner := &captureUpdateRunner{}
	err, rolledBack := executeUpdate(context.Background(), result, runner, nil, nil)
	if !errors.Is(err, checker.ErrOpenedExternally) || rolledBack {
		t.Fatalf("executeUpdate() = %v, rolled back %v; want handoff", err, rolledBack)
	}
	if runner.name != "open" || strings.Join(runner.args, " ") != "-a "+bundle {
		t.Fatalf("command = %s %v, want open -a %s", runner.name, runner.args, bundle)
	}
}

func TestExecuteUpdate_GitHubWithoutAssetOrUpdaterStillFails(t *testing.T) {
	result := &checker.UpdateResult{
		App:    &app.App{Name: "Tool", Path: filepath.Join(t.TempDir(), "Tool.app")},
		Source: "github", LatestVersion: "2.0.0", HasUpdate: true,
	}
	runner := &captureUpdateRunner{}
	err, _ := executeUpdate(context.Background(), result, runner, nil, nil)
	if err == nil || errors.Is(err, checker.ErrOpenedExternally) || runner.name != "" {
		t.Fatalf("executeUpdate() = %v, ran %q; want no-download error", err, runner.name)
	}
}

func TestExecuteUpdate_GitHubHandoffReportsLaunchFailure(t *testing.T) {
	bundle := filepath.Join(t.TempDir(), "App.app")
	if err := os.MkdirAll(filepath.Join(bundle, "Contents", "Frameworks", "Squirrel.framework"), 0o755); err != nil {
		t.Fatal(err)
	}
	result := &checker.UpdateResult{App: &app.App{Name: "App", Path: bundle}, Source: "github", LatestVersion: "2.0.0", HasUpdate: true}
	err, _ := executeUpdate(context.Background(), result, &checker.MockCmdRunner{Err: errors.New("launch failed")}, nil, nil)
	if err == nil || errors.Is(err, checker.ErrOpenedExternally) {
		t.Fatalf("executeUpdate() = %v, want launch error", err)
	}
}

func TestAutoUpdateSkipsGitHubWithoutDownload(t *testing.T) {
	cfg := &config.Config{}
	for _, source := range []string{"github", "sparkle"} {
		r := &checker.UpdateResult{App: &app.App{BundleID: "com.example.app"}, Source: source, LatestVersion: "2.0.0", HasUpdate: true}
		if got := autoUpdateSkipReason(r, cfg); got != "no installable download" {
			t.Errorf("%s without download: skip reason = %q", source, got)
		}
		r.DownloadURL = "https://example.com/app.dmg"
		if got := autoUpdateSkipReason(r, cfg); got != "" {
			t.Errorf("%s with download: skip reason = %q", source, got)
		}
	}
}

func writeFakeAppPlist(t *testing.T, bundlePath, bundleID, ver string) {
	t.Helper()
	contents := filepath.Join(bundlePath, "Contents")
	if err := os.MkdirAll(contents, 0o755); err != nil {
		t.Fatal(err)
	}
	plist := fmt.Sprintf(`<?xml version="1.0"?><plist version="1.0"><dict><key>CFBundleIdentifier</key><string>%s</string><key>CFBundleShortVersionString</key><string>%s</string></dict></plist>`, bundleID, ver)
	if err := os.WriteFile(filepath.Join(contents, "Info.plist"), []byte(plist), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestExecuteUpdate_MASQuietAppStoreHandoff(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	t.Run("mas upgrade fails hands off quietly", func(t *testing.T) {
		bundle := filepath.Join(t.TempDir(), "Canva.app")
		writeFakeAppPlist(t, bundle, "com.canva.canvaeditor", "1.128.0")
		runner := &yoloRunner{MultiMockCmdRunner: checker.MultiMockCmdRunner{Responses: map[string]checker.MockResponse{
			"mas upgrade 897446215": {Err: errors.New("exit status 37")},
		}}}
		res := &checker.UpdateResult{
			App:            &app.App{Name: "Canva", BundleID: "com.canva.canvaeditor", Path: bundle, MASID: "897446215", Source: app.SourceMAS},
			Source:         "mas",
			CurrentVersion: "1.128.0",
			LatestVersion:  "1.129.1",
			HasUpdate:      true,
		}
		err, rolledBack := executeUpdate(context.Background(), res, runner, nil, nil)
		if !errors.Is(err, checker.ErrOpenedExternally) || rolledBack {
			t.Fatalf("executeUpdate() = %v, rolledBack=%v; want ErrOpenedExternally", err, rolledBack)
		}
		wantCalls := []string{"mas upgrade 897446215", "open macappstore://showUpdatesPage"}
		if !slices.Equal(runner.calls, wantCalls) {
			t.Fatalf("calls = %v, want %v", runner.calls, wantCalls)
		}
	})

	t.Run("mas upgrade exits zero without advancing version hands off quietly", func(t *testing.T) {
		bundle := filepath.Join(t.TempDir(), "Canva.app")
		writeFakeAppPlist(t, bundle, "com.canva.canvaeditor", "1.128.0")
		runner := &yoloRunner{MultiMockCmdRunner: checker.MultiMockCmdRunner{Responses: map[string]checker.MockResponse{
			"mas upgrade 897446215": {Output: []byte("")},
		}}}
		res := &checker.UpdateResult{
			App:            &app.App{Name: "Canva", BundleID: "com.canva.canvaeditor", Path: bundle, MASID: "897446215", Source: app.SourceMAS},
			Source:         "mas",
			CurrentVersion: "1.128.0",
			LatestVersion:  "1.129.1",
			HasUpdate:      true,
		}
		err, rolledBack := executeUpdate(context.Background(), res, runner, nil, nil)
		if !errors.Is(err, checker.ErrOpenedExternally) || rolledBack {
			t.Fatalf("executeUpdate() = %v, rolledBack=%v; want ErrOpenedExternally", err, rolledBack)
		}
		wantCalls := []string{"mas upgrade 897446215", "open macappstore://showUpdatesPage"}
		if !slices.Equal(runner.calls, wantCalls) {
			t.Fatalf("calls = %v, want %v", runner.calls, wantCalls)
		}
	})

	t.Run("interactive UpdateAppStoreApp failure hands off quietly", func(t *testing.T) {
		bundle := filepath.Join(t.TempDir(), "Canva.app")
		writeFakeAppPlist(t, bundle, "com.canva.canvaeditor", "1.128.0")
		runner := &yoloRunner{MultiMockCmdRunner: checker.MultiMockCmdRunner{Responses: map[string]checker.MockResponse{
			"/usr/bin/mdls -raw -name kMDItemAppStoreAdamID " + bundle: {Err: errors.New("mdls failed")},
		}}}
		inst := installer.New(runner, nil)
		inst.AllowAuthorizationPrompt = true
		res := &checker.UpdateResult{
			App:            &app.App{Name: "Canva", BundleID: "com.canva.canvaeditor", Path: bundle, MASID: "897446215", Source: app.SourceMAS},
			Source:         "mas",
			CurrentVersion: "1.128.0",
			LatestVersion:  "1.129.1",
			HasUpdate:      true,
		}
		err, rolledBack := executeUpdate(context.Background(), res, runner, nil, inst)
		if !errors.Is(err, checker.ErrOpenedExternally) || rolledBack {
			t.Fatalf("executeUpdate() = %v, rolledBack=%v; want ErrOpenedExternally", err, rolledBack)
		}
		if !slices.Contains(runner.calls, "open macappstore://showUpdatesPage") {
			t.Fatalf("expected App Store handoff, calls = %v", runner.calls)
		}
	})

	t.Run("mas upgrade cancelled context does not open App Store", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		runner := &yoloRunner{MultiMockCmdRunner: checker.MultiMockCmdRunner{Responses: map[string]checker.MockResponse{
			"mas upgrade 897446215": {Err: context.Canceled},
		}}}
		res := &checker.UpdateResult{
			App:            &app.App{Name: "Canva", BundleID: "com.canva.canvaeditor", MASID: "897446215", Source: app.SourceMAS},
			Source:         "mas",
			CurrentVersion: "1.128.0",
			LatestVersion:  "1.129.1",
			HasUpdate:      true,
		}
		err, _ := executeUpdate(ctx, res, runner, nil, nil)
		if err == nil || errors.Is(err, checker.ErrOpenedExternally) {
			t.Fatalf("executeUpdate() = %v, want cancellation error", err)
		}
		if slices.Contains(runner.calls, "open macappstore://showUpdatesPage") {
			t.Fatalf("cancelled update should not open App Store: %v", runner.calls)
		}
	})

	t.Run("App Store launch failure returns error instead of ErrOpenedExternally", func(t *testing.T) {
		bundle := filepath.Join(t.TempDir(), "Canva.app")
		writeFakeAppPlist(t, bundle, "com.canva.canvaeditor", "1.128.0")
		launchErr := errors.New("open failed")
		runner := &yoloRunner{MultiMockCmdRunner: checker.MultiMockCmdRunner{Responses: map[string]checker.MockResponse{
			"mas upgrade 897446215":               {Output: []byte("")},
			"open macappstore://showUpdatesPage":  {Err: launchErr},
		}}}
		res := &checker.UpdateResult{
			App:            &app.App{Name: "Canva", BundleID: "com.canva.canvaeditor", Path: bundle, MASID: "897446215", Source: app.SourceMAS},
			Source:         "mas",
			CurrentVersion: "1.128.0",
			LatestVersion:  "1.129.1",
			HasUpdate:      true,
		}
		err, _ := executeUpdate(context.Background(), res, runner, nil, nil)
		if !errors.Is(err, launchErr) || errors.Is(err, checker.ErrOpenedExternally) {
			t.Fatalf("executeUpdate() = %v, want wrapped launch error", err)
		}
	})
}
