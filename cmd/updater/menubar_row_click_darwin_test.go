//go:build darwin

package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"sync"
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

type recordingPanel struct {
	mu    sync.Mutex
	snaps []panelSnapshot
}

func (p *recordingPanel) publish(snap panelSnapshot) {
	p.mu.Lock()
	p.snaps = append(p.snaps, snap)
	p.mu.Unlock()
}

func (p *recordingPanel) start() error { return nil }
func (p *recordingPanel) stop()        {}
func (p *recordingPanel) show()        {}

func (p *recordingPanel) last() panelSnapshot {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.snaps) == 0 {
		return panelSnapshot{}
	}
	return p.snaps[len(p.snaps)-1]
}

func drainPanelActions() {
	for {
		select {
		case <-panelActions:
		default:
			return
		}
	}
}

func (m *menubarApp) pendingIDsLocked() []string {
	snap := buildPanelSnapshot(m.panelBuild("", 0))
	var ids []string
	for _, row := range snap.Rows {
		if row.Outcome == "pending" {
			ids = append(ids, row.ID)
		}
	}
	return ids
}

func waitCondition(t *testing.T, timeout time.Duration, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatal("timed out waiting for condition")
}

func TestMenubarRowClickExactOnceAndUpdateAllAndManualAdminPkg(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("HOMEBREW_NO_AUTO_UPDATE", "1")
	t.Setenv("UPDATER_AGENT_MODE", "0")
	resetBackgroundAdminPkgCache(t)
	drainPanelActions()
	t.Cleanup(drainPanelActions)

	cfg := &config.Config{YOLOMode: false, ScheduledAutoUpdate: false}
	if err := cfg.Save(config.DefaultPath()); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		_, _ = fmt.Fprintf(w, `<rss version="2.0" xmlns:sparkle="http://www.andymatuschak.org/xml-namespaces/sparkle"><channel><item><enclosure url="https://example.invalid%s.zip" sparkle:version="2.0.0" sparkle:shortVersionString="2.0.0" /></item></channel></rss>`, r.URL.Path)
	}))
	defer srv.Close()

	appsDir := filepath.Join(t.TempDir(), "Applications")
	alphaPath := filepath.Join(appsDir, "Alpha.app")
	betaPath := filepath.Join(appsDir, "Beta.app")
	pkgPath := filepath.Join(appsDir, "AdminPkgApp.app")
	writeFakeAppPlist(t, alphaPath, "com.example.alpha", "1.0.0")
	writeFakeAppPlist(t, betaPath, "com.example.beta", "1.0.0")
	writeFakeAppPlist(t, pkgPath, "com.example.adminpkg", "1.0.0")

	alpha := &app.App{Name: "Alpha", BundleID: "com.example.alpha", Version: "1.0.0", Path: alphaPath}
	beta := &app.App{Name: "Beta", BundleID: "com.example.beta", Version: "1.0.0", Path: betaPath}
	pkgApp := &app.App{Name: "AdminPkgApp", BundleID: "com.example.adminpkg", Version: "1.0.0", Path: pkgPath}

	withStubbedPipeline(t, nil)
	discoverAll = func(_ context.Context, _ *config.Config, _ checker.CmdRunner) ([]*app.App, error) {
		found, err := app.Discover(appsDir)
		if err != nil {
			return nil, err
		}
		for _, item := range found {
			switch item.BundleID {
			case "com.example.alpha":
				item.Source = app.SourceSparkle
				item.FeedURL = srv.URL + "/alpha"
			case "com.example.beta":
				item.Source = app.SourceSparkle
				item.FeedURL = srv.URL + "/beta"
			case "com.example.adminpkg":
				item.Source = app.SourceBrewInfo
				item.CaskName = "admin-pkg-app"
			}
		}
		return found, nil
	}
	newRunner = func() checker.CmdRunner {
		return &checker.MultiMockCmdRunner{Responses: map[string]checker.MockResponse{
			"brew info --cask --json=v2 admin-pkg-app": {
				Output: []byte(`{"casks":[{"token":"admin-pkg-app","version":"2.0.0","url":"https://example.invalid/AdminPkgApp-2.0.0.dmg","artifacts":[{"installer":[{"manual":"AdminPkgApp.pkg"}]}]}]}`),
			},
		}}
	}

	oldPanel := panelUI
	panel := &recordingPanel{}
	panelUI = panel
	t.Cleanup(func() { panelUI = oldPanel })

	var (
		mu             sync.Mutex
		installedIDs   []string
		authPromptSeen = map[string]bool{}
		alphaStarted   = make(chan struct{})
		releaseAlpha   = make(chan struct{})
		alphaOnce      sync.Once
	)
	useExecuteUpdateFn(t, func(_ context.Context, r *checker.UpdateResult, _ checker.CmdRunner, _ *backup.Manager, inst *installer.Installer) (error, bool) {
		if r.App.BundleID == "com.example.alpha" {
			alphaOnce.Do(func() {
				close(alphaStarted)
				<-releaseAlpha
			})
		}
		mu.Lock()
		installedIDs = append(installedIDs, r.App.BundleID)
		if inst != nil {
			authPromptSeen[r.App.BundleID] = inst.AllowAuthorizationPrompt
		}
		mu.Unlock()
		writeFakeAppPlist(t, r.App.Path, r.App.BundleID, r.LatestVersion)
		return nil, false
	})

	oldExec := menubarExecUpdate
	t.Cleanup(func() { menubarExecUpdate = oldExec })
	var runUpdateMu sync.Mutex
	menubarExecUpdate = func(_ *menubarApp, ctx context.Context, id string) error {
		runUpdateMu.Lock()
		defer runUpdateMu.Unlock()
		oldAll, oldAuto, oldDry, oldJSON, oldBundle := flagAll, flagAuto, flagDryRun, flagDryRunJSON, flagBundleID
		flagAll, flagAuto, flagDryRun, flagDryRunJSON, flagBundleID = false, false, false, false, id
		defer func() {
			flagAll, flagAuto, flagDryRun, flagDryRunJSON, flagBundleID = oldAll, oldAuto, oldDry, oldJSON, oldBundle
		}()
		cmd := &cobra.Command{}
		cmd.SetContext(ctx)
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		return runUpdate(cmd, nil)
	}

	m := &menubarApp{notified: map[string]string{}, quitWake: make(chan struct{}, 1)}
	m.refresh()
	if got := m.pendingIDs(); len(got) != 3 {
		t.Fatalf("initial pending = %v, want 3 pending apps", got)
	}

	actionsDone := make(chan struct{})
	go func() {
		defer close(actionsDone)
		m.handleActions()
	}()
	t.Cleanup(func() {
		menubarStopRequested.Store(false)
		enqueuePanelAction("quit", "")
		<-actionsDone
		menubarStopRequested.Store(false)
	})

	enqueuePanelAction("update", "com.example.alpha")
	<-alphaStarted
	m.runUpdates([]string{"com.example.alpha"})
	m.runUpdates(m.pendingIDs())
	m.refresh()
	mu.Lock()
	gotWhileBlocked := slices.Clone(installedIDs)
	mu.Unlock()
	if len(gotWhileBlocked) != 0 {
		t.Fatalf("concurrent requests ran while Alpha was blocked: %v", gotWhileBlocked)
	}
	close(releaseAlpha)

	waitCondition(t, 5*time.Second, func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return !m.updating && !m.refreshing && !slices.Contains(m.pendingIDsLocked(), "com.example.alpha")
	})

	mu.Lock()
	gotAfterRow := slices.Clone(installedIDs)
	mu.Unlock()
	if !slices.Equal(gotAfterRow, []string{"com.example.alpha"}) {
		t.Fatalf("row click installed %v, want only [com.example.alpha]", gotAfterRow)
	}
	if ver, _ := alpha.InstalledVersion(); ver != "2.0.0" {
		t.Fatalf("Alpha installed version = %s, want 2.0.0", ver)
	}
	if ver, _ := beta.InstalledVersion(); ver != "1.0.0" {
		t.Fatalf("Beta installed version = %s, want 1.0.0", ver)
	}
	if ver, _ := pkgApp.InstalledVersion(); ver != "1.0.0" {
		t.Fatalf("AdminPkgApp installed version = %s, want 1.0.0", ver)
	}

	enqueuePanelAction("updateAll", "")
	waitCondition(t, 5*time.Second, func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return !m.updating && !m.refreshing && len(m.pendingIDsLocked()) == 0
	})

	if ver, _ := beta.InstalledVersion(); ver != "2.0.0" {
		t.Fatalf("Beta after Update All = %s, want 2.0.0", ver)
	}
	if ver, _ := pkgApp.InstalledVersion(); ver != "2.0.0" {
		t.Fatalf("AdminPkgApp after Update All = %s, want 2.0.0", ver)
	}
	mu.Lock()
	pkgManualAuth := authPromptSeen["com.example.adminpkg"]
	mu.Unlock()
	if !pkgManualAuth {
		t.Fatal("manual update did not keep AllowAuthorizationPrompt=true for admin .pkg")
	}

	entries, err := history.List(history.DefaultPath())
	if err != nil || len(entries) != 3 {
		t.Fatalf("durable history = %d entries (err=%v), want 3", len(entries), err)
	}
	if last := panel.last(); last.Phase != "upToDate" {
		t.Fatalf("final panel phase = %q, want upToDate", last.Phase)
	}
}
