package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lu-zhengda/updater/internal/app"
	"github.com/lu-zhengda/updater/internal/backup"
	"github.com/lu-zhengda/updater/internal/checker"
	"github.com/lu-zhengda/updater/internal/config"
	"github.com/lu-zhengda/updater/internal/history"
	"github.com/lu-zhengda/updater/internal/installer"
	"github.com/spf13/cobra"
)

type kittyRunner struct {
	t      *testing.T
	mounts int
}

func (r *kittyRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	switch name {
	case "hdiutil":
		if args[0] == "attach" {
			r.mounts++
		}
	case "ls", "cp", "/usr/bin/xattr":
	default:
		r.t.Errorf("unexpected live command %q", name)
		return nil, errors.New("command denied")
	}
	return (&checker.RealCmdRunner{}).Run(ctx, name, args...)
}

func runHeadlessKitty(t *testing.T, path string) (int, func()) {
	t.Helper()
	cmd := exec.Command(filepath.Join(path, "Contents", "MacOS", "kitty"), "+runpy", "import sys; print('ready',flush=True); sys.stdin.readline()")
	cmd.Dir = filepath.Dir(path)
	return startFixtureProcess(t, cmd)
}

func TestLiveKittyDeferredUpdate(t *testing.T) {
	source := os.Getenv("UPDATER_TEST_KITTY_APP")
	if source == "" {
		t.Skip("set UPDATER_TEST_KITTY_APP to an older signed kitty.app")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("UPDATER_AGENT_MODE", "0")
	const id = "net.kovidgoyal.kitty"
	apps := filepath.Join(t.TempDir(), "Applications")
	target := filepath.Join(apps, "kitty.app")
	if err := exec.Command("ditto", source, target).Run(); err != nil {
		t.Fatal(err)
	}
	start, err := os.Lstat(target)
	if err != nil || !start.IsDir() || exec.Command("/usr/sbin/spctl", "--assess", "--type", "execute", target).Run() != nil {
		t.Fatal("expected a trusted local copy of kitty")
	}
	cfg := &config.Config{YOLOMode: true}
	save := func() {
		if err := cfg.Save(config.DefaultPath()); err != nil {
			t.Fatal(err)
		}
	}
	save()
	runner := &kittyRunner{t: t}
	withStubbedPipeline(t, nil)
	newRunner = func() checker.CmdRunner { return runner }
	discoverAll = func(context.Context, *config.Config, checker.CmdRunner) ([]*app.App, error) {
		found, err := app.Discover(apps)
		if err != nil || len(found) != 1 || found[0].Path != target || found[0].BundleID != id {
			return nil, errors.New("discovery must contain only the disposable kitty")
		}
		found[0].Source = app.SourceGitHub
		found[0].GitHubRepo = "kovidgoyal/kitty"
		return found, nil
	}
	n := &recordingNotifier{}
	useNotifier(t, n)
	var atSwap func()
	useExecuteUpdateFn(t, func(ctx context.Context, r *checker.UpdateResult, run checker.CmdRunner, bm *backup.Manager, inst *installer.Installer) (error, bool) {
		if r.App.Path != target || r.App.BundleID != id || inst.BeforeInstall == nil || bm != nil ||
			r.Source != "github" || !strings.HasPrefix(r.DownloadDigest, "sha256:") || !strings.HasSuffix(r.DownloadURL, ".dmg") {
			t.Error("refusing any target except a guarded kitty DMG")
			return errors.New("unexpected install plan"), false
		}
		guard := inst.BeforeInstall
		checks := 0
		inst.BeforeInstall = func() error {
			checks++
			if checks == 2 && atSwap != nil {
				atSwap()
				atSwap = nil
			}
			return guard()
		}
		return executeUpdate(ctx, r, run, bm, inst)
	})

	m := &menubarApp{notified: make(map[string]string), quitWake: make(chan struct{}, 1)}
	scan := func() *checker.UpdateResult {
		rows, err := m.runCheck(t.Context())
		if err != nil || len(m.results) != 1 || m.results[0].Error != nil {
			t.Fatalf("kitty scan failed: %v, results %+v", err, m.results)
		}
		m.notifyNewUpdates(rows)
		return m.results[0]
	}
	pid, exit := runHeadlessKitty(t, target)
	first := scan()
	if !first.HasUpdate || m.deferred[first] == nil || m.deferred[first].pid != pid {
		t.Fatalf("expected a running kitty with an available update, got %+v", first)
	}
	unchanged := func() {
		current, err := os.Stat(target)
		if err != nil || !os.SameFile(start, current) || !first.App.MatchesInstallation() || !slices.Equal(m.pendingIDs(), []string{id}) {
			t.Fatal("pending row or original bundle changed")
		}
		assertNoInstall(t, n)
	}
	previousAuto, previousID, previousNotify := flagAuto, flagBundleID, flagAutoUpdate
	t.Cleanup(func() { flagAuto, flagBundleID, flagAutoUpdate = previousAuto, previousID, previousNotify })
	flagAuto, flagBundleID, flagAutoUpdate = true, id, true
	cmd := &cobra.Command{}
	cmd.SetContext(t.Context())
	var output bytes.Buffer
	cmd.SetOut(&output)
	if err := runUpdate(cmd, nil); err != nil || output.Len() != 0 {
		t.Fatalf("CLI auto did not defer silently: %v", err)
	}
	cfg.YOLOMode, cfg.ScheduledAutoUpdate = false, true
	save()
	if err := runNotify(cmd, nil); err != nil {
		t.Fatalf("scheduled update: %v", err)
	}
	cfg.YOLOMode, cfg.ScheduledAutoUpdate = true, false
	save()
	time.Sleep(6 * time.Second)
	m.retryExited(t.Context())
	unchanged()
	if runningBundlePID(target, pid) != pid || runner.mounts != 0 {
		t.Fatal("disturbed running kitty or mounted a DMG before exit")
	}
	t.Logf("kitty %s stayed running, pending and unchanged across menu, CLI and scheduled checks", first.CurrentVersion)
	exit()
	atSwap = func() { cfg.Pin(id); save() }
	m.retryExited(t.Context())
	unchanged()
	if atSwap != nil || len(m.deferred) != 0 || runner.mounts != 1 {
		t.Fatal("pin did not cancel the staged install")
	}
	cfg.Unpin(id)
	save()
	_, exit = runHeadlessKitty(t, target)
	scan()
	exit()
	atSwap = func() { pid, exit = runHeadlessKitty(t, target) }
	m.retryExited(t.Context())
	unchanged()
	if atSwap != nil || len(m.deferred) != 1 || runningBundlePID(target, pid) != pid || runner.mounts != 2 {
		t.Fatal("relaunch did not re-arm the deferred update")
	}
	t.Log("pin and relaunch at the verified swap boundary each preserved the original bundle")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	done := make(chan struct{})
	go func() {
		defer close(done)
		m.watchDeferred(ctx, 2*time.Second)
	}()
	defer func() { cancel(); <-done }()
	exit()
	for {
		m.mu.Lock()
		finished := !m.refreshing && len(m.deferred) == 0
		m.mu.Unlock()
		if finished || ctx.Err() != nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	cancel()
	<-done
	entries, err := history.List(history.DefaultPath())
	if err != nil || len(entries) != 1 || !entries[0].Success || entries[0].BundleID != id || entries[0].ToVersion != first.LatestVersion ||
		len(m.pendingIDs()) != 0 || runner.mounts != 3 {
		t.Fatalf("expected one verified install, got %d entries, %d mounts, %d pending", len(entries), runner.mounts, len(m.pendingIDs()))
	}
	last := scan()
	if last.HasUpdate || last.App.Version != first.LatestVersion || len(m.pendingIDs()) != 0 || runner.mounts != 3 {
		t.Fatalf("rescan did not clear update: %+v", last)
	}
	t.Logf("natural quit installed %s once, verified digest, signature, team, architecture and Gatekeeper, rescan clear", last.App.Version)
}
