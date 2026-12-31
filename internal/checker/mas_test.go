package checker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lu-zhengda/updater/internal/app"
)

type countingMASRunner struct {
	mu          sync.Mutex
	counts      map[string]int
	responses   map[string]MockResponse
	masOutdated func(ctx context.Context) ([]byte, error)
}

func (r *countingMASRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	key := name
	if len(args) > 0 {
		key = name + " " + strings.Join(args, " ")
	}
	r.mu.Lock()
	if r.counts == nil {
		r.counts = make(map[string]int)
	}
	r.counts[key]++
	resp, ok := r.responses[key]
	outdatedFn := r.masOutdated
	r.mu.Unlock()

	if key == "mas outdated" && outdatedFn != nil {
		return outdatedFn(ctx)
	}
	if ok {
		return resp.Output, resp.Err
	}
	return nil, nil
}

func (r *countingMASRunner) count(key string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.counts[key]
}

func emptyLookupServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"resultCount":0,"results":[]}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestMASChecker_Name(t *testing.T) {
	c := NewMASChecker(nil)
	if got := c.Name(); got != "mas" {
		t.Errorf("Name() = %q, want %q", got, "mas")
	}
}

func TestMASChecker_CheckRunnerError(t *testing.T) {
	srv := emptyLookupServer(t)
	runner := &MockCmdRunner{Err: fmt.Errorf("mas not found")}
	c := NewMASChecker(runner).WithHTTPClient(srv.Client()).WithLookupURL(srv.URL)
	a := &app.App{Name: "Magnet", Version: "3.0.6", Source: app.SourceMAS, MASID: "441258766"}

	res, err := c.Check(context.Background(), a)
	if err != nil {
		t.Fatalf("unexpected error when mas fails: %v", err)
	}
	if res.Error != nil {
		t.Fatalf("expected nil UpdateResult.Error, got %v", res.Error)
	}
	if res.HasUpdate {
		t.Error("expected HasUpdate to be false")
	}
	if res.LatestVersion != "3.0.6" {
		t.Errorf("LatestVersion = %q, want %q", res.LatestVersion, "3.0.6")
	}
}

func TestMASChecker_ParseOutdated(t *testing.T) {
	output := "441258766 Magnet (3.0.6 -> 3.0.7)\n1176895641 Spark (3.27.8 -> 3.27.9)\n"

	items, err := parseMASOutdated([]byte(output))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(items) != 2 {
		t.Fatalf("expected 2 items, got %d", len(items))
	}

	tests := []struct {
		idx         int
		wantID      string
		wantName    string
		wantCurrent string
		wantLatest  string
	}{
		{0, "441258766", "Magnet", "3.0.6", "3.0.7"},
		{1, "1176895641", "Spark", "3.27.8", "3.27.9"},
	}

	for _, tt := range tests {
		item := items[tt.idx]
		if item.ID != tt.wantID {
			t.Errorf("item[%d] ID = %s, want %s", tt.idx, item.ID, tt.wantID)
		}
		if item.Name != tt.wantName {
			t.Errorf("item[%d] Name = %s, want %s", tt.idx, item.Name, tt.wantName)
		}
		if item.CurrentVersion != tt.wantCurrent {
			t.Errorf("item[%d] CurrentVersion = %s, want %s", tt.idx, item.CurrentVersion, tt.wantCurrent)
		}
		if item.LatestVersion != tt.wantLatest {
			t.Errorf("item[%d] LatestVersion = %s, want %s", tt.idx, item.LatestVersion, tt.wantLatest)
		}
	}
}

func TestMASChecker_CanCheck(t *testing.T) {
	checker := NewMASChecker(nil)

	tests := []struct {
		name string
		app  *app.App
		want bool
	}{
		{
			name: "MAS app with ID",
			app:  &app.App{Source: app.SourceMAS, MASID: "441258766"},
			want: true,
		},
		{
			name: "MAS source without ID",
			app:  &app.App{Source: app.SourceMAS},
			want: true,
		},
		{
			name: "non-MAS app",
			app:  &app.App{Source: app.SourceSparkle},
			want: false,
		},
		{
			name: "nil app",
			app:  nil,
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := checker.CanCheck(tt.app)
			if got != tt.want {
				t.Errorf("CanCheck() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestMASChecker_CheckWithMock(t *testing.T) {
	masOutput := "441258766 Magnet (3.0.6 -> 3.0.7)\n1176895641 Spark (3.27.8 -> 3.27.9)\n"
	runner := &MockCmdRunner{
		Output: []byte(masOutput),
	}

	checker := NewMASChecker(runner)
	a := &app.App{
		Name:    "Magnet",
		Version: "3.0.6",
		Source:  app.SourceMAS,
		MASID:   "441258766",
	}

	result, err := checker.Check(context.Background(), a)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !result.HasUpdate {
		t.Error("expected HasUpdate to be true")
	}
	if result.LatestVersion != "3.0.7" {
		t.Errorf("expected LatestVersion 3.0.7, got %s", result.LatestVersion)
	}
	if result.CurrentVersion != "3.0.6" {
		t.Errorf("expected CurrentVersion 3.0.6, got %s", result.CurrentVersion)
	}
	if result.Source != "mas" {
		t.Errorf("expected Source mas, got %s", result.Source)
	}
}

func TestMASChecker_CheckByName(t *testing.T) {
	masOutput := "441258766 Magnet (3.0.6 -> 3.0.7)\n"
	runner := &MockCmdRunner{
		Output: []byte(masOutput),
	}

	checker := NewMASChecker(runner)
	a := &app.App{
		Name:    "Magnet",
		Version: "3.0.6",
		Source:  app.SourceMAS,
		// No MASID set — should match by name
	}

	result, err := checker.Check(context.Background(), a)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !result.HasUpdate {
		t.Error("expected HasUpdate to be true")
	}
	if result.LatestVersion != "3.0.7" {
		t.Errorf("LatestVersion = %q, want %q", result.LatestVersion, "3.0.7")
	}
	// Verify MASID was populated
	if a.MASID != "441258766" {
		t.Errorf("MASID = %q, want %q", a.MASID, "441258766")
	}
}

func TestMASChecker_CheckNoUpdate(t *testing.T) {
	// Empty output means no updates
	srv := emptyLookupServer(t)
	runner := &MockCmdRunner{
		Output: []byte(""),
	}

	checker := NewMASChecker(runner).WithHTTPClient(srv.Client()).WithLookupURL(srv.URL)
	a := &app.App{
		Name:    "Magnet",
		Version: "3.0.7",
		Source:  app.SourceMAS,
		MASID:   "441258766",
	}

	result, err := checker.Check(context.Background(), a)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if result.HasUpdate {
		t.Error("expected HasUpdate to be false")
	}
}

func TestMASChecker_DeduplicatesMasOutdatedConcurrently(t *testing.T) {
	srv := emptyLookupServer(t)
	runner := &countingMASRunner{
		responses: map[string]MockResponse{
			"mas outdated": {Output: []byte("441258766 Magnet (3.0.6 -> 3.0.7)\n")},
		},
	}

	c := NewMASChecker(runner).WithHTTPClient(srv.Client()).WithLookupURL(srv.URL)
	apps := []*app.App{
		{Name: "Magnet", Version: "3.0.6", Source: app.SourceMAS, MASID: "441258766"},
		{Name: "Spark", Version: "3.27.9", Source: app.SourceMAS, MASID: "1176895641"},
		{Name: "Pages", Version: "14.0", Source: app.SourceMAS, MASID: "409201541"},
		{Name: "Numbers", Version: "14.0", Source: app.SourceMAS, MASID: "409203825"},
	}
	c.PrepareApps(apps)

	var wg sync.WaitGroup
	results := make([]*UpdateResult, len(apps))
	errs := make([]error, len(apps))
	for i, a := range apps {
		wg.Add(1)
		go func(idx int, target *app.App) {
			defer wg.Done()
			results[idx], errs[idx] = c.Check(context.Background(), target)
		}(i, a)
	}
	wg.Wait()

	if got := runner.count("mas outdated"); got != 1 {
		t.Fatalf("mas outdated called %d times, want 1", got)
	}
	for i, err := range errs {
		if err != nil {
			t.Fatalf("app[%d] unexpected error: %v", i, err)
		}
		if results[i] == nil {
			t.Fatalf("app[%d] returned nil result", i)
		}
	}
	if !results[0].HasUpdate || results[0].LatestVersion != "3.0.7" {
		t.Errorf("Magnet result = %+v, want update to 3.0.7", results[0])
	}
	for i := 1; i < len(results); i++ {
		if results[i].HasUpdate {
			t.Errorf("app[%d] unexpected update: %+v", i, results[i])
		}
	}
}

func TestMASChecker_NonZeroExitQuietAndPartialStdout(t *testing.T) {
	exit37 := &exec.ExitError{Stderr: []byte("Error: 37 failures")}
	tests := []struct {
		name       string
		stdout     string
		err        error
		app        *app.App
		wantUpdate bool
		wantLatest string
		wantMASID  string
	}{
		{
			name:       "exit 37 empty stdout returns quiet ok",
			stdout:     "",
			err:        exit37,
			app:        &app.App{Name: "Calculate84", Version: "2.6.4", Source: app.SourceMAS, MASID: "1459712793"},
			wantUpdate: false,
			wantLatest: "2.6.4",
			wantMASID:  "1459712793",
		},
		{
			name:       "non-zero exit with partial stdout still parses update",
			stdout:     "441258766 Magnet (3.0.6 -> 3.0.7)\n",
			err:        exit37,
			app:        &app.App{Name: "Magnet", Version: "3.0.6", Source: app.SourceMAS},
			wantUpdate: true,
			wantLatest: "3.0.7",
			wantMASID:  "441258766",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := emptyLookupServer(t)
			runner := &MultiMockCmdRunner{Responses: map[string]MockResponse{
				"mas outdated": {Output: []byte(tt.stdout), Err: tt.err},
			}}
			c := NewMASChecker(runner).WithHTTPClient(srv.Client()).WithLookupURL(srv.URL)

			res, err := c.Check(context.Background(), tt.app)
			if err != nil {
				t.Fatalf("Check() error = %v, want nil", err)
			}
			if res.Error != nil {
				t.Fatalf("UpdateResult.Error = %v, want nil", res.Error)
			}
			if res.HasUpdate != tt.wantUpdate {
				t.Errorf("HasUpdate = %v, want %v", res.HasUpdate, tt.wantUpdate)
			}
			if res.LatestVersion != tt.wantLatest {
				t.Errorf("LatestVersion = %q, want %q", res.LatestVersion, tt.wantLatest)
			}
			if tt.app.MASID != tt.wantMASID {
				t.Errorf("MASID = %q, want %q", tt.app.MASID, tt.wantMASID)
			}
		})
	}
}

func TestMASChecker_BatchedITunesLookupFallback(t *testing.T) {
	var hits atomic.Int32
	var capturedQuery url.Values
	var mu sync.Mutex

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		mu.Lock()
		capturedQuery = r.URL.Query()
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"resultCount": 4,
			"results": [
				{"trackId": 897446215, "trackName": "Canva", "version": "1.129.1", "minimumOsVersion": "13.0", "kind": "software"},
				{"trackId": 310633997, "trackName": "WhatsApp", "version": "26.48.74", "minimumOsVersion": "12.1", "kind": "software"},
				{"trackId": 545519333, "trackName": "Prime Video", "version": "10.160", "minimumOsVersion": "14.0", "kind": "software"},
				{"trackId": 1459712793, "trackName": "Calculate84", "version": "2.6.4", "minimumOsVersion": "14.0", "kind": "software"}
			]
		}`))
	}))
	defer srv.Close()

	runner := &countingMASRunner{
		responses: map[string]MockResponse{
			"mas outdated": {
				Output: []byte("441258766 Magnet (3.0.6 -> 3.0.7)\n"),
				Err:    &exec.ExitError{},
			},
			"defaults read -g AppleLocale": {Output: []byte("en_US\n")},
			"sw_vers -productVersion":      {Output: []byte("15.4\n")},
		},
	}

	apps := []*app.App{
		{Name: "Magnet", Version: "3.0.6", Source: app.SourceMAS, MASID: "441258766"},
		{Name: "Canva", Version: "1.128.0", Source: app.SourceMAS, MASID: "897446215"},
		{Name: "\u200eWhatsApp", Version: "26.48.74", Source: app.SourceMAS, MASID: "310633997"},
		{Name: "Prime Video", Version: "10.160", Source: app.SourceMAS, MASID: "545519333"},
		{Name: "Calculate84", Version: "2.6.4", Source: app.SourceMAS, MASID: "1459712793"},
	}

	c := NewMASChecker(runner).WithHTTPClient(srv.Client()).WithLookupURL(srv.URL)
	c.PrepareApps(apps)

	var wg sync.WaitGroup
	got := make(map[string]*UpdateResult, len(apps))
	var resMu sync.Mutex
	for _, a := range apps {
		wg.Add(1)
		go func(target *app.App) {
			defer wg.Done()
			res, err := c.Check(context.Background(), target)
			if err != nil {
				t.Errorf("Check(%s) error = %v", target.Name, err)
				return
			}
			resMu.Lock()
			got[target.MASID] = res
			resMu.Unlock()
		}(a)
	}
	wg.Wait()

	if gotCalls := runner.count("mas outdated"); gotCalls != 1 {
		t.Fatalf("mas outdated count = %d, want 1", gotCalls)
	}
	if gotHits := hits.Load(); gotHits != 1 {
		t.Fatalf("iTunes lookup HTTP calls = %d, want 1", gotHits)
	}

	mu.Lock()
	q := capturedQuery
	mu.Unlock()
	if q.Get("media") != "software" {
		t.Errorf("media = %q, want software", q.Get("media"))
	}
	if q.Get("entity") != "desktopSoftware" {
		t.Errorf("entity = %q, want desktopSoftware", q.Get("entity"))
	}
	if q.Get("country") != "us" {
		t.Errorf("country = %q, want us", q.Get("country"))
	}
	wantIDs := "1459712793,310633997,545519333,897446215"
	if q.Get("id") != wantIDs {
		t.Errorf("id = %q, want %q", q.Get("id"), wantIDs)
	}

	expected := []struct {
		id         string
		wantUpdate bool
		wantLatest string
	}{
		{"441258766", true, "3.0.7"},
		{"897446215", true, "1.129.1"},
		{"310633997", false, "26.48.74"},
		{"545519333", false, "10.160"},
		{"1459712793", false, "2.6.4"},
	}
	for _, tc := range expected {
		res := got[tc.id]
		if res == nil {
			t.Fatalf("missing result for %s", tc.id)
		}
		if res.Failed() {
			t.Errorf("%s unexpected failure: %v", tc.id, res.Error)
		}
		if res.HasUpdate != tc.wantUpdate || res.LatestVersion != tc.wantLatest {
			t.Errorf("%s got HasUpdate=%v Latest=%q, want HasUpdate=%v Latest=%q",
				tc.id, res.HasUpdate, res.LatestVersion, tc.wantUpdate, tc.wantLatest)
		}
	}
}

func TestMASChecker_LookupFailuresFallbackQuietly(t *testing.T) {
	tests := []struct {
		name    string
		want    string
		handler http.HandlerFunc
		timeout time.Duration
	}{
		{
			name: "HTTP 403 forbidden",
			want: "HTTP 403",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusForbidden)
			},
		},
		{
			name: "HTTP 500 server error",
			want: "HTTP 500",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
			},
		},
		{
			name: "malformed JSON",
			want: "Invalid update data",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte("{not valid json"))
			},
		},
		{
			name: "timeout",
			want: "Timed out",
			handler: func(w http.ResponseWriter, r *http.Request) {
				select {
				case <-r.Context().Done():
				case <-time.After(2 * time.Second):
				}
			},
			timeout: 40 * time.Millisecond,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(tt.handler)
			defer srv.Close()

			runner := &MultiMockCmdRunner{Responses: map[string]MockResponse{
				"mas outdated": {Err: &exec.ExitError{}},
			}}
			c := NewMASChecker(runner).WithHTTPClient(srv.Client()).WithLookupURL(srv.URL)
			if tt.timeout > 0 {
				c.WithLookupTimeout(tt.timeout)
			}

			a := &app.App{Name: "Canva", Version: "1.128.0", Source: app.SourceMAS, MASID: "897446215"}
			res, err := c.Check(context.Background(), a)
			if err != nil {
				t.Fatalf("Check() error = %v, want nil", err)
			}
			if res.Error != nil {
				t.Fatalf("UpdateResult.Error = %v, want nil", res.Error)
			}
			if res.HasUpdate {
				t.Errorf("HasUpdate = true, want false")
			}
			if res.LatestVersion != "1.128.0" {
				t.Errorf("LatestVersion = %q, want 1.128.0", res.LatestVersion)
			}
			if got := res.FailureReason(); got != tt.want {
				t.Errorf("reason=%q, want %q", got, tt.want)
			}
			if !res.Failed() {
				t.Error("a failed lookup read as a successful check")
			}
		})
	}
}

func TestMASChecker_PopulatesMASIDFromMDLS(t *testing.T) {
	tests := []struct {
		name       string
		mdlsOut    string
		mdlsErr    error
		wantMASID  string
		wantUpdate bool
		wantHits   int32
	}{
		{
			name:       "valid adam ID populates MASID and finds lookup update",
			mdlsOut:    "897446215\n",
			wantMASID:  "897446215",
			wantUpdate: true,
			wantHits:   1,
		},
		{
			name:       "null mdls output leaves MASID empty",
			mdlsOut:    "(null)\n",
			wantMASID:  "",
			wantUpdate: false,
			wantHits:   0,
		},
		{
			name:       "empty mdls output leaves MASID empty",
			mdlsOut:    "   \n",
			wantMASID:  "",
			wantUpdate: false,
			wantHits:   0,
		},
		{
			name:       "mdls error leaves MASID empty",
			mdlsErr:    errors.New("mdls failed"),
			wantMASID:  "",
			wantUpdate: false,
			wantHits:   0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				hits.Add(1)
				_, _ = w.Write([]byte(`{"resultCount":1,"results":[{"trackId":897446215,"version":"1.129.1","minimumOsVersion":"13.0"}]}`))
			}))
			defer srv.Close()

			const appPath = "/Applications/Canva.app"
			runner := &MultiMockCmdRunner{Responses: map[string]MockResponse{
				"mas outdated": {Output: nil},
				"mdls -raw -name kMDItemAppStoreAdamID " + appPath: {Output: []byte(tt.mdlsOut), Err: tt.mdlsErr},
				"sw_vers -productVersion":                          {Output: []byte("15.4")},
			}}
			a := &app.App{Name: "Canva", Version: "1.128.0", Path: appPath, Source: app.SourceMAS}
			c := NewMASChecker(runner).WithHTTPClient(srv.Client()).WithLookupURL(srv.URL)
			c.PrepareApps([]*app.App{a})

			res, err := c.Check(context.Background(), a)
			if err != nil {
				t.Fatalf("Check() error = %v", err)
			}
			if a.MASID != tt.wantMASID {
				t.Errorf("MASID = %q, want %q", a.MASID, tt.wantMASID)
			}
			if res.HasUpdate != tt.wantUpdate {
				t.Errorf("HasUpdate = %v, want %v", res.HasUpdate, tt.wantUpdate)
			}
			if gotHits := hits.Load(); gotHits != tt.wantHits {
				t.Errorf("HTTP hits = %d, want %d", gotHits, tt.wantHits)
			}
		})
	}
}

func TestMASChecker_MinimumOSVersionFilter(t *testing.T) {
	tests := []struct {
		name       string
		runningOS  string
		minOS      string
		wantUpdate bool
	}{
		{name: "compatible lower minimum", runningOS: "15.4", minOS: "14.0", wantUpdate: true},
		{name: "compatible equal two vs three part", runningOS: "14.0.0", minOS: "14.0", wantUpdate: true},
		{name: "compatible equal exact", runningOS: "15.4", minOS: "15.4", wantUpdate: true},
		{name: "incompatible newer major", runningOS: "14.7", minOS: "15.0", wantUpdate: false},
		{name: "incompatible newer minor", runningOS: "15.2", minOS: "15.4", wantUpdate: false},
		{name: "missing minimumOsVersion allowed", runningOS: "14.7", minOS: "", wantUpdate: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = fmt.Fprintf(w, `{"resultCount":1,"results":[{"trackId":897446215,"version":"1.129.1","minimumOsVersion":%q}]}`, tt.minOS)
			}))
			defer srv.Close()

			runner := &MultiMockCmdRunner{Responses: map[string]MockResponse{
				"mas outdated":            {Output: nil},
				"sw_vers -productVersion": {Output: []byte(tt.runningOS + "\n")},
			}}
			c := NewMASChecker(runner).WithHTTPClient(srv.Client()).WithLookupURL(srv.URL)
			a := &app.App{Name: "Canva", Version: "1.128.0", Source: app.SourceMAS, MASID: "897446215"}

			res, err := c.Check(context.Background(), a)
			if err != nil {
				t.Fatalf("Check() error = %v", err)
			}
			if res.HasUpdate != tt.wantUpdate {
				t.Errorf("HasUpdate = %v, want %v (runningOS=%s, minOS=%s)", res.HasUpdate, tt.wantUpdate, tt.runningOS, tt.minOS)
			}
		})
	}
}

func TestParseCountryCode(t *testing.T) {
	tests := []struct {
		raw  string
		want string
	}{
		{"en_US\n", "us"},
		{"en_GB", "gb"},
		{"zh_Hans_CN", "cn"},
		{"zh_Hant_TW", "tw"},
		{"en_US@rg=jpzzzz", "jp"},
		{"en_001@rg=auzzzz;calendar=gregorian", "au"},
		{"en_US@calendar=gregorian", "us"},
		{"en_US.UTF-8", "us"},
		{"en_US_POSIX", "us"},
		{"en-CA", "ca"},
		{"en-u-ca-gregory", ""},
		{"en_001", ""},
		{"zh_Hans", ""},
		{"POSIX", ""},
		{"", ""},
		{"441258766 Magnet (3.0.6 -> 3.0.7)", ""},
	}
	for _, tt := range tests {
		if got := parseCountryCode(tt.raw); got != tt.want {
			t.Errorf("parseCountryCode(%q) = %q, want %q", tt.raw, got, tt.want)
		}
	}
}

func TestMASChecker_KnownMASIDDoesNotMatchDifferentAppByName(t *testing.T) {
	srv := emptyLookupServer(t)
	runner := &MultiMockCmdRunner{Responses: map[string]MockResponse{
		"mas outdated": {Output: []byte("999999999 Kindle Create (1.0 -> 2.0)\n")},
	}}
	a := &app.App{Name: "Kindle", Version: "7.71", Source: app.SourceMAS, MASID: "302584613"}
	c := NewMASChecker(runner).WithHTTPClient(srv.Client()).WithLookupURL(srv.URL)

	res, err := c.Check(context.Background(), a)
	if err != nil {
		t.Fatalf("Check() error = %v", err)
	}
	if res.HasUpdate {
		t.Errorf("HasUpdate = true, want false; should not match Kindle Create")
	}
	if a.MASID != "302584613" {
		t.Errorf("MASID mutated to %q, want 302584613", a.MASID)
	}
}

func TestMASChecker_InjectableHelpersAndCountryOmittedWhenUnavailable(t *testing.T) {
	var capturedQuery url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedQuery = r.URL.Query()
		_, _ = w.Write([]byte(`{"results":[{"trackId":897446215,"version":"1.129.1","minimumOsVersion":"13.0"}]}`))
	}))
	defer srv.Close()

	runner := &MultiMockCmdRunner{Responses: map[string]MockResponse{
		"mas outdated": {Output: nil},
	}}
	c := NewMASChecker(runner).
		WithHTTPClient(srv.Client()).
		WithLookupURL(srv.URL).
		WithMASIDReader(func(context.Context, string) string { return "897446215" }).
		WithOSVersion(func(context.Context) string { return "15.4" }).
		WithCountry(func(context.Context) string { return "" })

	a := &app.App{Name: "Canva", Version: "1.128.0", Path: "/Applications/Canva.app", Source: app.SourceMAS}
	res, err := c.Check(context.Background(), a)
	if err != nil {
		t.Fatalf("Check() error = %v", err)
	}
	if !res.HasUpdate || res.LatestVersion != "1.129.1" {
		t.Fatalf("got HasUpdate=%v Latest=%q, want true/1.129.1", res.HasUpdate, res.LatestVersion)
	}
	if capturedQuery.Has("country") {
		t.Errorf("country should be omitted when unavailable, got %q", capturedQuery.Get("country"))
	}
}

func TestMASChecker_FailedBatchLeavesOtherBatchesChecked(t *testing.T) {
	const answered, delisted, unanswered = "100000000", "100000001", "100000200"
	apps := make([]*app.App, maxITunesLookupBatchSize+1)
	for i := range apps {
		apps[i] = &app.App{Name: fmt.Sprintf("App %d", i), Version: "1.0", Source: app.SourceMAS, MASID: strconv.Itoa(100000000 + i)}
	}
	for _, failing := range []string{answered, unanswered} {
		t.Run("batch with "+failing, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ids := strings.Split(r.URL.Query().Get("id"), ",")
				if slices.Contains(ids, failing) {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				var payload itunesLookupResponse
				for _, id := range ids {
					if id == delisted {
						continue
					}
					n, err := strconv.ParseInt(id, 10, 64)
					if err != nil {
						t.Error(err)
					}
					payload.Results = append(payload.Results, itunesAppInfo{TrackID: n, Version: "1.0"})
				}
				if err := json.NewEncoder(w).Encode(payload); err != nil {
					t.Error(err)
				}
			}))
			defer srv.Close()
			c := NewMASChecker(&MultiMockCmdRunner{Responses: map[string]MockResponse{"mas outdated": {}}}).WithHTTPClient(srv.Client()).WithLookupURL(srv.URL)
			c.PrepareApps(apps)
			for _, a := range apps {
				res, err := c.Check(t.Context(), a)
				if err != nil {
					t.Fatal(err)
				}
				want := (a.MASID == unanswered) == (failing == unanswered)
				if res.Failed() != want || res.HasUpdate {
					t.Fatalf("%s: failed=%t update=%t, want failed=%t", a.MASID, res.Failed(), res.HasUpdate, want)
				}
			}
		})
	}
}

func TestMASChecker_SingleLookupFailureIsPerApp(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("id") == "100000001" {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{"results":[{"trackId":100000002,"version":"1.0"}]}`))
	}))
	defer srv.Close()
	c := NewMASChecker(&MultiMockCmdRunner{Responses: map[string]MockResponse{"mas outdated": {}}}).WithHTTPClient(srv.Client()).WithLookupURL(srv.URL)
	for _, id := range []string{"100000001", "100000002", "100000001"} {
		res, err := c.Check(t.Context(), &app.App{Name: id, Version: "1.0", Source: app.SourceMAS, MASID: id})
		if err != nil || res.Failed() != (id == "100000001") {
			t.Fatalf("%s: %+v, %v", id, res, err)
		}
	}
}

func TestMASChecker_CanceledLookupIsNotAnAnswer(t *testing.T) {
	srv := emptyLookupServer(t)
	c := NewMASChecker(&MultiMockCmdRunner{Responses: map[string]MockResponse{"mas outdated": {}}}).WithHTTPClient(srv.Client()).WithLookupURL(srv.URL)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	res, err := c.Check(ctx, &app.App{Name: "Sample", Version: "1.0", Source: app.SourceMAS, MASID: "100000001"})
	if err != nil || !res.Failed() {
		t.Fatalf("a canceled lookup read as current: %+v, %v", res, err)
	}
}

func TestMASChecker_FailedOutdatedIsNotAnAnswer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"results":[{"trackId":100000001,"version":"1.0"}]}`))
	}))
	defer srv.Close()
	const partial = "100000009 Listed (1.0 -> 2.0)\n"
	for _, tc := range []struct {
		name, id, output string
		err              error
		failed, update   bool
	}{
		{"Unlisted", "", "", errors.New("exit status 1"), true, false},
		{"Unlisted", "", partial, &exec.ExitError{}, true, false},
		{"Unlisted", "", partial, nil, false, false},
		{"Listed", "", partial, &exec.ExitError{}, false, true},
		{"In the store", "100000001", "", errors.New("exit status 1"), false, false},
		{"Not in the store", "100000002", "", errors.New("exit status 1"), true, false},
		{"Not in the store", "100000002", "", nil, false, false},
		{"Not in the store", "100000002", "", exec.ErrNotFound, false, false},
		{"Unlisted", "", "", exec.ErrNotFound, true, false},
	} {
		for _, batched := range []bool{true, false} {
			c := NewMASChecker(&MultiMockCmdRunner{Responses: map[string]MockResponse{"mas outdated": {Output: []byte(tc.output), Err: tc.err}}}).
				WithHTTPClient(srv.Client()).WithLookupURL(srv.URL)
			a := &app.App{Name: tc.name, Version: "1.0", Source: app.SourceMAS, MASID: tc.id}
			if batched {
				c.PrepareApps([]*app.App{a})
			}
			res, err := c.Check(t.Context(), a)
			if err != nil || res.Error != nil || res.Failed() != tc.failed || res.HasUpdate != tc.update {
				t.Errorf("%+v batched=%t: failed=%t update=%t (%v)", tc, batched, res.Failed(), res.HasUpdate, err)
			}
		}
	}
}

func TestMASDiagnosticEmptyLookup(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"resultCount":0,"results":[]}`))
	}))
	defer srv.Close()
	for _, runErr := range []error{nil, exec.ErrNotFound} {
		c := NewMASChecker(&MockCmdRunner{Err: runErr}).WithHTTPClient(srv.Client()).WithLookupURL(srv.URL)
		a := &app.App{Name: "Sample", Version: "3.1", Source: app.SourceMAS, MASID: "497799835"}
		r, err := c.Check(WithDiagnostics(t.Context()), a)
		if err != nil || !r.Unverified || r.FailureReason() == "" {
			t.Errorf("empty store lookup: %+v, %v", r, err)
		}
	}
}
