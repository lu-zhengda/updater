package app

import (
	"os"
	"path/filepath"
	"testing"
)

const nestedSparkle = "Contents/Resources/app.asar.unpacked/node_modules/@vendor/core-mac/bin/Release/Core.bundle/Contents/Frameworks/Sparkle.framework"

func TestDiscoverElectronSparkleFeedAgainstGitHubMetadata(t *testing.T) {
	const feed = "https://example.com/appcast.xml"
	const key = "MCowBQYDK2VwAyEA"
	for _, tc := range []struct {
		name, feed, key string
		nested          string
		source          Source
		repo            string
	}{
		{"signed feed with nested framework", feed, key, nestedSparkle, SourceSparkle, ""},
		{"signed feed without a framework on disk", feed, key, "", SourceSparkle, ""},
		{"unsigned feed keeps GitHub", feed, "", "", SourceGitHub, "vendor/desktop"},
		{"blank key keeps GitHub", feed, "   ", nestedSparkle, SourceGitHub, "vendor/desktop"},
		{"whitespace key keeps GitHub", feed, "\n\t ", nestedSparkle, SourceGitHub, "vendor/desktop"},
		{"key without feed keeps GitHub", "", key, nestedSparkle, SourceGitHub, "vendor/desktop"},
		{"insecure feed keeps GitHub", "http://example.com/appcast.xml", key, nestedSparkle, SourceGitHub, "vendor/desktop"},
		{"framework owned by a helper keeps GitHub", "", "", "Contents/Library/LoginItems/Helper.app/Contents/Frameworks/Sparkle.framework", SourceGitHub, "vendor/desktop"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			bundle := createFakeApp(t, dir, "Desktop", plistData{
				BundleName: "Desktop", BundleID: "com.example.desktop", ShortVersionString: "1.0.0", BundleVersion: "1.0.0.10",
				FeedURL: tc.feed, PublicEDKey: tc.key,
			}, false, false)
			dirs := []string{"Contents/Frameworks/Electron Framework.framework", "Contents/Resources"}
			if tc.nested != "" {
				dirs = append(dirs, tc.nested)
			}
			for _, rel := range dirs {
				if err := os.MkdirAll(filepath.Join(bundle, rel), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			yml := []byte("owner: vendor\nrepo: desktop\nprovider: github\n")
			if err := os.WriteFile(filepath.Join(bundle, "Contents/Resources/app-update.yml"), yml, 0o644); err != nil {
				t.Fatal(err)
			}

			apps, err := Discover(dir)
			if err != nil || len(apps) != 1 {
				t.Fatalf("Discover: %v, %v", apps, err)
			}
			if a := apps[0]; a.Source != tc.source || a.GitHubRepo != tc.repo || a.FeedURL != tc.feed {
				t.Fatalf("source=%s repo=%q feed=%q, want source=%s repo=%q feed=%q", a.Source, a.GitHubRepo, a.FeedURL, tc.source, tc.repo, tc.feed)
			}
		})
	}
}

func TestDiscoverKeepsAppWithMalformedSparkleKey(t *testing.T) {
	for _, value := range []string{"<string>key</string>", "<data>AAAA</data>", "<array/>", "<true/>", "<dict/>"} {
		t.Run(value, func(t *testing.T) {
			dir := t.TempDir()
			contents := filepath.Join(dir, "Native.app", "Contents")
			if err := os.MkdirAll(contents, 0o755); err != nil {
				t.Fatal(err)
			}
			info := `<?xml version="1.0"?><plist version="1.0"><dict><key>CFBundleIdentifier</key><string>com.example.native</string><key>SUPublicEDKey</key>` + value + `</dict></plist>`
			if err := os.WriteFile(filepath.Join(contents, "Info.plist"), []byte(info), 0o644); err != nil {
				t.Fatal(err)
			}
			if apps, err := Discover(dir); err != nil || len(apps) != 1 {
				t.Fatalf("Discover: %v, %v", apps, err)
			}
		})
	}
}
