package checker

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/lu-zhengda/updater/internal/app"
)

func TestSparkleCheckerUnusableVersions(t *testing.T) {
	original := getMacOSVersionFn
	getMacOSVersionFn = func() string { return "15.0" }
	t.Cleanup(func() { getMacOSVersionFn = original })

	for _, tc := range []struct {
		name, items, latest string
	}{
		{"missing", `<item><enclosure url="https://example.com/App.dmg"/></item>`, ""},
		{"blank attributes", `<item><enclosure url="https://example.com/App.dmg" sparkle:version=" " sparkle:shortVersionString=" "/></item>`, ""},
		{"versionless item needs a newer macOS", `<item><sparkle:minimumSystemVersion>99.0</sparkle:minimumSystemVersion><enclosure url="https://example.com/App.dmg"/></item>`, ""},
		{"versionless item beside a release", `<item><enclosure url="https://example.com/App.dmg"/></item><item><enclosure url="https://example.com/App.dmg" sparkle:version="2.0"/></item>`, "2.0"},
		{"blank short version beside a build", `<item><enclosure url="https://example.com/App.dmg" sparkle:version="2.0" sparkle:shortVersionString=" "/></item>`, "2.0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`<rss xmlns:sparkle="http://www.andymatuschak.org/xml-namespaces/sparkle"><channel>` + tc.items + `</channel></rss>`))
			}))
			defer server.Close()
			r, err := NewSparkleChecker(server.Client()).Check(context.Background(), &app.App{Name: "Sample", Version: "1.0", FeedURL: server.URL})
			if tc.latest == "" {
				if err == nil || !strings.Contains(err.Error(), "no usable version") {
					t.Fatalf("result=%+v error=%v, want an unusable-version error", r, err)
				}
				return
			}
			if err != nil || !r.HasUpdate || r.LatestVersion != tc.latest {
				t.Fatalf("result=%+v error=%v, want update %s", r, err, tc.latest)
			}
		})
	}
}

func TestSparklePlatformProbePerScan(t *testing.T) {
	old := getMacOSVersionFn
	t.Cleanup(func() { getMacOSVersionFn = old })
	var probes atomic.Int32
	getMacOSVersionFn = func() string { probes.Add(1); return "15.0" }
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		limit := ""
		if r.URL.Path == "/bounded" {
			limit = "<sparkle:maximumSystemVersion>14.0</sparkle:maximumSystemVersion>"
		}
		_, _ = io.WriteString(w, `<rss xmlns:sparkle="http://www.andymatuschak.org/xml-namespaces/sparkle"><channel><item>`+limit+`<enclosure sparkle:version="2"/></item></channel></rss>`)
	}))
	defer server.Close()
	for run := int32(1); run <= 2; run++ {
		c := NewSparkleChecker(server.Client())
		a := &app.App{Version: "1", FeedURL: server.URL}
		if got, err := c.Check(t.Context(), a); err != nil || !got.HasUpdate || probes.Load() != run-1 {
			t.Errorf("unrestricted feed: %+v, %v; probes=%d", got, err, probes.Load())
		}
		a.FeedURL += "/bounded"
		var group sync.WaitGroup
		for range 32 {
			group.Go(func() {
				got, err := c.Check(t.Context(), a)
				if err != nil || got.HasUpdate {
					t.Errorf("incompatible release: %+v, %v", got, err)
				}
			})
		}
		group.Wait()
		if probes.Load() != run {
			t.Fatalf("platform probes=%d, want %d", probes.Load(), run)
		}
	}

	getMacOSVersionFn = func() string { return "" }
	a := &app.App{Version: "1", FeedURL: server.URL + "/bounded"}
	if got, err := NewSparkleChecker(server.Client()).Check(t.Context(), a); err == nil {
		t.Fatalf("missing platform returned a conclusive result: %+v", got)
	}
}
