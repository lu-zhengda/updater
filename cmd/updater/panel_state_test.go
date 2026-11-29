package main

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/lu-zhengda/updater/internal/app"
	"github.com/lu-zhengda/updater/internal/checker"
	"github.com/lu-zhengda/updater/internal/config"
)

func TestPanelSnapshotUpdateAutomaticallyDefaultsOff(t *testing.T) {
	snap := buildPanelSnapshot(panelBuild{})
	if snap.UpdateAutomatically {
		t.Fatal("Update Automatically defaults on")
	}
	if snap.CheckHours != 24 {
		t.Fatalf("check hours = %d, want 24", snap.CheckHours)
	}
	if snap.Phase != "upToDate" {
		t.Fatalf("phase = %s", snap.Phase)
	}
	if snap.MinutesLeft != nil {
		t.Fatal("invented a minutes-left estimate")
	}
	data, err := marshalPanel(snap)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "minutesLeft") {
		t.Fatalf("minutes encoded: %s", data)
	}
}

func TestPanelSnapshotQuietCheckFailure(t *testing.T) {
	item := &app.App{Name: "Sketch", BundleID: "com.sketch", Version: "1.0", Path: "/Applications/Sketch.app"}
	result := &checker.UpdateResult{
		App:            item,
		CurrentVersion: "1.0",
		LatestVersion:  "2.0",
		HasUpdate:      true,
		Error:          errors.New("check failed"),
	}
	snap := buildPanelSnapshot(panelBuild{
		cfg:        &config.Config{},
		discovered: []*app.App{item},
		results:    []*checker.UpdateResult{result},
	})
	if len(snap.Rows) != 1 {
		t.Fatalf("rows = %d", len(snap.Rows))
	}
	row := snap.Rows[0]
	if row.Outcome != "current" || row.Latest != "" || row.IconPath != item.Path {
		t.Fatalf("check failure is visible: %+v", row)
	}
	if snap.Phase != "upToDate" {
		t.Fatalf("phase = %s", snap.Phase)
	}
	data, err := marshalPanel(snap)
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"error", "failed", "backup", "confirmation"} {
		if _, ok := raw[key]; ok {
			t.Fatalf("snapshot has %s", key)
		}
	}
}

func TestPanelSnapshotPinnedAndIgnoredLeaveUpdates(t *testing.T) {
	pinned := &app.App{Name: "Raycast", BundleID: "com.raycast", Version: "1.0"}
	ignored := &app.App{Name: "Slack", BundleID: "com.slack", Version: "4.0"}
	waiting := &app.App{Name: "Zoom", BundleID: "us.zoom", Version: "1.0"}
	native := &app.App{Name: "Notion", BundleID: "notion.id", Version: "1.0"}
	cfg := &config.Config{}
	cfg.Pin(pinned.BundleID)
	cfg.Ignore(ignored.BundleID)
	results := []*checker.UpdateResult{
		{App: pinned, CurrentVersion: "1.0", LatestVersion: "2.0", HasUpdate: true},
		{App: ignored, CurrentVersion: "4.0", LatestVersion: "5.0", HasUpdate: true},
		{App: waiting, CurrentVersion: "1.0", LatestVersion: "1.1", HasUpdate: true},
		{App: native, CurrentVersion: "1.0", HasUpdate: true, NativeUpgrade: true},
	}
	snap := buildPanelSnapshot(panelBuild{
		cfg:        cfg,
		discovered: []*app.App{pinned, ignored, waiting, native},
		results:    results,
	})
	byID := map[string]panelRow{}
	for _, row := range snap.Rows {
		byID[row.ID] = row
	}
	if byID[pinned.BundleID].Outcome != "current" || !byID[pinned.BundleID].Pinned || byID[pinned.BundleID].Latest != "" {
		t.Fatalf("pinned row stayed in Updates: %+v", byID[pinned.BundleID])
	}
	if byID[ignored.BundleID].Outcome != "current" || !byID[ignored.BundleID].Ignored {
		t.Fatalf("ignored row: %+v", byID[ignored.BundleID])
	}
	if byID[waiting.BundleID].Outcome != "pending" || byID[waiting.BundleID].Latest != "1.1" {
		t.Fatalf("update row: %+v", byID[waiting.BundleID])
	}
	if byID[native.BundleID].Outcome != "pending" || !byID[native.BundleID].Native {
		t.Fatalf("native row: %+v", byID[native.BundleID])
	}
	if snap.Phase != "updates" || snap.Total != 3 {
		t.Fatalf("phase %s total %d", snap.Phase, snap.Total)
	}
}

func TestPanelSnapshotVisualKeepsAFailedUpdatePending(t *testing.T) {
	item := &app.App{Name: "Zoom", BundleID: "us.zoom", Version: "1.0"}
	snap := buildPanelSnapshot(panelBuild{
		cfg:        &config.Config{},
		discovered: []*app.App{item},
		results: []*checker.UpdateResult{{
			App: item, CurrentVersion: "1.0", LatestVersion: "1.1", HasUpdate: true,
		}},
		visuals: map[string]panelVisual{"us.zoom": {outcome: "pending"}},
		phase:   "updating",
	})
	if snap.Rows[0].Outcome != "pending" || snap.Rows[0].Latest != "1.1" {
		t.Fatalf("failed update left the list: %+v", snap.Rows[0])
	}
	if snap.Phase != "updating" {
		t.Fatalf("phase = %s", snap.Phase)
	}
}

func TestMenuBarSourceDropsTheListWindow(t *testing.T) {
	data, err := os.ReadFile("menubar_app.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, banned := range []string{"systray", "Open Updater", "Back Up", "check failed", "webview"} {
		if strings.Contains(text, banned) {
			t.Fatalf("menubar_app.go contains %q", banned)
		}
	}
	for _, name := range []string{"window.go", "window_html.go", "window_activate.go"} {
		if _, err := os.Stat(name); !os.IsNotExist(err) {
			t.Fatalf("%s still exists", name)
		}
	}
}
