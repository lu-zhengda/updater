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
			if err == nil && isAppCask(data) {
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

// AppCaskExists checks whether Homebrew has a cask suitable for app enrichment.
func AppCaskExists(ctx context.Context, runner CmdRunner, name string) bool {
	output, err := runner.Run(ctx, "brew", "info", "--cask", "--json=v2", name)
	if err != nil {
		return false
	}
	return isAppCask(output)
}

func isAppCask(output []byte) bool {
	var info brewInfoResponse
	return json.Unmarshal(output, &info) == nil && len(info.Casks) > 0 && !info.Casks[0].cliOnly()
}
