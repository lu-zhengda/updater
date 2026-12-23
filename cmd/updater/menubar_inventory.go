package main

import (
	"errors"

	"github.com/lu-zhengda/updater/internal/app"
	"github.com/lu-zhengda/updater/internal/checker"
	"github.com/lu-zhengda/updater/internal/config"
	"github.com/lu-zhengda/updater/internal/updater"
)

type brewInventoryFailure struct {
	formulae, casks, appCasks bool
	appCasksIncomplete        bool
	err                       error
}

func (b *brewInventoryFailure) warn(source string, err error) {
	warnDiscovery(source, err)
	switch source {
	case updater.BrewFormulaeInventory:
		b.formulae = true
	case updater.BrewCLICaskInventory:
		b.casks = true
	case updater.BrewAppCaskInventory:
		b.appCasks = true
		if errors.Is(err, checker.ErrCaskroomIncomplete) {
			b.appCasksIncomplete = true
		}
	default:
		return
	}
	b.err = err
}

type brewInventorySummary struct {
	discovered     []*app.App
	missing        []*app.App
	extraUnchecked int
	knownCount     bool
}

func (b brewInventoryFailure) reconcile(previous, discovered []*app.App, results []*checker.UpdateResult, cfg *config.Config) brewInventorySummary {
	nextDiscovered := make([]*app.App, len(discovered))
	copy(nextDiscovered, discovered)
	discoveredIdx := make(map[string]int, len(nextDiscovered))
	seen := make(map[string]bool, len(nextDiscovered))
	for i, item := range nextDiscovered {
		id := panelRowID(item)
		seen[id] = true
		discoveredIdx[id] = i
	}
	checked := make(map[string]bool, len(results))
	for _, r := range results {
		if r != nil && r.App != nil {
			checked[panelRowID(r.App)] = true
		}
	}

	emptyScan := len(discovered) == 0
	var missing []*app.App
	var formulaeMissing, casksMissing, appCasksCounted, appCasksSkipped int
	for _, item := range previous {
		if !stillInstalled(item) {
			continue
		}
		id := panelRowID(item)
		ignored := cfg != nil && cfg.IsIgnored(id)
		if idx, ok := discoveredIdx[id]; ok {
			if b.appCasks && item.InstalledViaBrew && !item.IsBrewCLICask() {
				cur := nextDiscovered[idx]
				if sameAppFields(item, cur) && !cur.InstalledViaBrew {
					copied := *cur
					copied.InstalledViaBrew = true
					if copied.CaskName == "" {
						copied.CaskName = item.CaskName
					}
					if copied.Source == app.SourceUnknown {
						copied.Source = item.Source
					}
					nextDiscovered[idx] = &copied
				}
				if !ignored && !checked[id] {
					appCasksSkipped++
					appCasksCounted++
				}
			}
			continue
		}
		if seen[id] || ignored {
			continue
		}
		matchFormula := b.formulae && item.FormulaName != ""
		matchCLICask := b.casks && item.IsBrewCLICask()
		if emptyScan || matchFormula || matchCLICask {
			missing = append(missing, item)
			seen[id] = true
			if matchFormula {
				formulaeMissing++
			}
			if matchCLICask {
				casksMissing++
			}
			if b.appCasks && item.InstalledViaBrew && !item.IsBrewCLICask() {
				appCasksCounted++
			}
		}
	}

	knownCount := true
	if b.formulae && formulaeMissing == 0 {
		knownCount = false
	}
	if b.casks && casksMissing == 0 {
		knownCount = false
	}
	if b.appCasks && (b.appCasksIncomplete || appCasksCounted == 0) {
		knownCount = false
	}
	return brewInventorySummary{
		discovered:     nextDiscovered,
		missing:        missing,
		extraUnchecked: len(missing) + appCasksSkipped,
		knownCount:     knownCount,
	}
}

func retainKnownUpdates(previous, results []*checker.UpdateResult, inventory []*app.App) []*checker.UpdateResult {
	known := make(map[string]*checker.UpdateResult)
	for _, old := range previous {
		if old != nil && old.App != nil && old.Error == nil && old.HasUpdate {
			known[panelRowID(old.App)] = old
		}
	}
	for i, result := range results {
		id := panelRowID(result.App)
		if old := known[id]; result.Error != nil && sameInstallation(old, result.App) {
			results[i] = old
		}
		delete(known, id)
	}
	for _, item := range inventory {
		id := panelRowID(item)
		if old := known[id]; sameInstallation(old, item) {
			results = append(results, old)
			delete(known, id)
		}
	}
	return results
}

func pruneStaleDesktopState(discovered []*app.App, results []*checker.UpdateResult, cfg *config.Config) ([]*app.App, []*checker.UpdateResult, int) {
	keptDiscovered := make([]*app.App, 0, len(discovered))
	appCount := 0
	for _, item := range discovered {
		if item == nil {
			continue
		}
		next := item
		if !stillInstalled(item) {
			cur, err := item.InstalledVersion()
			if err != nil {
				continue
			}
			copied := *item
			copied.Version = cur
			copied.Build = ""
			next = &copied
		}
		keptDiscovered = append(keptDiscovered, next)
		if cfg == nil || !cfg.IsIgnored(panelRowID(next)) {
			appCount++
		}
	}

	keptResults := make([]*checker.UpdateResult, 0, len(results))
	for _, result := range results {
		if result == nil || result.App == nil || !stillInstalled(result.App) {
			continue
		}
		keptResults = append(keptResults, result)
	}
	return keptDiscovered, keptResults, appCount
}

func sameInstallation(old *checker.UpdateResult, item *app.App) bool {
	return old != nil && sameAppFields(old.App, item) && stillInstalled(item)
}

func sameAppFields(a, b *app.App) bool {
	return a != nil && b != nil && a.Version == b.Version && a.Build == b.Build && a.Path == b.Path
}

func stillInstalled(item *app.App) bool {
	return item != nil && (item.Path == "" || item.MatchesInstallation())
}
