package main

import (
	"encoding/json"
	"fmt"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
)

type App struct {
	Token       string `json:"token"`
	Name        string `json:"name"`
	Desc        string `json:"desc"`
	Homepage    string `json:"homepage"`
	Version     string `json:"version"`
	SelfUpdates bool   `json:"self_updates"`
	SingleApp   bool   `json:"single_app"`
	MinMacOS    string `json:"min_macos,omitempty"`
	BundleID    string `json:"bundle_id,omitempty"`
	Bundle      string `json:"bundle,omitempty"`
	Host        string `json:"download_host,omitempty"`
	Installs    int    `json:"installs"`
	Deprecated  bool   `json:"deprecated,omitempty"`
}

type Snapshot struct {
	Checked     string   `json:"checked"`
	Source      string   `json:"source"`
	CatalogApps int      `json:"catalog_apps"`
	GreedyOnly  []string `json:"greedy_only"`
	Apps        []App    `json:"apps"`
}

type rawCask struct {
	Token       string                       `json:"token"`
	Name        []string                     `json:"name"`
	Desc        string                       `json:"desc"`
	Homepage    string                       `json:"homepage"`
	URL         string                       `json:"url"`
	Version     string                       `json:"version"`
	AutoUpdates *bool                        `json:"auto_updates"`
	Deprecated  bool                         `json:"deprecated"`
	Disabled    bool                         `json:"disabled"`
	DependsOn   map[string]json.RawMessage   `json:"depends_on"`
	Artifacts   []map[string]json.RawMessage `json:"artifacts"`
}

type rawAnalytics struct {
	Items []struct {
		Cask  string `json:"cask"`
		Count string `json:"count"`
	} `json:"items"`
}

const greedyExamples = 8

var macOSNames = map[string]string{
	"10.13": "High Sierra",
	"10.14": "Mojave",
	"10.15": "Catalina",
	"11":    "Big Sur",
	"12":    "Monterey",
	"13":    "Ventura",
	"14":    "Sonoma",
	"15":    "Sequoia",
	"26":    "Tahoe",
}

func buildSnapshot(caskJSON, analyticsJSON []byte, checked string, limit int) (*Snapshot, error) {
	var casks []rawCask
	if err := json.Unmarshal(caskJSON, &casks); err != nil {
		return nil, fmt.Errorf("cask catalog: %w", err)
	}
	var analytics rawAnalytics
	if err := json.Unmarshal(analyticsJSON, &analytics); err != nil {
		return nil, fmt.Errorf("cask analytics: %w", err)
	}
	installs := make(map[string]int, len(analytics.Items))
	for _, item := range analytics.Items {
		n, err := strconv.Atoi(strings.ReplaceAll(item.Count, ",", ""))
		if err != nil {
			return nil, fmt.Errorf("cask analytics: count %q for %s: %w", item.Count, item.Cask, err)
		}
		installs[item.Cask] = n
	}

	type ranked struct {
		name     string
		installs int
	}
	var greedy []ranked
	apps := make([]App, 0, len(casks))
	for i := range casks {
		cask := &casks[i]
		if needsGreedy(cask) {
			greedy = append(greedy, ranked{strings.TrimSpace(cask.Name[0]), installs[cask.Token]})
		}
		app, ok := appFromCask(cask)
		if !ok {
			continue
		}
		app.Installs = installs[cask.Token]
		apps = append(apps, app)
	}
	if len(apps) == 0 {
		return nil, fmt.Errorf("cask catalog: no app casks in %d entries", len(casks))
	}
	total := len(apps)
	sort.SliceStable(apps, func(i, j int) bool {
		if apps[i].Installs != apps[j].Installs {
			return apps[i].Installs > apps[j].Installs
		}
		return apps[i].Token < apps[j].Token
	})
	apps = uniqueNames(apps)
	if limit > 0 && len(apps) > limit {
		apps = apps[:limit]
	}
	sort.SliceStable(greedy, func(i, j int) bool { return greedy[i].installs > greedy[j].installs })
	if len(greedy) > greedyExamples {
		greedy = greedy[:greedyExamples]
	}
	names := make([]string, 0, len(greedy))
	for _, item := range greedy {
		names = append(names, item.name)
	}
	return &Snapshot{
		Checked:     checked,
		Source:      caskCatalogURL,
		CatalogApps: total,
		GreedyOnly:  names,
		Apps:        apps,
	}, nil
}

func uniqueNames(apps []App) []App {
	seen := make(map[string]bool, len(apps))
	out := apps[:0]
	for i := range apps {
		key := strings.ToLower(apps[i].Name)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, apps[i])
	}
	return out
}

func needsGreedy(cask *rawCask) bool {
	if cask.Disabled || cask.Deprecated || strings.Contains(cask.Token, "@") || len(cask.Name) == 0 {
		return false
	}
	if cask.AutoUpdates == nil || !*cask.AutoUpdates || cleanCaskVersion(cask.Version) == "latest" {
		return false
	}
	_, count := appArtifact(cask.Artifacts)
	return count != 1
}

func appFromCask(cask *rawCask) (App, bool) {
	if cask.Disabled || cask.Token == "" || strings.Contains(cask.Token, "@") {
		return App{}, false
	}
	if len(cask.Name) == 0 || strings.TrimSpace(cask.Name[0]) == "" || strings.TrimSpace(cask.Desc) == "" {
		return App{}, false
	}
	version := cleanCaskVersion(cask.Version)
	if version == "" || version == "latest" {
		return App{}, false
	}
	bundle, count := appArtifact(cask.Artifacts)
	if bundle == "" {
		return App{}, false
	}
	app := App{
		Token:       cask.Token,
		Name:        strings.TrimSpace(cask.Name[0]),
		Desc:        strings.TrimSpace(cask.Desc),
		Homepage:    cask.Homepage,
		Version:     version,
		SelfUpdates: cask.AutoUpdates != nil && *cask.AutoUpdates,
		SingleApp:   count == 1,
		MinMacOS:    minMacOS(cask.DependsOn["macos"]),
		BundleID:    bundleID(cask.Artifacts),
		Bundle:      bundle,
		Deprecated:  cask.Deprecated,
	}
	if u, err := url.Parse(cask.URL); err == nil {
		app.Host = u.Hostname()
	}
	return app, true
}

func cleanCaskVersion(version string) string {
	head, _, _ := strings.Cut(version, ",")
	return strings.TrimSpace(head)
}

func appArtifact(artifacts []map[string]json.RawMessage) (first string, count int) {
	for _, artifact := range artifacts {
		raw, ok := artifact["app"]
		if !ok {
			continue
		}
		count++
		if first != "" {
			continue
		}
		var parts []json.RawMessage
		if err := json.Unmarshal(raw, &parts); err != nil || len(parts) == 0 {
			continue
		}
		var name string
		if err := json.Unmarshal(parts[0], &name); err != nil {
			continue
		}
		name = path.Base(name)
		if strings.HasSuffix(name, ".app") {
			first = name
		}
	}
	return first, count
}

func bundleID(artifacts []map[string]json.RawMessage) string {
	for _, artifact := range artifacts {
		raw, ok := artifact["uninstall"]
		if !ok {
			continue
		}
		var steps []map[string]json.RawMessage
		if err := json.Unmarshal(raw, &steps); err != nil {
			continue
		}
		for _, step := range steps {
			for _, id := range stringOrList(step["quit"]) {
				if looksLikeBundleID(id) {
					return id
				}
			}
		}
	}
	return ""
}

func stringOrList(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var one string
	if err := json.Unmarshal(raw, &one); err == nil {
		return []string{one}
	}
	var many []string
	if err := json.Unmarshal(raw, &many); err == nil {
		return many
	}
	return nil
}

func looksLikeBundleID(id string) bool {
	return strings.Count(id, ".") >= 2 && !strings.ContainsAny(id, " /*")
}

func minMacOS(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var rule map[string][]string
	if err := json.Unmarshal(raw, &rule); err != nil {
		return ""
	}
	versions := rule[">="]
	if len(versions) != 1 {
		return ""
	}
	return versions[0]
}

func macOSLabel(version string) string {
	if version == "" {
		return ""
	}
	if name, ok := macOSNames[version]; ok {
		return "macOS " + version + " " + name
	}
	return "macOS " + version
}
