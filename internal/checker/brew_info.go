package checker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/lu-zhengda/updater/internal/app"
	"github.com/lu-zhengda/updater/internal/version"
)

// brewInfoRetryDelay is the pause before retrying a failed brew info call.
// A var so tests can shorten it.
var brewInfoRetryDelay = 500 * time.Millisecond

// brewInfoResponse represents the JSON response from `brew info --cask --json=v2`.
type brewInfoResponse struct {
	Casks []brewInfoCask `json:"casks"`
}

type brewInfoCask struct {
	Token     string                       `json:"token"`
	FullToken string                       `json:"full_token"`
	Installed string                       `json:"installed"`
	Version   string                       `json:"version"`
	URL       string                       `json:"url"`
	Sha256    string                       `json:"sha256"`
	Artifacts []map[string]json.RawMessage `json:"artifacts"`
}

func (c brewInfoCask) cliOnly() bool {
	binary := false
	for _, artifact := range c.Artifacts {
		if artifact["app"] != nil || artifact["suite"] != nil {
			return false
		}
		if raw := artifact["artifact"]; raw != nil {
			var args []json.RawMessage
			var source, target string
			if json.Unmarshal(raw, &args) == nil && len(args) > 0 {
				_ = json.Unmarshal(args[0], &source)
			}
			_ = json.Unmarshal(artifact["target"], &target)
			if strings.EqualFold(path.Ext(source), ".app") || strings.EqualFold(path.Ext(target), ".app") {
				return false
			}
		}
		binary = binary || artifact["binary"] != nil
	}
	return binary
}

// ListInstalledCLICasks maps qualified tokens to installed versions for casks
// that declare an executable and no app or suite artifact.
func ListInstalledCLICasks(ctx context.Context, runner CmdRunner) (map[string]string, error) {
	output, err := runner.Run(ctx, "brew", "info", "--installed", "--cask", "--json=v2")
	if err != nil {
		return nil, fmt.Errorf("failed to inspect installed brew casks: %w", err)
	}
	var info brewInfoResponse
	if err := json.Unmarshal(output, &info); err != nil {
		return nil, fmt.Errorf("failed to parse installed brew casks: %w", err)
	}
	casks := make(map[string]string)
	for _, c := range info.Casks {
		if c.FullToken != "" && c.Installed != "" && c.cliOnly() {
			casks[c.FullToken] = c.Installed
		}
	}
	return casks, nil
}

// brewCaskArtifact is the update-relevant data parsed from brew info output.
type brewCaskArtifact struct {
	Version          string
	DownloadURL      string
	DownloadDigest   string
	InstallerPackage string
}

// BrewInfoChecker checks for updates using `brew info --cask --json=v2`.
// Unlike BrewChecker, this works for any cask regardless of whether
// it was installed via brew.
type BrewInfoChecker struct {
	runner CmdRunner
}

// NewBrewInfoChecker creates a new BrewInfoChecker with the given command runner.
func NewBrewInfoChecker(runner CmdRunner) *BrewInfoChecker {
	if runner == nil {
		runner = &RealCmdRunner{}
	}
	return &BrewInfoChecker{runner: runner}
}

// Name returns the checker's display name.
func (b *BrewInfoChecker) Name() string {
	return "brew-info"
}

// CanCheck accepts known casks and apps with eligible cask candidates.
func (b *BrewInfoChecker) CanCheck(a *app.App) bool {
	return a.CaskName != "" || len(a.PendingCaskTokens) > 0
}

// ErrNoMatchingCask means Homebrew has no app cask for the candidate tokens.
var ErrNoMatchingCask = errors.New("no matching Homebrew app cask")

// Check runs `brew info --cask --json=v2 <cask-name>` and compares versions.
func (b *BrewInfoChecker) Check(ctx context.Context, a *app.App) (*UpdateResult, error) {
	token, output, err := b.caskInfo(ctx, a)
	if err != nil {
		return nil, err
	}
	artifact, err := parseBrewInfo(output)
	if err != nil {
		return nil, fmt.Errorf("failed to parse brew info for %s: %w", token, err)
	}

	currentVersion := caskInstalledVersion(a.Version, a.Build, artifact.Version)
	return &UpdateResult{
		App:              a,
		Source:           "brew-info",
		CurrentVersion:   currentVersion,
		LatestVersion:    artifact.Version,
		HasUpdate:        version.IsNewer(currentVersion, artifact.Version),
		IsMajorUpdate:    version.IsMajorUpgrade(currentVersion, artifact.Version),
		DownloadURL:      artifact.DownloadURL,
		DownloadDigest:   artifact.DownloadDigest,
		InstallerPackage: artifact.InstallerPackage,
	}, nil
}

func (b *BrewInfoChecker) caskInfo(ctx context.Context, a *app.App) (string, []byte, error) {
	token := a.CaskName
	if token == "" {
		if len(a.PendingCaskTokens) == 0 {
			return "", nil, fmt.Errorf("failed to check brew info: no cask name for %s", a.Name)
		}
		for _, candidate := range a.PendingCaskTokens {
			if err := ctx.Err(); err != nil {
				return "", nil, err
			}
			data, err := b.runner.Run(ctx, "brew", "info", "--cask", "--json=v2", candidate)
			if err == nil && caskMatchesApp(data, a) {
				return candidate, data, nil
			}
		}
		if err := ctx.Err(); err != nil {
			return "", nil, err
		}
		return "", nil, ErrNoMatchingCask
	}

	output, err := b.runner.Run(ctx, "brew", "info", "--cask", "--json=v2", token)
	if err != nil {
		// brew fails transiently when several brew processes contend for its
		// locks/cache during a concurrent check run; retry once after a pause.
		select {
		case <-ctx.Done():
			return "", nil, ctx.Err()
		case <-time.After(brewInfoRetryDelay):
		}
		output, err = b.runner.Run(ctx, "brew", "info", "--cask", "--json=v2", token)
		if err != nil {
			return "", nil, fmt.Errorf("failed to run brew info for %s: %w", token, err)
		}
	}

	return token, output, nil
}

// caskInstalledVersion selects the bundle version corresponding to a cask's
// version scheme. Casks do not say which plist key they use, so only prefer the
// build for an exact match or a numeric build suffix shared with the cask.
// Comparing every cask against both versions would hide real releases when an
// app uses an unrelated (and numerically much larger) internal build counter.
func caskInstalledVersion(shortVersion, buildVersion, latest string) string {
	if buildVersion == "" || latest == shortVersion {
		return shortVersion
	}
	if shortVersion == "" || latest == buildVersion {
		return buildVersion
	}

	short, build, cask := numericVersionParts(shortVersion), numericVersionParts(buildVersion), numericVersionParts(latest)
	// OneDrive packs the first two release components together in its plist
	// build. Only use its revision if the entire installed release matches.
	if len(short) >= 2 && len(build) == len(short) && len(cask) == len(short)+1 {
		if revision, ok := strings.CutPrefix(buildVersion, strings.Replace(shortVersion, ".", "", 1)+"."); ok {
			return shortVersion + "." + revision
		}
	}
	if len(short) == 0 || len(build) == 0 || len(build) != len(cask) {
		return shortVersion
	}

	// A build may append components to the installed short version: 1.2.3.40.
	if len(build) > len(short) && slices.Equal(build[:len(short)], short) {
		return buildVersion
	}

	// Some version schemes replace the last release component with a build
	// counter or date, e.g. 3.7.2 vs 3.7.50321.
	// Require a shared installed release prefix and at least three extra digits
	// in both build suffixes, so an ordinary patch increment still uses short.
	last := len(short) - 1
	if len(short) == len(build) && last > 0 && slices.Equal(short[:last], build[:last]) &&
		len(build[last]) >= len(short[last])+3 && len(cask[last]) >= len(short[last])+3 {
		return buildVersion
	}
	return shortVersion
}

func numericVersionParts(v string) []string {
	parts := strings.Split(v, ".")
	for i, part := range parts {
		if part == "" || strings.IndexFunc(part, func(r rune) bool { return r < '0' || r > '9' }) != -1 {
			return nil
		}
		n, err := strconv.ParseUint(part, 10, 64)
		if err != nil {
			return nil
		}
		parts[i] = strconv.FormatUint(n, 10)
	}
	return parts
}

// parseBrewInfo extracts the version and download artifact from brew info JSON
// output. Handles composite versions like "4.60.1,218372" by taking the part
// before the comma. Casks declaring `sha256 :no_check` yield an empty digest.
func parseBrewInfo(data []byte) (brewCaskArtifact, error) {
	var resp brewInfoResponse
	if err := json.Unmarshal(data, &resp); err != nil {
		return brewCaskArtifact{}, fmt.Errorf("failed to unmarshal brew info JSON: %w", err)
	}

	if len(resp.Casks) == 0 {
		return brewCaskArtifact{}, fmt.Errorf("no cask found in brew info response")
	}

	cask := resp.Casks[0]
	v := cask.Version
	// Strip composite build number suffix (e.g., "4.60.1,218372" → "4.60.1").
	// A comma with nothing before it is not a version.
	if idx := strings.IndexByte(v, ','); idx != -1 {
		v = v[:idx]
	}
	if v == "" {
		return brewCaskArtifact{}, fmt.Errorf("empty version in brew info response")
	}

	artifact := brewCaskArtifact{
		Version:          v,
		DownloadURL:      cask.URL,
		InstallerPackage: extractManualPkgHint(cask.Artifacts),
	}
	if cask.Sha256 != "" && cask.Sha256 != "no_check" {
		artifact.DownloadDigest = "sha256:" + cask.Sha256
	}
	return artifact, nil
}

func extractManualPkgHint(artifacts []map[string]json.RawMessage) string {
	for _, artifact := range artifacts {
		raw := artifact["installer"]
		if raw == nil {
			continue
		}
		var entries []json.RawMessage
		if err := json.Unmarshal(raw, &entries); err != nil {
			continue
		}
		for _, entry := range entries {
			var manual struct {
				Manual string `json:"manual"`
			}
			if err := json.Unmarshal(entry, &manual); err != nil {
				continue
			}
			if isSafePkgFilename(manual.Manual) {
				return manual.Manual
			}
		}
	}
	return ""
}

func isSafePkgFilename(name string) bool {
	if name == "" || strings.TrimSpace(name) != name {
		return false
	}
	if strings.HasPrefix(name, ".") || strings.Contains(name, "..") || strings.ContainsAny(name, `/\`) {
		return false
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	if path.Base(name) != name {
		return false
	}
	ext := path.Ext(name)
	if !strings.EqualFold(ext, ".pkg") {
		return false
	}
	return strings.TrimSpace(strings.TrimSuffix(name, ext)) != ""
}

// CaskInfoVersion returns the version brew info --cask --json=v2 reports.
// That version is what `brew upgrade --cask` will install. It is not the
// GitHub release tag.
func CaskInfoVersion(data []byte) (string, error) {
	artifact, err := parseBrewInfo(data)
	if err != nil {
		return "", err
	}
	return artifact.Version, nil
}

// AppCaskMatches reports whether Homebrew has an app cask whose artifacts or
// uninstall identifiers confirm it matches the installed app.
func AppCaskMatches(ctx context.Context, runner CmdRunner, name string, a *app.App) bool {
	output, err := runner.Run(ctx, "brew", "info", "--cask", "--json=v2", name)
	if err != nil {
		return false
	}
	return caskMatchesApp(output, a)
}

// CaskState reports whether Homebrew has a cask installed, and whether the cask
// still installs an app with the file name of appPath.
func CaskState(ctx context.Context, runner CmdRunner, token, appPath string) (installed, keepsApp bool, err error) {
	output, err := runner.Run(ctx, "brew", "info", "--cask", "--json=v2", token)
	if err != nil {
		return false, false, err
	}
	var info brewInfoResponse
	if err := json.Unmarshal(output, &info); err != nil {
		return false, false, err
	}
	if len(info.Casks) == 0 {
		return false, false, fmt.Errorf("no cask %s", token)
	}
	cask, otherApp := info.Casks[0], false
	for _, artifact := range cask.Artifacts {
		if artifactMatchesAppName(artifact, normalizeAppBaseName(appPath)) {
			return cask.Installed != "", true, nil
		}
		otherApp = otherApp || hasJSONValue(artifact["app"])
	}
	return cask.Installed != "", !otherApp, nil
}

func caskMatchesApp(output []byte, a *app.App) bool {
	if a == nil {
		return false
	}
	var info brewInfoResponse
	if json.Unmarshal(output, &info) != nil || len(info.Casks) == 0 || info.Casks[0].cliOnly() {
		return false
	}
	if a.InstalledViaBrew {
		return true
	}
	return info.Casks[0].matchesApp(a)
}

func (c brewInfoCask) matchesApp(a *app.App) bool {
	appName := installedAppName(a)
	bundleID := strings.ToLower(strings.TrimSpace(a.BundleID))
	for _, artifact := range c.Artifacts {
		if appName != "" && artifactMatchesAppName(artifact, appName) {
			return true
		}
		if bundleID != "" && artifactMatchesBundleID(artifact, bundleID) {
			return true
		}
	}
	return false
}

func installedAppName(a *app.App) string {
	if a == nil {
		return ""
	}
	if p := strings.TrimSpace(a.Path); p != "" {
		return normalizeAppBaseName(p)
	}
	if n := strings.TrimSpace(a.Name); n != "" {
		return stripAppSuffix(n)
	}
	return ""
}

func normalizeAppBaseName(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	base := path.Base(strings.ReplaceAll(raw, `\`, `/`))
	if base == "." || base == "/" {
		return ""
	}
	return stripAppSuffix(base)
}

func stripAppSuffix(name string) string {
	name = strings.TrimSpace(name)
	if len(name) >= 4 && strings.EqualFold(name[len(name)-4:], ".app") {
		name = name[:len(name)-4]
	}
	return strings.ToLower(strings.TrimSpace(name))
}

func hasAppExt(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return false
	}
	base := path.Base(strings.ReplaceAll(raw, `\`, `/`))
	if base == "." || base == "/" {
		return false
	}
	return strings.EqualFold(path.Ext(base), ".app") && len(base) > len(".app")
}

func hasJSONValue(raw json.RawMessage) bool {
	trimmed := strings.TrimSpace(string(raw))
	return trimmed != "" && trimmed != "null"
}

func artifactMatchesAppName(artifact map[string]json.RawMessage, want string) bool {
	if raw := artifact["app"]; hasJSONValue(raw) {
		if matchAppArtifactEntries(raw, artifact["target"], want, false) {
			return true
		}
	}
	if raw := artifact["artifact"]; hasJSONValue(raw) {
		if matchAppArtifactEntries(raw, artifact["target"], want, true) {
			return true
		}
	}
	return false
}

func matchAppArtifactEntries(raw, siblingTarget json.RawMessage, want string, requireAppExt bool) bool {
	var entries []json.RawMessage
	if json.Unmarshal(raw, &entries) == nil {
		for _, entry := range entries {
			var s string
			if json.Unmarshal(entry, &s) == nil {
				if matchesCandidateAppPath(s, want, requireAppExt) {
					return true
				}
				continue
			}
			var targetObj struct {
				Target string `json:"target"`
			}
			if json.Unmarshal(entry, &targetObj) == nil && targetObj.Target != "" {
				if matchesCandidateAppPath(targetObj.Target, want, requireAppExt) {
					return true
				}
			}
		}
	} else {
		var s string
		if json.Unmarshal(raw, &s) == nil && matchesCandidateAppPath(s, want, requireAppExt) {
			return true
		}
	}
	if hasJSONValue(siblingTarget) {
		var target string
		if json.Unmarshal(siblingTarget, &target) == nil && matchesCandidateAppPath(target, want, requireAppExt) {
			return true
		}
	}
	return false
}

func matchesCandidateAppPath(candidate, want string, requireAppExt bool) bool {
	if requireAppExt && !hasAppExt(candidate) {
		return false
	}
	got := normalizeAppBaseName(candidate)
	return got != "" && got == want
}

func artifactMatchesBundleID(artifact map[string]json.RawMessage, bundleID string) bool {
	if raw := artifact["uninstall"]; hasJSONValue(raw) && uninstallMatchesBundleID(raw, bundleID) {
		return true
	}
	if raw := artifact["zap"]; hasJSONValue(raw) && zapMatchesBundleID(raw, bundleID) {
		return true
	}
	return false
}

func uninstallMatchesBundleID(raw json.RawMessage, bundleID string) bool {
	var entries []json.RawMessage
	if json.Unmarshal(raw, &entries) != nil {
		return false
	}
	for _, entryRaw := range entries {
		var entry map[string]json.RawMessage
		if json.Unmarshal(entryRaw, &entry) != nil {
			continue
		}
		for _, key := range []string{"quit", "launchctl"} {
			for _, id := range parseStringOrList(entry[key]) {
				if strings.EqualFold(id, bundleID) {
					return true
				}
			}
		}
		for _, id := range parseStringOrList(entry["pkgutil"]) {
			lower := strings.ToLower(id)
			if lower == bundleID || strings.HasPrefix(lower, bundleID+".") {
				return true
			}
		}
	}
	return false
}

func zapMatchesBundleID(raw json.RawMessage, bundleID string) bool {
	var entries []json.RawMessage
	if json.Unmarshal(raw, &entries) != nil {
		return false
	}
	for _, entryRaw := range entries {
		var entry map[string]json.RawMessage
		if json.Unmarshal(entryRaw, &entry) != nil {
			continue
		}
		for _, key := range []string{"trash", "delete"} {
			for _, p := range parseStringOrList(entry[key]) {
				if zapPathMatchesBundleID(p, bundleID) {
					return true
				}
			}
		}
	}
	return false
}

func zapPathMatchesBundleID(rawPath, bundleID string) bool {
	rawPath = strings.TrimSpace(rawPath)
	if rawPath == "" || bundleID == "" {
		return false
	}
	base := path.Base(strings.ReplaceAll(rawPath, `\`, `/`))
	if base == "." || base == "/" {
		return false
	}
	lower := strings.ToLower(base)
	return lower == bundleID || strings.HasPrefix(lower, bundleID+".")
}

func parseStringOrList(raw json.RawMessage) []string {
	if !hasJSONValue(raw) {
		return nil
	}
	var single string
	if json.Unmarshal(raw, &single) == nil {
		if s := strings.TrimSpace(single); s != "" {
			return []string{s}
		}
		return nil
	}
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) != nil {
		return nil
	}
	var out []string
	for _, elem := range list {
		var s string
		if json.Unmarshal(elem, &s) == nil {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
	}
	return out
}
