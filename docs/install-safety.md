# Install safety

What happens to the installed app on each install path, and who controls it.
Manual and unattended updates use the same steps unless a row says otherwise.

## Where the old app is altered

| Path | The old app is gone or altered when | Controlled by | Protection |
|---|---|---|---|
| Direct DMG, ZIP, tar | One `renamex_np(RENAME_SWAP)` exchanges it with the new app | Updater | The new app is copied beside the old one, verified, and flushed to disk first. The old app is kept until the new one passes its check in place. |
| Homebrew cask | `brew` moves the old app away and then moves the new one in | brew | A complete copy is kept beside the app while `brew` runs. |
| App Store | The App Store service replaces the app after `mas` asks for it | mas, macOS | Same copy. |
| Direct PKG | `/usr/sbin/installer` writes over the app | macOS | The package signature and team are checked first. Same copy. |
| Restore from backup | One `RENAME_SWAP`, or one rename when the app is gone | Updater | The backup is copied beside the app first. |
| Updater itself | One `RENAME_SWAP`, or `brew` | Updater, brew | Its own helper, backup, and recovery in `cmd/updater/self_upgrade.go`. |
| App with its own updater | The app updates itself | The app | None. Updater only opens it. |

Before a direct swap the new app must match the installed one in signature, team,
and bundle ID, run on this Mac's processor and macOS version, and not be older.
If the app is opened during the swap, the swap is undone.

## What a crash leaves behind

Each update writes a record in `~/.local/share/updater/installs` before it
touches anything, and works in a `.updater-staging-*` folder beside the app. The
command line and the menu bar app read the records when they start, and the menu
bar app reads them again at each refresh:

- The app at its path is at least as sound as before: the leftovers are deleted.
- The app is missing or broken: the copy goes back in one rename.
- The installer is still running: nothing happens until it ends.
- A direct update was interrupted and the app is missing: the user removed it, so it stays removed. A cask whose uninstall finished is treated the same way.

"Sound" means `Info.plist`, the bundle ID, and the main executable are there, and
the code signature is valid if it was valid before.

## Limits

- `brew`, `mas`, and `installer` can leave the app missing for a while. After a crash it stays missing until Updater next starts.
- After a restore, Homebrew can still list the new version. `brew reinstall --cask <token>` fixes that.
- An unattended update is refused when no copy can be made, for example on a full disk. A manual one prints a warning and goes on.
- A cask that links its app out of the Caskroom gets no copy.
- A copy needs write access to the app's folder. macOS can refuse to move an app that root owns. Updater then says that the app must be reinstalled.
- Only the app bundle is covered. Files that a PKG or a cask installs elsewhere are not.
- Volumes without an atomic swap, such as HFS+, refuse direct updates and keep the old app.
- Two macOS users who update the same app at the same time are not kept apart.

`internal/installer/fault_test.go` injects a fault at every step of these paths.
It uses fixture apps and stands in for `brew`, `mas`, and `installer` with fakes.
