package main

import (
	"errors"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/lu-zhengda/updater/internal/app"
	"github.com/lu-zhengda/updater/internal/checker"
	"github.com/lu-zhengda/updater/internal/config"
)

func TestDeferredCheckCycle(t *testing.T) {
	a := &app.App{BundleID: "org.example.widget", Name: "Widget", Version: "1.0", Path: filepath.Join(t.TempDir(), "Widget.app")}
	writeFakeAppPlist(t, a.Path, a.BundleID, a.Version)
	known := &checker.UpdateResult{App: a, HasUpdate: true, Source: "github", LatestVersion: "2.0", DownloadURL: "https://example.org/Widget.dmg"}
	original := &config.Config{YOLOMode: true}
	d := &deferredUpdate{cfg: original, pid: 123}
	prev := deferredUpdates{known: d}
	for _, answer := range []string{"missing", "error", "unverified", "current", "newer"} {
		for _, policy := range []string{"allowed", "off", "manual", "notify-only", "pin", "ignore", "new source"} {
			cfg := &config.Config{YOLOMode: policy != "off"}
			switch policy {
			case "manual", "notify-only":
				cfg.SetPolicy(a.BundleID, policy)
			case "pin":
				cfg.Pin(a.BundleID)
			case "ignore":
				cfg.Ignore(a.BundleID)
			case "new source":
				cfg.GitHubMappings = map[string]string{a.BundleID: "other/repo"}
			}
			l := &listing{items: []*app.App{a}, unlisted: map[itemKey]bool{keyOf(a): answer == "missing"}}
			m := &menubarApp{cfg: cfg, results: []*checker.UpdateResult{known}}
			result := *known
			result.HasUpdate = answer == "newer"
			result.LatestVersion = "3.0"
			result.Unverified = answer == "unverified"
			if answer == "error" {
				result.Error = errors.New("offline")
			}
			fresh := []*checker.UpdateResult{&result}
			if answer == "missing" {
				fresh = nil
			}
			waiting := make(deferredUpdates)
			if answer == "newer" && policy == "allowed" {
				waiting[&result] = d
			}
			kept := preservedDeferredAfterRefresh(prev, waiting, fresh, cfg)
			m.settle(fullCheck, l, fresh, original, false)
			snap := menubarSnapshot(m)
			unknown := answer != "newer" && answer != "current"
			if (kept[known] == d) != (unknown && policy == "allowed") || len(kept)+len(waiting) > 1 || snap.CheckFailed != (unknown && policy != "ignore") || unknown && (len(m.results) != 1 || m.results[0] != known) {
				t.Fatalf("%s/%s: kept=%d queued=%d snapshot=%+v", policy, answer, len(kept), len(waiting), snap)
			}
		}
	}
}

func TestCaskGuardProperty(t *testing.T) {
	for i := 1; i <= 6; i++ {
		for j := 1; j <= 6; j++ {
			for k := 1; k <= 6; k++ {
				if caskVersionAllowed(fmt.Sprintf("1.%d.0", i), fmt.Sprintf("v1.%d.0", j), fmt.Sprintf("1.%d.0-2-gabcdef", k)) != (i >= j && i >= k) {
					t.Fatalf("cask %d target %d installed %d", i, j, k)
				}
			}
		}
	}
}

func TestPackageSelectorsAreUnambiguous(t *testing.T) {
	for _, prefix := range []string{"npm.global.", "uv.tool.", "pipx.venv.", "pnpm.global.", "cargo.crate.", "homebrew.formula.", app.BrewCaskIDPrefix} {
		tool := &app.App{Name: "Sample Tool", BundleID: prefix + "sample"}
		desktop := &app.App{Name: tool.Name, BundleID: "org.example.sample"}
		for _, apps := range [][]*app.App{{tool, desktop}, {desktop, tool}} {
			if got, err := resolveAppSelection(apps, joinAppNameArgs([]string{"sample", "tool"})); err == nil || got != nil {
				t.Fatal("ambiguous display name selected")
			}
			cfg := &config.Config{}
			cfg.Pin(tool.BundleID)
			if !cfg.IsPinned(tool.BundleID) || cfg.IsPinned(desktop.BundleID) {
				t.Fatal("pin crossed sources")
			}
		}
	}
}
