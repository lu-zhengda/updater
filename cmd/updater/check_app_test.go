package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lu-zhengda/updater/internal/checker"
	"github.com/lu-zhengda/updater/internal/config"
	"github.com/spf13/cobra"
)

type probeRunner struct{ t *testing.T }

func (r probeRunner) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	switch name + " " + strings.Join(args, " ") {
	case "brew --caskroom":
		return nil, nil
	case "brew info --cask --json=v2 sample":
		return []byte(`{"casks":[{"token":"sample","version":"3.5","url":"https://example.org/sample.zip"}]}`), nil
	default:
		r.t.Fatalf("unexpected command %s %v", name, args)
		return nil, nil
	}
}

func probeBundle(t *testing.T, feed string) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("UPDATER_AGENT_MODE", "0")
	old := newRunner
	newRunner = func() checker.CmdRunner { return probeRunner{t} }
	t.Cleanup(func() { newRunner = old })
	path := filepath.Join(home, "Sample App.app")
	dir := filepath.Join(path, "Contents")
	if err := os.MkdirAll(filepath.Join(dir, "Frameworks", "Sparkle.framework"), 0755); err != nil {
		t.Fatal(err)
	}
	data := fmt.Sprintf(`<plist version="1.0"><dict><key>CFBundleIdentifier</key><string>test.sample</string><key>CFBundleShortVersionString</key><string>3.1</string><key>SUFeedURL</key><string>%s</string></dict></plist>`, feed)
	if err := os.WriteFile(filepath.Join(dir, "Info.plist"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func probeJSON(t *testing.T, path string, code int) checkEntry {
	t.Helper()
	var stdout, stderr bytes.Buffer
	cmd := &cobra.Command{Use: "check", RunE: runCheck}
	cmd.Flags().String("app", "", "")
	old := flagCheckJSON
	cmd.Flags().BoolVar(&flagCheckJSON, "json", false, "")
	t.Cleanup(func() { flagCheckJSON = old })
	cmd.SetArgs([]string{"--app", path, "--json"})
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	err := cmd.Execute()
	failure, reported := err.(*appCheckFailure)
	if code == 0 && err != nil || code != 0 && (!reported || failure.code != code) || stderr.Len() != 0 {
		t.Fatalf("err=%v stdout=%s stderr=%s", err, stdout.String(), stderr.String())
	}
	var entry checkEntry
	if err := json.Unmarshal(stdout.Bytes(), &entry); err != nil {
		t.Fatal(err)
	}
	return entry
}

func TestCheckAppSparkle(t *testing.T) {
	fixture, err := os.ReadFile("../../internal/checker/testdata/spark-desktop-appcast.xml")
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/feed":
			_, _ = w.Write(fixture)
		case "/redirect":
			http.Redirect(w, r, "/sourceforge/appcast.xml", http.StatusFound)
		case "/sourceforge/appcast.xml":
			w.WriteHeader(http.StatusForbidden)
		default:
			t.Errorf("unexpected request %s", r.URL)
		}
	}))
	defer server.Close()
	path := probeBundle(t, server.URL+"/feed")
	got := probeJSON(t, path, 0)
	if got.Source != "sparkle" || got.CurrentVersion != "3.1" || got.LatestVersion != "3.34.0" || got.Status != "update_available" {
		t.Fatalf("%+v", got)
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("HOME"), ".config")); !os.IsNotExist(err) {
		t.Fatalf("config created: %v", err)
	}
	path = probeBundle(t, server.URL+"/redirect")
	got = probeJSON(t, path, 1)
	if got.Source != "sparkle" || got.Status != "error" || !strings.Contains(got.Error, "HTTP status 403 at "+server.URL+"/sourceforge/appcast.xml") {
		t.Fatalf("%+v", got)
	}
	if got := probeJSON(t, path+".missing.app", 2); got.Status != "error" || got.Error == "" {
		t.Fatalf("%+v", got)
	}
}

func TestCheckAppCaskReadOnly(t *testing.T) {
	path := probeBundle(t, "")
	file := config.DefaultPath()
	data := []byte("cask_mappings:\n  test.sample: sample\n")
	if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, data, 0644); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	got := probeJSON(t, path, 0)
	if got.Source != "brew-info" || got.LatestVersion != "3.5" {
		t.Fatalf("%+v", got)
	}
	after, err := os.Stat(file)
	if err != nil || before.Mode() != after.Mode() || !before.ModTime().Equal(after.ModTime()) {
		t.Fatalf("config changed: %v %v", after, err)
	}
	current, err := os.ReadFile(file)
	if err != nil || !bytes.Equal(current, data) {
		t.Fatalf("config changed: %v", err)
	}
}
