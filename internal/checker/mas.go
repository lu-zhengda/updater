package checker

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lu-zhengda/updater/internal/app"
	"github.com/lu-zhengda/updater/internal/version"
)

const (
	defaultITunesLookupURL   = "https://itunes.apple.com/lookup"
	defaultMASLookupTimeout  = 5 * time.Second
	maxITunesLookupBatchSize = 200
)

// masOutdatedRegex matches lines from `mas outdated` output.
// Format: "441258766 Magnet (3.0.6 -> 3.0.7)"
var masOutdatedRegex = regexp.MustCompile(`^(\d+)\s+(.+?)\s+\((.+?)\s+->\s+(.+?)\)$`)

var numericOSVersionRegex = regexp.MustCompile(`^\d+(\.\d+)*$`)

// masOutdatedItem represents a single outdated app from `mas outdated`.
type masOutdatedItem struct {
	ambiguous      bool
	ID             string
	Name           string
	CurrentVersion string
	LatestVersion  string
}

type itunesLookupResponse struct {
	Results []itunesAppInfo `json:"results"`
}

type itunesAppInfo struct {
	failureReason    string
	TrackID          int64  `json:"trackId"`
	Version          string `json:"version"`
	MinimumOSVersion string `json:"minimumOsVersion"`
}

// MASChecker checks for Mac App Store updates via mas-cli and a batched
// Mac App Store lookup fallback for apps that mas does not flag.
type MASChecker struct {
	runner        CmdRunner
	client        *http.Client
	lookupURL     string
	lookupTimeout time.Duration
	readMASID     func(ctx context.Context, appPath string) string
	countryFn     func(ctx context.Context) string
	osVersionFn   func(ctx context.Context) string

	mu                  sync.Mutex
	batchApps           []*app.App
	batchSet            map[*app.App]struct{}
	outdatedOnce        sync.Once
	outdatedItems       []masOutdatedItem
	outdatedErr         error
	outdatedByApp       map[*app.App]masOutdatedItem
	lookupOnce          sync.Once
	batchLookupResults  map[string]itunesAppInfo
	singleLookupResults map[string]itunesAppInfo
	lookedUpIDs         map[string]struct{}
	osVersionOnce       sync.Once
	osVersion           string
	countryOnce         sync.Once
	country             string
}

// NewMASChecker creates a new MASChecker with the given command runner.
// If runner is nil, a RealCmdRunner is used.
func NewMASChecker(runner CmdRunner) *MASChecker {
	if runner == nil {
		runner = &RealCmdRunner{}
	}
	return &MASChecker{
		runner:        runner,
		client:        hardenedHTTPClient(nil, defaultMASLookupTimeout),
		lookupURL:     defaultITunesLookupURL,
		lookupTimeout: defaultMASLookupTimeout,
	}
}

// WithHTTPClient configures the HTTP client used for the iTunes lookup fallback.
func (m *MASChecker) WithHTTPClient(client *http.Client) *MASChecker {
	m.client = hardenedHTTPClient(client, defaultMASLookupTimeout)
	return m
}

// WithLookupURL overrides the iTunes lookup endpoint for tests.
func (m *MASChecker) WithLookupURL(rawURL string) *MASChecker {
	if rawURL != "" {
		m.lookupURL = rawURL
	}
	return m
}

// WithLookupTimeout overrides the per-request timeout for the iTunes lookup fallback.
func (m *MASChecker) WithLookupTimeout(d time.Duration) *MASChecker {
	if d > 0 {
		m.lookupTimeout = d
	}
	return m
}

// WithMASIDReader overrides the Spotlight metadata lookup used to resolve MASID.
func (m *MASChecker) WithMASIDReader(fn func(ctx context.Context, appPath string) string) *MASChecker {
	m.readMASID = fn
	return m
}

// WithOSVersion overrides the running macOS version lookup used for minimumOsVersion filtering.
func (m *MASChecker) WithOSVersion(fn func(ctx context.Context) string) *MASChecker {
	m.osVersionFn = fn
	return m
}

// WithCountry overrides the storefront country code lookup used in the iTunes lookup query.
func (m *MASChecker) WithCountry(fn func(ctx context.Context) string) *MASChecker {
	m.countryFn = fn
	return m
}

// PrepareApps registers all apps in the current check run so MASChecker can
// deduplicate `mas outdated` and batch unflagged MAS IDs into one lookup request.
func (m *MASChecker) PrepareApps(apps []*app.App) {
	m.mu.Lock()
	defer m.mu.Unlock()

	var batch []*app.App
	batchSet := make(map[*app.App]struct{})
	for _, a := range apps {
		if a == nil || !m.CanCheck(a) {
			continue
		}
		if _, exists := batchSet[a]; exists {
			continue
		}
		batchSet[a] = struct{}{}
		batch = append(batch, a)
	}

	m.batchApps = batch
	m.batchSet = batchSet
	m.outdatedOnce = sync.Once{}
	m.outdatedItems = nil
	m.outdatedErr = nil
	m.outdatedByApp = nil
	m.lookupOnce = sync.Once{}
	m.batchLookupResults = nil
	m.singleLookupResults = nil
	m.lookedUpIDs = nil
	m.osVersionOnce = sync.Once{}
	m.osVersion = ""
	m.countryOnce = sync.Once{}
	m.country = ""
}

// ReadMASID reads the Mac App Store Adam ID for an app bundle via mdls.
func ReadMASID(ctx context.Context, runner CmdRunner, appPath string) string {
	if runner == nil || appPath == "" {
		return ""
	}
	out, err := runner.Run(ctx, "mdls", "-raw", "-name", "kMDItemAppStoreAdamID", appPath)
	if err != nil {
		return ""
	}
	return parseMASID(string(out))
}

// Name returns the checker's display name.
func (m *MASChecker) Name() string {
	return "mas"
}

// CanCheck returns true if the app is from the Mac App Store.
func (m *MASChecker) CanCheck(a *app.App) bool {
	return a != nil && a.Source == app.SourceMAS
}

// Check runs `mas outdated` once per check run and falls back to a batched
// Mac-only iTunes lookup for apps that mas did not flag.
func (m *MASChecker) Check(ctx context.Context, a *app.App) (*UpdateResult, error) {
	if a == nil {
		return &UpdateResult{Source: "mas"}, nil
	}
	m.initOutdated(ctx)

	_, inBatch := m.batchSet[a]
	matched := m.outdatedByApp[a]
	if !inBatch {
		matched = m.match(ctx, a)
	}
	if matched.ID != "" {
		return &UpdateResult{
			App:            a,
			Source:         "mas",
			CurrentVersion: a.Version,
			LatestVersion:  matched.LatestVersion,
			HasUpdate:      version.IsNewer(a.Version, matched.LatestVersion),
			IsMajorUpdate:  version.IsMajorUpgrade(a.Version, matched.LatestVersion),
		}, nil
	}

	masID := parseMASID(a.MASID)
	var reason string
	unverified := m.outdatedErr != nil || matched.ambiguous
	if Diagnostic(ctx) && masID == "" {
		unverified = true
		reason = "no matching App Store ID"
		if m.outdatedErr != nil {
			reason += "; mas outdated: " + m.outdatedErr.Error()
		}
	}
	if masID != "" {
		info, answered := m.lookupApp(ctx, masID, inBatch)
		unlisted := info.Version == "" && !errors.Is(m.outdatedErr, exec.ErrNotFound)
		reason = info.failureReason
		unverified = !answered || reason != "" || unverified && unlisted
		if Diagnostic(ctx) && info.Version == "" && reason == "" {
			unverified = true
			reason = "no version returned by the App Store"
		}
		if info.Version != "" && version.IsNewer(a.Version, info.Version) {
			if m.isOSCompatible(ctx, info.MinimumOSVersion) {
				return &UpdateResult{
					App:            a,
					Source:         "mas",
					CurrentVersion: a.Version,
					LatestVersion:  info.Version,
					HasUpdate:      true,
					IsMajorUpdate:  version.IsMajorUpgrade(a.Version, info.Version),
				}, nil
			}
		}
	}

	// App not in outdated list — no update available.
	return &UpdateResult{
		App:            a,
		Source:         "mas",
		CurrentVersion: a.Version,
		LatestVersion:  a.Version,
		HasUpdate:      false,
		Unverified:     unverified,
		failureReason:  reason,
	}, nil
}

func (m *MASChecker) initOutdated(ctx context.Context) {
	m.outdatedOnce.Do(func() {
		// platform: mas 7 exits with its error count while still writing valid outdated lines to stdout.
		output, err := m.runner.Run(ctx, "mas", "outdated")
		m.outdatedErr = err
		if len(output) > 0 {
			if items, err := parseMASOutdated(output); err == nil {
				m.outdatedItems = items
			}
		}

		m.outdatedByApp = make(map[*app.App]masOutdatedItem, len(m.batchApps))
		for _, b := range m.batchApps {
			if item := m.match(ctx, b); item.ID != "" || item.ambiguous {
				m.outdatedByApp[b] = item
			}
		}
	})
}

func (m *MASChecker) match(ctx context.Context, a *app.App) masOutdatedItem {
	if a.MASID == "" && a.Path != "" {
		a.MASID = m.resolveMASID(ctx, a.Path)
	}
	item := matchMASOutdated(a, m.outdatedItems)
	if item.ID != "" {
		a.MASID = item.ID
	}
	return item
}

func (m *MASChecker) resolveMASID(ctx context.Context, appPath string) string {
	if m.readMASID != nil {
		return parseMASID(m.readMASID(ctx, appPath))
	}
	return ReadMASID(ctx, m.runner, appPath)
}

func (m *MASChecker) lookupApp(ctx context.Context, masID string, inBatch bool) (itunesAppInfo, bool) {
	if inBatch {
		m.lookupOnce.Do(func() {
			seen := make(map[string]struct{}, len(m.batchApps))
			ids := make([]string, 0, len(m.batchApps))
			for _, b := range m.batchApps {
				if _, flagged := m.outdatedByApp[b]; flagged {
					continue
				}
				id := parseMASID(b.MASID)
				if id == "" {
					continue
				}
				if _, dup := seen[id]; dup {
					continue
				}
				seen[id] = struct{}{}
				ids = append(ids, id)
			}
			if _, ok := seen[masID]; !ok {
				ids = append(ids, masID)
			}
			sort.Strings(ids)
			m.batchLookupResults = m.fetchITunesLookup(ctx, ids)
		})
		info, ok := m.batchLookupResults[masID]
		return info, ok
	}

	m.mu.Lock()
	if m.lookedUpIDs != nil {
		if _, done := m.lookedUpIDs[masID]; done {
			info, ok := m.singleLookupResults[masID]
			m.mu.Unlock()
			return info, ok
		}
	}
	m.mu.Unlock()

	fetched := m.fetchITunesLookup(ctx, []string{masID})

	m.mu.Lock()
	if m.singleLookupResults == nil {
		m.singleLookupResults = make(map[string]itunesAppInfo)
	}
	if m.lookedUpIDs == nil {
		m.lookedUpIDs = make(map[string]struct{})
	}
	m.lookedUpIDs[masID] = struct{}{}
	for k, v := range fetched {
		m.singleLookupResults[k] = v
	}
	info, ok := m.singleLookupResults[masID]
	m.mu.Unlock()
	return info, ok
}

func (m *MASChecker) fetchITunesLookup(ctx context.Context, ids []string) map[string]itunesAppInfo {
	if len(ids) == 0 || ctx.Err() != nil {
		return nil
	}
	if err := validateHTTPSURL(m.lookupURL); err != nil {
		return nil
	}

	country := m.storeCountry(ctx)
	results := make(map[string]itunesAppInfo, len(ids))

	for start := 0; start < len(ids); start += maxITunesLookupBatchSize {
		if ctx.Err() != nil {
			break
		}
		end := start + maxITunesLookupBatchSize
		if end > len(ids) {
			end = len(ids)
		}
		chunk, err := m.fetchITunesLookupChunk(ctx, ids[start:end], country)
		if err != nil {
			reason := failureReason(err)
			if Diagnostic(ctx) {
				reason = err.Error()
			}
			for _, id := range ids[start:end] {
				results[id] = itunesAppInfo{failureReason: reason}
			}
			continue
		}
		for _, id := range ids[start:end] {
			results[id] = chunk[id]
		}
	}
	return results
}

func (m *MASChecker) fetchITunesLookupChunk(ctx context.Context, ids []string, country string) (map[string]itunesAppInfo, error) {
	endpoint, err := buildITunesLookupURL(m.lookupURL, ids, country)
	if err != nil {
		return nil, err
	}

	timeout := m.lookupTimeout
	if timeout <= 0 {
		timeout = defaultMASLookupTimeout
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}

	client := m.client
	if client == nil {
		client = hardenedHTTPClient(nil, timeout)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if err := validateHTTPSURL(resp.Request.URL.String()); err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, responseError(ctx, resp)
	}

	data, err := readMetadataResponse(resp.Body)
	if err != nil {
		return nil, err
	}

	var payload itunesLookupResponse
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, err
	}

	out := make(map[string]itunesAppInfo, len(payload.Results))
	for _, entry := range payload.Results {
		if entry.TrackID <= 0 {
			continue
		}
		ver := strings.TrimSpace(entry.Version)
		if ver == "" {
			continue
		}
		out[strconv.FormatInt(entry.TrackID, 10)] = itunesAppInfo{
			TrackID:          entry.TrackID,
			Version:          ver,
			MinimumOSVersion: strings.TrimSpace(entry.MinimumOSVersion),
		}
	}
	return out, nil
}

func (m *MASChecker) isOSCompatible(ctx context.Context, minOS string) bool {
	minOS = strings.TrimSpace(minOS)
	if minOS == "" {
		return true
	}
	osVer := m.runningOSVersion(ctx)
	if osVer == "" {
		return true
	}
	return !version.IsNewer(osVer, minOS)
}

func (m *MASChecker) runningOSVersion(ctx context.Context) string {
	m.osVersionOnce.Do(func() {
		if m.osVersionFn != nil {
			m.osVersion = parseOSVersion(m.osVersionFn(ctx))
			return
		}
		out, err := m.runner.Run(ctx, "sw_vers", "-productVersion")
		if err != nil {
			return
		}
		m.osVersion = parseOSVersion(string(out))
	})
	return m.osVersion
}

func (m *MASChecker) storeCountry(ctx context.Context) string {
	m.countryOnce.Do(func() {
		if m.countryFn != nil {
			m.country = normalizeCountryCode(m.countryFn(ctx))
			return
		}
		out, err := m.runner.Run(ctx, "defaults", "read", "-g", "AppleLocale")
		if err != nil {
			return
		}
		m.country = parseCountryCode(string(out))
	})
	return m.country
}

func buildITunesLookupURL(baseURL string, ids []string, country string) (string, error) {
	parsed, err := url.Parse(baseURL)
	if err != nil {
		return "", err
	}
	q := parsed.Query()
	q.Set("id", strings.Join(ids, ","))
	q.Set("media", "software")
	// platform: entity=desktopSoftware restricts Apple's lookup API to the Mac App Store catalog.
	q.Set("entity", "desktopSoftware")
	if country != "" {
		q.Set("country", country)
	}
	parsed.RawQuery = q.Encode()
	return parsed.String(), nil
}

func matchMASOutdated(a *app.App, items []masOutdatedItem) masOutdatedItem {
	if masID := parseMASID(a.MASID); masID != "" {
		for _, item := range items {
			if item.ID == masID {
				return item
			}
		}
		return masOutdatedItem{}
	}
	name := strings.ToLower(normalizeMASName(a.Name))
	if name == "" {
		return masOutdatedItem{}
	}
	var exact, partial masOutdatedItem
	for _, item := range items {
		candidate := strings.ToLower(normalizeMASName(item.Name))
		var match *masOutdatedItem
		switch {
		case candidate == name:
			match = &exact
		case strings.Contains(candidate, name):
			match = &partial
		default:
			continue
		}
		if match.ambiguous || match.ID != "" && match.ID != item.ID {
			*match = masOutdatedItem{ambiguous: true}
		} else {
			*match = item
		}
	}
	if exact.ID != "" || exact.ambiguous {
		return exact
	}
	return partial
}

func normalizeMASName(name string) string {
	return strings.TrimSpace(strings.Trim(name, "\u200e\u200f"))
}

func parseMASID(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "(null)" {
		return ""
	}
	id, err := strconv.ParseUint(trimmed, 10, 64)
	if err != nil || id == 0 {
		return ""
	}
	return strconv.FormatUint(id, 10)
}

func parseOSVersion(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if !numericOSVersionRegex.MatchString(trimmed) {
		return ""
	}
	return trimmed
}

func parseCountryCode(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsAny(s, " \t\r\n") {
		return ""
	}
	base, modifiers, hasMod := strings.Cut(s, "@")
	if hasMod {
		for part := range strings.SplitSeq(modifiers, ";") {
			key, val, ok := strings.Cut(part, "=")
			if ok && strings.EqualFold(key, "rg") && len(val) >= 2 {
				if cc := normalizeCountryCode(val[:2]); cc != "" {
					return cc
				}
			}
		}
	}
	base, _, _ = strings.Cut(base, ".")
	parts := strings.FieldsFunc(base, func(r rune) bool { return r == '_' || r == '-' })
	if len(parts) < 2 || !isASCIILetters(parts[0]) || len(parts[0]) < 2 || len(parts[0]) > 3 {
		return ""
	}
	for _, part := range parts[1:] {
		if len(part) == 1 {
			break
		}
		if cc := normalizeCountryCode(part); cc != "" {
			return cc
		}
	}
	return ""
}

func normalizeCountryCode(code string) string {
	code = strings.TrimSpace(code)
	if len(code) != 2 || !isASCIILetters(code) {
		return ""
	}
	return strings.ToLower(code)
}

func isASCIILetters(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') {
			return false
		}
	}
	return true
}

// parseMASOutdated parses the text output of `mas outdated`.
func parseMASOutdated(data []byte) ([]masOutdatedItem, error) {
	var items []masOutdatedItem
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")

	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		matches := masOutdatedRegex.FindStringSubmatch(line)
		if matches == nil {
			continue
		}

		items = append(items, masOutdatedItem{
			ID:             matches[1],
			Name:           matches[2],
			CurrentVersion: matches[3],
			LatestVersion:  matches[4],
		})
	}

	return items, nil
}
