package tui

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/lu-zhengda/updater/internal/app"
	"github.com/lu-zhengda/updater/internal/checker"
	"github.com/lu-zhengda/updater/internal/config"
)

func TestRenderRowKeepsMetadataOnOneLine(t *testing.T) {
	a := &app.App{
		Name:    "scoped\npackage",
		Version: "1.0.0\rinstalled",
		Source:  app.SourceNpm,
	}
	m := Model{
		width: 120,
		rows: []row{{
			app:     a,
			checked: true,
			result: &checker.UpdateResult{
				App:           a,
				Source:        "npm",
				LatestVersion: "[\n  \"2.0.0\"\n]",
				HasUpdate:     true,
			},
		}},
		updating: make(map[int]bool),
		ignored:  make(map[int]bool),
		pinned:   make(map[int]bool),
	}

	got := m.renderRow(0, false, false)
	if strings.ContainsAny(got, "\r\n") {
		t.Fatalf("renderRow() produced multiple terminal lines: %q", got)
	}
}

func TestRenderUnverifiedCheck(t *testing.T) {
	a := &app.App{Name: "Pages", Version: "1", Source: app.SourceMAS}
	m := Model{width: 120, rows: []row{{app: a, checked: true, result: &checker.UpdateResult{App: a, Source: "mas", Unverified: true}}}}
	m.height = 30
	m.rebuildVisible()
	if len(m.visible) != 1 || strings.Contains(m.View(), "All apps are up to date") {
		t.Fatal("the default view hid a failed check")
	}
	if got := m.renderRow(0, false, false); !strings.Contains(got, "unverified") {
		t.Fatalf("row: %s", got)
	}
}

func TestStaleTUIMutationsKeepOtherSettings(t *testing.T) {
	for _, update := range []func(*Model){(*Model).saveLastChecked, (*Model).saveScheduleOffered, (*Model).togglePin, (*Model).toggleIgnore} {
		path := filepath.Join(t.TempDir(), "prefs.yaml")
		cfg := &config.Config{ScheduleInterval: 12}
		if err := cfg.Save(path); err != nil {
			t.Fatal(err)
		}
		m := Model{cfg: &config.Config{}, cfgPath: path, visible: []int{0}, rows: []row{{app: &app.App{BundleID: "fixture"}}}, ignored: map[int]bool{}, ignoredIDs: map[string]bool{}, pinned: map[int]bool{}, pinnedIDs: map[string]bool{}}
		update(&m)
		got, err := config.Load(path)
		if err != nil || got.ScheduleInterval != 12 {
			t.Errorf("concurrent preferences lost, err=%v", err)
		}
	}
}
