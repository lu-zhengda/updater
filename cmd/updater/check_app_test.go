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
	if name == "mdls" || name == "mas" {
		return nil, nil
	}
	switch name + " " + strings.Join(args, " ") {
	case "brew info --cask --json=v2 missing":
		return []byte("{}"), nil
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
	cmd.SetFlagErrorFunc(checkCmd.FlagErrorFunc())
	args := []string{"--json", "--app"}
	if path != "" {
		args = append(args, path)
	}
	oldArgs := os.Args
	os.Args = append([]string{"updater", "check"}, args...)
	t.Cleanup(func() { os.Args = oldArgs })
	cmd.SetArgs(args)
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
	if err := os.Remove(filepath.Join(path, "Contents", "Frameworks", "Sparkle.framework")); err != nil {
		t.Fatal(err)
	}
	file := config.DefaultPath()
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("cask_mappings: {test.sample: missing}"), 0600); err != nil {
		t.Fatal(err)
	}
	got = probeJSON(t, path, 1)
	if got.Source != "sparkle" || !strings.Contains(got.Error, "HTTP status 403 at "+server.URL+"/sourceforge/appcast.xml") || !strings.Contains(got.Error, "brew-info:") {
		t.Fatalf("%+v", got)
	}
	if got := probeJSON(t, "", 2); got.Error == "" {
		t.Fatal("missing flag error")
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

func TestCheckAppUnidentifiedStoreCopy(t *testing.T) {
	path := probeBundle(t, "")
	dir := filepath.Join(path, "Contents", "_MASReceipt")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "receipt"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	got := probeJSON(t, path, 1)
	if got.Status != "unverified" || got.LatestVersion != "" || got.Error == "" {
		t.Fatalf("%+v", got)
	}
}

func TestCheckAppBrewOwned(t *testing.T) {
	path := probeBundle(t, "")
	home := os.Getenv("HOME")
	link := filepath.Join(home, "Caskroom", "sample", "3.1", "Sample App.app")
	if err := os.MkdirAll(filepath.Dir(link), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
[ "$HOMEBREW_NO_AUTO_UPDATE" = 1 ] || exit 1
case "$1" in
--caskroom) echo "$HOME/Caskroom";;
outdated) echo '[{"name":"sample","current_version":"5.0"}]';;
*) exit 1;;
esac
`
	if err := os.WriteFile(filepath.Join(home, "brew"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", home)
	t.Setenv("HOMEBREW_NO_AUTO_UPDATE", "")
	newRunner = func() checker.CmdRunner { return &checker.RealCmdRunner{} }
	got := probeJSON(t, path, 0)
	if got.Source != "brew" || got.Status != "major_update" || got.LatestVersion != "5.0" {
		t.Fatalf("%+v", got)
	}
}

func TestCheckAppManaged(t *testing.T) {
	p := probeBundle(t, "")
	q := filepath.Join(filepath.Dir(p), "Setapp", filepath.Base(p))
	if err := os.Mkdir(filepath.Dir(q), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(p, q); err != nil {
		t.Fatal(err)
	}
	got, code := diagnoseApp(t.Context(), q, nil, nil)
	if code != 1 || got.Status != "unverified" || got.Source != "setapp" || got.LatestVersion != "" || got.Error == "" {
		t.Fatalf("exit %d: %+v", code, got)
	}
}

func TestCheckAppFlagOrder(t *testing.T) {
	t.Setenv("UPDATER_AGENT_MODE", "0")
	oldArgs, oldJSON := os.Args, flagCheckJSON
	t.Cleanup(func() { os.Args, flagCheckJSON = oldArgs, oldJSON })
	for _, args := range [][]string{{"--app", "--json"}, {"--app", "X.app", "--json=t", "--bad"}, {"--bogus", "--app", "X.app", "--json"}, {"--app", "X.app", "--bogus", "--json"}} {
		os.Args = append([]string{"updater", "check"}, args...)
		cmd := &cobra.Command{Use: "check", RunE: runCheck}
		cmd.Flags().String("app", "", "")
		cmd.Flags().BoolVar(&flagCheckJSON, "json", false, "")
		cmd.SetFlagErrorFunc(checkCmd.FlagErrorFunc())
		cmd.SetArgs(args)
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		err := cmd.Execute()
		if failure, ok := err.(*appCheckFailure); !ok || failure.code != 2 || !json.Valid(out.Bytes()) {
			t.Errorf("%v: %v, %s", args, err, out.String())
		}
	}
}
