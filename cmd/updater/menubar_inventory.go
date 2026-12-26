package main

import (
	"errors"
	"io/fs"
	"log/slog"
	"slices"

	"github.com/lu-zhengda/updater/internal/app"
	"github.com/lu-zhengda/updater/internal/checker"
	"github.com/lu-zhengda/updater/internal/config"
	"github.com/lu-zhengda/updater/internal/updater"
)

const appScan = ""

type itemKey struct{ id, path string }

func keyOf(item *app.App) itemKey {
	return itemKey{panelRowID(item), item.Path}
}

func inventorySource(item *app.App) string {
	if item.Path != "" && item.InstalledViaBrew {
		return updater.BrewAppCaskInventory
	}
	return updater.PackageInventory(item.BundleID)
}

type listing struct {
	items           []*app.App
	failed          map[string]bool
	partialCaskroom bool
	unlisted        map[itemKey]bool
}

func (l *listing) warn(source string, err error) {
	warnDiscovery(source, err)
	if errors.Is(err, checker.ErrCaskroomIncomplete) {
		l.partialCaskroom = true
		return
	}
	l.failed[source] = true
}

func (l *listing) merge(previous []*app.App) {
	l.items = slices.Clone(l.items)
	listed := make(map[itemKey]*app.App, len(l.items))
	for _, item := range l.items {
		listed[keyOf(item)] = item
	}
	l.unlisted = make(map[itemKey]bool)
	ownerUnknown := l.partialCaskroom || l.failed[updater.BrewAppCaskInventory]
	for _, old := range previous {
		cur := listed[keyOf(old)]
		if cur == nil {
			if cur = l.stillThere(old); cur != nil {
				l.items = append(l.items, cur)
				l.unlisted[keyOf(cur)] = true
			}
			continue
		}
		if ownerUnknown && old.InstalledViaBrew && !cur.InstalledViaBrew && (!cur.SourceOverrideActive || cur.CaskName == old.CaskName) {
			cur.InstalledViaBrew, cur.CaskName, cur.Source, cur.PendingCaskTokens = true, old.CaskName, old.Source, nil
		}
	}
	for _, item := range l.items {
		if l.failed[inventorySource(item)] {
			l.unlisted[keyOf(item)] = true
		}
	}
}

func (l *listing) stillThere(old *app.App) *app.App {
	if old.Path == "" {
		if old.Source == app.SourceSystem || l.failed[appScan] || l.failed[inventorySource(old)] {
			return old
		}
		return nil
	}
	now, err := old.Installed()
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return old
	case l.failed[appScan]:
		return now
	}
	return nil
}

func (l *listing) needsRetry(fresh []*checker.UpdateResult, cfg *config.Config) bool {
	for _, source := range []string{appScan, updater.BrewFormulaeInventory, updater.BrewCLICaskInventory, updater.BrewAppCaskInventory} {
		if l.failed[source] {
			return true
		}
	}
	unchecked, attempted := 0, len(fresh)
	for _, result := range fresh {
		if result.Failed() {
			unchecked++
		}
	}
	for _, item := range updater.FilterIgnored(l.items, cfg) {
		if l.unlisted[keyOf(item)] {
			unchecked++
			attempted++
		}
	}
	return unchecked*2 > attempted
}

func (m *menubarApp) settle(kind checkKind, l *listing, fresh []*checker.UpdateResult, checkedWith *config.Config, retry bool) {
	known, checked := resultsByItem(m.results), resultsByItem(fresh)
	m.discovered, m.failedSources = l.items, l.failed
	m.results, m.unchecked = nil, make(map[itemKey]panelFailure)
	for _, item := range l.items {
		key := keyOf(item)
		old, result := known[key], checked[key]
		if old != nil && !sameInstallation(old.App, item) {
			old = nil
		}
		hadUpdate := old != nil && old.HasUpdate
		skipped := l.unlisted[key] || hadUpdate || checkedWith != nil && checkedWith.IsIgnored(key.id)
		if result == nil && skipped || result != nil && result.Failed() {
			m.recordFailure(item, result, l.unlisted[key])
			if hadUpdate || result == nil {
				result = old
			}
		} else if m.visuals[key.id].recheckFailed {
			delete(m.visuals, key.id)
		}
		if result != nil {
			m.results = append(m.results, result)
		}
	}
	now := menubarNow().Round(0)
	m.schedule.record(kind, now, retry)
	if !buildPanelSnapshot(m.panelBuild("", 0)).CheckFailed {
		m.lastComplete = now
	}
}

func (m *menubarApp) recordFailure(item *app.App, result *checker.UpdateResult, unlisted bool) {
	key := keyOf(item)
	failure := panelFailure{Name: item.Name, Source: string(item.Source), Reason: "Not checked"}
	if failure.Name == "" {
		failure.Name = key.id
	}
	if result != nil {
		failure.Source, failure.Reason = result.Source, result.FailureReason()
	} else if unlisted {
		failure.Source, failure.Reason = inventorySource(item), "Inventory unavailable"
		if failure.Source == appScan {
			failure.Source = "applications"
		}
	}
	if m.unchecked == nil {
		m.unchecked = make(map[itemKey]panelFailure)
	}
	m.unchecked[key] = failure
	if result != nil || unlisted {
		slog.Warn("update check failed", "app", key.id, "source", failure.Source, "reason", failure.Reason)
	}
}

func resultsByItem(results []*checker.UpdateResult) map[itemKey]*checker.UpdateResult {
	byItem := make(map[itemKey]*checker.UpdateResult, len(results))
	for _, result := range results {
		if result != nil && result.App != nil {
			byItem[keyOf(result.App)] = result
		}
	}
	return byItem
}

func sameInstallation(a, b *app.App) bool {
	return a.Version == b.Version && a.Build == b.Build && a.IntelOnly == b.IntelOnly
}
