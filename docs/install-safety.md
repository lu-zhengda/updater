# Install safety

What happens to the installed app on each install path, and who controls it.
Manual and unattended updates use the same steps unless a row says otherwise.

## Where the old app is altered

| Path | The old app is gone or altered when | Controlled by | Protection |
|---|---|---|---|
| Direct DMG or ZIP | One `renamex_np(RENAME_SWAP)` exchanges it with the new app | Updater | The new app is copied beside the old one, verified, and written out first: `fsync` for each file, then `F_FULLFSYNC` on the folder. The old app is kept until the new one passes its check in place. |
| Homebrew cask | `brew` moves the old app away and then moves the new one in | brew | A complete copy is kept beside the app while `brew` runs. |
| App Store | The App Store service replaces the app after `mas` asks for it | mas, macOS | Same copy. |
| Direct PKG | `/usr/sbin/installer` writes over the app | macOS | The package signature and team are checked first. Same copy. |
| Restore from backup | One `RENAME_SWAP`, or one rename when the app is gone | Updater | The backup is copied beside the app first. It must be a real app folder that can run; a backup that is only a link is refused. A backup of a linked app holds the app, not the link. |
| Updater itself | One `RENAME_SWAP`, or `brew` | Updater, brew | Its own helper, backup, and recovery in `cmd/updater/self_upgrade.go`. |
| App with its own updater | The app updates itself | The app | None. Updater only opens it. |

Before a direct swap the new app must match the installed one in signature, team,
and bundle ID, run on this Mac's processor and macOS version, have a main
executable that can be run, and not be older. If the app is opened during the
swap, the swap is undone, but only while the app at the path still matches the
verified copy as it was before the swap. Any other undo or restore checks first
that the app at the path is still the one Updater saw there. If another installer
has replaced it, that app stays. A restore from backup looks before it copies anything, so an app
that arrives, changes, or goes away while the copy is made also stops it. Each of
these checks, and the one before a direct swap, compares every file in the app by
identity, mode, size, and change time, so an update written into the same app
folder counts as a change.

One lock per app covers every path in the table except the last two. It is held
until the installer is done, also when the app is missing or is a link and no copy
is made. `brew`, `mas`, and PKG updates also write a record that leads to a lock the
installer holds itself, so it stays in force when Updater is killed first, and when
the command ends, with or without an error, while a child it started still works. A second
update of the same app stops, and no update runs without the lock or while an
earlier record cannot be settled.

An unattended update does not start when the disk has less free space than the
size of the app plus 1 GB, or when no copy can be made. A manual one prints a
warning, goes on without a copy, and reports an app that ends up missing or broken.

## What a crash leaves behind

Each update writes a record in `~/.local/share/updater/installs` before it
touches anything, and works in a `.updater-staging-*` folder beside the app.
`update`, `notify`, `rollback`, and `ui` read the records when they start. The
menu bar app reads them at each check, and every minute while one has to wait.

| Found | What Updater does |
|---|---|
| Direct update or rollback, not swapped yet | Deletes the staged app. The installed app is not touched. |
| Direct update or rollback, swapped | Puts the old app back only when the app it placed is still there and broken. |
| `brew`, `mas`, or PKG, app works | Deletes the copy. |
| `brew`, `mas`, or PKG that ran without a copy | Waits for the installer, then deletes the record. It has nothing to put back. |
| `brew`, `mas`, or PKG, app missing or cannot run | Puts the copy back. |
| Same, but only the signature is broken | Leaves the app, which may be another version by now, and says to reinstall it. |
| Missing, and Homebrew does not list the cask as installed | Leaves it missing and says so. |
| Missing, and Homebrew does not answer | Leaves it missing, says so, and keeps the copy for the next try. |
| The record cannot be read | Keeps the record and the copy, and says so. No update or rollback of that app starts until it can be read. |
| The broken app is open, its installer is still running, or the two minutes for all records are over | Waits. |

"Cannot run" means `Info.plist`, the bundle ID, or the main executable is missing, or the main
executable has no execute access.

`brew` and the `mas` command hold a lock that ends with them. Installers that an
administrator authorizes do not, so Updater looks for a running
`/usr/sbin/installer` or `mas`. It cannot see the App Store service, which can go
on alone when `mas` is killed.

## Limits

- `brew`, `mas`, and `installer` can leave the app missing for a while. After a crash it stays missing until Updater next reads the records.
- The restore needs a little free space. On a full disk the app can stay missing. Updater then says where the copy is and tries again later.
- After a restore, Homebrew can still list the new version. `brew reinstall --cask <token>` fixes that.
- An app that you drag to the Trash after a crash comes back if Homebrew still lists it, or if `mas` or a PKG was updating it.
- An app that is a link has no copy. A cask's own link into the Caskroom is updated anyway. For any other link an unattended `brew`, `mas`, or PKG update is refused.
- A copy needs write access to the app's folder. macOS can refuse to move an app that root owns. Updater then says that the app must be reinstalled.
- An old app that cannot be deleted, for example because root owns its files, stays in its `.updater-staging-*` folder.
- Only the app bundle is covered. Files that a PKG or a cask installs elsewhere are not.
- HFS+ and other volumes without an atomic swap refuse direct updates, unattended `brew`, `mas`, and PKG updates, and a rollback over an installed app.
- A rollback killed before its swap leaves the app as it was, also when it was missing. Run it again.
- A killed update can leave its disk image mounted.
- An app that writes into its own bundle while it is updated stops the update. Try again.
- A process that `brew` starts and leaves running can hold the lock. The app then counts as busy until that process ends.
- The check before an undo or a restore and the swap after it are two steps. Another installer that writes in the instant between them is not seen.
- Two macOS users who update the same app at the same time are not kept apart.

`fault_test.go`, `recovery_test.go`, `blockers_test.go`, and `races_test.go` in `internal/installer` inject a fault at every
step of these paths. They use fixture apps and stand in for `brew`, `mas`, and
`installer` with fakes.
