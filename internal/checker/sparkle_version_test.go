package checker

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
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
