package main

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/lu-zhengda/updater/internal/app"
	"github.com/lu-zhengda/updater/internal/checker"
	"github.com/lu-zhengda/updater/internal/config"
	"github.com/lu-zhengda/updater/internal/updater"
	"github.com/spf13/cobra"
)

func TestDeferredRecheckReportsFeedFallbackFailure(t *testing.T) {
	const appcast = `<rss xmlns:sparkle="http://www.andymatuschak.org/xml-namespaces/sparkle"><channel><item><enclosure url="https://example.com/App.dmg" sparkle:version="%[1]s" sparkle:shortVersionString="%[1]s"/></item></channel></rss>`
	for _, tc := range []struct {
		name                     string
		githubBefore, feedBefore int
		githubAfter, feedAfter   int
		versionAfter             string
		wantFailed               bool
	}{
		{"feed fails at quit", 404, 200, 404, 500, "2.0", true},
		{"GitHub is rate limited at quit", 404, 200, 403, 200, "2.0", true},
		{"repository disappears and feed fails", 200, 200, 404, 500, "2.0", true},
		{"repository disappears and feed has no version", 200, 200, 404, 200, "", true},
		{"repository disappears and feed has a blank version", 200, 200, 404, 200, "  ", true},
		{"repository disappears and feed is current", 200, 200, 404, 200, "1.0", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			var github, feed atomic.Int32
			var version atomic.Value
			github.Store(int32(tc.githubBefore))
			feed.Store(int32(tc.feedBefore))
			version.Store("2.0")
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/appcast.xml" {
					w.WriteHeader(int(feed.Load()))
					_, _ = fmt.Fprintf(w, appcast, version.Load())
					return
				}
				w.WriteHeader(int(github.Load()))
				_, _ = fmt.Fprint(w, `{"tag_name":"v2.0","assets":[{"name":"App-mac.dmg","browser_download_url":"https://example.com/App-mac.dmg"}]}`)
			}))
			defer server.Close()
			a := &app.App{Name: "Sample", BundleID: "org.example.sample", Version: "1.0", Path: filepath.Join(t.TempDir(), "Sample.app"),
				Source: app.SourceGitHub, GitHubRepo: "vendor/desktop", FeedURL: server.URL + "/appcast.xml"}
			writeFakeAppPlist(t, a.Path, a.BundleID, a.Version)
			if err := (&config.Config{YOLOMode: true}).Save(config.DefaultPath()); err != nil {
				t.Fatal(err)
			}
			withStubbedPipeline(t, []*app.App{a})
			old := menubarBuildCheckers
			t.Cleanup(func() { menubarBuildCheckers = old })
			menubarBuildCheckers = func(checker.CmdRunner, string) []checker.Checker {
				return []checker.Checker{checker.NewSparkleChecker(server.Client()), checker.NewGitHubChecker(server.Client(), server.URL, "")}
			}
			notifier := &recordingNotifier{}
			useNotifier(t, notifier)
			_, stop := startBundleProcess(t, a.Path)
			m := &menubarApp{notified: map[string]string{}}
			m.refresh()
			if len(m.results) != 1 || m.deferred[m.results[0]] == nil {
				t.Fatalf("no queued update: %+v", m.results)
			}

			stop()
			github.Store(int32(tc.githubAfter))
			feed.Store(int32(tc.feedAfter))
			version.Store(tc.versionAfter)
			m.retryExited(t.Context())

			if got := len(notifier.notices) == 1 && strings.Contains(notifier.notices[0].body, "Check Now"); got != tc.wantFailed {
				t.Errorf("recheck notice = %v, want %v: %+v", got, tc.wantFailed, notifier.notices)
			}
			if tc.wantFailed && (len(m.results) != 1 || !m.results[0].HasUpdate || m.results[0].LatestVersion != "2.0") {
				t.Errorf("queued update was cleared: %+v", m.results)
			}
			if !tc.wantFailed && (m.results[0].Source != "sparkle" || m.results[0].HasUpdate) {
				t.Errorf("feed answer was dropped: %+v", m.results[0])
			}
		})
	}
}

func TestCheckTableKeepsFeedFallbackFailureOnOneRow(t *testing.T) {
	server := httptest.NewTLSServer(http.NotFoundHandler())
	defer server.Close()
	a := &app.App{Name: "Desktop", BundleID: "org.example.desktop", Version: "1.0", Source: app.SourceGitHub, GitHubRepo: "vendor/desktop", FeedURL: server.URL + "/appcast.xml"}
	results := updater.CheckAll(context.Background(), []*app.App{a}, []checker.Checker{checker.NewSparkleChecker(server.Client()), checker.NewGitHubChecker(server.Client(), server.URL, "")}, 1)
	var out bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&out)
	printCheckResults(cmd, results, &config.Config{})
	if rows := strings.Count(out.String(), "\n") - 1; rows != 1 {
		t.Errorf("one app printed %d rows:\n%s", rows, out.String())
	}
}
