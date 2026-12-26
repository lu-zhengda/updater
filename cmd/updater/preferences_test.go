package main

import (
	"context"
	"io"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/lu-zhengda/updater/internal/app"
	"github.com/lu-zhengda/updater/internal/backup"
	"github.com/lu-zhengda/updater/internal/checker"
	"github.com/lu-zhengda/updater/internal/config"
	"github.com/lu-zhengda/updater/internal/installer"
	"github.com/spf13/cobra"
)

func TestScheduledCheckHonorsNewPreferences(t *testing.T) {
	const id = "npm.global.widget"
	for _, action := range []string{"none", "pin", "ignore", "disable", "manual", "notify-only"} {
		t.Run(action, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			path := config.DefaultPath()
			if err := (&config.Config{YOLOMode: true}).Save(path); err != nil {
				t.Fatal(err)
			}
			withStubbedPipeline(t, nil)
			newRunner = func() checker.CmdRunner {
				return &checker.MockCmdRunner{Output: []byte(`{"widget":{"latest":"1.1.0"}}`)}
			}
			discoverAll = func(context.Context, *config.Config, checker.CmdRunner) ([]*app.App, error) {
				_, err := config.Update(path, func(c *config.Config) {
					switch action {
					case "pin":
						c.Pin(id)
					case "ignore":
						c.Ignore(id)
					case "disable":
						c.YOLOMode = false
					case "manual", "notify-only":
						c.SetPolicy(id, action)
					}
				})
				return []*app.App{{Name: "widget", NpmPackage: "widget", BundleID: id, Source: app.SourceNpm, Version: "1.0.0"}}, err
			}
			notices := &recordingNotifier{}
			useNotifier(t, notices)
			calls := 0
			useExecuteUpdateFn(t, func(context.Context, *checker.UpdateResult, checker.CmdRunner, *backup.Manager, *installer.Installer) (error, bool) {
				calls++
				return nil, false
			})
			cmd := &cobra.Command{}
			cmd.SetOut(io.Discard)
			cmd.SetContext(t.Context())
			if err := runNotify(cmd, nil); err != nil {
				t.Fatal(err)
			}
			if (calls == 1) != (action == "none") || calls > 1 || (len(notices.notices) == 0) != (action == "pin" || action == "ignore") {
				t.Fatalf("after %s: installs=%d notifications=%d", action, calls, len(notices.notices))
			}
		})
	}
}

func TestDoctorPreservesChangedMappings(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	const id = "org.example.widget"
	stale := &config.Config{GitHubMappings: map[string]string{id: "old/repo"}, CaskMappings: map[string]string{id: "old"}}
	stale.SetPolicy(id, config.PolicyAuto)
	stale.Pin(id)
	fix := validateConfigMappings(stale, nil)[0].fixFn
	latest := &config.Config{GitHubMappings: map[string]string{id: "new/repo"}, CaskMappings: map[string]string{id: "new"}}
	latest.SetPolicy(id, config.PolicyManual)
	latest.Pin(id)
	if err := latest.Save(config.DefaultPath()); err != nil {
		t.Fatal(err)
	}
	result := fix()
	got, err := config.Load(config.DefaultPath())
	if err != nil || got.GitHubMappings[id] != "new/repo" || got.CaskMappings[id] != "new" || got.Policy(id) != config.PolicyManual || got.IsPinned(id) || result != "removed 1 stale entry" {
		t.Fatalf("fix removed a newer value: %s, err=%v", result, err)
	}
}

func TestNotificationTruncationPreservesUTF8(t *testing.T) {
	for _, char := range []string{"ø", "新", "📦"} {
		for n := 193; n <= 200; n++ {
			name := strings.Repeat("a", n) + strings.Repeat(char, 8)
			body := buildNotificationBody([]*checker.UpdateResult{{App: &app.App{Name: name}}})
			if !utf8.ValidString(body) || len(body) > 200 || !strings.HasSuffix(body, "...") {
				t.Fatalf("cut %q at byte %d: %q", char, n, body)
			}
		}
	}
}

func TestUIRefreshReloadsPreferences(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	alpha := &app.App{Name: "Alpha", BundleID: "com.example.alpha", Source: app.SourceGitHub}
	beta := &app.App{Name: "Beta", BundleID: "com.example.beta", Source: app.SourceGitHub}
	withStubbedPipeline(t, []*app.App{alpha, beta})
	path := config.DefaultPath()
	load := uiLoader(path, newRunner())
	first, err := load(t.Context())
	if err != nil || len(first.Apps) != 2 {
		t.Fatalf("initial load: %+v, %v", first, err)
	}
	if _, err = config.Update(path, func(c *config.Config) { c.Ignore(alpha.BundleID); c.Pin(beta.BundleID) }); err != nil {
		t.Fatal(err)
	}
	next, err := load(t.Context())
	if err != nil || len(next.Apps) != 1 || next.Apps[0] != beta || !next.PinnedIDs[beta.BundleID] || first.PinnedIDs[beta.BundleID] {
		t.Fatalf("refreshed rows: %+v, %v", next, err)
	}
}
