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

func TestSparkleArtifactIgnoresUnrelatedQueryValues(t *testing.T) {
	arch := architecture.Native()
	other := "arm64"
	if arch == "arm64" {
		other = "amd64"
	}
	generic := sparkleItem{Version: "3", Enclosure: sparkleEnclosure{URL: "https://example.org/download?from=" + other}}
	if got := findBestItem([]sparkleItem{generic}, "26"); got != generic {
		t.Errorf("tracking parameter excluded a generic download")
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

func TestSparkleQueryOnlyArchitecture(t *testing.T) {
	native, other := "arm64", "x86_64"
	if architecture.Native() != native {
		native, other = other, native
	}
	for _, query := range []string{"arch=%s", "architecture=%s", "file=App-%s.zip", "filename=App-%s.dmg", "platform=mac-%s", "cpu=%s", "platform=mac&cpu=%s"} {
		url := "https://example.org/download?from=" + native + "&" + query
		want := fmt.Sprintf(url, native)
		items := []sparkleItem{
			{Version: "3", Enclosure: sparkleEnclosure{URL: fmt.Sprintf(url, other)}},
			{Version: "3", Enclosure: sparkleEnclosure{URL: want}},
			{Version: "3", Enclosure: sparkleEnclosure{URL: "https://example.org/download"}},
		}
		if got := findBestItem(items[:1], "26"); got.Version != "" {
			t.Errorf("offered incompatible download %q", got.Enclosure.URL)
		}
		for range len(items) {
			if got := findBestItem(items, "26"); got.Enclosure.URL != want {
				t.Errorf("selected %q, want %s", got.Enclosure.URL, want)
			}
			items = append(items[1:], items[0])
		}
	}
}

func TestSparkleCompatibleBuildOrder(t *testing.T) {
	for _, osVersion := range []string{"26", "26.0", "26.0.0"} {
		for _, minimum := range []string{"26", "26.0", "26.0.0"} {
			items := []sparkleItem{
				{Version: "100", ShortVersionString: "2.1", MinSystemVersion: minimum},
				{Version: "102", ShortVersionString: "2.2", MinSystemVersion: "26.1"},
				{Version: "103", ShortVersionString: "2.3", MaxSystemVersion: "25.9"},
				{Version: "101", ShortVersionString: "2.1", MinSystemVersion: minimum},
			}
			for range len(items) {
				if got := findBestItem(items, osVersion); got.Version != "101" {
					t.Fatalf("macOS %s, floor %s: selected build %q, want 101", osVersion, minimum, got.Version)
				}
				items = append(items[1:], items[0])
			}
		}
	}
}

func FuzzMacArtifactSelection(f *testing.F) {
	for _, order := range []uint8{0, 1, 2, 3, 4, 5} {
		f.Add(order, uint16(7))
	}
	f.Fuzz(func(t *testing.T, order uint8, build uint16) {
		arch, other := architecture.Native(), "amd64"
		if arch == "amd64" {
			other = "arm64"
		}
		name := fmt.Sprintf("Widget-%d-%s.dmg", build, arch)
		want := GitHubAsset{Name: name, DownloadURL: "https://example.org/" + name, Digest: fmt.Sprintf("sha256:%064x", build)}
		assets := []GitHubAsset{want, {Name: "Other-" + other + ".dmg"}, {Name: "Widget-universal.pkg"}, {Name: "Widget-win-" + arch + ".zip"}, {Name: "Widget.zip"}}
		n := int(order) % len(assets)
		assets = append(assets[n:], assets[:n]...)
		if order&1 != 0 {
			slices.Reverse(assets)
		}
		if got := findMacAsset(assets); got != want {
			t.Fatalf("asset %+v, want %+v", got, want)
		}

		files := "version: 2.0\nfiles:\n"
		for _, asset := range assets {
			if asset.Name == "Widget-win-"+arch+".zip" {
				continue
			}
			files += fmt.Sprintf("  - url: %s\n    sha512: %s\n", asset.Name, asset.Name)
		}
		a := &app.App{Source: app.SourceElectron, Version: "1.0", ElectronUpdateURL: "https://example.org"}
		r, err := NewElectronChecker(vendorTestClient(files, 200, nil)).Check(t.Context(), a)
		if err != nil || r.DownloadURL != want.DownloadURL || r.DownloadDigest != "sha512:"+name {
			t.Fatalf("wrong Electron asset or digest: %+v, %v", r, err)
		}
	})
}

func TestPackageMetadataProperties(t *testing.T) {
	for i := 1; i <= 25; i++ {
		short := fmt.Sprintf("26.%d.5", i)
		build := fmt.Sprintf("26%d.5.7", i)
		if got := caskInstalledVersion(short, build, short+".8"); got != short+".7" {
			t.Fatalf("revision lost: %s", got)
		}
		if got := caskInstalledVersion(short, "99999", short); got != short {
			t.Fatalf("compared release to build: %s", got)
		}
		for _, raw := range []string{short, fmt.Sprintf("%q", short), fmt.Sprintf(`["0.1",%q,""]`, short)} {
			c := NewNpmChecker(&MockCmdRunner{Output: []byte(raw)})
			if got, err := c.viewLatestVersion(t.Context(), "widget"); err != nil || got != short {
				t.Fatalf("%q: %q %v", raw, got, err)
			}
		}
		appName := fmt.Sprintf("Widget%d", i)
		a := &app.App{Name: appName, Path: "/Applications/" + appName + ".app", BundleID: "org.example." + appName}
		for _, suffix := range []string{"", " Pro", "2"} {
			catalog := fmt.Sprintf(`{"casks":[{"token":"widget","artifacts":[{"app":[%q]}]}]}`, appName+suffix+".app")
			if caskMatchesApp([]byte(catalog), a) != (suffix == "") {
				t.Fatalf("wrong cask match for %s", catalog)
			}
		}
	}
}
