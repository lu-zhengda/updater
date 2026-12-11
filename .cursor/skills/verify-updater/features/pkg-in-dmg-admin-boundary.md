# PKG-in-DMG and admin authorization boundary

A non-brew-managed app whose update ships as a `.pkg` (either directly or inside a `.dmg`) verifies its Developer ID Installer signature and notarization before crossing the macOS administrator authorization boundary. Background auto-updates skip admin `.pkg` updates quietly without downloading or generating failure noise, while manual updates still reach the interactive macOS password prompt.

## Sub-features

- `cask-artifact-resolution` resolves a Homebrew cask via `brew info --cask --json=v2 <cask-token>` into an artifact URL, expected `sha256`, and optional `artifacts[].installer[].manual` `.pkg` filename hint (`UpdateResult.InstallerPackage`).
- `dmg-mount-and-pkg-select` downloads and verifies the artifact `sha256`, attaches the DMG (`hdiutil attach`), selects the target `.pkg` (using `installer.manual` hint when present, or a single non-uninstall `.pkg` in the volume), stages it into a temp directory under `$TMPDIR`, and detaches the DMG (`hdiutil detach`) before verification.
- `pkg-signature-verification` runs `VerifyInstallerPackage` against the installed app: `codesign --display --verbose=4` for the installed app's Developer Team ID, `/usr/sbin/pkgutil --check-signature` for a valid `Developer ID Installer` certificate matching that Team ID, and `/usr/sbin/spctl --assess --type install --verbose=4` for notarization and Gatekeeper acceptance.
- `admin-authorization-boundary` separates interactive updates (`AllowAuthorizationPrompt=true`: `/usr/bin/osascript` invoking `do shell script ... with administrator privileges`) from unattended/background updates (`AllowAuthorizationPrompt=false`: `/usr/bin/sudo -n /usr/sbin/installer -pkg <pkg> -target /`, returning `installer.ErrPackageAuthorization`).
- `background-quiet-skip` ensures background auto-updates (`autoUpdateAfterNotify` and `updater update --auto`) skip known admin `.pkg` updates before downloading, cache unhinted `ErrPackageAuthorization` results per `(bundleID, latestVersion)` for the process lifetime, emit no `"Needs attention"` notification or `~/.local/share/updater/history.json` failure, and leave the menu-bar row plain pending so manual Update remains unchanged.

## How to get to it (user POV)

- Background auto-update runs via menu-bar YOLO Mode (`autoUpdateAfterNotify`), `updater notify --auto-update`, or `updater update --auto`. Known `.pkg` updates (hinted or `.pkg` URL) are skipped silently before downloading; unhinted DMGs containing a `.pkg` stop cleanly at the unattended boundary and are cached for that version.
- Manual update runs via the menu-bar **Update** button (`updater update --bundle-id <id>`), CLI (`updater update <app>`), or interactive TUI (`updater ui`). Those paths set `AllowAuthorizationPrompt=true`, ignore the background skip cache, and display the macOS administrator password prompt via `osascript`.
- Dry-run inspection runs via `updater update --bundle-id <id> --dry-run`, which prints the `direct install` plan for a non-brew-managed app.

## Driving it with verify-updater

Preconditions:

- This scenario verifies a local build and the live macOS toolchain (`brew`, `curl`, `shasum`, `hdiutil`, `codesign`, `pkgutil`, `spctl`, `osascript`, `sudo`); it is not part of the published-release `verify-updater.sh` run.
- Use a scratch directory under `$TMPDIR` (for example `$TMPDIR/verify-pkg-boundary`) and do not modify `/Applications` or run an actual privileged install in unattended mode.
- Unattended runs must stop at the macOS admin password prompt and report explicitly that the prompt itself was not clicked.

- **Resolve cask metadata.** Run `HOMEBREW_NO_AUTO_UPDATE=1 brew info --cask --json=v2 <cask-token>`. Confirm the JSON provides the artifact `url`, `sha256`, and (for hinted DMG-with-pkg casks) `artifacts[].installer[].manual` naming a bare `.pkg` file.
- **Download and verify checksum.** Download the artifact into `$TMPDIR/verify-pkg-boundary/` with `curl -fsSL` and verify `shasum -a 256` matches the `sha256` from `brew info`.
- **Mount and select the `.pkg`.** Attach read-only without Finder UI: `hdiutil attach -nobrowse -readonly -mountpoint "$TMPDIR/verify-pkg-boundary/mnt" <dmg-path>` (in code, `installDMG` attaches with `hdiutil attach -nobrowse -plist`, lists entries, selects the `.pkg`, stages it to `$TMPDIR/updater-dmg-pkg-*`, and detaches before verification). Confirm `.pkg` selection: when `installer.manual` is set, that exact `.pkg` is chosen even if other `.pkg` files exist; when unhinted, a single non-uninstall `.pkg` in the volume is chosen (ignoring names containing `uninstall`, `remove`, or `removal`). Copy the `.pkg` into `$TMPDIR/verify-pkg-boundary/` and detach the volume with `hdiutil detach "$TMPDIR/verify-pkg-boundary/mnt" -quiet`.
- **Verify `VerifyInstallerPackage` checks.** Inspect the installed app's team ID with `/usr/bin/codesign --display --verbose=4 <installed-app-path>` (`TeamIdentifier=...`). Run `/usr/sbin/pkgutil --check-signature <staged-pkg>` and confirm exit `0` with `1. Developer ID Installer: ... (<TeamID>)` matching the installed app's Team ID. Run `/usr/sbin/spctl --assess --type install --verbose=4 <staged-pkg>` and confirm exit `0` (notarized and accepted by Gatekeeper).
- **Verify the authorization boundary.**
  - *Unattended / background (`AllowAuthorizationPrompt=false`):* Confirm `installPKG` invokes `/usr/bin/sudo -n /usr/sbin/installer -pkg <pkg> -target /` without prompting and maps non-interactive sudo auth errors to `installer.ErrPackageAuthorization`.
  - *Interactive / manual (`AllowAuthorizationPrompt=true`):* Confirm `installPKG` invokes `/usr/bin/osascript -e` with `do shell script ("/usr/sbin/installer -pkg " & quoted form of (item 1 of argv) & " -target / 2>&1") with administrator privileges`. On a dry-run local build check, run `updater update --bundle-id <id> --dry-run` and confirm it prints `direct install` for the app. Stop before clicking the macOS admin password prompt in unattended verification and report explicitly that the prompt itself was not clicked.
- **Verify background auto-update quiet-skip.** Drive via `go test -race ./cmd/updater -run 'Test.*Pkg|Test.*AdminPkg'` and/or a local build with an isolated `HOME` under `$TMPDIR`:
  - *(a) Hinted / `.pkg` URL pre-skip:* Confirm `InstallerPackage != ""` or a download URL whose parsed path ends in `.pkg` (case-insensitive, ignoring `?query` and `#fragment`) downloads `0` bytes and skips before calling the installer. Confirm brew-managed (`InstalledViaBrew`) casks are not skipped.
  - *(b) Unhinted DMG-with-pkg session cache:* Confirm cycle 1 attempts once, receives `ErrPackageAuthorization`, and caches `(bundleID, latestVersion)`; cycle 2 skips before download (`0` bytes); bumping `latestVersion` clears the old key's effect and attempts again.
  - *(c) No noise:* Confirm neither pre-skipped `.pkg` updates nor `ErrPackageAuthorization` results appear in `failed`, trigger a `"Needs attention"` notification via `updateResultNotice`, or write a failure entry to `~/.local/share/updater/history.json`. Non-authorization errors (such as network failures) still notify and record.
  - *(d) Pending state and manual path:* Confirm `HasUpdate` remains `true` (menu-bar row stays plain pending with no new badge/label) and manual `updater update --bundle-id <id>` (without `--auto`) ignores the pre-skip and session cache and still reaches the `osascript` authorization boundary.
- **Cleanup.** Detach any test mount (`hdiutil detach "$TMPDIR/verify-pkg-boundary/mnt" -quiet`, falling back to `-force -quiet` if busy) and remove `$TMPDIR/verify-pkg-boundary` plus any leftover `$TMPDIR/updater-install-*` or `$TMPDIR/updater-dmg-pkg-*` directories created by the run. Confirm no test entries were written to `~/.local/share/updater/history.json`.

## Gotchas

- Never click or automate the macOS administrator password dialog during an unattended run; stop at the authorization boundary and record explicitly in the report that the prompt itself was not clicked.
- `hdiutil detach` must run before `VerifyInstallerPackage` and `installPKG`, and again in cleanup if any step fails, so stale volumes do not remain mounted under `/Volumes/`.
- A DMG or ZIP URL with `pkg` only in its directory name, query string, or fragment (for example `/pkg/app.dmg?format=pkg#file.pkg`) is not a `.pkg` URL and must not be pre-skipped.
- The session cache is strictly in-memory and process-lifetime, keyed by `(bundleID, latestVersion)`. Manual updates (`AllowAuthorizationPrompt=true`) must neither consult nor populate it.
- Keep all temporary downloads, mounts, and test `HOME` directories under `$TMPDIR` so cleanup leaves the repository clean without changing `.cursor/skills/verify-updater/scripts/cleanup-allowlist.txt`.
