# Cask name-match confirmation

When Updater guesses Homebrew cask tokens from an unmanaged app's filename, display name, or bundle ID, it confirms each candidate against the cask's `brew info --cask --json=v2` metadata before adopting it. A candidate is accepted only if it is an app cask and either its `app` / `.app` `artifact` filename matches the installed bundle, its `uninstall` identifiers (`quit`, `launchctl`, or `pkgutil`) match the app's `CFBundleIdentifier`, or a `zap` `trash`/`delete` path's final component matches the bundle ID. Unconfirmed guesses are dropped quietly with no error or false update.

## Sub-features

- `phase4-enrichment-confirmation` validates each guessed token in `EnrichApps` Phase 4 via `checker.AppCaskMatches`, leaving `CaskName` empty when no candidate confirms.
- `deferred-check-confirmation` validates `PendingCaskTokens` in `BrewInfoChecker.caskInfo` via `caskMatchesApp`, continuing past mismatching candidates to try later ones and returning `checker.ErrNoMatchingCask` (dropped quietly by `CheckAllProgress`) when none match.
- `artifact-filename-match` compares the installed app's base name (from `Path`, or `Name` when `Path` is empty, case-insensitive, with or without `.app`) against the cask's `artifacts[].app` entries (strings, `{"target": "..."}` objects, and the sibling `target` key) and `artifacts[].artifact` entries whose source or target ends in `.app`.
- `uninstall-and-zap-bundle-id-match` compares the installed app's non-empty `BundleID` (case-insensitive) against `artifacts[].uninstall[]` `quit` (string or list), `launchctl` (string or list), and `pkgutil` (string or list, exact match or `<BundleID>.` prefix), as well as the final path component (base name) of `artifacts[].zap[]` `trash` and `delete` entries (string or list, exact match or `<BundleID>.` prefix, covering `.plist`, `.ShipIt`, `.sfl*`, and `.savedState`). This preserves legitimate matches when the `.app` bundle or upstream product was renamed.
- `explicit-and-brew-bypass` skips confirmation for apps owned by Homebrew (`InstalledViaBrew: true`), explicit config `CaskMappings`, and `source_overrides`.

## How to get to it (user POV)

- `updater scan --json` runs `DiscoverAll` (`EnrichApps` Phase 4) and prints `cask_name` only for confirmed, brew-owned, or explicitly mapped apps.
- `updater check --json` and `updater outdated --json` run `DiscoverForCheck` (deferred `PendingCaskTokens`) and `BrewInfoChecker`, silently omitting unconfirmed guesses while reporting genuine cask updates.
- Background auto-update (`updater update --auto` and menu-bar YOLO Mode) uses the same check pipeline, preventing an unrelated cask from being treated as an available update.

## Driving it with verify-updater

Preconditions:

- This scenario verifies a local build against live read-only `brew info --cask --json=v2` metadata; it is not part of the published-release `verify-updater.sh` run.
- Do not install, upgrade, or modify `/Applications`, and do not trigger any macOS administrator authorization prompts.
- The CLI has no dedicated custom apps-directory flag; `DiscoverApps` scans `/Applications`, `$HOME/Applications`, `/Applications/Setapp`, and `$HOME/Applications/Setapp`. Set `HOME` to a scratch directory under `$TMPDIR` (for example `WORK="$TMPDIR/verify-cask-name-match"`) so the throwaway bundle is discovered under `$HOME/Applications` without touching the real `~/Applications` or `~/.config/updater`.

- **Create a throwaway fake `Prism.app` bundle.** Under `WORK="$TMPDIR/verify-cask-name-match"`, create `$WORK/Applications/Prism.app/Contents/Info.plist` with `CFBundleName` = `Prism`, `CFBundleIdentifier` = `dev.prism.manager`, and `CFBundleShortVersionString` = `1.3.3` (no binary or signature needed).
- **Inspect live cask metadata.** Run `HOMEBREW_NO_AUTO_UPDATE=1 brew info --cask --json=v2 prism` and confirm the cask declares `app` `"Prism 11.app"` (with sibling `target` `"/Applications/Prism 11.app"`) and `uninstall` `quit` `"com.GraphPad.Prism"`, neither of which matches `Prism.app` / `dev.prism.manager`.
- **Verify `scan --json` drops the false match.** Build the local binary (with `cmd/updater/panelib` built via `PANEL_HOST_ONLY=1 sh scripts/build-panel.sh`, running with `DYLD_LIBRARY_PATH="$PWD/cmd/updater/panelib"`) and run `HOME="$WORK" HOMEBREW_NO_AUTO_UPDATE=1 ./updater scan --json`. Locate the `dev.prism.manager` entry and confirm `cask_name` is absent/empty and `installed_via_brew` is `false`.
- **Verify `check --json` and `outdated --json` report no false update.** Run `HOME="$WORK" HOMEBREW_NO_AUTO_UPDATE=1 ./updater check --json` and `HOME="$WORK" HOMEBREW_NO_AUTO_UPDATE=1 ./updater outdated --json`. Confirm `dev.prism.manager` does not appear with a `1.3.3 -> 11.2.0` update or any error entry, and confirm in the same read-only output that at least one real cask-matched app (such as Visual Studio Code or another non-brew app matched to a Homebrew cask) still resolves and checks normally.
- **Run targeted Go verification tests (optional isolated harness).** Run `go test -race ./internal/checker -run 'TestCaskMatchesApp|TestAppCaskMatches|TestBrewInfoChecker_PendingCaskTokens'` and `go test -race ./internal/updater -run 'TestEnrichApps_Phase4_PrismMismatchRejected|TestEnrichApps_VSCode_GetsCaskViaBasename'` to exercise both Phase 4 and deferred `PendingCaskTokens` paths in isolation.
- **Cleanup.** Remove `$WORK` (`rm -rf "$WORK"`) and any built binary outside ignored paths so the checkout and `$TMPDIR` stay clean.

## Gotchas

- `DiscoverApps` still reads `/Applications` even when `HOME` is overridden, so `scan --json` and `check --json` include real `/Applications` bundles alongside `$HOME/Applications/Prism.app`; filter the JSON output by `bundle_id == "dev.prism.manager"` when asserting the Prism result, and use the real `/Applications` entries for the positive sanity check.
- Always set `HOMEBREW_NO_AUTO_UPDATE=1` during read-only verification so `brew` does not mutate taps or stall on network refreshes.
- Never install or upgrade any app during this check; verification is strictly read-only (`scan`, `check`, `outdated`, and `brew info`).
- Keep the throwaway `HOME` and fake bundle strictly under `$TMPDIR` and remove them before finishing so `cleanup` stays green.
