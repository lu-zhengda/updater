package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"html/template"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type Site struct {
	BaseURL     string
	Prefix      string
	Owner       string
	Repo        string
	RepoURL     string
	ReleasesURL string
	IssuesURL   string
	Install     string
	Family      []Sibling
	Checked     time.Time
	CatalogApps int
	Apps        []*AppPage
	Guides      []*Guide
	SelfCount   int
	SelfPercent int
	GreedyOnly  []string
	CSS         template.CSS
}

type Sibling struct {
	Name    string
	Tagline string
	URL     string
	Install string
}

type AppPage struct {
	App
	Rank    int
	Path    string
	Related []*AppPage
}

type Guide struct {
	Slug    string
	Title   string
	Desc    string
	Updated time.Time
	Path    string
	body    string
}

type Meta struct {
	Path    string
	Title   string
	Desc    string
	Type    string
	JSONLD  []template.JS
	NoIndex bool
}

type View struct {
	Site  *Site
	Meta  Meta
	App   *AppPage
	Guide *Guide
	FAQ   []QA
}

func (a *AppPage) Short() string {
	return strings.TrimSuffix(a.Bundle, ".app")
}

func (a *AppPage) MacOS() string {
	return macOSLabel(a.MinMacOS)
}

func (a *AppPage) NeedsGreedy() bool {
	return a.SelfUpdates && !a.SingleApp
}

func (a *AppPage) BrewUpgrade() string {
	if a.NeedsGreedy() {
		return "brew upgrade --cask --greedy " + a.Token
	}
	return "brew upgrade --cask " + a.Token
}

func (a *AppPage) VersionCommand() string {
	return fmt.Sprintf("defaults read %q CFBundleShortVersionString", "/Applications/"+a.Bundle+"/Contents/Info")
}

func (a *AppPage) UpdaterCommand() string {
	return fmt.Sprintf("updater update %q", a.Short())
}

func (s *Site) CheckedISO() string {
	return s.Checked.Format("2006-01-02")
}

func (s *Site) CheckedHuman() string {
	return s.Checked.Format("January 2, 2006")
}

func (s *Site) Top(n int) []*AppPage {
	if n > len(s.Apps) {
		n = len(s.Apps)
	}
	return s.Apps[:n]
}

func (s *Site) URL(path string) string {
	return s.Prefix + path
}

func (s *Site) Abs(path string) string {
	return s.BaseURL + path
}

func newSite(baseURL, repoSlug string, snap *Snapshot, guides []*Guide, css string) (*Site, error) {
	base, err := url.Parse(strings.TrimRight(baseURL, "/"))
	if err != nil || base.Scheme == "" || base.Host == "" {
		return nil, fmt.Errorf("base URL %q must be absolute, for example https://example.com/updater", baseURL)
	}
	owner, repo, ok := strings.Cut(repoSlug, "/")
	if !ok || owner == "" || repo == "" || strings.Contains(repo, "/") {
		return nil, fmt.Errorf("repository %q must look like owner/name", repoSlug)
	}
	checked, err := time.Parse("2006-01-02", snap.Checked)
	if err != nil {
		return nil, fmt.Errorf("snapshot date %q: %w", snap.Checked, err)
	}
	if len(snap.Apps) == 0 {
		return nil, fmt.Errorf("snapshot has no apps")
	}
	repoURL := "https://github.com/" + owner + "/" + repo
	site := &Site{
		BaseURL:     base.String(),
		Prefix:      strings.TrimRight(base.Path, "/"),
		Owner:       owner,
		Repo:        repo,
		RepoURL:     repoURL,
		ReleasesURL: repoURL + "/releases/latest",
		IssuesURL:   repoURL + "/issues",
		Install:     "brew install --cask " + owner + "/tap/" + repo,
		Family: []Sibling{
			{
				Name:    "Fold",
				Tagline: "Clipboard history that stays on your Mac.",
				URL:     "https://github.com/" + owner + "/fold",
				Install: "brew install --cask " + owner + "/tap/fold",
			},
			{
				Name:    "Toggle",
				Tagline: "One-tap system switches in the menu bar.",
				URL:     "https://github.com/" + owner + "/toggle",
				Install: "brew install --cask " + owner + "/tap/toggle",
			},
		},
		Checked:     checked,
		CatalogApps: snap.CatalogApps,
		GreedyOnly:  snap.GreedyOnly,
		Guides:      guides,
		CSS:         template.CSS(css),
	}
	seen := make(map[string]bool, 2*len(snap.Apps))
	for i := range snap.Apps {
		app := snap.Apps[i]
		if app.Token == "" || app.Name == "" || app.Version == "" || app.Bundle == "" {
			return nil, fmt.Errorf("snapshot app %d (%q) is missing a token, name, version, or bundle", i, app.Token)
		}
		name := "name:" + strings.ToLower(app.Name)
		if seen[app.Token] || seen[name] {
			return nil, fmt.Errorf("snapshot lists %s (%s) twice", app.Token, app.Name)
		}
		seen[app.Token], seen[name] = true, true
		page := &AppPage{App: app, Rank: i + 1, Path: "/apps/" + app.Token + "/"}
		site.Apps = append(site.Apps, page)
		if app.SelfUpdates {
			site.SelfCount++
		}
	}
	site.SelfPercent = (site.SelfCount*100 + len(site.Apps)/2) / len(site.Apps)
	for i, page := range site.Apps {
		page.Related = related(site.Apps, i, 6)
	}
	return site, nil
}

func related(apps []*AppPage, index, count int) []*AppPage {
	out := make([]*AppPage, 0, count)
	for offset := 1; len(out) < count && offset < len(apps); offset++ {
		if after := index + offset; after < len(apps) {
			out = append(out, apps[after])
		}
		if before := index - offset; before >= 0 && len(out) < count {
			out = append(out, apps[before])
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Rank < out[j].Rank })
	return out
}

func loadSnapshot(path string) (*Snapshot, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var snap Snapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &snap, nil
}

func writeSnapshot(path string, snap *Snapshot) error {
	data, err := json.MarshalIndent(snap, "", " ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}

func loadGuides(dir string) ([]*Guide, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.html"))
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	guides := make([]*Guide, 0, len(files))
	for _, file := range files {
		guide, err := parseGuide(file)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		guides = append(guides, guide)
	}
	sort.SliceStable(guides, func(i, j int) bool { return guides[i].Updated.After(guides[j].Updated) })
	return guides, nil
}

func parseGuide(file string) (*Guide, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	head, body, ok := strings.Cut(string(data), "\n---\n")
	if !ok {
		return nil, fmt.Errorf("missing the --- line that ends the header")
	}
	guide := &Guide{Slug: strings.TrimSuffix(filepath.Base(file), ".html"), body: body}
	scanner := bufio.NewScanner(strings.NewReader(head))
	for scanner.Scan() {
		key, value, found := strings.Cut(scanner.Text(), ":")
		if !found {
			continue
		}
		value = strings.TrimSpace(value)
		switch strings.TrimSpace(key) {
		case "title":
			guide.Title = value
		case "description":
			guide.Desc = value
		case "updated":
			guide.Updated, err = time.Parse("2006-01-02", value)
			if err != nil {
				return nil, fmt.Errorf("updated %q: %w", value, err)
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if guide.Title == "" || guide.Desc == "" || guide.Updated.IsZero() {
		return nil, fmt.Errorf("header needs title, description, and updated")
	}
	guide.Path = "/guides/" + guide.Slug + "/"
	return guide, nil
}

func repoFromModule(root string) (string, error) {
	data, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(data), "\n") {
		module, ok := strings.CutPrefix(strings.TrimSpace(line), "module github.com/")
		if ok && strings.Count(module, "/") == 1 {
			return module, nil
		}
	}
	return "", fmt.Errorf("go.mod has no github.com/owner/name module line")
}
