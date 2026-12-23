package main

import (
	"github.com/lu-zhengda/updater/internal/app"
	"github.com/lu-zhengda/updater/internal/checker"
	"github.com/lu-zhengda/updater/internal/config"
	"github.com/lu-zhengda/updater/internal/updater"
)

type brewInventoryFailure struct {
	formulae, casks bool
	err             error
}

func (b *brewInventoryFailure) warn(source string, err error) {
	warnDiscovery(source, err)
	switch source {
	case updater.BrewFormulaeInventory:
		b.formulae = true
	case updater.BrewCLICaskInventory:
		b.casks = true
	default:
		return
	}
	b.err = err
}

func (b brewInventoryFailure) missing(previous, discovered []*app.App, cfg *config.Config, inconclusive bool) []*app.App {
	seen := make(map[string]bool, len(discovered))
	for _, item := range discovered {
		seen[panelRowID(item)] = true
	}
	var missing []*app.App
	for _, item := range previous {
		id := panelRowID(item)
		if seen[id] || cfg.IsIgnored(id) {
			continue
		}
		if inconclusive || (b.formulae && item.FormulaName != "") || (b.casks && item.IsBrewCLICask()) {
			missing = append(missing, item)
			seen[id] = true
		}
	}
	return missing
}

func retainKnownUpdates(previous, results []*checker.UpdateResult, inventory []*app.App) []*checker.UpdateResult {
	known := make(map[string]*checker.UpdateResult)
	for _, old := range previous {
		if old.Error == nil && old.HasUpdate {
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

func sameInstallation(old *checker.UpdateResult, item *app.App) bool {
	return old != nil && old.App.Version == item.Version && old.App.Build == item.Build && old.App.Path == item.Path
}
