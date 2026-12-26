package updater

import (
	"errors"
	"fmt"
	"testing"

	"github.com/lu-zhengda/updater/internal/app"
	"github.com/lu-zhengda/updater/internal/checker"
	"github.com/lu-zhengda/updater/internal/config"
)

func TestNestedFeedRoutingProperty(t *testing.T) {
	for _, key := range []string{"", " ", "a2V5"} {
		a := electronGitHubBundle(t, "https://example.org/feed.xml", key)
		for _, kind := range []config.SourceOverrideKind{"", "github", "brew", "sparkle", "github", ""} {
			cfg := &config.Config{}
			if kind != "" {
				cfg.SourceOverrides = map[string]*config.SourceOverrideConfig{a.BundleID: {Kind: kind, Repo: "example/desktop", Cask: "desktop", AppcastURL: "https://example.org/override"}}
			}
			applyExplicitSourceOverrides([]*app.App{a}, cfg)
			for _, missing := range []bool{false, true} {
				fail := errors.New("status 403")
				if missing {
					fail = fmt.Errorf("private repo: %w", checker.ErrGitHubReleaseNotFound)
				}
				accept := func(*app.App) bool { return true }
				gh := &mockChecker{name: "github", canCheck: accept, err: fail}
				feed := &mockChecker{name: "sparkle", canCheck: accept, result: &checker.UpdateResult{Source: "sparkle", LatestVersion: "4", HasUpdate: true}}
				brew := &mockChecker{name: "brew-info", canCheck: accept, result: &checker.UpdateResult{Source: "brew-info", LatestVersion: "5", HasUpdate: true}}
				want := "github"
				switch {
				case kind == "brew":
					want = "brew-info"
				case kind == "sparkle" || kind == "" && (key == "a2V5" || missing):
					want = "sparkle"
				}
				for _, order := range [][]checker.Checker{{gh, brew, feed}, {feed, brew, gh}, {brew, gh, feed}} {
					results := CheckAll(t.Context(), []*app.App{a}, order, 1)
					if len(results) != 1 || results[0].Source != want || results[0].Failed() != (want == "github") || results[0].SourceOverrideActive != (kind != "") {
						t.Fatalf("key=%q override=%q 404=%t: want %s, got %v", key, kind, missing, want, results)
					}
					if feed.result.App != nil || brew.result.App != nil || feed.result.SourceOverrideActive || brew.result.SourceOverrideActive {
						t.Fatal("shared result mutated")
					}
				}
			}
		}
	}
}
