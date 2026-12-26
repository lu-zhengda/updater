package checker

import (
	"fmt"
	"slices"
	"testing"

	"github.com/lu-zhengda/updater/internal/app"
	"github.com/lu-zhengda/updater/internal/architecture"
)

func TestOutdatedRespectsPackageKindAndTap(t *testing.T) {
	for _, names := range [][]string{{"widget", "alice/tap/widget", "bob/tap/widget"}, {"bob/tap/widget", "alice/tap/widget", "widget"}} {
		data := fmt.Sprintf(`{"formulae":[{"name":"widget","current_version":"9"}],"casks":[{"name":%q,"current_version":"2"},{"name":%q,"current_version":"3"},{"name":%q,"current_version":"4"}]}`, names[0], names[1], names[2])
		runner := &MockCmdRunner{Output: []byte(data)}
		c := NewBrewChecker(runner)
		for i, name := range names {
			r, err := c.Check(t.Context(), &app.App{Version: "1", CaskName: name, InstalledViaBrew: true})
			if err != nil || r.LatestVersion != fmt.Sprint(i+2) {
				t.Errorf("cask %q: got %+v, %v, want %d", name, r, err, i+2)
			}
		}
	}
}

func TestMissingCatalogDataIsNotCurrent(t *testing.T) {
	for _, data := range []string{"null", "{}", `{"error":"unavailable"}`, `{"casks":null}`, `[{"name":"fixture"}]`} {
		runner := &MockCmdRunner{Output: []byte(data)}
		for _, c := range []Checker{NewBrewChecker(runner), NewBrewFormulaChecker(runner)} {
			r, err := c.Check(t.Context(), &app.App{Version: "1", CaskName: "fixture", FormulaName: "fixture"})
			if err == nil && !r.Failed() {
				t.Errorf("%s reported %q as current", c.Name(), data)
			}
		}
	}
	for _, data := range []string{"null", "{}", `{"tag_name":" "}`, `{"tag_name":"v"}`} {
		c := NewGitHubChecker(vendorTestClient(data, 200, nil), "https://example.org", "")
		r, err := c.Check(t.Context(), &app.App{Version: "1", GitHubRepo: "org/app"})
		if err == nil && !r.Failed() {
			t.Errorf("GitHub reported %q as current", data)
		}
	}
}

func TestMASAmbiguousNamesNeverPickAnArbitraryID(t *testing.T) {
	for _, pair := range [][2]string{{"Notes Pro", "Notes Lite"}, {"Notes", "NOTES"}} {
		lines := []string{"12 " + pair[0] + " (1 -> 2)\n", "13 " + pair[1] + " (1 -> 3)\n"}
		for range 2 {
			for _, batched := range []bool{false, true} {
				c := NewMASChecker(&MockCmdRunner{Output: []byte(lines[0] + lines[1])})
				a := &app.App{Name: "Notes", Version: "1", Source: app.SourceMAS}
				if batched {
					c.PrepareApps([]*app.App{a})
				}
				r, err := c.Check(t.Context(), a)
				if err != nil || !r.Failed() || r.HasUpdate || a.MASID != "" {
					t.Errorf("%v batched=%v matched %q: %+v, %v", pair, batched, a.MASID, r, err)
				}
			}
			slices.Reverse(lines)
		}
	}
}

func TestSparkleArtifactIgnoresQueryArchitecture(t *testing.T) {
	arch := architecture.Native()
	other := "arm64"
	if arch == "arm64" {
		other = "amd64"
	}
	items := []sparkleItem{
		{Version: "3", Enclosure: sparkleEnclosure{URL: "https://example.org/App-" + other + ".zip?from=" + arch}},
		{Version: "2", Enclosure: sparkleEnclosure{URL: "https://example.org/App-" + arch + ".zip"}},
	}
	for range 2 {
		if got := findBestItem(items, "26"); got.Version != "2" {
			t.Errorf("selected %s", got.Enclosure.URL)
		}
		slices.Reverse(items)
	}
}
