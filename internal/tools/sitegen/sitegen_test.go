package main

import (
	"encoding/xml"
	"html"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const repoRoot = "../../.."

func fixtureSnapshot(t *testing.T) *Snapshot {
	t.Helper()
	casks, err := os.ReadFile(filepath.Join("testdata", "cask.json"))
	if err != nil {
		t.Fatal(err)
	}
	analytics, err := os.ReadFile(filepath.Join("testdata", "installs.json"))
	if err != nil {
		t.Fatal(err)
	}
	snap, err := buildSnapshot(casks, analytics, "2026-12-22", 400)
	if err != nil {
		t.Fatal(err)
	}
	return snap
}

func TestBuildSnapshotFromHomebrewFixture(t *testing.T) {
	snap := fixtureSnapshot(t)

	var tokens []string
	byToken := map[string]App{}
	for i := range snap.Apps {
		app := snap.Apps[i]
		tokens = append(tokens, app.Token)
		byToken[app.Token] = app
	}
	want := "visual-studio-code docker-desktop firefox blender telegram"
	if got := strings.Join(tokens, " "); got != want {
		t.Fatalf("apps = %q, want %q (ordered by installs; no @ variants, fonts, pkg installers, or disabled casks)", got, want)
	}
	if snap.CatalogApps != 5 {
		t.Errorf("CatalogApps = %d, want 5", snap.CatalogApps)
	}

	code := byToken["visual-studio-code"]
	if code.Name != "Microsoft Visual Studio Code" || code.Bundle != "Visual Studio Code.app" || code.BundleID != "com.microsoft.VSCode" {
		t.Errorf("visual-studio-code = %+v", code)
	}
	if !code.SelfUpdates || !code.SingleApp || code.Installs != 141365 || code.Host != "update.code.visualstudio.com" {
		t.Errorf("visual-studio-code flags = %+v", code)
	}
	if blender := byToken["blender"]; blender.SelfUpdates || blender.MinMacOS != "13" {
		t.Errorf("blender = %+v, want not self-updating and macOS 13", blender)
	}
	if got := byToken["telegram"].Version; got != "13.5.0" {
		t.Errorf("telegram version = %q, want the text before the comma", got)
	}
	if got := byToken["docker-desktop"].Version; got != "4.103.0" {
		t.Errorf("docker-desktop version = %q, want 4.103.0", got)
	}
	if got := strings.Join(snap.GreedyOnly, ","); got != "Zoom" {
		t.Errorf("GreedyOnly = %q, want Zoom (self-updating, installed from a pkg)", got)
	}
}

func TestUniqueNamesKeepsMostInstalled(t *testing.T) {
	apps := uniqueNames([]App{{Token: "godot", Name: "Godot Engine"}, {Token: "blender", Name: "Blender"}, {Token: "godot-mono", Name: "Godot engine"}})
	if len(apps) != 2 || apps[0].Token != "godot" || apps[1].Token != "blender" {
		t.Errorf("uniqueNames = %+v, want godot and blender", apps)
	}
}

func TestBuildSnapshotRejectsBadInput(t *testing.T) {
	if _, err := buildSnapshot([]byte(`[]`), []byte(`{"items":[]}`), "2026-12-22", 10); err == nil {
		t.Error("empty catalog: want an error")
	}
	if _, err := buildSnapshot([]byte(`{`), []byte(`{"items":[]}`), "2026-12-22", 10); err == nil {
		t.Error("truncated catalog: want an error")
	}
	if _, err := buildSnapshot([]byte(`[]`), []byte(`{"items":[{"cask":"a","count":"x"}]}`), "2026-12-22", 10); err == nil {
		t.Error("non-numeric install count: want an error")
	}
}

func TestMacOSLabel(t *testing.T) {
	cases := map[string]string{"": "", "13": "macOS 13 Ventura", "26": "macOS 26 Tahoe", "99": "macOS 99"}
	for in, want := range cases {
		if got := macOSLabel(in); got != want {
			t.Errorf("macOSLabel(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestBrewUpgradeCommand(t *testing.T) {
	single := &AppPage{App: App{Token: "firefox", SelfUpdates: true, SingleApp: true}}
	if got := single.BrewUpgrade(); got != "brew upgrade --cask firefox" {
		t.Errorf("single self-updating app = %q, want no --greedy on Homebrew 6+", got)
	}
	suite := &AppPage{App: App{Token: "suite", SelfUpdates: true, SingleApp: false}}
	if got := suite.BrewUpgrade(); got != "brew upgrade --cask --greedy suite" {
		t.Errorf("multi-app self-updating cask = %q, want --greedy", got)
	}
	plain := &AppPage{App: App{Token: "blender"}}
	if got := plain.BrewUpgrade(); got != "brew upgrade --cask blender" {
		t.Errorf("plain cask = %q", got)
	}
}

func TestBuildCommittedSite(t *testing.T) {
	out := filepath.Join(t.TempDir(), "dist")
	base := "https://example.test/sub"
	count, err := run(&options{root: repoRoot, out: out, baseURL: base, repo: "example-owner/updater"})
	if err != nil {
		t.Fatal(err)
	}
	snap, err := loadSnapshot(filepath.Join(repoRoot, "site", "data", "casks.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Apps) < 100 {
		t.Fatalf("committed snapshot has %d apps, want at least 100", len(snap.Apps))
	}
	guides, err := filepath.Glob(filepath.Join(repoRoot, "site", "guides", "*.html"))
	if err != nil {
		t.Fatal(err)
	}
	if want := len(snap.Apps) + len(guides) + 4; count != want {
		t.Fatalf("pages = %d, want %d (apps, guides, home, two indexes, 404)", count, want)
	}

	owner, err := repoFromModule(repoRoot)
	if err != nil {
		t.Fatal(err)
	}
	owner, _, _ = strings.Cut(owner, "/")

	titlePattern := regexp.MustCompile(`<title>([^<]*)</title>`)
	canonicalPattern := regexp.MustCompile(`<link rel="canonical" href="([^"]+)">`)
	descPattern := regexp.MustCompile(`<meta name="description" content="([^"]*)">`)
	titles := map[string]string{}
	canonicals := map[string]bool{}
	err = filepath.WalkDir(out, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".html") {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		page := string(data)
		rel, err := filepath.Rel(out, path)
		if err != nil {
			return err
		}
		if n := strings.Count(page, "<h1"); n != 1 {
			t.Errorf("%s has %d h1 elements, want 1", rel, n)
		}
		if strings.Contains(page, owner) {
			t.Errorf("%s contains the module owner; the repository must come from -repo", rel)
		}
		if strings.Contains(page, "localhost") {
			t.Errorf("%s mentions localhost", rel)
		}
		title := titlePattern.FindStringSubmatch(page)
		if title == nil || strings.TrimSpace(title[1]) == "" {
			t.Errorf("%s has no title", rel)
			return nil
		}
		if other, dup := titles[title[1]]; dup {
			t.Errorf("%s and %s share the title %q", rel, other, title[1])
		}
		titles[title[1]] = rel
		desc := descPattern.FindStringSubmatch(page)
		if desc == nil || len(desc[1]) < 50 {
			t.Errorf("%s has no usable meta description", rel)
		}
		if rel == "404.html" {
			if !strings.Contains(page, `<meta name="robots" content="noindex">`) {
				t.Errorf("404.html must be noindex")
			}
			return nil
		}
		canonical := canonicalPattern.FindStringSubmatch(page)
		if canonical == nil {
			t.Errorf("%s has no canonical link", rel)
			return nil
		}
		canonicals[html.UnescapeString(canonical[1])] = true
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	home, err := os.ReadFile(filepath.Join(out, "index.html"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"brew install --cask example-owner/tap/updater",
		"https://github.com/example-owner/updater/releases/latest",
		`href="/sub/apps/"`,
		`"@type":"SoftwareApplication"`,
	} {
		if !strings.Contains(string(home), want) {
			t.Errorf("home page is missing %q", want)
		}
	}

	var set struct {
		URLs []struct {
			Loc     string `xml:"loc"`
			LastMod string `xml:"lastmod"`
		} `xml:"url"`
	}
	data, err := os.ReadFile(filepath.Join(out, "sitemap.xml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := xml.Unmarshal(data, &set); err != nil {
		t.Fatal(err)
	}
	if len(set.URLs) != count-1 {
		t.Errorf("sitemap has %d URLs, want %d (every page except 404)", len(set.URLs), count-1)
	}
	for _, entry := range set.URLs {
		if !strings.HasPrefix(entry.Loc, base+"/") {
			t.Errorf("sitemap URL %q is not under %s", entry.Loc, base)
		}
		if !canonicals[entry.Loc] {
			t.Errorf("sitemap URL %q is not the canonical of any page", entry.Loc)
		}
		if entry.LastMod == "" {
			t.Errorf("sitemap URL %q has no lastmod", entry.Loc)
		}
	}
	robots, err := os.ReadFile(filepath.Join(out, "robots.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(robots), "Sitemap: "+base+"/sitemap.xml") {
		t.Errorf("robots.txt = %q", robots)
	}
	for _, asset := range []string{"og.png", "panel-light.png", "panel-dark.png", "icon-32.png"} {
		if _, err := os.Stat(filepath.Join(out, "assets", asset)); err != nil {
			t.Errorf("missing asset %s", asset)
		}
	}
}

func TestCheckLinksReportsMissingTarget(t *testing.T) {
	out := t.TempDir()
	site := &Site{Prefix: "/sub"}
	page := `<a href="/sub/ok/">ok</a><a href="/sub/gone/">gone</a><a href="/elsewhere/">out</a><a href="https://example.test/">ext</a><a href="#top">top</a>`
	if err := writeFile(filepath.Join(out, "index.html"), []byte(page)); err != nil {
		t.Fatal(err)
	}
	if err := writeFile(filepath.Join(out, "ok", "index.html"), []byte("ok")); err != nil {
		t.Fatal(err)
	}
	err := checkLinks(site, out)
	if err == nil {
		t.Fatal("want an error for the missing and out-of-prefix links")
	}
	for _, want := range []string{"/sub/gone/", "/elsewhere/"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not name %s", err, want)
		}
	}
	if strings.Contains(err.Error(), "/sub/ok/") {
		t.Errorf("error %q names a link that resolves", err)
	}
}

func TestParseGuideRequiresHeader(t *testing.T) {
	dir := t.TempDir()
	good := filepath.Join(dir, "good.html")
	if err := os.WriteFile(good, []byte("title: T\ndescription: D\nupdated: 2026-12-22\n---\n<p>x</p>\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	guide, err := parseGuide(good)
	if err != nil {
		t.Fatal(err)
	}
	if guide.Slug != "good" || guide.Path != "/guides/good/" || guide.Title != "T" {
		t.Errorf("guide = %+v", guide)
	}
	for name, body := range map[string]string{
		"no-rule.html":  "title: T\ndescription: D\nupdated: 2026-12-22\n<p>x</p>\n",
		"no-date.html":  "title: T\ndescription: D\n---\n<p>x</p>\n",
		"bad-date.html": "title: T\ndescription: D\nupdated: yesterday\n---\n<p>x</p>\n",
	} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := parseGuide(path); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func TestNewSiteRejectsBadConfig(t *testing.T) {
	snap := fixtureSnapshot(t)
	if _, err := newSite("example.test/sub", "a/b", snap, nil, ""); err == nil {
		t.Error("relative base URL: want an error")
	}
	if _, err := newSite("https://example.test", "nameonly", snap, nil, ""); err == nil {
		t.Error("repository without an owner: want an error")
	}
	dup := *snap
	dup.Apps = append(append([]App{}, snap.Apps...), snap.Apps[0])
	if _, err := newSite("https://example.test", "a/b", &dup, nil, ""); err == nil {
		t.Error("duplicate token: want an error")
	}
	twin := snap.Apps[0]
	twin.Token += "-mono"
	dup.Apps = append(append([]App{}, snap.Apps...), twin)
	if _, err := newSite("https://example.test", "a/b", &dup, nil, ""); err == nil {
		t.Error("two apps with one name: want an error")
	}
	site, err := newSite("https://example.test/", "a/b", snap, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if site.Prefix != "" || site.Abs("/apps/") != "https://example.test/apps/" || site.URL("/apps/") != "/apps/" {
		t.Errorf("root site: prefix %q abs %q url %q", site.Prefix, site.Abs("/apps/"), site.URL("/apps/"))
	}
	if site.SelfCount != 4 || site.SelfPercent != 80 {
		t.Errorf("self-updating = %d (%d%%), want 4 (80%%)", site.SelfCount, site.SelfPercent)
	}
}

func TestGroupDigits(t *testing.T) {
	cases := map[int]string{0: "0", 999: "999", 1000: "1,000", 68580: "68,580", 1234567: "1,234,567"}
	for in, want := range cases {
		if got := groupDigits(in); got != want {
			t.Errorf("groupDigits(%d) = %q, want %q", in, got, want)
		}
	}
}
