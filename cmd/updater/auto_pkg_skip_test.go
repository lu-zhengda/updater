package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/lu-zhengda/updater/internal/app"
	"github.com/lu-zhengda/updater/internal/backup"
	"github.com/lu-zhengda/updater/internal/checker"
	"github.com/lu-zhengda/updater/internal/config"
	"github.com/lu-zhengda/updater/internal/history"
	"github.com/lu-zhengda/updater/internal/installer"
	"github.com/spf13/cobra"
)

func resetBackgroundAdminPkgCache(t *testing.T) {
	t.Helper()
	backgroundAdminPkgCache.reset()
	t.Cleanup(func() { backgroundAdminPkgCache.reset() })
}

func useExecuteUpdateFn(t *testing.T, fn func(context.Context, *checker.UpdateResult, checker.CmdRunner, *backup.Manager, *installer.Installer) (error, bool)) {
	t.Helper()
	prev := executeUpdateFn
	executeUpdateFn = fn
	t.Cleanup(func() { executeUpdateFn = prev })
}

func TestIsPkgDownloadURL(t *testing.T) {
	tests := []struct {
		name string
		url  string
		want bool
	}{
		{name: "plain lowercase pkg", url: "https://example.com/releases/App-1.2.3.pkg", want: true},
		{name: "pkg with query", url: "https://example.com/releases/App.pkg?token=abc&sig=123", want: true},
		{name: "pkg with fragment", url: "https://example.com/releases/App.pkg#download", want: true},
		{name: "pkg with query and fragment", url: "https://example.com/releases/App.pkg?v=2#sha", want: true},
		{name: "uppercase PKG", url: "https://example.com/releases/App.PKG", want: true},
		{name: "mixed case Pkg with query", url: "https://example.com/releases/My%20App.Pkg?x=1#top", want: true},
		{name: "dmg with pkg in query", url: "https://example.com/releases/App.dmg?format=pkg", want: false},
		{name: "zip with pkg in query", url: "https://example.com/releases/App.zip?file=installer.pkg", want: false},
		{name: "dmg with pkg in fragment", url: "https://example.com/releases/App.dmg#installer.pkg", want: false},
		{name: "zip with pkg in directory", url: "https://example.com/pkg/App.zip", want: false},
		{name: "dmg with pkg in filename stem", url: "https://example.com/releases/App-pkg-1.0.dmg", want: false},
		{name: "archive wrapping pkg name", url: "https://example.com/releases/App.pkg.zip", want: false},
		{name: "empty URL", url: "", want: false},
		{name: "invalid URL control byte", url: "https://example.com/app\x7f.pkg", want: false},
		{name: "invalid URL missing scheme", url: "://not-a-valid-url.pkg", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isPkgDownloadURL(tt.url); got != tt.want {
				t.Errorf("isPkgDownloadURL(%q) = %v, want %v", tt.url, got, tt.want)
			}
		})
	}
}

func TestShouldSkipBackgroundAdminPkg(t *testing.T) {
	cache := newAdminPkgSkipCache()
	cache.record("com.example.cached", "2.0.0")

	tests := []struct {
		name   string
		result *checker.UpdateResult
		want   bool
	}{
		{
			name: "hinted InstallerPackage on brew-info direct install",
			result: &checker.UpdateResult{
				App:              &app.App{Name: "Agent", BundleID: "com.example.agent", Path: "/Applications/Agent.app"},
				Source:           "brew-info",
				LatestVersion:    "7.0.0",
				DownloadURL:      "https://example.com/agent.dmg",
				InstallerPackage: "agent-7.0.0.pkg",
			},
			want: true,
		},
		{
			name: "brew-managed cask is not skipped even with pkg hint or pkg URL",
			result: &checker.UpdateResult{
				App:              &app.App{Name: "Agent", BundleID: "com.example.agent", Path: "/Applications/Agent.app", CaskName: "agent", InstalledViaBrew: true},
				Source:           "brew-info",
				LatestVersion:    "7.0.0",
				DownloadURL:      "https://example.com/agent.pkg",
				InstallerPackage: "agent-7.0.0.pkg",
			},
			want: false,
		},
		{
			name: "brew source is never skipped",
			result: &checker.UpdateResult{
				App:              &app.App{Name: "Agent", BundleID: "com.example.agent", CaskName: "agent", InstalledViaBrew: true},
				Source:           "brew",
				LatestVersion:    "7.0.0",
				DownloadURL:      "https://example.com/agent.pkg",
				InstallerPackage: "agent-7.0.0.pkg",
			},
			want: false,
		},
		{
			name: "sparkle pkg URL with query and uppercase extension",
			result: &checker.UpdateResult{
				App:           &app.App{Name: "Tool", BundleID: "com.example.tool", Path: "/Applications/Tool.app"},
				Source:        "sparkle",
				LatestVersion: "2.0.0",
				DownloadURL:   "https://example.com/Tool.PKG?dl=1#v2",
			},
			want: true,
		},
		{
			name: "github dmg URL with pkg in query is not skipped",
			result: &checker.UpdateResult{
				App:           &app.App{Name: "Tool", BundleID: "com.example.tool", Path: "/Applications/Tool.app"},
				Source:        "github",
				LatestVersion: "2.0.0",
				DownloadURL:   "https://example.com/pkg/Tool.dmg?want=pkg#Tool.pkg",
			},
			want: false,
		},
		{
			name: "cached bundleID and version is skipped",
			result: &checker.UpdateResult{
				App:           &app.App{Name: "Cached", BundleID: "com.example.cached", Path: "/Applications/Cached.app"},
				Source:        "brew-info",
				LatestVersion: "2.0.0",
				DownloadURL:   "https://example.com/cached.dmg",
			},
			want: true,
		},
		{
			name: "cached bundleID with bumped version is not skipped",
			result: &checker.UpdateResult{
				App:           &app.App{Name: "Cached", BundleID: "com.example.cached", Path: "/Applications/Cached.app"},
				Source:        "brew-info",
				LatestVersion: "2.1.0",
				DownloadURL:   "https://example.com/cached.dmg",
			},
			want: false,
		},
		{
			name: "invalid URL is tolerated and not skipped",
			result: &checker.UpdateResult{
				App:           &app.App{Name: "BadURL", BundleID: "com.example.badurl", Path: "/Applications/BadURL.app"},
				Source:        "vendor",
				LatestVersion: "1.1.0",
				DownloadURL:   "://invalid-url.pkg",
			},
			want: false,
		},
		{
			name:   "nil result",
			result: nil,
			want:   false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := shouldSkipBackgroundAdminPkg(tt.result, cache); got != tt.want {
				t.Errorf("shouldSkipBackgroundAdminPkg() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestAutoUpdateAfterNotify_PreSkipsKnownAdminPkgWithoutDownload(t *testing.T) {
	tests := []struct {
		name   string
		result func(baseURL, appPath string) *checker.UpdateResult
	}{
		{
			name: "hinted InstallerPackage",
			result: func(baseURL, appPath string) *checker.UpdateResult {
				return &checker.UpdateResult{
					App:              &app.App{Name: "Agent", BundleID: "com.example.agent", Path: appPath},
					Source:           "brew-info",
					CurrentVersion:   "7.0.0",
					LatestVersion:    "7.1.0",
					HasUpdate:        true,
					DownloadURL:      baseURL + "/agent-7.1.0.dmg",
					InstallerPackage: "agent-7.1.0.pkg",
				}
			},
		},
		{
			name: "pkg URL with query",
			result: func(baseURL, appPath string) *checker.UpdateResult {
				return &checker.UpdateResult{
					App:            &app.App{Name: "PkgApp", BundleID: "com.example.pkgapp", Path: appPath},
					Source:         "sparkle",
					CurrentVersion: "1.0.0",
					LatestVersion:  "1.1.0",
					HasUpdate:      true,
					DownloadURL:    baseURL + "/PkgApp.pkg?download=1",
				}
			},
		},
		{
			name: "uppercase PKG URL with fragment",
			result: func(baseURL, appPath string) *checker.UpdateResult {
				return &checker.UpdateResult{
					App:            &app.App{Name: "UpperPkg", BundleID: "com.example.upperpkg", Path: appPath},
					Source:         "github",
					CurrentVersion: "1.0.0",
					LatestVersion:  "1.2.0",
					HasUpdate:      true,
					DownloadURL:    baseURL + "/UpperPkg.PKG#latest",
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			resetBackgroundAdminPkgCache(t)

			var httpRequests atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				httpRequests.Add(1)
				w.WriteHeader(http.StatusOK)
			}))
			defer srv.Close()

			rec := &recordingNotifier{}
			useNotifier(t, rec)

			prevRunner := newRunner
			newRunner = func() checker.CmdRunner { return &yoloRunner{} }
			t.Cleanup(func() { newRunner = prevRunner })

			appPath := filepath.Join(t.TempDir(), "Sample.app")
			r := tt.result(srv.URL, appPath)

			updated, failed := autoUpdateAfterNotify(context.Background(), &config.Config{YOLOMode: true}, []*checker.UpdateResult{r})
			if len(updated) != 0 || len(failed) != 0 {
				t.Fatalf("updated=%v failed=%v, want both empty", updated, failed)
			}
			if got := httpRequests.Load(); got != 0 {
				t.Fatalf("download requests = %d, want 0", got)
			}
			if !r.HasUpdate {
				t.Fatal("HasUpdate was cleared; skipped update must remain pending")
			}
			if len(rec.notices) != 0 {
				t.Fatalf("unexpected notices = %+v", rec.notices)
			}
			entries, err := history.List(history.DefaultPath())
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 0 {
				t.Fatalf("unexpected history entries = %+v", entries)
			}
		})
	}
}

func TestAutoUpdateAfterNotify_SessionCacheForUnhintedDMG(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	resetBackgroundAdminPkgCache(t)

	rec := &recordingNotifier{}
	useNotifier(t, rec)

	prevRunner := newRunner
	newRunner = func() checker.CmdRunner { return &yoloRunner{} }
	t.Cleanup(func() { newRunner = prevRunner })

	var calls int
	var gotPromptFlags []bool
	useExecuteUpdateFn(t, func(_ context.Context, r *checker.UpdateResult, _ checker.CmdRunner, _ *backup.Manager, inst *installer.Installer) (error, bool) {
		calls++
		gotPromptFlags = append(gotPromptFlags, inst != nil && inst.AllowAuthorizationPrompt)
		if r.LatestVersion == "1.1.0" {
			return fmt.Errorf("%w; run the update manually", installer.ErrPackageAuthorization), false
		}
		return nil, false
	})

	appPath := filepath.Join(t.TempDir(), "Unhinted.app")
	makeResult := func(latest string) *checker.UpdateResult {
		return &checker.UpdateResult{
			App:            &app.App{Name: "Unhinted", BundleID: "com.example.unhinted", Path: appPath},
			Source:         "brew-info",
			CurrentVersion: "1.0.0",
			LatestVersion:  latest,
			HasUpdate:      true,
			DownloadURL:    "https://example.com/unhinted.dmg",
		}
	}

	r1 := makeResult("1.1.0")
	updated, failed := autoUpdateAfterNotify(context.Background(), &config.Config{YOLOMode: true}, []*checker.UpdateResult{r1})
	if calls != 1 {
		t.Fatalf("cycle 1 calls = %d, want 1", calls)
	}
	if len(gotPromptFlags) != 1 || gotPromptFlags[0] {
		t.Fatalf("cycle 1 AllowAuthorizationPrompt = %v, want false", gotPromptFlags)
	}
	if len(updated) != 0 || len(failed) != 0 {
		t.Fatalf("cycle 1 updated=%v failed=%v, want empty", updated, failed)
	}
	if !r1.HasUpdate {
		t.Fatal("cycle 1 cleared HasUpdate; must stay pending")
	}
	if len(rec.notices) != 0 {
		t.Fatalf("cycle 1 posted unexpected notice: %+v", rec.notices)
	}
	entries, err := history.List(history.DefaultPath())
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("cycle 1 recorded unexpected history: %+v", entries)
	}

	r2 := makeResult("1.1.0")
	updated, failed = autoUpdateAfterNotify(context.Background(), &config.Config{YOLOMode: true}, []*checker.UpdateResult{r2})
	if calls != 1 {
		t.Fatalf("cycle 2 calls = %d, want still 1 (pre-skipped from cache)", calls)
	}
	if len(updated) != 0 || len(failed) != 0 {
		t.Fatalf("cycle 2 updated=%v failed=%v, want empty", updated, failed)
	}
	if !r2.HasUpdate {
		t.Fatal("cycle 2 cleared HasUpdate; must stay pending")
	}
	if len(rec.notices) != 0 {
		t.Fatalf("cycle 2 posted unexpected notice: %+v", rec.notices)
	}

	r3 := makeResult("1.2.0")
	updated, failed = autoUpdateAfterNotify(context.Background(), &config.Config{YOLOMode: true}, []*checker.UpdateResult{r3})
	if calls != 2 {
		t.Fatalf("cycle 3 calls = %d, want 2 after version bump", calls)
	}
	if len(updated) != 1 || updated[0] != "Unhinted" || len(failed) != 0 {
		t.Fatalf("cycle 3 updated=%v failed=%v, want [Unhinted] and []", updated, failed)
	}
	if r3.HasUpdate {
		t.Fatal("cycle 3 should have marked update applied")
	}
	if len(rec.notices) != 1 || rec.notices[0].body != "Updated: Unhinted" {
		t.Fatalf("cycle 3 notices = %+v, want Updated: Unhinted", rec.notices)
	}
}

func TestAutoUpdateAfterNotify_NoticeAndHistoryExclusionsAndOtherErrors(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	resetBackgroundAdminPkgCache(t)

	rec := &recordingNotifier{}
	useNotifier(t, rec)

	prevRunner := newRunner
	newRunner = func() checker.CmdRunner { return &yoloRunner{} }
	t.Cleanup(func() { newRunner = prevRunner })

	var attempted []string
	useExecuteUpdateFn(t, func(_ context.Context, r *checker.UpdateResult, _ checker.CmdRunner, _ *backup.Manager, _ *installer.Installer) (error, bool) {
		attempted = append(attempted, r.App.Name)
		switch r.App.Name {
		case "GoodApp":
			return nil, false
		case "UnhintedPkg":
			return fmt.Errorf("%w; run the update manually", installer.ErrPackageAuthorization), false
		case "BrokenNet":
			return errors.New("network timeout"), false
		default:
			t.Errorf("unexpected install attempt for %s", r.App.Name)
			return nil, false
		}
	})

	tmp := t.TempDir()
	results := []*checker.UpdateResult{
		{
			App:            &app.App{Name: "GoodApp", BundleID: "com.example.good", Path: filepath.Join(tmp, "GoodApp.app")},
			Source:         "sparkle",
			CurrentVersion: "1.0.0",
			LatestVersion:  "1.1.0",
			HasUpdate:      true,
			DownloadURL:    "https://example.com/good.dmg?pkg=ignored",
		},
		{
			App:              &app.App{Name: "HintedPkg", BundleID: "com.example.hinted", Path: filepath.Join(tmp, "HintedPkg.app")},
			Source:           "brew-info",
			CurrentVersion:   "2.0.0",
			LatestVersion:    "2.1.0",
			HasUpdate:        true,
			DownloadURL:      "https://example.com/hinted.dmg",
			InstallerPackage: "hinted.pkg",
		},
		{
			App:            &app.App{Name: "UnhintedPkg", BundleID: "com.example.unhinted", Path: filepath.Join(tmp, "UnhintedPkg.app")},
			Source:         "brew-info",
			CurrentVersion: "3.0.0",
			LatestVersion:  "3.1.0",
			HasUpdate:      true,
			DownloadURL:    "https://example.com/unhinted.dmg",
		},
		{
			App:            &app.App{Name: "BrokenNet", BundleID: "com.example.broken", Path: filepath.Join(tmp, "BrokenNet.app")},
			Source:         "github",
			CurrentVersion: "4.0.0",
			LatestVersion:  "4.1.0",
			HasUpdate:      true,
			DownloadURL:    "https://example.com/broken.zip",
		},
	}

	updated, failed := autoUpdateAfterNotify(context.Background(), &config.Config{YOLOMode: true}, results)
	if strings.Join(attempted, ",") != "GoodApp,UnhintedPkg,BrokenNet" {
		t.Fatalf("attempted = %v, want [GoodApp UnhintedPkg BrokenNet]", attempted)
	}
	if strings.Join(updated, ",") != "GoodApp" {
		t.Fatalf("updated = %v, want [GoodApp]", updated)
	}
	if strings.Join(failed, ",") != "BrokenNet" {
		t.Fatalf("failed = %v, want [BrokenNet]", failed)
	}
	if len(rec.notices) != 1 || rec.notices[0].body != "Updated: GoodApp. Needs attention: BrokenNet" {
		t.Fatalf("notices = %+v, want only GoodApp updated and BrokenNet needing attention", rec.notices)
	}

	entries, err := history.List(history.DefaultPath())
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("history len = %d, want 2 (GoodApp + BrokenNet): %+v", len(entries), entries)
	}
	byName := map[string]history.Entry{}
	for _, e := range entries {
		byName[e.AppName] = e
	}
	if e, ok := byName["GoodApp"]; !ok || !e.Success {
		t.Fatalf("GoodApp history = %+v, want Success=true", e)
	}
	if e, ok := byName["BrokenNet"]; !ok || e.Success {
		t.Fatalf("BrokenNet history = %+v, want Success=false", e)
	}
	if _, ok := byName["HintedPkg"]; ok {
		t.Fatal("pre-skipped HintedPkg must not be in history")
	}
	if _, ok := byName["UnhintedPkg"]; ok {
		t.Fatal("ErrPackageAuthorization UnhintedPkg must not be in history")
	}
	if !results[1].HasUpdate || !results[2].HasUpdate {
		t.Fatal("skipped admin pkg results must remain HasUpdate=true")
	}
}

func TestAutoUpdateSkipReason_AdminPkgAndCache(t *testing.T) {
	resetBackgroundAdminPkgCache(t)
	cfg := &config.Config{}

	backgroundAdminPkgCache.record("com.example.cached", "2.0.0")

	tests := []struct {
		name     string
		result   *checker.UpdateResult
		wantSkip bool
	}{
		{
			name: "hinted InstallerPackage skipped",
			result: &checker.UpdateResult{
				App:              &app.App{BundleID: "com.example.agent"},
				Source:           "brew-info",
				LatestVersion:    "7.1.0",
				DownloadURL:      "https://example.com/agent.dmg",
				InstallerPackage: "agent.pkg",
			},
			wantSkip: true,
		},
		{
			name: "direct pkg URL skipped",
			result: &checker.UpdateResult{
				App:           &app.App{BundleID: "com.example.pkg"},
				Source:        "sparkle",
				LatestVersion: "1.2.0",
				DownloadURL:   "https://example.com/App.PKG?sig=1#top",
			},
			wantSkip: true,
		},
		{
			name: "cached bundle and version skipped",
			result: &checker.UpdateResult{
				App:           &app.App{BundleID: "com.example.cached"},
				Source:        "brew-info",
				LatestVersion: "2.0.0",
				DownloadURL:   "https://example.com/cached.dmg",
			},
			wantSkip: true,
		},
		{
			name: "cached bundle with newer version not skipped",
			result: &checker.UpdateResult{
				App:           &app.App{BundleID: "com.example.cached"},
				Source:        "brew-info",
				LatestVersion: "2.1.0",
				DownloadURL:   "https://example.com/cached.dmg",
			},
			wantSkip: false,
		},
		{
			name: "brew-managed cask not skipped",
			result: &checker.UpdateResult{
				App:              &app.App{BundleID: "com.example.brew", CaskName: "brew-app", InstalledViaBrew: true},
				Source:           "brew-info",
				LatestVersion:    "1.2.0",
				DownloadURL:      "https://example.com/app.pkg",
				InstallerPackage: "app.pkg",
			},
			wantSkip: false,
		},
		{
			name: "dmg URL with pkg in query not skipped",
			result: &checker.UpdateResult{
				App:           &app.App{BundleID: "com.example.dmg"},
				Source:        "github",
				LatestVersion: "1.2.0",
				DownloadURL:   "https://example.com/pkg/app.dmg?pkg=1#file.pkg",
			},
			wantSkip: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reason := autoUpdateSkipReason(tt.result, cfg)
			if gotSkip := reason != ""; gotSkip != tt.wantSkip {
				t.Errorf("autoUpdateSkipReason() = %q (skip=%v), want skip=%v", reason, gotSkip, tt.wantSkip)
			}
		})
	}
}

func TestPerformUpdate_BackgroundVsManualErrPackageAuthorization(t *testing.T) {
	t.Run("background auto mode caches, skips history, returns nil", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		resetBackgroundAdminPkgCache(t)

		useExecuteUpdateFn(t, func(_ context.Context, _ *checker.UpdateResult, _ checker.CmdRunner, _ *backup.Manager, _ *installer.Installer) (error, bool) {
			return fmt.Errorf("%w; run the update manually", installer.ErrPackageAuthorization), false
		})

		cmd := &cobra.Command{}
		var out, errOut bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&errOut)

		inst := installer.New(&checker.MockCmdRunner{}, nil)
		inst.AllowAuthorizationPrompt = false
		r := &checker.UpdateResult{
			App:            &app.App{Name: "Agent", BundleID: "com.example.agent", Path: "/nonexistent/Applications/Agent.app"},
			Source:         "brew-info",
			CurrentVersion: "1.0.0",
			LatestVersion:  "1.1.0",
			HasUpdate:      true,
			DownloadURL:    "https://example.com/agent.dmg",
		}

		if err := performUpdate(cmd, context.Background(), r, &checker.MockCmdRunner{}, nil, inst); err != nil {
			t.Fatalf("performUpdate() error = %v, want nil in background auto mode", err)
		}
		if !backgroundAdminPkgCache.has("com.example.agent", "1.1.0") {
			t.Fatal("expected (bundleID, latestVersion) to be cached")
		}
		entries, err := history.List(history.DefaultPath())
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Fatalf("unexpected history entries in background mode: %+v", entries)
		}
	})

	t.Run("manual mode ignores cache, does not populate cache, preserves error and history", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		resetBackgroundAdminPkgCache(t)

		var called int
		var sawPrompt bool
		useExecuteUpdateFn(t, func(_ context.Context, _ *checker.UpdateResult, _ checker.CmdRunner, _ *backup.Manager, inst *installer.Installer) (error, bool) {
			called++
			sawPrompt = inst != nil && inst.AllowAuthorizationPrompt
			return fmt.Errorf("%w: cancelled", installer.ErrPackageAuthorization), false
		})

		cmd := &cobra.Command{}
		var out, errOut bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&errOut)

		inst := installer.New(&checker.MockCmdRunner{}, nil)
		inst.AllowAuthorizationPrompt = true
		r := &checker.UpdateResult{
			App:              &app.App{Name: "Agent", BundleID: "com.example.agent", Path: "/nonexistent/Applications/Agent.app"},
			Source:           "brew-info",
			CurrentVersion:   "1.0.0",
			LatestVersion:    "1.1.0",
			HasUpdate:        true,
			DownloadURL:      "https://example.com/agent.dmg",
			InstallerPackage: "agent.pkg",
		}

		err := performUpdate(cmd, context.Background(), r, &checker.MockCmdRunner{}, nil, inst)
		if !errors.Is(err, installer.ErrPackageAuthorization) {
			t.Fatalf("performUpdate() error = %v, want ErrPackageAuthorization", err)
		}
		if called != 1 || !sawPrompt {
			t.Fatalf("called=%d sawPrompt=%v, want 1 and true", called, sawPrompt)
		}
		if backgroundAdminPkgCache.has("com.example.agent", "1.1.0") {
			t.Fatal("manual update must not populate backgroundAdminPkgCache")
		}
		entries, listErr := history.List(history.DefaultPath())
		if listErr != nil || len(entries) != 1 || entries[0].Success {
			t.Fatalf("manual history entries = %+v (err=%v), want 1 unsuccessful entry", entries, listErr)
		}
	})
}

func TestRunUpdate_ManualIgnoresPreSkipAndCacheWhileAutoSkips(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("UPDATER_AGENT_MODE", "0")
	resetBackgroundAdminPkgCache(t)

	appPath := filepath.Join(t.TempDir(), "Agent.app")
	withStubbedPipeline(t, []*app.App{
		{
			Name:     "Agent",
			BundleID: "com.example.agent",
			Version:  "1.0.0",
			Path:     appPath,
			CaskName: "agent",
		},
	})
	newRunner = func() checker.CmdRunner {
		return &checker.MultiMockCmdRunner{Responses: map[string]checker.MockResponse{
			"brew info --cask --json=v2 agent": {
				Output: []byte(`{"casks":[{"token":"agent","version":"1.1.0","url":"https://example.com/agent.dmg","artifacts":[{"installer":[{"manual":"agent-1.1.0.pkg"}]}]}]}`),
			},
		}}
	}

	backgroundAdminPkgCache.record("com.example.agent", "1.1.0")

	origAll, origAuto, origDryRun, origDryRunJSON, origBundleID := flagAll, flagAuto, flagDryRun, flagDryRunJSON, flagBundleID
	t.Cleanup(func() {
		flagAll, flagAuto, flagDryRun, flagDryRunJSON, flagBundleID = origAll, origAuto, origDryRun, origDryRunJSON, origBundleID
	})

	var calls int
	var promptEnabled bool
	useExecuteUpdateFn(t, func(_ context.Context, _ *checker.UpdateResult, _ checker.CmdRunner, _ *backup.Manager, inst *installer.Installer) (error, bool) {
		calls++
		promptEnabled = inst != nil && inst.AllowAuthorizationPrompt
		return nil, false
	})

	var out bytes.Buffer
	updateCmd.SetOut(&out)
	updateCmd.SetErr(&bytes.Buffer{})
	updateCmd.SetContext(context.Background())
	t.Cleanup(func() { updateCmd.SetOut(nil); updateCmd.SetErr(nil) })

	flagAll, flagAuto, flagDryRun, flagDryRunJSON, flagBundleID = false, true, false, false, "com.example.agent"
	if err := runUpdate(updateCmd, nil); err != nil {
		t.Fatalf("runUpdate(--auto) error = %v", err)
	}
	if calls != 0 {
		t.Fatalf("runUpdate(--auto) called executeUpdateFn %d times, want 0", calls)
	}
	if !strings.Contains(out.String(), "Skipping Agent") {
		t.Fatalf("runUpdate(--auto) output = %q, want skip line", out.String())
	}

	out.Reset()
	flagAuto, flagDryRun = false, true
	if err := runUpdate(updateCmd, nil); err != nil {
		t.Fatalf("runUpdate(--dry-run) error = %v", err)
	}
	if !strings.Contains(out.String(), "direct install") {
		t.Fatalf("manual dry-run output = %q, want direct install", out.String())
	}

	out.Reset()
	flagAuto, flagDryRun = false, false
	if err := runUpdate(updateCmd, nil); err != nil {
		t.Fatalf("runUpdate(manual) error = %v", err)
	}
	if calls != 1 || !promptEnabled {
		t.Fatalf("manual calls=%d promptEnabled=%v, want 1 and true", calls, promptEnabled)
	}
}

func TestAdminPkgSkipCache_ConcurrentAccess(t *testing.T) {
	cache := newAdminPkgSkipCache()
	var wg sync.WaitGroup
	var addedCount atomic.Int32
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			if cache.record("com.example.shared", "1.0.0") {
				addedCount.Add(1)
			}
			_ = cache.has("com.example.shared", "1.0.0")
			cache.record(fmt.Sprintf("com.example.app%d", id), "2.0.0")
			if !cache.has(fmt.Sprintf("com.example.app%d", id), "2.0.0") {
				t.Errorf("missing recorded key for app%d", id)
			}
		}(i)
	}
	wg.Wait()
	if got := addedCount.Load(); got != 1 {
		t.Fatalf("addedCount for shared key = %d, want 1", got)
	}
}
