# Defer an update until quit

Prove an unattended update leaves an active app undisturbed and installs once after a natural exit. This local-build check uses an older, signed kitty release with a newer DMG available on GitHub.

## Sub-features

- Menu bar automatic checks, scheduled checks and `update --auto` leave the running app pending quietly.
- A pin or relaunch after staging and signature verification prevents the swap.
- After exit, the menu bar retries only the deferred app. A rescan confirms the new version.

## How to get to it (user POV)

Enable Update Automatically, leave an outdated app running through a check, then quit that app normally. The menu bar count clears after installation. Manual **Update** still follows the existing quit and reopen path.

## Driving it with verify-updater

Use a trusted, older `kitty.app` from [kitty releases](https://github.com/kovidgoyal/kitty/releases). Check the DMG against its published SHA-256 before copying the app. Set `UPDATER_TEST_KITTY_APP` to that copy and `TMPDIR` to a private scratch directory. From the checkout, run

```sh
PANEL_HOST_ONLY=1 sh scripts/build-panel.sh
DYLD_LIBRARY_PATH="$PWD/cmd/updater/panelib" go test -race -count=1 -v ./cmd/updater -run '^TestLiveKittyDeferredUpdate$'
```

Require PASS and the observed old and new versions. A skipped test gives no live proof. The local build runs discovery against a temporary Applications directory, uses a private HOME, captures notices and allows only disk-image and staging commands through its command runner. A headless kitty process exits on stdin EOF. The test injects a pin and a relaunch at the last guard, then drives the actual exit watcher and checks history and a fresh scan.

## Gotchas

- Keep the network available for GitHub and Gatekeeper. A current app or a release without a compatible DMG cannot prove an install.
- The test runs the menu bar check and retry code without launching the status item or taking over another instance. Published release, cask and self-update checks are separate.
