package installer

import (
	"context"
	"crypto/sha512"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lu-zhengda/updater/internal/checker"
)

func TestDownloadRejectsEveryIncompletePrefix(t *testing.T) {
	const payload = "release contents"
	sum := sha512.Sum512([]byte(payload))
	digest := "sha512:" + base64.StdEncoding.EncodeToString(sum[:])
	for _, tc := range []struct {
		name, digest string
		length       int64
	}{
		{"declared", "", int64(len(payload))}, {"streamed", digest, -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for n := 0; n <= len(payload); n++ {
				client := &http.Client{Transport: masTestTransport(func(req *http.Request) (*http.Response, error) {
					return &http.Response{Request: req, StatusCode: 200, ContentLength: tc.length, Body: io.NopCloser(strings.NewReader(payload[:n]))}, nil
				})}
				path, err := New(nil, client).download(t.Context(), "https://example.org/app.zip", dir, tc.digest)
				if n == len(payload) {
					if err != nil || path == "" {
						t.Fatalf("complete download: %v", err)
					}
					continue
				}
				entries, readErr := os.ReadDir(dir)
				if err == nil || path != "" || readErr != nil || len(entries) != 0 {
					t.Fatalf("accepted or retained prefix of length %d: %v", n, err)
				}
			}
		})
	}
}

func TestRestoreCancelledBeforeSwap(t *testing.T) {
	for _, present := range []bool{true, false} {
		t.Run(map[bool]string{true: "present", false: "missing"}[present], func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, "Sample.app")
			if present {
				if err := os.Mkdir(path, 0700); err != nil {
					t.Fatal(err)
				}
			}
			original, err := observe(path)
			if err != nil {
				t.Fatal(err)
			}
			backup := filepath.Join(root, "backup.app")
			contents := filepath.Join(backup, "Contents")
			if err := os.MkdirAll(filepath.Join(contents, "MacOS"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(contents, "Info.plist"), []byte(`<plist version="1.0"><dict><key>CFBundleIdentifier</key><string>org.example.sample</string><key>CFBundleExecutable</key><string>sample</string></dict></plist>`), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(contents, "MacOS", "sample"), []byte("#!/bin/sh\n"), 0700); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			old := checkpoint
			t.Cleanup(func() { checkpoint = old })
			checkpoint = func(step string) {
				if step == "ready" {
					cancel()
				}
			}
			err = RestoreCopy(ctx, &checker.RealCmdRunner{}, backup, path)
			after, statErr := observe(path)
			if !errors.Is(err, context.Canceled) || statErr != nil || after != original {
				t.Errorf("canceled rollback changed target=%t error=%v", after != original, err)
			}
			if stages, err := filepath.Glob(filepath.Join(root, stagePrefix+"*")); err != nil || len(stages) != 0 {
				t.Error("rollback left staged data")
			}
		})
	}
}
