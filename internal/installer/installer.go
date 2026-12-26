package installer

import (
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/lu-zhengda/updater/internal/checker"
	"github.com/lu-zhengda/updater/internal/signing"
	"github.com/lu-zhengda/updater/internal/useragent"
)

const maxDownloadSize int64 = 4 << 30 // 4 GiB

var dmgDetachRetryDelay = 200 * time.Millisecond

// ErrPackageAuthorization means the package installer never received permission to run.
var ErrPackageAuthorization = errors.New("package installation requires administrator authorization")

// ErrAppManagement means macOS denied access to replace an app bundle.
var ErrAppManagement = errors.New("macOS blocked app replacement; check System Settings → Privacy & Security → App Management for Updater or the app that launched it")

type artifactVerifier interface {
	VerifyReplacementApp(context.Context, string, string) error
	VerifyInstallerPackage(context.Context, string, string) error
}

type installError struct {
	err             error
	mayHaveModified bool
}

func (e *installError) Error() string { return e.err.Error() }
func (e *installError) Unwrap() error { return e.err }

// MayRequireRollback reports whether a failed install reached a point where
// the existing app may have been modified. Download, extraction, and security
// verification failures return false and must not touch a healthy app.
func MayRequireRollback(err error) bool {
	var installErr *installError
	return errors.As(err, &installErr) && installErr.mayHaveModified
}

// Installer downloads and installs macOS app updates.
type Installer struct {
	runner   checker.CmdRunner
	client   *http.Client
	verifier artifactVerifier

	// AllowAuthorizationPrompt is for user-initiated updates in a macOS session.
	AllowAuthorizationPrompt bool
	BeforeInstall            func() error
	RetryAfterQuit           bool
}

// New creates a new Installer.
func New(runner checker.CmdRunner, client *http.Client) *Installer {
	client = secureDownloadClientWith(client)
	return &Installer{runner: runner, client: client, verifier: signing.NewVerifier()}
}

// Install downloads the update from downloadURL and installs it, replacing the
// app at appPath. beforeReplace can quit a running app before replacing its
// bundle. A macOS package manages its own lifecycle after authorization.
func (inst *Installer) Install(ctx context.Context, downloadURL, appPath, appName, expectedDigest string, beforeReplace func()) error {
	return inst.InstallWithPackageHint(ctx, downloadURL, appPath, appName, expectedDigest, "", beforeReplace)
}

// InstallWithPackageHint downloads the update from downloadURL and installs it,
// preferring pkgHint when a mounted DMG contains a macOS installer package.
func (inst *Installer) InstallWithPackageHint(ctx context.Context, downloadURL, appPath, appName, expectedDigest, pkgHint string, beforeReplace func()) error {
	if !inst.AllowAuthorizationPrompt {
		if err := requireFreeSpace(appPath); err != nil {
			return err
		}
	}
	tmpDir, err := os.MkdirTemp("", "updater-install-*")
	if err != nil {
		return fmt.Errorf("failed to create temp dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	localPath, err := inst.download(ctx, downloadURL, tmpDir, expectedDigest)
	if err != nil {
		return err
	}

	ext := strings.ToLower(filepath.Ext(localPath))
	switch ext {
	case ".dmg":
		return inst.installDMG(ctx, localPath, appPath, appName, pkgHint, beforeReplace)
	case ".zip":
		return inst.installZIP(ctx, localPath, appPath, appName, beforeReplace)
	case ".pkg":
		return inst.installPKG(ctx, localPath, appPath)
	default:
		return fmt.Errorf("unsupported file format: %s", ext)
	}
}

// download fetches a URL to a local file in destDir.
// Returns the local file path. Uses Content-Disposition for filename if available.
func (inst *Installer) download(ctx context.Context, rawURL, destDir, expectedDigest string) (string, error) {
	if err := validateSecureURL(rawURL); err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", fmt.Errorf("failed to create download request: %w", err)
	}

	resp, err := inst.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("failed to download: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download failed: status %d", resp.StatusCode)
	}
	if err := validateSecureURL(resp.Request.URL.String()); err != nil {
		return "", fmt.Errorf("download redirected to an insecure URL: %w", err)
	}
	if resp.ContentLength > maxDownloadSize {
		return "", fmt.Errorf("download is too large: %d bytes exceeds %d-byte limit", resp.ContentLength, maxDownloadSize)
	}

	// Determine filename from Content-Disposition or URL path. Use the final
	// (post-redirect) URL: extension-less endpoints like a cask's
	// "/download/latest" often redirect to the actual artifact name.
	filename, err := filenameFromResponse(resp, resp.Request.URL.String())
	if err != nil {
		return "", err
	}
	localPath := filepath.Join(destDir, filename)
	if err := ensureContainedPath(destDir, localPath); err != nil {
		return "", err
	}

	f, err := os.OpenFile(localPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", fmt.Errorf("failed to create file: %w", err)
	}
	defer func() { _ = f.Close() }()

	hasher, err := digestHasher(expectedDigest)
	if err != nil {
		_ = os.Remove(localPath)
		return "", err
	}
	var writer io.Writer = f
	if hasher != nil {
		writer = io.MultiWriter(f, hasher)
	}
	written, err := io.Copy(writer, io.LimitReader(resp.Body, maxDownloadSize+1))
	if err != nil {
		_ = os.Remove(localPath)
		return "", fmt.Errorf("failed to write download: %w", err)
	}
	if written == 0 || resp.ContentLength >= 0 && written != resp.ContentLength {
		_ = os.Remove(localPath)
		return "", fmt.Errorf("incomplete download: received %d bytes (content length %d)", written, resp.ContentLength)
	}
	if written > maxDownloadSize {
		_ = os.Remove(localPath)
		return "", fmt.Errorf("download exceeds %d-byte limit", maxDownloadSize)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(localPath)
		return "", fmt.Errorf("failed to close download: %w", err)
	}
	if err := verifyDigest(expectedDigest, hasher); err != nil {
		_ = os.Remove(localPath)
		return "", err
	}

	return localPath, nil
}

// filenameFromResponse extracts the filename from the response headers or URL.
func filenameFromResponse(resp *http.Response, rawURL string) (string, error) {
	if cd := resp.Header.Get("Content-Disposition"); cd != "" {
		_, params, err := mime.ParseMediaType(cd)
		if err != nil {
			return "", fmt.Errorf("invalid Content-Disposition header: %w", err)
		}
		if name := params["filename"]; name != "" {
			if err := validateFilename(name); err != nil {
				return "", err
			}
			return name, nil
		}
	}
	// Fallback to URL path.
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("invalid download URL: %w", err)
	}
	name := filepath.Base(parsed.Path)
	if name != "." && name != "/" && name != "" {
		if err := validateFilename(name); err != nil {
			return "", err
		}
		return name, nil
	}
	return "download", nil
}

// installDMG mounts a DMG, installs the .app or .pkg inside, and detaches.
func (inst *Installer) installDMG(ctx context.Context, dmgPath, appPath, appName, pkgHint string, beforeReplace func()) (err error) {
	output, err := inst.runner.Run(ctx, "hdiutil", "attach", "-readonly", "-nobrowse", "-noautoopen", "-plist", dmgPath)
	mountPoint, target := attachmentPaths(output)
	if err != nil || mountPoint == "" {
		if err != nil {
			err = fmt.Errorf("failed to mount DMG: %w", err)
		} else {
			err = errors.New("failed to find mount point in hdiutil output")
		}
		return errors.Join(err, inst.cleanupPartialAttach(ctx, dmgPath, target))
	}
	detach := func() error {
		if target == "" {
			return nil
		}
		device := target
		target = ""
		return inst.detachDMG(ctx, device)
	}
	defer func() {
		if cleanupErr := detach(); cleanupErr != nil {
			err = errors.Join(err, cleanupErr)
		}
	}()

	// Find the .app bundle in the mounted volume.
	entries, err := listVolumeEntries(ctx, inst.runner, mountPoint)
	if err != nil {
		return fmt.Errorf("failed to inspect mounted DMG for %s: %w", appName, err)
	}
	if appBundle := selectAppInVolume(entries, mountPoint, appName); appBundle != "" {
		return inst.replaceApp(ctx, appBundle, appPath, beforeReplace, detach)
	}

	pkgSource, err := selectPkgInVolume(entries, mountPoint, appName, pkgHint)
	if err != nil {
		return err
	}
	if pkgSource == "" {
		return fmt.Errorf("no .app bundle or .pkg installer found in DMG for %s", appName)
	}

	pkgTmpDir, err := os.MkdirTemp("", "updater-dmg-pkg-*")
	if err != nil {
		return fmt.Errorf("failed to create temp dir for DMG package: %w", err)
	}
	defer func() { _ = os.RemoveAll(pkgTmpDir) }()

	stagedPkg, err := inst.stageDMGPackage(ctx, mountPoint, pkgSource, pkgTmpDir)
	if err != nil {
		return err
	}

	if err := detach(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return inst.installPKG(ctx, stagedPkg, appPath)
}

func (inst *Installer) detachDMG(ctx context.Context, mountPoint string) error {
	baseCtx := context.Background()
	if ctx != nil {
		baseCtx = context.WithoutCancel(ctx)
	}
	detachCtx, cancel := context.WithTimeout(baseCtx, 30*time.Second)
	defer cancel()
	for attempt := 0; attempt < 3; attempt++ {
		if _, err := inst.runner.Run(detachCtx, "hdiutil", "detach", mountPoint, "-quiet"); err == nil {
			return nil
		}
		if attempt < 2 && dmgDetachRetryDelay > 0 {
			time.Sleep(dmgDetachRetryDelay)
		}
	}
	if _, err := inst.runner.Run(detachCtx, "hdiutil", "detach", mountPoint, "-force", "-quiet"); err != nil {
		return fmt.Errorf("failed to detach DMG %s: %w", mountPoint, err)
	}
	return nil
}

func (inst *Installer) stageDMGPackage(ctx context.Context, mountPoint, srcPkg, pkgTmpDir string) (string, error) {
	if err := ensureContainedPath(mountPoint, srcPkg); err != nil {
		return "", fmt.Errorf("DMG package path escapes mounted volume: %w", err)
	}
	if err := rejectSymlinkOrSpecial(srcPkg); err != nil {
		return "", err
	}
	dstPkg := filepath.Join(pkgTmpDir, filepath.Base(srcPkg))
	if err := ensureContainedPath(pkgTmpDir, dstPkg); err != nil {
		return "", fmt.Errorf("staged package path escapes temporary directory: %w", err)
	}
	if _, err := inst.runner.Run(ctx, "cp", "-a", "--", srcPkg, dstPkg); err != nil {
		return "", fmt.Errorf("failed to copy DMG package: %w", err)
	}
	if err := rejectSymlinkOrSpecial(dstPkg); err != nil {
		return "", err
	}
	return dstPkg, nil
}

func rejectSymlinkOrSpecial(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("failed to inspect installer package: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("installer package must not be a symbolic link")
	}
	if info.Mode().IsRegular() {
		return nil
	}
	if !info.IsDir() {
		return fmt.Errorf("installer package is not a regular file or directory")
	}
	return filepath.WalkDir(path, func(entryPath string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("installer package directory must not contain symbolic links: %s", filepath.Base(entryPath))
		}
		return nil
	})
}

// replaceApp swaps the verified staged copy and the installed bundle atomically.
func (inst *Installer) replaceApp(ctx context.Context, srcBundle, appPath string, beforeReplace func(), afterCopy func() error) error {
	claim, err := claimApp(appPath)
	if err != nil {
		return err
	}
	defer claim.release()
	if err := claim.settleEarlier(ctx, inst.runner, false); err != nil {
		return err
	}
	target := AppBundle{Path: appPath, Name: strings.TrimSuffix(filepath.Base(appPath), ".app")}
	// Preserve the bundle's name: macOS uses it to resolve the executable in
	// signed apps such as Muse that omit CFBundleExecutable.
	in, err := claim.beginInstall(ctx, target, filepath.Base(srcBundle), false)
	if err != nil {
		return err
	}
	keep := false
	defer func() {
		if !keep {
			in.cleanUp()
		}
	}()
	original, statErr := observe(in.App)
	staging := in.incoming()

	if _, err := inst.runner.Run(ctx, "cp", "-a", srcBundle, staging); err != nil {
		return fmt.Errorf("failed to stage new app: %w", err)
	}
	if afterCopy != nil {
		if err := afterCopy(); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Some vendor DMGs (including Chrome) carry Finder metadata that strict
	// codesign verification rejects. Normalize only the disposable copy, and
	// leave quarantine and all other attributes intact. -s avoids following
	// symlinks outside the bundle. Never weaken signature/Gatekeeper checks.
	// Read-only files can reject removal even when the attribute is absent
	// (Muse). Cleanup is best-effort; verification below must still succeed.
	for _, attr := range []string{"com.apple.FinderInfo", "com.apple.ResourceFork"} {
		_, _ = inst.runner.Run(ctx, "/usr/bin/xattr", "-rds", attr, staging)
	}
	if err := inst.verifier.VerifyReplacementApp(ctx, appPath, staging); err != nil {
		return fmt.Errorf("downloaded app failed security verification: %w", err)
	}
	if statErr != nil {
		return fmt.Errorf("failed to inspect installed app: %w", statErr)
	}
	if !runnableBundle(staging) {
		return errors.New("the downloaded app cannot be opened: its main executable is missing or not executable")
	}
	if err := in.markReady(healthSigned); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if inst.BeforeInstall != nil {
		if err := inst.BeforeInstall(); err != nil {
			return err
		}
	} else if beforeReplace != nil {
		beforeReplace()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	keep, err = in.commit(ctx, original)
	if errors.Is(err, ErrAppOpened) && inst.BeforeInstall != nil {
		if deferred := inst.BeforeInstall(); deferred != nil {
			return deferred
		}
	}
	return err
}

// findAppInVolume searches for a .app bundle in the mounted volume.
// Prefers matching by appName, falls back to first .app found.
func findAppInVolume(ctx context.Context, runner checker.CmdRunner, mountPoint, appName string) string {
	entries, err := listVolumeEntries(ctx, runner, mountPoint)
	if err != nil {
		return ""
	}
	return selectAppInVolume(entries, mountPoint, appName)
}

func listVolumeEntries(ctx context.Context, runner checker.CmdRunner, mountPoint string) ([]string, error) {
	output, err := runner.Run(ctx, "ls", mountPoint)
	if err != nil {
		return nil, err
	}
	var entries []string
	for _, line := range strings.Split(strings.TrimSpace(string(output)), "\n") {
		entry := strings.TrimSpace(line)
		if entry != "" {
			entries = append(entries, entry)
		}
	}
	return entries, nil
}

func selectAppInVolume(entries []string, mountPoint, appName string) string {
	var firstApp string
	for _, entry := range entries {
		if !strings.HasSuffix(entry, ".app") {
			continue
		}
		fullPath := filepath.Join(mountPoint, entry)
		if firstApp == "" {
			firstApp = fullPath
		}
		// Prefer matching app name.
		base := strings.TrimSuffix(entry, ".app")
		if strings.EqualFold(base, appName) {
			return fullPath
		}
	}
	return firstApp
}

func selectPkgInVolume(entries []string, mountPoint, appName, pkgHint string) (string, error) {
	var pkgs []string
	for _, entry := range entries {
		if isSafePkgFilename(entry) {
			pkgs = append(pkgs, entry)
		}
	}
	if len(pkgs) == 0 {
		return "", nil
	}
	if isSafePkgFilename(pkgHint) {
		for _, pkg := range pkgs {
			if pkg == pkgHint {
				return filepath.Join(mountPoint, pkg), nil
			}
		}
		var foldMatches []string
		for _, pkg := range pkgs {
			if strings.EqualFold(pkg, pkgHint) {
				foldMatches = append(foldMatches, pkg)
			}
		}
		if len(foldMatches) == 1 {
			return filepath.Join(mountPoint, foldMatches[0]), nil
		}
	}
	var autoPkgs []string
	for _, pkg := range pkgs {
		if !isUninstallPkgName(pkg) {
			autoPkgs = append(autoPkgs, pkg)
		}
	}
	if len(autoPkgs) == 0 {
		return "", nil
	}
	if appName != "" {
		match, ambiguous := matchPkgByAppName(autoPkgs, appName)
		if ambiguous {
			return "", fmt.Errorf("multiple .pkg installers found in DMG for %s", appName)
		}
		if match != "" {
			return filepath.Join(mountPoint, match), nil
		}
	}
	if len(autoPkgs) == 1 {
		return filepath.Join(mountPoint, autoPkgs[0]), nil
	}
	return "", fmt.Errorf("multiple .pkg installers found in DMG for %s", appName)
}

func isUninstallPkgName(name string) bool {
	stem := strings.ToLower(strings.TrimSuffix(name, filepath.Ext(name)))
	return strings.Contains(stem, "uninstall") ||
		strings.Contains(stem, "remove") ||
		strings.Contains(stem, "removal")
}

func matchPkgByAppName(pkgs []string, appName string) (string, bool) {
	var exact []string
	for _, pkg := range pkgs {
		stem := strings.TrimSuffix(pkg, filepath.Ext(pkg))
		if strings.EqualFold(stem, appName) {
			exact = append(exact, pkg)
		}
	}
	if len(exact) == 1 {
		return exact[0], false
	}
	if len(exact) > 1 {
		return "", true
	}
	normApp := normalizePackageName(appName)
	if normApp == "" {
		return "", false
	}
	var prefix []string
	for _, pkg := range pkgs {
		stem := strings.TrimSuffix(pkg, filepath.Ext(pkg))
		if hasNamePrefix(normalizePackageName(stem), normApp) {
			prefix = append(prefix, pkg)
		}
	}
	if len(prefix) == 1 {
		return prefix[0], false
	}
	if len(prefix) > 1 {
		return "", true
	}
	return "", false
}

func normalizePackageName(s string) string {
	s = strings.ToLower(s)
	var b strings.Builder
	inSpace := true
	for _, r := range s {
		if r == '-' || r == '_' || r == ' ' || r == '\t' {
			if !inSpace {
				b.WriteByte(' ')
				inSpace = true
			}
			continue
		}
		b.WriteRune(r)
		inSpace = false
	}
	return strings.TrimSpace(b.String())
}

func hasNamePrefix(normStem, normApp string) bool {
	if normApp == "" || !strings.HasPrefix(normStem, normApp) {
		return false
	}
	if len(normStem) == len(normApp) {
		return true
	}
	next := normStem[len(normApp)]
	return next == ' ' || next == '.'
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
	if filepath.Base(name) != name {
		return false
	}
	ext := filepath.Ext(name)
	if !strings.EqualFold(ext, ".pkg") {
		return false
	}
	return strings.TrimSpace(strings.TrimSuffix(name, ext)) != ""
}

// installZIP extracts a ZIP and copies the .app to the target location.
func (inst *Installer) installZIP(ctx context.Context, zipPath, appPath, appName string, beforeReplace func()) error {
	tmpDir, err := os.MkdirTemp("", "updater-zip-*")
	if err != nil {
		return fmt.Errorf("failed to create temp dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	// Extract using ditto (preserves resource forks and code signatures).
	_, err = inst.runner.Run(ctx, "ditto", "-xk", zipPath, tmpDir)
	if err != nil {
		return fmt.Errorf("failed to extract ZIP: %w", err)
	}

	// Find .app in extracted contents.
	appBundle := findAppInVolume(ctx, inst.runner, tmpDir, appName)
	if appBundle == "" {
		return fmt.Errorf("no .app bundle found in ZIP for %s", appName)
	}

	return inst.replaceApp(ctx, appBundle, appPath, beforeReplace, nil)
}

const authorizePackageScript = `on run argv
	try
		do shell script ("/usr/sbin/installer -pkg " & quoted form of (item 1 of argv) & " -target / 2>&1") with administrator privileges
		return "installed"
	on error detail number status
		return (status as text) & ": " & detail
	end try
end run`

// installPKG verifies the package before requesting administrator privileges.
func (inst *Installer) installPKG(ctx context.Context, pkgPath, appPath string) error {
	if err := inst.verifier.VerifyInstallerPackage(ctx, appPath, pkgPath); err != nil {
		return fmt.Errorf("downloaded package failed security verification: %w", err)
	}
	if !inst.AllowAuthorizationPrompt {
		// platform: sudo -l only reports whether sudo would run the command.
		if out, err := inst.runner.Run(ctx, "/usr/bin/sudo", "-n", "-l", "/usr/sbin/installer", "-pkg", pkgPath, "-target", "/"); isSudoAuthFailure(out, err) {
			return fmt.Errorf("%w; run the update manually", ErrPackageAuthorization)
		}
	}
	target := AppBundle{Path: appPath, Name: strings.TrimSuffix(filepath.Base(appPath), ".app")}
	return inst.KeepCopy(ctx, target, func(ctx context.Context) error { return inst.runPKG(ctx, pkgPath) })
}

func (inst *Installer) runPKG(ctx context.Context, pkgPath string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if inst.BeforeInstall != nil {
		if err := inst.BeforeInstall(); err != nil {
			return err
		}
	}
	if inst.AllowAuthorizationPrompt {
		out, err := inst.runner.Run(ctx, "/usr/bin/osascript", "-e", authorizePackageScript, pkgPath)
		if err == nil {
			result := strings.TrimSpace(string(out))
			if result == "installed" {
				return nil
			}
			status, _, _ := strings.Cut(result, ":")
			switch status {
			case "-128", "-60006":
				return fmt.Errorf("%w: cancelled", ErrPackageAuthorization)
			case "-60005", "-60007":
				return fmt.Errorf("%w: %s", ErrPackageAuthorization, result)
			}
			err = fmt.Errorf("%s", result)
		}
		return &installError{err: fmt.Errorf("failed to install PKG: %w", err), mayHaveModified: true}
	}
	out, err := inst.runner.Run(ctx, "/usr/bin/sudo", "-n", "/usr/sbin/installer", "-pkg", pkgPath, "-target", "/")
	if err != nil {
		if isSudoAuthFailure(out, err) {
			return fmt.Errorf("%w; run the update manually", ErrPackageAuthorization)
		}
		return &installError{err: fmt.Errorf("failed to install PKG: %w", err), mayHaveModified: true}
	}
	return nil
}

func isSudoAuthFailure(out []byte, err error) bool {
	var exit *exec.ExitError
	if len(out) != 0 || !errors.As(err, &exit) {
		return false
	}
	stderr := string(exit.Stderr)
	return strings.Contains(stderr, "sudo: a password is required") ||
		strings.Contains(stderr, "sudo: a terminal is required") ||
		strings.Contains(stderr, "sudo: no askpass program specified") ||
		strings.Contains(stderr, "sudo: sorry, you must have a tty")
}

func secureDownloadClientWith(client *http.Client) *http.Client {
	client = useragent.WrapClient(client)
	if client.Timeout <= 0 {
		clone := *client
		clone.Timeout = 30 * time.Minute
		client = &clone
	}
	previousRedirectPolicy := client.CheckRedirect
	clone := *client
	clone.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if previousRedirectPolicy != nil {
			if err := previousRedirectPolicy(req, via); err != nil {
				return err
			}
		}
		if len(via) >= 10 {
			return fmt.Errorf("too many redirects")
		}
		return validateSecureURL(req.URL.String())
	}
	return &clone
}

func validateSecureURL(rawURL string) error {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("invalid URL: %w", err)
	}
	if parsed.Scheme == "https" && parsed.Hostname() != "" {
		return nil
	}
	if parsed.Scheme == "http" && isLoopbackHost(parsed.Hostname()) {
		return nil
	}
	return fmt.Errorf("URL must use HTTPS")
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func validateFilename(name string) error {
	if name == "" || name == "." || name == ".." || filepath.Base(name) != name || strings.ContainsAny(name, `/\\`) {
		return fmt.Errorf("unsafe download filename %q", name)
	}
	return nil
}

func ensureContainedPath(parent, child string) error {
	parentAbs, err := filepath.Abs(parent)
	if err != nil {
		return fmt.Errorf("failed to resolve download directory: %w", err)
	}
	childAbs, err := filepath.Abs(child)
	if err != nil {
		return fmt.Errorf("failed to resolve download path: %w", err)
	}
	rel, err := filepath.Rel(parentAbs, childAbs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return fmt.Errorf("download path escapes temporary directory")
	}
	return nil
}

func digestHasher(expected string) (hash.Hash, error) {
	if expected == "" {
		return nil, nil
	}
	algorithm, _, ok := strings.Cut(expected, ":")
	if !ok {
		return nil, fmt.Errorf("invalid expected digest format")
	}
	switch strings.ToLower(algorithm) {
	case "sha256":
		return sha256.New(), nil
	case "sha512":
		return sha512.New(), nil
	default:
		return nil, fmt.Errorf("unsupported digest algorithm %q", algorithm)
	}
}

func verifyDigest(expected string, hasher hash.Hash) error {
	if expected == "" {
		return nil
	}
	algorithm, value, _ := strings.Cut(expected, ":")
	var actual string
	switch strings.ToLower(algorithm) {
	case "sha256":
		actual = hex.EncodeToString(hasher.Sum(nil))
	case "sha512":
		actual = base64.StdEncoding.EncodeToString(hasher.Sum(nil))
	}
	if subtle.ConstantTimeCompare([]byte(actual), []byte(value)) != 1 {
		return fmt.Errorf("download digest mismatch")
	}
	return nil
}
