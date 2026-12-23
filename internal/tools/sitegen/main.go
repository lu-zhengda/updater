package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

const (
	caskCatalogURL   = "https://formulae.brew.sh/api/cask.json"
	caskAnalyticsURL = "https://formulae.brew.sh/api/analytics/cask-install/30d.json"
	sitegenUserAgent = "updater-sitegen/1.0"
	maxCatalogBytes  = 64 << 20
)

type options struct {
	root          string
	out           string
	baseURL       string
	repo          string
	live          bool
	writeSnapshot bool
	limit         int
}

func main() {
	var opts options
	flag.StringVar(&opts.root, "root", ".", "repository root")
	flag.StringVar(&opts.out, "out", "", "output directory (default <root>/site/dist)")
	flag.StringVar(&opts.baseURL, "base-url", "http://localhost:8000", "absolute URL the site is served from")
	flag.StringVar(&opts.repo, "repo", os.Getenv("GITHUB_REPOSITORY"), "owner/name of the repository (default GITHUB_REPOSITORY, then go.mod)")
	flag.BoolVar(&opts.live, "live", false, "fetch the Homebrew cask catalog instead of reading site/data/casks.json")
	flag.BoolVar(&opts.writeSnapshot, "write-snapshot", false, "with -live, also rewrite site/data/casks.json")
	flag.IntVar(&opts.limit, "limit", 400, "number of apps to keep when fetching the catalog")
	flag.Parse()
	count, err := run(&opts)
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "sitegen:", err)
		os.Exit(1)
	}
	_, _ = fmt.Fprintf(os.Stderr, "sitegen: wrote %d pages\n", count)
}

func run(opts *options) (int, error) {
	src := filepath.Join(opts.root, "site")
	out := opts.out
	if out == "" {
		out = filepath.Join(src, "dist")
	}
	repo := opts.repo
	if repo == "" {
		var err error
		repo, err = repoFromModule(opts.root)
		if err != nil {
			return 0, err
		}
	}
	snapshotPath := filepath.Join(src, "data", "casks.json")
	var snap *Snapshot
	if opts.live {
		fresh, err := fetchSnapshot(context.Background(), opts.limit)
		if err != nil {
			_, _ = fmt.Fprintf(os.Stderr, "::warning::sitegen: live catalog failed, using the committed snapshot: %v\n", err)
		} else {
			snap = fresh
			if opts.writeSnapshot {
				if err := writeSnapshot(snapshotPath, snap); err != nil {
					return 0, err
				}
			}
		}
	}
	if snap == nil {
		var err error
		snap, err = loadSnapshot(snapshotPath)
		if err != nil {
			return 0, err
		}
	}
	guides, err := loadGuides(filepath.Join(src, "guides"))
	if err != nil {
		return 0, err
	}
	css, err := os.ReadFile(filepath.Join(src, "static", "style.css"))
	if err != nil {
		return 0, err
	}
	site, err := newSite(opts.baseURL, repo, snap, guides, string(css))
	if err != nil {
		return 0, err
	}
	pages, err := build(site, src, out)
	if err != nil {
		return 0, err
	}
	return len(pages), nil
}

func fetchSnapshot(ctx context.Context, limit int) (*Snapshot, error) {
	client := &http.Client{Timeout: 90 * time.Second}
	casks, err := fetch(ctx, client, caskCatalogURL)
	if err != nil {
		return nil, err
	}
	analytics, err := fetch(ctx, client, caskAnalyticsURL)
	if err != nil {
		return nil, err
	}
	return buildSnapshot(casks, analytics, time.Now().UTC().Format("2006-01-02"), limit)
}

func fetch(ctx context.Context, client *http.Client, target string) (data []byte, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", sitegenUserAgent)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := resp.Body.Close(); err == nil {
			err = closeErr
		}
	}()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: HTTP %d", target, resp.StatusCode)
	}
	data, err = io.ReadAll(io.LimitReader(resp.Body, maxCatalogBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxCatalogBytes {
		return nil, fmt.Errorf("%s: larger than %d bytes", target, maxCatalogBytes)
	}
	return data, nil
}
