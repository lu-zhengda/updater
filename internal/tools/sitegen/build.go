package main

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"html"
	"html/template"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

type QA struct {
	Q string `json:"q"`
	A string `json:"a"`
}

type builtPage struct {
	Path    string
	Updated time.Time
	Indexed bool
}

var linkPattern = regexp.MustCompile(`(?:href|src)="([^"]+)"`)

func build(site *Site, src, out string) ([]builtPage, error) {
	funcs := template.FuncMap{
		"url":   site.URL,
		"abs":   site.Abs,
		"num":   groupDigits,
		"human": func(t time.Time) string { return t.Format("January 2, 2006") },
		"iso":   func(t time.Time) string { return t.Format("2006-01-02") },
	}
	base, err := template.New("base.html").Funcs(funcs).ParseFiles(filepath.Join(src, "templates", "base.html"))
	if err != nil {
		return nil, err
	}
	layout := func(name string) (*template.Template, error) {
		clone, err := base.Clone()
		if err != nil {
			return nil, err
		}
		return clone.ParseFiles(filepath.Join(src, "templates", name))
	}
	homeFAQ, err := loadFAQ(filepath.Join(src, "data", "faq.json"))
	if err != nil {
		return nil, err
	}
	if err := os.RemoveAll(out); err != nil {
		return nil, err
	}

	var pages []builtPage
	render := func(tmpl *template.Template, view *View, updated time.Time, indexed bool) error {
		view.Site = site
		var buf bytes.Buffer
		if err := tmpl.ExecuteTemplate(&buf, "base.html", view); err != nil {
			return fmt.Errorf("%s: %w", view.Meta.Path, err)
		}
		if bytes.Contains(buf.Bytes(), []byte("<no value>")) {
			return fmt.Errorf("%s: template printed <no value>", view.Meta.Path)
		}
		if err := writeFile(outputFile(out, view.Meta.Path), buf.Bytes()); err != nil {
			return err
		}
		pages = append(pages, builtPage{Path: view.Meta.Path, Updated: updated, Indexed: indexed})
		return nil
	}

	home, err := layout("home.html")
	if err != nil {
		return nil, err
	}
	homeView := &View{FAQ: homeFAQ, Meta: Meta{
		Path:  "/",
		Title: "Updater: update every Mac app from the menu bar",
		Desc:  "Free, open-source Mac app updater. One menu bar panel checks Homebrew, the Mac App Store, Sparkle, GitHub Releases and Electron apps, then installs verified updates.",
		Type:  "website",
		JSONLD: []template.JS{
			jsonLD(softwareLD(site)),
			jsonLD(faqLD(homeFAQ)),
		},
	}}
	if err := render(home, homeView, site.Checked, true); err != nil {
		return nil, err
	}

	appsIndex, err := layout("apps.html")
	if err != nil {
		return nil, err
	}
	if err := render(appsIndex, &View{Meta: Meta{
		Path:  "/apps/",
		Title: fmt.Sprintf("Latest versions of %d popular Mac apps", len(site.Apps)),
		Desc:  fmt.Sprintf("Current version, update method and minimum macOS for the %d most-installed Mac apps, refreshed from the Homebrew cask catalog on %s.", len(site.Apps), site.CheckedHuman()),
		Type:  "website",
		JSONLD: []template.JS{
			jsonLD(breadcrumbLD(site, crumb{"Apps", "/apps/"})),
		},
	}}, site.Checked, true); err != nil {
		return nil, err
	}

	appTmpl, err := layout("app.html")
	if err != nil {
		return nil, err
	}
	for _, app := range site.Apps {
		faq := appFAQ(site, app)
		view := &View{App: app, FAQ: faq, Meta: Meta{
			Path:  app.Path,
			Title: fmt.Sprintf("Update %s on Mac: latest version %s", app.Name, app.Version),
			Desc:  fmt.Sprintf("%s %s is the latest Mac version (%s). How it updates, the Homebrew command that works, and how to keep it current.", app.Name, app.Version, site.Checked.Format("Jan 2, 2006")),
			Type:  "article",
			JSONLD: []template.JS{
				jsonLD(breadcrumbLD(site, crumb{"Apps", "/apps/"}, crumb{app.Name, app.Path})),
				jsonLD(faqLD(faq)),
			},
		}}
		if err := render(appTmpl, view, site.Checked, true); err != nil {
			return nil, err
		}
	}

	guidesIndex, err := layout("guides.html")
	if err != nil {
		return nil, err
	}
	newest := site.Checked
	for _, guide := range site.Guides {
		if guide.Updated.After(newest) {
			newest = guide.Updated
		}
	}
	if err := render(guidesIndex, &View{Meta: Meta{
		Path:  "/guides/",
		Title: "Guides to updating Mac apps",
		Desc:  "Plain answers about keeping Mac apps current: Homebrew's greedy flag, App Store updates from Terminal, MacUpdater alternatives, and how app updates work.",
		Type:  "website",
		JSONLD: []template.JS{
			jsonLD(breadcrumbLD(site, crumb{"Guides", "/guides/"})),
		},
	}}, newest, true); err != nil {
		return nil, err
	}

	for _, guide := range site.Guides {
		guideTmpl, err := layout("guide.html")
		if err != nil {
			return nil, err
		}
		if _, err := guideTmpl.New("guide-body").Parse(`{{define "guide-body"}}` + guide.body + `{{end}}`); err != nil {
			return nil, fmt.Errorf("guide %s: %w", guide.Slug, err)
		}
		view := &View{Guide: guide, Meta: Meta{
			Path:  guide.Path,
			Title: guide.Title,
			Desc:  guide.Desc,
			Type:  "article",
			JSONLD: []template.JS{
				jsonLD(breadcrumbLD(site, crumb{"Guides", "/guides/"}, crumb{guide.Title, guide.Path})),
				jsonLD(articleLD(site, guide)),
			},
		}}
		if err := render(guideTmpl, view, guide.Updated, true); err != nil {
			return nil, err
		}
	}

	missing, err := layout("notfound.html")
	if err != nil {
		return nil, err
	}
	if err := render(missing, &View{Meta: Meta{
		Path:    "/404.html",
		Title:   "Page not found",
		Desc:    "This page does not exist. Start again from the Updater home page, the app list, or the guides.",
		Type:    "website",
		NoIndex: true,
	}}, site.Checked, false); err != nil {
		return nil, err
	}

	if err := copyTree(filepath.Join(src, "static"), filepath.Join(out, "assets")); err != nil {
		return nil, err
	}
	if err := writeFile(filepath.Join(out, "sitemap.xml"), sitemap(site, pages)); err != nil {
		return nil, err
	}
	robots := "User-agent: *\nAllow: /\n\nSitemap: " + site.Abs("/sitemap.xml") + "\n"
	if err := writeFile(filepath.Join(out, "robots.txt"), []byte(robots)); err != nil {
		return nil, err
	}
	if err := writeFile(filepath.Join(out, ".nojekyll"), nil); err != nil {
		return nil, err
	}
	if err := checkLinks(site, out); err != nil {
		return nil, err
	}
	return pages, nil
}

func appFAQ(site *Site, app *AppPage) []QA {
	faq := []QA{{
		Q: fmt.Sprintf("What is the latest version of %s for Mac?", app.Name),
		A: fmt.Sprintf("%s %s is the newest version in the Homebrew cask catalog as of %s. Vendors sometimes release in stages, so the app's own update check can trail the catalog by a few days.", app.Name, app.Version, site.CheckedHuman()),
	}}
	switch {
	case app.NeedsGreedy():
		faq = append(faq, QA{
			Q: fmt.Sprintf("Why does brew upgrade skip %s?", app.Name),
			A: fmt.Sprintf("Homebrew marks %s as an app that updates itself, and its cask is not a single app bundle, so Homebrew has no one version to read from disk. A plain brew upgrade leaves it alone. Add --greedy to include it: %s.", app.Name, app.BrewUpgrade()),
		})
	case app.SelfUpdates:
		faq = append(faq, QA{
			Q: fmt.Sprintf("Does brew upgrade update %s?", app.Name),
			A: fmt.Sprintf("Yes, on Homebrew 6 or later. %s is marked as self-updating, and Homebrew used to skip such apps unless you added --greedy. Since Homebrew 6.0 (June 2026) it reads the version of the copy on disk and upgrades it when that copy is behind. On an older Homebrew, add --greedy.", app.Name),
		})
	default:
		faq = append(faq, QA{
			Q: fmt.Sprintf("Does %s update itself?", app.Name),
			A: fmt.Sprintf("Homebrew does not mark %s as self-updating. If you installed it with Homebrew, %s picks up new versions. If you downloaded it yourself, Homebrew does not manage that copy.", app.Name, app.BrewUpgrade()),
		})
	}
	if label := app.MacOS(); label != "" {
		faq = append(faq, QA{
			Q: fmt.Sprintf("Which macOS does %s %s need?", app.Name, app.Version),
			A: fmt.Sprintf("%s %s needs %s or later. On an older system Homebrew refuses the upgrade, so the version you already have stays in place.", app.Name, app.Version, label),
		})
	}
	faq = append(faq, QA{
		Q: fmt.Sprintf("How do I update %s without opening it?", app.Name),
		A: fmt.Sprintf("Install Updater and run %s in Terminal, or turn on Update Automatically in its settings. Background updates wait until you quit %s, so nothing restarts while you work.", app.UpdaterCommand(), app.Short()),
	})
	return faq
}

func loadFAQ(path string) ([]QA, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var faq []QA
	if err := json.Unmarshal(data, &faq); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if len(faq) == 0 {
		return nil, fmt.Errorf("%s: no questions", path)
	}
	return faq, nil
}

type crumb struct {
	Name string
	Path string
}

func jsonLD(value any) template.JS {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return template.JS(data)
}

func softwareLD(site *Site) map[string]any {
	return map[string]any{
		"@context":            "https://schema.org",
		"@type":               "SoftwareApplication",
		"name":                "Updater",
		"applicationCategory": "UtilitiesApplication",
		"operatingSystem":     "macOS 26 or later",
		"description":         "Menu bar app and command-line tool that checks and installs updates for Mac apps from Homebrew, the Mac App Store, Sparkle, GitHub Releases and Electron update feeds.",
		"url":                 site.Abs("/"),
		"downloadUrl":         site.ReleasesURL,
		"license":             "https://opensource.org/license/mit",
		"image":               site.Abs("/assets/og.png"),
		"offers": map[string]any{
			"@type":         "Offer",
			"price":         "0",
			"priceCurrency": "USD",
		},
	}
}

func faqLD(faq []QA) map[string]any {
	items := make([]map[string]any, 0, len(faq))
	for _, qa := range faq {
		items = append(items, map[string]any{
			"@type": "Question",
			"name":  qa.Q,
			"acceptedAnswer": map[string]any{
				"@type": "Answer",
				"text":  qa.A,
			},
		})
	}
	return map[string]any{
		"@context":   "https://schema.org",
		"@type":      "FAQPage",
		"mainEntity": items,
	}
}

func breadcrumbLD(site *Site, crumbs ...crumb) map[string]any {
	all := append([]crumb{{"Updater", "/"}}, crumbs...)
	items := make([]map[string]any, 0, len(all))
	for i, c := range all {
		items = append(items, map[string]any{
			"@type":    "ListItem",
			"position": i + 1,
			"name":     c.Name,
			"item":     site.Abs(c.Path),
		})
	}
	return map[string]any{
		"@context":        "https://schema.org",
		"@type":           "BreadcrumbList",
		"itemListElement": items,
	}
}

func articleLD(site *Site, guide *Guide) map[string]any {
	return map[string]any{
		"@context":         "https://schema.org",
		"@type":            "Article",
		"headline":         guide.Title,
		"description":      guide.Desc,
		"dateModified":     guide.Updated.Format("2006-01-02"),
		"mainEntityOfPage": site.Abs(guide.Path),
		"image":            site.Abs("/assets/og.png"),
		"publisher": map[string]any{
			"@type": "Organization",
			"name":  "Updater",
			"url":   site.Abs("/"),
		},
	}
}

func sitemap(site *Site, pages []builtPage) []byte {
	type entry struct {
		Loc     string `xml:"loc"`
		LastMod string `xml:"lastmod"`
	}
	type urlset struct {
		XMLName xml.Name `xml:"urlset"`
		XMLNS   string   `xml:"xmlns,attr"`
		URLs    []entry  `xml:"url"`
	}
	set := urlset{XMLNS: "http://www.sitemaps.org/schemas/sitemap/0.9"}
	for _, page := range pages {
		if !page.Indexed {
			continue
		}
		set.URLs = append(set.URLs, entry{Loc: site.Abs(page.Path), LastMod: page.Updated.Format("2006-01-02")})
	}
	sort.SliceStable(set.URLs, func(i, j int) bool { return set.URLs[i].Loc < set.URLs[j].Loc })
	body, err := xml.MarshalIndent(set, "", " ")
	if err != nil {
		panic(err)
	}
	body = append(body, '\n')
	return append([]byte(xml.Header), body...)
}

func groupDigits(n int) string {
	digits := strconv.Itoa(n)
	if len(digits) <= 3 {
		return digits
	}
	var b strings.Builder
	lead := len(digits) % 3
	if lead > 0 {
		b.WriteString(digits[:lead])
	}
	for i := lead; i < len(digits); i += 3 {
		if b.Len() > 0 {
			b.WriteByte(',')
		}
		b.WriteString(digits[i : i+3])
	}
	return b.String()
}

func outputFile(out, path string) string {
	if strings.HasSuffix(path, "/") {
		return filepath.Join(out, filepath.FromSlash(path), "index.html")
	}
	return filepath.Join(out, filepath.FromSlash(path))
}

func writeFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if entry.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if strings.HasPrefix(entry.Name(), ".") || entry.Name() == "style.css" {
			return nil
		}
		return copyFile(path, target)
	})
}

func copyFile(src, dst string) (err error) {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := in.Close(); err == nil {
			err = closeErr
		}
	}()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := out.Close(); err == nil {
			err = closeErr
		}
	}()
	_, err = io.Copy(out, in)
	return err
}

func checkLinks(site *Site, out string) error {
	var broken []string
	err := filepath.WalkDir(out, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".html") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, match := range linkPattern.FindAllSubmatch(data, -1) {
			target, _, _ := strings.Cut(html.UnescapeString(string(match[1])), "#")
			if target == "" || !strings.HasPrefix(target, "/") {
				continue
			}
			local, ok := strings.CutPrefix(target, site.Prefix+"/")
			if !ok {
				broken = append(broken, fmt.Sprintf("%s links outside the site prefix: %s", path, target))
				continue
			}
			if _, statErr := os.Stat(outputFile(out, "/"+local)); statErr != nil {
				broken = append(broken, fmt.Sprintf("%s links to a missing file: %s", path, target))
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if len(broken) > 0 {
		sort.Strings(broken)
		if len(broken) > 20 {
			broken = append(broken[:20], fmt.Sprintf("and %d more", len(broken)-20))
		}
		return fmt.Errorf("broken links:\n%s", strings.Join(broken, "\n"))
	}
	return nil
}
