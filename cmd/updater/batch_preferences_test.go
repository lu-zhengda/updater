package main

import (
	"context"
	"slices"
	"testing"

	"github.com/lu-zhengda/updater/internal/app"
	"github.com/lu-zhengda/updater/internal/backup"
	"github.com/lu-zhengda/updater/internal/checker"
	"github.com/lu-zhengda/updater/internal/config"
	"github.com/lu-zhengda/updater/internal/installer"
)

func TestRunUpdateAutoRevalidatesPackages(t *testing.T) {
	for _, pinAt := range []string{"never", "discovery", "first install"} {
		t.Run(pinAt, func(t *testing.T) {
			cmd, _, runner, apps := setupSelectorUpdate(t, &config.Config{})
			flagAll = true
			widget := &app.App{Name: "widget", BundleID: "npm.global.widget", NpmPackage: "widget", Source: app.SourceNpm, Version: "1.0.0"}
			runner.Responses["npm outdated -g --json"] = checker.MockResponse{Output: []byte(`{"widget":{"latest":"1.1.0"}}`)}
			pin := func() {
				if _, err := config.Update(config.DefaultPath(), func(c *config.Config) { c.Pin(widget.BundleID) }); err != nil {
					t.Fatal(err)
				}
			}
			discoverAll = func(context.Context, *config.Config, checker.CmdRunner) ([]*app.App, error) {
				if pinAt == "discovery" {
					pin()
				}
				return []*app.App{apps[0], widget}, nil
			}
			var installed []string
			useExecuteUpdateFn(t, func(_ context.Context, r *checker.UpdateResult, _ checker.CmdRunner, _ *backup.Manager, _ *installer.Installer) (error, bool) {
				installed = append(installed, r.App.BundleID)
				if r.App == apps[0] && pinAt == "first install" {
					pin()
				}
				return nil, false
			})
			if err := runUpdate(cmd, nil); err != nil {
				t.Fatal(err)
			}
			want := []string{apps[0].BundleID}
			if pinAt == "never" {
				want = append(want, widget.BundleID)
			}
			if !slices.Equal(installed, want) {
				t.Fatalf("installed %v, want %v", installed, want)
			}
		})
	}
}

func TestBackgroundBatchRevalidatesSelfUpdate(t *testing.T) {
	cfg := savedYOLOConfig(t)
	useNotifier(t, &recordingNotifier{})
	useRunner(t, &breakingRunner{during: func() {
		if _, err := config.Update(config.DefaultPath(), func(c *config.Config) { c.Pin(app.UpdaterBundleID) }); err != nil {
			t.Fatal(err)
		}
	}})
	oldStart := startSelfUpgrade
	t.Cleanup(func() { startSelfUpgrade = oldStart })
	startSelfUpgrade = func(context.Context, string) error {
		t.Error("started the self-update helper after Updater was pinned")
		return nil
	}
	first := &checker.UpdateResult{App: &app.App{Name: "node", BundleID: "formula.node", FormulaName: "node"}, Source: "formula", HasUpdate: true}
	self := &checker.UpdateResult{App: &app.App{Name: "Updater", BundleID: app.UpdaterBundleID, Path: "/Applications/Updater.app"}, Source: "github", HasUpdate: true}
	updated, failed := autoUpdateAfterNotify(t.Context(), cfg, []*checker.UpdateResult{first, self})
	if !slices.Equal(updated, []string{"node"}) || len(failed) != 0 || !self.HasUpdate {
		t.Fatalf("installed %v, failed %v, self pending %t", updated, failed, self.HasUpdate)
	}
}

func TestBackgroundBatchRevalidatesPackages(t *testing.T) {
	cfg := savedYOLOConfig(t)
	useNotifier(t, &recordingNotifier{})
	var results []*checker.UpdateResult
	for _, name := range []string{"first", "pinned", "unverified", "last"} {
		a := &app.App{Name: name, Source: app.SourceNpm, NpmPackage: name, BundleID: "npm.global." + name}
		results = append(results, &checker.UpdateResult{App: a, Source: "npm", HasUpdate: true, CurrentVersion: "1.0", LatestVersion: "1.1", Unverified: name == "unverified"})
	}
	useExecuteUpdateFn(t, func(_ context.Context, r *checker.UpdateResult, _ checker.CmdRunner, _ *backup.Manager, _ *installer.Installer) (error, bool) {
		if r.App.Name == "first" {
			if _, err := config.Update(config.DefaultPath(), func(c *config.Config) { c.Pin("npm.global.pinned") }); err != nil {
				t.Fatal(err)
			}
		}
		return nil, false
	})
	updated, failed := backgroundBatch{checkedWith: cfg}.apply(t.Context(), cfg, results)
	if len(failed) != 0 || len(updated) != 2 || updated[0] != "first" || updated[1] != "last" {
		t.Fatalf("installed %v, failed %v", updated, failed)
	}
}
