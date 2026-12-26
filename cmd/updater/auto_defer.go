package main

import (
	"github.com/lu-zhengda/updater/internal/app"
	"github.com/lu-zhengda/updater/internal/checker"
	"github.com/lu-zhengda/updater/internal/config"
	"github.com/lu-zhengda/updater/internal/installer"
	"github.com/lu-zhengda/updater/internal/procs"
)

var runningBundlePID = procs.InBundle

type deferredUpdate struct {
	pid int
	cfg *config.Config
}

func (*deferredUpdate) Error() string { return "automatic update deferred" }

type deferredUpdates map[*checker.UpdateResult]*deferredUpdate

type backgroundBatch struct {
	checkedWith    *config.Config
	waiting        deferredUpdates
	retryAfterQuit bool
}

func desktopUpdate(a *app.App) bool {
	return a.Path != "" && a.BundleID != app.UpdaterBundleID
}

func runningUpdate(a *app.App) int {
	if !desktopUpdate(a) {
		return 0
	}
	return runningBundlePID(a.Path, 0)
}

func sameUpdateSource(a, b *config.Config, id string) bool {
	left, right := a.SourceOverride(id), b.SourceOverride(id)
	return a.CaskToken(id) == b.CaskToken(id) && a.GitHubRepo(id) == b.GitHubRepo(id) &&
		(left == right || (left != nil && right != nil && *left == *right))
}

func (d *deferredUpdate) currentConfig(a *app.App, cli bool) *config.Config {
	cfg := automaticPreferences(d.cfg, a.BundleID, cli)
	if cfg == nil || !a.MatchesInstallation() {
		return nil
	}
	return cfg
}

func automaticPreferences(previous *config.Config, id string, cli bool) *config.Config {
	cfg, err := config.Load(config.DefaultPath())
	if err != nil || cfg.IsPinned(id) || cfg.IsIgnored(id) || !sameUpdateSource(previous, cfg, id) {
		return nil
	}
	scheduled := !previous.YOLOMode && previous.ScheduledAutoUpdate && cfg.ScheduledAutoUpdate
	if !cli && !cfg.YOLOMode && !scheduled {
		return nil
	}
	policy := cfg.Policy(id)
	if policy == config.PolicyManual || policy == config.PolicyNotifyOnly {
		return nil
	}
	return cfg
}

func automaticInstaller(inst *installer.Installer, a *app.App, cfg *config.Config, cli bool) *installer.Installer {
	if !desktopUpdate(a) {
		if automaticPreferences(cfg, a.BundleID, cli) == nil {
			return nil
		}
		return inst
	}
	local := *inst
	local.BeforeInstall = func() error {
		d := &deferredUpdate{cfg: cfg}
		if d.currentConfig(a, cli) == nil {
			return d
		}
		if d.pid = runningUpdate(a); d.pid != 0 {
			return d
		}
		return nil
	}
	return &local
}
