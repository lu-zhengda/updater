package updater

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/lu-zhengda/updater/internal/app"
	"github.com/lu-zhengda/updater/internal/checker"
)

func electronGitHubBundle(t *testing.T, feed, key string) *app.App {
	t.Helper()
	dir := t.TempDir()
	contents := filepath.Join(dir, "Spark Desktop.app", "Contents")
	for _, rel := range []string{
		"Frameworks/Electron Framework.framework",
		"Resources/app.asar.unpacked/node_modules/@readdle/sparkcore-mac/bin/Release/SparkCore.bundle/Contents/Frameworks/Sparkle.framework",
	} {
		if err := os.MkdirAll(filepath.Join(contents, rel), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	plist := `<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict>
<key>CFBundleName</key><string>Spark Desktop</string>
<key>CFBundleIdentifier</key><string>com.readdle.SparkDesktop</string>
<key>CFBundleShortVersionString</key><string>3.33.3</string>
<key>CFBundleVersion</key><string>3.33.3.141967</string>`
	if feed != "" {
		plist += "<key>SUFeedURL</key><string>" + feed + "</string>"
	}
	if key != "" {
		plist += "<key>SUPublicEDKey</key><string>" + key + "</string>"
	}
	for name, data := range map[string]string{
		"Info.plist":               plist + "</dict></plist>",
		"Resources/app-update.yml": "owner: readdle\nrepo: spark-web-client\nprovider: github\n",
	} {
		if err := os.WriteFile(filepath.Join(contents, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	apps, err := app.Discover(dir)
	if err != nil || len(apps) != 1 {
		t.Fatalf("Discover: %v, %v", apps, err)
	}
	return apps[0]
}

func TestElectronGitHubMetadataWithSparkleFeed(t *testing.T) {
	appcast, err := os.ReadFile("../checker/testdata/spark-desktop-appcast.xml")
	if err != nil {
		t.Fatal(err)
	}
	staleAppcast := []byte(strings.ReplaceAll(string(appcast), "3.34.0", "3.1.0"))
	versionless := []byte(`<rss><channel><item><enclosure url="https://example.com/Spark.dmg"/></item></channel></rss>`)
	const release = `{"tag_name":"v3.35.0","assets":[{"name":"Spark-mac.dmg","browser_download_url":"https://example.com/Spark-mac.dmg"}]}`

	for _, tc := range []struct {
		name                 string
		key                  string
		noFeed               bool
		githubStatus         int
		feedStatus           int
		appcast              []byte
		change               func(*app.App)
		source, version      string
		errorParts           []string
		githubHits, feedHits int32
	}{
		{name: "signed feed never asks GitHub", key: "a2V5", githubStatus: 404, feedStatus: 200, appcast: appcast, source: "sparkle", version: "3.34.0", feedHits: 1},
		{name: "unsigned feed answers a missing repo", githubStatus: 404, feedStatus: 200, appcast: appcast, source: "sparkle", version: "3.34.0", githubHits: 1, feedHits: 1},
		{name: "reachable repo wins over unsigned feed", githubStatus: 200, feedStatus: 200, appcast: appcast, source: "github", version: "3.35.0", githubHits: 1},
		{name: "reachable repo wins over a blank key", key: "   ", githubStatus: 200, feedStatus: 200, appcast: appcast, source: "github", version: "3.35.0", githubHits: 1},
		{name: "missing repo and versionless feed report both", githubStatus: 404, feedStatus: 200, appcast: versionless, source: "github", errorParts: []string{"status 404", "no usable version"}, githubHits: 1, feedHits: 1},
		{name: "rate limit is not a missing repo", githubStatus: 403, feedStatus: 200, appcast: appcast, source: "github", errorParts: []string{"status 403"}, githubHits: 1},
		{name: "missing repo without a feed", noFeed: true, githubStatus: 404, source: "github", errorParts: []string{"status 404"}, githubHits: 1},
		{name: "missing repo and failed feed report both", githubStatus: 404, feedStatus: 500, source: "github", errorParts: []string{"status 404", "status 500"}, githubHits: 1, feedHits: 1},
		{name: "missing repo and stale feed keep the error", githubStatus: 404, feedStatus: 200, appcast: staleAppcast, source: "github", errorParts: []string{"status 404"}, githubHits: 1, feedHits: 1},
		{name: "explicit GitHub override stays on GitHub", githubStatus: 404, feedStatus: 200, appcast: appcast, change: func(a *app.App) {
			a.SourceOverrideActive, a.SourceOverrideKind = true, "github"
		}, source: "github", errorParts: []string{"status 404"}, githubHits: 1},
		{name: "Updater itself stays on GitHub", githubStatus: 404, feedStatus: 200, appcast: appcast, change: func(a *app.App) {
			a.BundleID = app.UpdaterBundleID
		}, source: "github", errorParts: []string{"status 404"}, githubHits: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var githubHits, feedHits atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/appcast.xml" {
					feedHits.Add(1)
					w.WriteHeader(tc.feedStatus)
					_, _ = w.Write(tc.appcast)
					return
				}
				githubHits.Add(1)
				w.WriteHeader(tc.githubStatus)
				_, _ = fmt.Fprint(w, release)
			}))
			defer server.Close()
			feed := server.URL + "/appcast.xml"
			if tc.noFeed {
				feed = ""
			}
			a := electronGitHubBundle(t, feed, tc.key)
			if tc.change != nil {
				tc.change(a)
			}

			results := CheckAll(context.Background(), []*app.App{a}, []checker.Checker{
				checker.NewSparkleChecker(server.Client()),
				checker.NewGitHubChecker(server.Client(), server.URL, ""),
			}, 1)
			if len(results) != 1 {
				t.Fatalf("got %d results, want 1", len(results))
			}
			r := results[0]
			if tc.githubStatus == 404 && tc.feedStatus == 500 && r.FailureReason() != "Release not found" {
				t.Errorf("%s incorrectly reports the fallback error: %s", r.Source, r.FailureReason())
			}
			if r.Source != tc.source || r.LatestVersion != tc.version || r.HasUpdate != (tc.version != "") {
				t.Errorf("source=%q latest=%q update=%v error=%v, want source=%q latest=%q", r.Source, r.LatestVersion, r.HasUpdate, r.Error, tc.source, tc.version)
			}
			if (r.Error != nil) != (len(tc.errorParts) > 0) {
				t.Errorf("error = %v, want parts %q", r.Error, tc.errorParts)
			}
			for _, part := range tc.errorParts {
				if r.Error == nil || !strings.Contains(r.Error.Error(), part) {
					t.Errorf("error = %v, want %q", r.Error, part)
				}
			}
			if githubHits.Load() != tc.githubHits || feedHits.Load() != tc.feedHits {
				t.Errorf("requests github=%d feed=%d, want github=%d feed=%d", githubHits.Load(), feedHits.Load(), tc.githubHits, tc.feedHits)
			}
		})
	}
}

func TestElectronGitHubFallbackNeverRequestsHTTPFeed(t *testing.T) {
	var feedHits atomic.Int32
	feed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		feedHits.Add(1)
		_, _ = fmt.Fprint(w, `<rss xmlns:sparkle="http://www.andymatuschak.org/xml-namespaces/sparkle"><channel><item><enclosure url="https://example.com/Spark.dmg" sparkle:version="9.0"/></item></channel></rss>`)
	}))
	defer feed.Close()
	github := httptest.NewTLSServer(http.NotFoundHandler())
	defer github.Close()

	for _, key := range []string{"", "a2V5"} {
		a := electronGitHubBundle(t, feed.URL+"/appcast.xml", key)
		r := CheckWithFallthrough(context.Background(), a, []checker.Checker{
			checker.NewSparkleChecker(feed.Client()),
			checker.NewGitHubChecker(github.Client(), github.URL, ""),
		})
		if r.Source != "github" || r.Error == nil || r.Error.Error() != "failed to fetch release for Spark Desktop: status 404" {
			t.Errorf("key=%q: source=%q latest=%q error=%v, want the GitHub 404", key, r.Source, r.LatestVersion, r.Error)
		}
	}
	if n := feedHits.Load(); n != 0 {
		t.Errorf("HTTP feed got %d requests, want 0", n)
	}
}
