package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lu-zhengda/updater/internal/app"
	"github.com/lu-zhengda/updater/internal/checker"
	"github.com/lu-zhengda/updater/internal/history"
	"github.com/lu-zhengda/updater/internal/installer"
	"github.com/spf13/cobra"
	"howett.net/plist"
)

type directInstallRunner struct {
	opened   bool
	openArgs []string
	openErr  error
}

func (r *directInstallRunner) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	if name == "pgrep" {
		return nil, errors.New("not running")
	}
	if name == "open" {
		r.opened = true
		r.openArgs = append([]string(nil), args...)
		return nil, r.openErr
	}
	return nil, nil
}

func TestDirectInstallFailureOpensManualFallbackAndReportsCause(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) }))
	defer srv.Close()
	for _, source := range []string{"brew-info", "electron", "sparkle", "github", "vendor"} {
		t.Run(source, func(t *testing.T) {
			runner := &directInstallRunner{}
			r := &checker.UpdateResult{App: &app.App{Name: "Code", BundleID: "com.microsoft.VSCode", Path: t.TempDir() + "/Code.app"}, Source: source, DownloadURL: srv.URL + "/Code.zip"}
			err, _ := executeUpdate(context.Background(), r, runner, nil, installer.New(runner, srv.Client()))
			if err == nil || errors.Is(err, checker.ErrOpenedExternally) || !strings.Contains(err.Error(), "503") || !strings.Contains(err.Error(), "for manual update") || !runner.opened {
				t.Fatalf("expected manual handoff with original failure: err=%v opened=%v", err, runner.opened)
			}
			want := "-a " + r.App.Path
			if source == "sparkle" || source == "github" {
				want = r.DownloadURL
			}
			if strings.Join(runner.openArgs, " ") != want {
				t.Fatalf("fallback opened %v, want %s", runner.openArgs, want)
			}
		})
	}
}

func TestDirectInstallReportsFailedManualHandoff(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) }))
	defer srv.Close()
	runner := &directInstallRunner{openErr: errors.New("Launch Services unavailable")}
	r := &checker.UpdateResult{App: &app.App{Name: "Code", Path: t.TempDir() + "/Code.app"}, Source: "vendor", DownloadURL: srv.URL + "/Code.zip"}
	err, _ := executeUpdate(context.Background(), r, runner, nil, installer.New(runner, srv.Client()))
	if err == nil || !strings.Contains(err.Error(), "503") || !strings.Contains(err.Error(), "Launch Services unavailable") || strings.Contains(err.Error(), "opened app") {
		t.Fatalf("expected both install and handoff errors: %v", err)
	}
}

func TestCancelledDirectInstallDoesNotOpenManualFallback(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	runner := &directInstallRunner{}
	r := &checker.UpdateResult{App: &app.App{Name: "Code", Path: t.TempDir() + "/Code.app"}, Source: "vendor", DownloadURL: "https://example.com/Code.zip"}
	err, _ := tryDirectInstall(ctx, r, runner, nil, installer.New(runner, nil))
	if !errors.Is(err, context.Canceled) || runner.opened {
		t.Fatalf("cancelled install opened fallback: err=%v opened=%v", err, runner.opened)
	}
}

func TestVersionOnlyReleaseCannotReportInstalled(t *testing.T) {
	r := &checker.UpdateResult{App: &app.App{Name: "Code"}, Source: "github", HasUpdate: true, LatestVersion: "1.140.0"}
	err, _ := executeUpdate(context.Background(), r, &directInstallRunner{}, nil, nil)
	if err == nil || errors.Is(err, checker.ErrOpenedExternally) {
		t.Fatalf("version-only release reported success: %v", err)
	}
}

type brewInfoDMGRunner struct {
	brewJSON   string
	mountPoint string
	lsOutput   string
	copiedSrc  string
	detached   bool
	opened     bool
}

func (r *brewInfoDMGRunner) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	switch name {
	case "brew":
		return []byte(r.brewJSON), nil
	case "hdiutil":
		if len(args) > 0 && args[0] == "attach" {
			return plist.Marshal(map[string]any{"system-entities": []map[string]string{{"mount-point": r.mountPoint}}}, plist.XMLFormat)
		}
		if len(args) > 0 && args[0] == "detach" {
			r.detached = true
			return nil, nil
		}
	case "ls":
		return []byte(r.lsOutput), nil
	case "cp":
		if len(args) >= 3 {
			r.copiedSrc = args[2]
		}
		return nil, nil
	case "pgrep":
		return nil, errors.New("not running")
	case "open":
		r.opened = true
		return nil, nil
	}
	return nil, nil
}

func TestBrewInfoDMGPkgHintCarriedThroughUpdatePath(t *testing.T) {
	payload := []byte("fake-dmg-payload")
	sum := sha256.Sum256(payload)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	origHistoryPath := history.DefaultPath
	historyPath := filepath.Join(t.TempDir(), "history.json")
	history.DefaultPath = func() string { return historyPath }
	defer func() { history.DefaultPath = origHistoryPath }()

	pkgName := "datadog-agent-7.86.1-1.arm64.pkg"
	mountPoint := "/Volumes/Datadog Agent"
	runner := &brewInfoDMGRunner{
		brewJSON: fmt.Sprintf(
			`{"casks":[{"token":"datadog-agent","version":"7.86.1-1","url":"%s/datadog-agent-7.86.1-1.arm64.dmg","sha256":"%x","artifacts":[{"installer":[{"manual":%q}]}]}]}`,
			srv.URL, sum, pkgName,
		),
		mountPoint: mountPoint,
		lsOutput:   "Uninstall.pkg\n" + pkgName + "\nOther.pkg\n",
	}

	a := &app.App{
		Name:     "Datadog Agent",
		BundleID: "com.datadoghq.agent",
		Version:  "7.85.0",
		Path:     filepath.Join(t.TempDir(), "Datadog Agent.app"),
		CaskName: "datadog-agent",
	}
	result, err := checker.NewBrewInfoChecker(runner).Check(context.Background(), a)
	if err != nil {
		t.Fatalf("Check() error: %v", err)
	}
	if result.InstallerPackage != pkgName {
		t.Fatalf("InstallerPackage = %q, want %q", result.InstallerPackage, pkgName)
	}

	cmd := &cobra.Command{}
	cmd.SetOut(&bytes.Buffer{})
	err = performUpdate(cmd, context.Background(), result, runner, nil, installer.New(runner, srv.Client()))
	if err == nil {
		t.Fatal("expected signature verification error for unsigned test fixture")
	}
	if runner.copiedSrc != filepath.Join(mountPoint, pkgName) {
		t.Errorf("copied pkg = %q, want %q", runner.copiedSrc, filepath.Join(mountPoint, pkgName))
	}
	if !runner.detached {
		t.Error("expected DMG to be detached")
	}
	entries, listErr := history.List(historyPath)
	if listErr != nil || len(entries) != 1 || entries[0].Success {
		t.Fatalf("history entries = %+v (err=%v), want 1 unsuccessful entry", entries, listErr)
	}
}

func TestBrewInfoDMGNeitherAppNorPkgRecordsNoSuccess(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("fake-dmg"))
	}))
	defer srv.Close()

	origHistoryPath := history.DefaultPath
	historyPath := filepath.Join(t.TempDir(), "history.json")
	history.DefaultPath = func() string { return historyPath }
	defer func() { history.DefaultPath = origHistoryPath }()

	runner := &brewInfoDMGRunner{
		mountPoint: "/Volumes/EmptyDMG",
		lsOutput:   "README.txt\nLICENSE\n",
	}
	r := &checker.UpdateResult{
		App:            &app.App{Name: "EmptyApp", BundleID: "com.example.empty", Path: filepath.Join(t.TempDir(), "EmptyApp.app")},
		Source:         "brew-info",
		CurrentVersion: "1.0.0",
		LatestVersion:  "2.0.0",
		HasUpdate:      true,
		DownloadURL:    srv.URL + "/EmptyApp.dmg",
	}

	cmd := &cobra.Command{}
	cmd.SetOut(&bytes.Buffer{})
	err := performUpdate(cmd, context.Background(), r, runner, nil, installer.New(runner, srv.Client()))
	if err == nil || !strings.Contains(err.Error(), "no .app bundle or .pkg installer found in DMG") {
		t.Fatalf("performUpdate() error = %v, want clear neither-found error", err)
	}
	if !runner.detached {
		t.Error("expected DMG to be detached")
	}
	entries, listErr := history.List(historyPath)
	if listErr != nil || len(entries) != 1 || entries[0].Success {
		t.Fatalf("history entries = %+v (err=%v), want 1 unsuccessful entry", entries, listErr)
	}
}
