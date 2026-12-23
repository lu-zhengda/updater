# Site

A static site for Updater: a landing page, one page per popular Mac app, and a
few guides. `internal/tools/sitegen` renders it from the files here. There is
no JavaScript framework, no build dependency beyond Go, and no server.

## Build and preview

```sh
go run ./internal/tools/sitegen                # writes site/dist
python3 -m http.server 8000 --bind 127.0.0.1 --directory site/dist
```

`-base-url` sets the address used in canonical links and the sitemap. When it
has a path, such as `https://example.com/updater`, every internal link gets
that prefix, so preview it from a folder with the same name.

The install command, repository links, and sibling app links come from
`-repo owner/name`. It defaults to `GITHUB_REPOSITORY`, then to the module
path in `go.mod`, so no account name is written in the templates.

The build fails on a broken internal link, a template error, an app without
a version, or two apps with one name. `go test ./internal/tools/sitegen`
builds the committed site and checks titles, canonical links, and the sitemap.

## Layout

| Path | What it is |
| --- | --- |
| `templates/` | Page layouts (`html/template`) |
| `guides/*.html` | One guide per file: a `title`, `description`, `updated` header, a `---` line, then the body |
| `data/casks.json` | Snapshot of the most-installed app casks, used when the live catalog is not fetched |
| `data/faq.json` | Home page questions, also emitted as structured data |
| `static/` | Stylesheet (inlined into each page), icons, screenshots, social card |

## App data

App pages come from the public Homebrew cask catalog and its 30-day install
counts. `-live` fetches both. If the fetch fails, the build falls back to the
snapshot and prints a warning, and pages show the snapshot's date.

```sh
go run ./internal/tools/sitegen -live -write-snapshot   # refresh data/casks.json
```

Claims about Homebrew behavior in the templates and guides were checked
against Homebrew 7.0. Recheck them when Homebrew changes how `brew upgrade`
treats `auto_updates` casks.

## Screenshots

The panel images are the real SwiftUI panel rendered with sample rows, so no
one's app list is in them:

```sh
PANEL_SCREENSHOT_DIR="$PWD/site/static" swift test --package-path ui --filter PanelScreenshotTests
```

Row icons come from apps installed on the Mac that runs it. A missing app gets
the generic icon.

## Publish

`.github/workflows/site.yml` publishes to GitHub Pages on a push to `main`
that touches the site and once a day. It does nothing until both are done:

1. Repository **Settings › Pages › Source**: GitHub Actions.
2. Set the repository variable `SITE_URL` to the address Pages serves, for
   example `gh variable set SITE_URL --body https://OWNER.github.io/updater`.

To use a custom domain later, set it in Pages settings and change `SITE_URL`.
After the first publish, add the site to Google Search Console and Bing
Webmaster Tools and submit `sitemap.xml`.
