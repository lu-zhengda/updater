# Updater for Mac

Updater is a free, open-source menu bar app that checks for updates from the Mac App Store, Homebrew, Sparkle and GitHub Releases and lets you install them in one place.

[Download for macOS 26 or later](https://github.com/lu-zhengda/updater/releases/latest) · [What’s new](https://github.com/lu-zhengda/updater/releases) · [Send feedback](https://github.com/lu-zhengda/updater/issues/new?template=feedback.md)

<img src="site/public/panel.png" width="340" alt="Updater showing four available updates, an Update All button and a warning that some apps couldn’t be checked.">

## Install

**Download the app** from the [latest release](https://github.com/lu-zhengda/updater/releases/latest). Under **Assets**, choose the file ending in `.dmg`. Open it and drag Updater into Applications.

**Or use Homebrew** in Terminal. This also installs the `updater` command and `mas`, the tool for checking Mac App Store apps.

```sh
brew install --cask lu-zhengda/tap/updater
```

Open **Updater** from Applications. Click its menu bar icon to see which apps have updates. Click the arrow beside an app to update just that one, or choose **Update All**.

## What you can do

- **See what will change.** Compare installed and available versions before you decide. Expand a warning to see which apps couldn’t be checked.
- **Keep a version you rely on.** Right-click a row to pin it, or ignore an app to stop checking it.
- **Use the source you installed from.** Homebrew apps stay with Homebrew. App Store apps stay with the App Store. Updater also reads update feeds built into apps, including Sparkle and Electron.
- **Check downloads.** Before replacing an app directly, Updater checks its signature, notarization and identity. It also verifies checksums when GitHub provides them.
- **Check from Terminal.** Run `updater check` for a list of app and tool updates or `updater check --json` for scripts. See the [command guide](docs/CONTRIBUTING.md#command-guide) for more.

## FAQ

**What do I need?** macOS 26 Tahoe or later. If you installed the DMG and want Mac App Store checks, install [Homebrew](https://brew.sh/) and run `brew install mas`.

**What permissions does it need?** Allow notifications if you want alerts. macOS may ask for administrator approval for App Store updates or installer packages. If macOS blocks a replacement, check **System Settings → Privacy & Security → App Management** for Updater or your terminal app.

**What leaves my Mac?** Updater finds installed apps locally. It contacts update providers to check versions and download updates. Requests can identify an app or package. [How installs are verified](docs/install-safety.md)

**Will it install updates automatically?** By default, Updater checks daily and leaves installation to you. Change the schedule or turn on automatic updates in Settings. Updater itself appears in the list when a new version is available. Some apps need you to finish in their own updater.

## Help improve Updater

Which app did you try, and how did it go? [Send feedback](https://github.com/lu-zhengda/updater/issues/new?template=feedback.md), [report a bug](https://github.com/lu-zhengda/updater/issues/new?template=bug.md) or [request a feature](https://github.com/lu-zhengda/updater/issues/new?template=feature.md).

[Contributing and building from source](docs/CONTRIBUTING.md) · [Report a security issue privately](SECURITY.md) · [MIT license](LICENSE)
