package main

import (
	"context"
	"testing"

	"github.com/lu-zhengda/updater/internal/app"
	"github.com/lu-zhengda/updater/internal/backup"
	"github.com/lu-zhengda/updater/internal/checker"
	"github.com/lu-zhengda/updater/internal/config"
	"github.com/lu-zhengda/updater/internal/installer"
)

func TestBackgroundBatchRevalidatesPackages(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfg := &config.Config{YOLOMode: true}
	if err := cfg.Save(config.DefaultPath()); err != nil {
		t.Fatal(err)
	}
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
