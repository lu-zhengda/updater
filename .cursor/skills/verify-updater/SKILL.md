---
name: verify-updater
description: "Prove a published Updater macOS release installs and updates on a real Mac: GitHub Release artifacts, a quarantined DMG, Homebrew cask install and upgrade, and in-app self-update. Use after every publish, or for a version such as 0.24.2."
---

# Verify Updater

Prove the published app, not a local build. `make app` ad-hoc signs a developer bundle and is not this proof. The harness is `.cursor/skills/verify-updater/scripts/verify-updater.sh`. It talks to `lu-zhengda/updater` GitHub Releases and `lu-zhengda/homebrew-tap` `Casks/updater.rb`. Run that file from the checkout. Do not keep a copy elsewhere on the Mac.

Run it on a Mac. Do not sign, notarize, tag, or publish from that Mac. Do not read signing secrets. The script unsets `GITHUB_TOKEN`, `HOMEBREW_TAP_TOKEN`, and the Apple signing and notarization variables so child processes do not inherit them.

A tag without a Release fails. v0.24.1 is the example.

## Launch

There is no local server. Launch means the published `Updater.app`.

```sh
sh .cursor/skills/verify-updater/scripts/verify-updater.sh
sh .cursor/skills/verify-updater/scripts/verify-updater.sh 0.24.2
```

The version argument is `0.24.2` or `v0.24.2`. Omitted, the script uses the latest GitHub Release that is not a draft and not a prerelease.

The script is ready when it prints `RESULT pass=N fail=M inconclusive=K` and exits. Exit `0` means every check passed. Any FAIL is exit `1`. `INCONCLUSIVE` is exit `2`: a Gatekeeper first-launch prompt is still waiting, so the launch and the in-app update checks did not prove the release. The script does not click that dialog.

`updater upgrade` from an app bundle schedules a helper and returns immediately with `self-update started; Updater will restart when ready`. The helper downloads `updater_<version>_darwin.tar.gz` for a copy that is not the Homebrew cask, checks the checksum and the Developer ID team, and replaces that bundle. A cask install runs `brew upgrade --cask lu-zhengda/tap/updater` instead. The menu bar **Update** action runs `<bundle>/Contents/MacOS/updater update --bundle-id <id>` (`cmd/updater/menubar_app.go`). The harness drives that command for `com.updater.app` on an older published bundle placed in `~/Applications`, after moving `/Applications/Updater.app` aside so discovery selects the older one. Clicking the status-item menu needs Accessibility permission for UI scripting, which this check does not request. `updater upgrade` remains the separate self-update proof.

The menu-bar app starts when the binary is launched with no arguments and stdin is not a terminal (`cmd/updater/main.go`).

## Doctor

```sh
sh .cursor/skills/verify-updater/scripts/verify-updater.sh --doctor
```

Doctor is read-only. It checks macOS and the tools the harness uses (`gh`, `curl`, `codesign`, `stapler`, `spctl`, `syspolicy_check`, `lipo`, `hdiutil`, `xattr`, `ditto`, `brew`, `python3`, `PlistBuddy`, `/usr/bin/log`). It prints `brew info --cask lu-zhengda/tap/updater` and does not install, mount, or launch. Exit `1` when a tool or macOS is missing, or when the cleanup check finds a stray file. A cask that Homebrew cannot load is still worth driving: the brew checks record that failure.

Run doctor before a full proof, and again after a failed run whose process or mount was left behind. One full proof at a time. The self-update helper takes `~/.config/updater/update.lock`, and the log and history files are shared with the real app.

## Drive

The feature map in `features/` is the source for the user journeys. The script runs the published-release journeys in this order:

1. `release-published`, `brew-tap`, `release-assets`, `release-checksums`
2. `dmg-trust`, `app-trust`, `quarantined-app`, `launch`
3. `self-update` on a temp copy of the previous published tarball
4. `menu-update`: `update --bundle-id com.updater.app` from the older bundle in `~/Applications`
5. `cask-metadata`, `brew-upgrade`, `brew-install`, `brew-inventory`

For local-build verification of `.pkg` updates inside a DMG, the macOS administrator authorization boundary, and background auto-update quiet-skip behavior, follow [PKG-in-DMG and admin authorization boundary](features/pkg-in-dmg-admin-boundary.md). Unattended runs stop at the macOS admin password prompt and report explicitly that the prompt itself was not clicked. For local-build verification that name-guessed Homebrew casks are confirmed against the installed app's filename or bundle ID before reporting updates, follow [Cask name-match confirmation](features/cask-name-match.md).

For a local build, follow [Defer an update until quit](features/defer-until-quit.md) to exercise the unattended CLI, schedule and menu bar paths with a disposable signed app.

`brew upgrade` runs before `brew install` so an older Homebrew receipt is still in place for the upgrade. The install and upgrade commands are only:

```sh
brew upgrade --cask lu-zhengda/tap/updater
brew install --cask lu-zhengda/tap/updater
```

`HOMEBREW_NO_AUTO_UPDATE=1` is set so Homebrew does not fetch other taps. The `brew-tap` check therefore brings `lu-zhengda/tap` up to date itself, with `git fetch` and `git merge --ff-only`, before anything is installed. It does that only on a clean checkout of the default branch, and the fetch never asks for a password. If that tap is still behind the release, the run says so and stops with exit 1. The harness exports `HOMEBREW_NO_AUTOREMOVE=1` and `HOMEBREW_NO_INSTALL_CLEANUP=1`. It compares `brew list --versions --json` before and after the run. Only the Updater cask is excluded. A failed snapshot or a change to any other formula or cask fails the proof.

The harness reads back the browser quarantine attribute on the DMG and on a dedicated assessment copy. The assessment copy must retain its exact quarantine value before and after each of `stapler validate`, `syspolicy_check distribution` and `spctl -a -vvv -t exec`, and again after launch. Any assessment failure stops the run with exit 1. A separate `cp -RX` copy must match the assessed executable and pass signature verification. The smoke test uses LaunchServices and checks that the process gets past dyld. It does not test an interactive first-launch confirmation. The older bundles used for update checks are also disposable copies. No check clears quarantine on the assessed download or changes Gatekeeper settings.

Downloads use `curl -fsSL` from `https://github.com/lu-zhengda/updater/releases/download/v<version>/`. Quarantine is applied after download, before the launch Gatekeeper check:

```sh
xattr -w com.apple.quarantine "0083;<unix-time-hex>;Safari;<uuid>" <file>
```

That is the browser-download flag. `curl` does not set it.

Do not delete a FAIL by skipping a command or editing the cask under test. If Homebrew cannot load `Casks/updater.rb`, `brew-install` and `brew-upgrade` fail.

## Evidence

Every check prints `PASS <name>`, `FAIL <name>`, or `INCONCLUSIVE <name>: <reason>` after the command output that justifies it. The same text is appended to:

```text
~/Library/Logs/verify-updater/<UTC-timestamp>.log
```

Override the directory with `VERIFY_UPDATER_EVIDENCE_DIR`. Cleanup must leave that file in place.

The proof is the published bytes and the processes and brew receipt they produce. A local `make app` bundle, a draft release, and a tag with no Release do not count.

## Cleanup

The script remembers every temp path it creates, including the work directory and the DMG mount, and a trap removes them on exit. It also removes `updater-self-helper-*` directories and `/Applications/.updater-self-*` or `~/Applications/.updater-self-*` directories that appeared during the run. After that removal, the `cleanup` check fails the run when any of these remain:

- a `.updater-self-*` directory beside `/Applications` or `~/Applications`
- a `verify-updater*` file or directory in `/tmp` or `$TMPDIR`
- an untracked or ignored file in the repo outside `.cursor/skills/verify-updater/scripts/cleanup-allowlist.txt`

`PASS cleanup` or `FAIL cleanup` is printed before `RESULT`. A failure there makes the script exit non-zero. The trap also:

- force-detaches the DMG mount it created
- sends SIGTERM, then SIGKILL, only to Updater processes that were not running when the script started and whose command line matches the temp bundle or `updater-self-helper-`
- restores `/Applications/Updater.app` and `~/Applications/Updater.app` if the menu-bar update check moved them
- restores `/Applications/Updater.app` from a `ditto` backup if a failed self-update or brew command changed or removed it
- restores `Casks/updater.rb` in the Homebrew tap if a downgrade swapped it

It does not delete `~/Library/Logs/verify-updater/`, `~/.config/updater/logs/self-update.log`, or `~/.local/share/updater/history.json`. A real self-update appends to those two files. It does not uninstall unrelated brew packages. Run the script from the checkout. Do not keep a copy of it elsewhere on the Mac.

A successful brew upgrade may leave the target version installed from the cask. That is the intended end state. If brew cannot load the cask, the previously installed app is left as it was.

## Helpers

`.cursor/skills/verify-updater/scripts/verify-updater.sh` is the harness. `cleanup-allowlist.txt` beside it lists workspace paths the cleanup check may leave. Invoke the script as shown under Launch. `--doctor` is the read-only check. Do not reimplement the checks ad hoc during a proof run.

## Maintain

When the app's install or update path changes, update this skill with `/maintain-verification-skill`. A behavior the map describes that the release no longer has is a product failure, not a reason to soften the check.
