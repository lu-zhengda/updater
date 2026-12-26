package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/lu-zhengda/updater/internal/app"
	"github.com/lu-zhengda/updater/internal/checker"
	"github.com/lu-zhengda/updater/internal/config"
)

type panelController interface {
	publish(panelSnapshot)
	start() error
	stop()
	show()
}

type nopPanel struct{}

func (nopPanel) publish(panelSnapshot) {}

func (nopPanel) start() error { return nil }

func (nopPanel) stop() {}

func (nopPanel) show() {}

var panelUI panelController = nopPanel{}

type panelAction struct {
	kind string
	arg  string
}

var panelActions = make(chan panelAction, 64)

func enqueuePanelAction(kind, arg string) {
	action := panelAction{kind: kind, arg: arg}
	if kind == "quit" {
		go func() { panelActions <- action }()
		return
	}
	select {
	case panelActions <- action:
	default:
	}
}

func showMenuPanel() {
	panelUI.show()
}

type panelFailure struct {
	Name   string `json:"name"`
	Source string `json:"source"`
	Reason string `json:"reason"`
}

type panelSnapshot struct {
	Failures            []panelFailure `json:"failures,omitempty"`
	Phase               string         `json:"phase"`
	Checked             int            `json:"checked"`
	Total               int            `json:"total"`
	MinutesLeft         *int           `json:"minutesLeft,omitempty"`
	UpdateAutomatically bool           `json:"updateAutomatically"`
	CheckHours          int            `json:"checkHours"`
	OpenAtLogin         bool           `json:"openAtLogin"`
	Rows                []panelRow     `json:"rows"`
	CheckFailed         bool           `json:"checkFailed,omitempty"`
	UncheckedApps       int            `json:"uncheckedApps,omitempty"`
	LastChecked         int64          `json:"lastChecked,omitempty"`
}

type panelRow struct {
	RecheckFailed bool     `json:"recheckFailed,omitempty"`
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Current       string   `json:"current,omitempty"`
	Latest        string   `json:"latest,omitempty"`
	Native        bool     `json:"native,omitempty"`
	Pinned        bool     `json:"pinned,omitempty"`
	Ignored       bool     `json:"ignored,omitempty"`
	IconPath      string   `json:"iconPath,omitempty"`
	Outcome       string   `json:"outcome"`
	Progress      *float64 `json:"progress,omitempty"`
}

type panelVisual struct {
	recheckFailed bool
	outcome       string
	progress      *float64
}

type panelBuild struct {
	cfg         *config.Config
	discovered  []*app.App
	results     []*checker.UpdateResult
	phase       string
	checked     int
	openAtLogin bool
	visuals     map[string]panelVisual
	minutesLeft *int
	unchecked   map[itemKey]panelFailure
	failed      map[string]bool
	lastChecked time.Time
}

func panelRowID(item *app.App) string {
	if item == nil {
		return ""
	}
	if item.BundleID != "" {
		return item.BundleID
	}
	return item.Name
}

func buildPanelSnapshot(in panelBuild) panelSnapshot {
	byItem := resultsByItem(in.results)
	var failures []panelFailure
	unchecked, uncounted := 0, maps.Clone(in.failed)
	rows := make([]panelRow, 0, len(in.discovered))
	total := 0
	for _, item := range in.discovered {
		if item == nil {
			continue
		}
		id := panelRowID(item)
		if id == "" {
			continue
		}
		ignored := in.cfg != nil && in.cfg.IsIgnored(id)
		if !ignored {
			total++
			if failure, ok := in.unchecked[keyOf(item)]; ok {
				failures = append(failures, failure)
				unchecked++
				delete(uncounted, inventorySource(item))
			}
		}
		var visual *panelVisual
		if in.visuals != nil {
			if found, ok := in.visuals[id]; ok {
				visual = &found
			}
		}
		rows = append(rows, classifyPanelRow(item, byItem[keyOf(item)], in.cfg, visual))
	}
	checkFailed := unchecked > 0 || len(uncounted) > 0
	if len(uncounted) > 0 {
		unchecked = 0
		for _, source := range slices.Sorted(maps.Keys(uncounted)) {
			if source == appScan {
				source = "Applications"
			}
			failures = append(failures, panelFailure{Name: source, Reason: "Inventory unavailable"})
		}
	}
	phase := in.phase
	if phase == "" {
		phase = derivePanelPhase(rows, checkFailed)
	}
	hours := 24
	auto := false
	if in.cfg != nil {
		hours = in.cfg.ScheduleIntervalOrDefault()
		auto = in.cfg.YOLOMode
	}
	snap := panelSnapshot{
		Phase:               phase,
		Checked:             in.checked,
		Total:               total,
		MinutesLeft:         in.minutesLeft,
		UpdateAutomatically: auto,
		CheckHours:          hours,
		OpenAtLogin:         in.openAtLogin,
		Rows:                rows,
		CheckFailed:         checkFailed,
		UncheckedApps:       unchecked,
		Failures:            failures,
	}
	if !in.lastChecked.IsZero() {
		snap.LastChecked = in.lastChecked.Unix()
	}
	return snap
}

func classifyPanelRow(item *app.App, result *checker.UpdateResult, cfg *config.Config, visual *panelVisual) panelRow {
	id := panelRowID(item)
	row := panelRow{
		ID:       id,
		Name:     item.Name,
		Current:  item.Version,
		IconPath: item.Path,
		Outcome:  "current",
	}
	if cfg != nil {
		row.Pinned = cfg.IsPinned(id)
		row.Ignored = cfg.IsIgnored(id)
	}
	if result != nil {
		if result.CurrentVersion != "" {
			row.Current = result.CurrentVersion
		}
		if result.Error == nil && result.HasUpdate && !row.Pinned && !row.Ignored {
			row.Outcome = "pending"
			row.RecheckFailed = visual != nil && visual.recheckFailed
			row.Latest = result.LatestVersion
			row.Native = result.NativeUpgrade
		}
	}
	if row.Ignored {
		row.Outcome = "current"
		row.Latest = ""
		row.Native = false
		row.Progress = nil
		return row
	}
	if visual != nil && visual.outcome != "" {
		row.Outcome = visual.outcome
		row.Progress = visual.progress
		if visual.outcome == "current" {
			row.Latest = ""
			row.Native = false
		}
	}
	return row
}

func derivePanelPhase(rows []panelRow, checkFailed bool) string {
	pending := false
	for _, row := range rows {
		switch row.Outcome {
		case "active", "queued", "done":
			return "updating"
		case "pending":
			pending = true
		}
	}
	if pending {
		return "updates"
	}
	if checkFailed {
		return "checkFailed"
	}
	return "upToDate"
}

func marshalPanel(snap panelSnapshot) ([]byte, error) {
	data, err := json.Marshal(snap)
	if err != nil {
		return nil, fmt.Errorf("panel snapshot: %w", err)
	}
	return data, nil
}

func panelHours(arg string) int {
	switch arg {
	case "1":
		return 1
	case "6":
		return 6
	case "24":
		return 24
	default:
		return 0
	}
}
