package main

import (
	"net/url"
	"strings"
	"sync"

	"github.com/lu-zhengda/updater/internal/app"
	"github.com/lu-zhengda/updater/internal/checker"
)

type adminPkgCacheKey struct {
	bundleID string
	version  string
}

type adminPkgSkipCache struct {
	mu      sync.Mutex
	entries map[adminPkgCacheKey]struct{}
}

func newAdminPkgSkipCache() *adminPkgSkipCache {
	return &adminPkgSkipCache{
		entries: make(map[adminPkgCacheKey]struct{}),
	}
}

func (c *adminPkgSkipCache) has(bundleID, version string) bool {
	if c == nil || bundleID == "" || version == "" {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.entries[adminPkgCacheKey{bundleID: bundleID, version: version}]
	return ok
}

func (c *adminPkgSkipCache) record(bundleID, version string) bool {
	if c == nil || bundleID == "" || version == "" {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	key := adminPkgCacheKey{bundleID: bundleID, version: version}
	if _, exists := c.entries[key]; exists {
		return false
	}
	c.entries[key] = struct{}{}
	return true
}

func (c *adminPkgSkipCache) reset() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	clear(c.entries)
}

var backgroundAdminPkgCache = newAdminPkgSkipCache()

func isPkgDownloadURL(rawURL string) bool {
	if rawURL == "" {
		return false
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	return strings.HasSuffix(strings.ToLower(parsed.Path), ".pkg")
}

func usesDirectInstall(r *checker.UpdateResult) bool {
	if r == nil || r.App == nil || r.App.BundleID == app.UpdaterBundleID {
		return false
	}
	switch r.Source {
	case "brew-info":
		return !r.App.InstalledViaBrew && r.DownloadURL != ""
	case "sparkle", "github", "electron", "vendor":
		return r.DownloadURL != ""
	default:
		return false
	}
}

func shouldSkipBackgroundAdminPkg(r *checker.UpdateResult, cache *adminPkgSkipCache) bool {
	if !usesDirectInstall(r) {
		return false
	}
	if strings.TrimSpace(r.InstallerPackage) != "" || isPkgDownloadURL(r.DownloadURL) {
		return true
	}
	return cache != nil && cache.has(r.App.BundleID, r.LatestVersion)
}
