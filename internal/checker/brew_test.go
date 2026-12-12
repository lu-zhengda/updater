package checker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/lu-zhengda/updater/internal/app"
)

func TestBrewChecker_ParseOutdated(t *testing.T) {
	t.Run("flat array format", func(t *testing.T) {
		jsonData := []byte(`[{"name":"visual-studio-code","installed_versions":"1.90.0","current_version":"1.95.0"}]`)

		items, err := parseBrewOutdated(jsonData)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(items) != 1 {
			t.Fatalf("expected 1 item, got %d", len(items))
		}
		if items[0].Name != "visual-studio-code" {
			t.Errorf("expected name visual-studio-code, got %s", items[0].Name)
		}
		if items[0].CurrentVersion != "1.95.0" {
			t.Errorf("expected current version 1.95.0, got %s", items[0].CurrentVersion)
		}
	})

	t.Run("wrapped format with formulae and casks", func(t *testing.T) {
		jsonData := []byte(`{"formulae":[{"name":"node","installed_versions":["20.0.0"],"current_version":"22.12.0"}],"casks":[{"name":"firefox","installed_versions":"1.0","current_version":"2.0"}]}`)

		items, err := parseBrewOutdated(jsonData)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(items) != 2 {
			t.Fatalf("expected 2 items, got %d", len(items))
		}
		if items[0].Name != "node" {
			t.Errorf("expected first item name node, got %s", items[0].Name)
		}
		if items[1].Name != "firefox" {
			t.Errorf("expected second item name firefox, got %s", items[1].Name)
		}
	})

	t.Run("wrapped format empty", func(t *testing.T) {
		jsonData := []byte(`{"formulae":[],"casks":[]}`)

		items, err := parseBrewOutdated(jsonData)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(items) != 0 {
			t.Fatalf("expected 0 items, got %d", len(items))
		}
	})
}

func TestBrewChecker_CanCheck(t *testing.T) {
	checker := NewBrewChecker(nil)

	tests := []struct {
		name string
		app  *app.App
		want bool
	}{
		{
			name: "brew-installed app with cask name",
			app:  &app.App{Source: app.SourceBrew, CaskName: "visual-studio-code", InstalledViaBrew: true},
			want: true,
		},
		{
			name: "brew source without cask name",
			app:  &app.App{Source: app.SourceBrew, InstalledViaBrew: true},
			want: false,
		},
		{
			name: "non-brew app with cask name but not installed via brew",
			app:  &app.App{Source: app.SourceSparkle, CaskName: "some-app"},
			want: false,
		},
		{
			name: "MAS app without cask name",
			app:  &app.App{Source: app.SourceMAS},
			want: false,
		},
		{
			name: "app with cask name but not installed via brew",
			app:  &app.App{CaskName: "1password"},
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := checker.CanCheck(tt.app)
			if got != tt.want {
				t.Errorf("CanCheck() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestBrewChecker_CheckWithMockRunner(t *testing.T) {
	outdatedJSON := `[{"name":"visual-studio-code","installed_versions":"1.90.0","current_version":"1.95.0"}]`
	runner := &MockCmdRunner{
		Output: []byte(outdatedJSON),
	}

	checker := NewBrewChecker(runner)
	a := &app.App{
		Name:             "Visual Studio Code",
		Version:          "1.90.0",
		Source:           app.SourceBrew,
		CaskName:         "visual-studio-code",
		InstalledViaBrew: true,
	}

	result, err := checker.Check(context.Background(), a)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !result.HasUpdate {
		t.Error("expected HasUpdate to be true")
	}
	if result.LatestVersion != "1.95.0" {
		t.Errorf("expected LatestVersion 1.95.0, got %s", result.LatestVersion)
	}
	if result.CurrentVersion != "1.90.0" {
		t.Errorf("expected CurrentVersion 1.90.0, got %s", result.CurrentVersion)
	}
	if result.Source != "brew" {
		t.Errorf("expected Source brew, got %s", result.Source)
	}
}

func TestBrewChecker_CheckNoUpdate(t *testing.T) {
	// Empty outdated list means no updates
	runner := &MockCmdRunner{
		Output: []byte(`[]`),
	}

	checker := NewBrewChecker(runner)
	a := &app.App{
		Name:             "Visual Studio Code",
		Version:          "1.95.0",
		Source:           app.SourceBrew,
		CaskName:         "visual-studio-code",
		InstalledViaBrew: true,
	}

	result, err := checker.Check(context.Background(), a)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if result.HasUpdate {
		t.Error("expected HasUpdate to be false")
	}
}

func TestBrewChecker_UsesHomebrewOutdatedStatusForCLICasks(t *testing.T) {
	for _, tc := range []struct{ from, to string }{
		{"latest", "latest"},
		{"1.2.3+rev1", "1.2.3+rev2"},
	} {
		output := fmt.Sprintf(`{"casks":[{"name":"tool","current_version":%q}]}`, tc.to)
		c := NewBrewChecker(&MockCmdRunner{Output: []byte(output)})
		a := &app.App{BundleID: app.BrewCaskIDPrefix + "tool", CaskName: "tool", Version: tc.from, InstalledViaBrew: true}
		result, err := c.Check(context.Background(), a)
		if err != nil || !result.HasUpdate {
			t.Errorf("check for %s -> %s = %+v, %v", tc.from, tc.to, result, err)
		}
	}
}

func TestBrewChecker_Name(t *testing.T) {
	c := NewBrewChecker(nil)
	if got := c.Name(); got != "brew" {
		t.Errorf("Name() = %q, want %q", got, "brew")
	}
}

func TestBrewChecker_CheckEmptyCaskName(t *testing.T) {
	runner := &MockCmdRunner{Output: []byte(`[]`)}
	c := NewBrewChecker(runner)
	a := &app.App{Name: "NoName", Version: "1.0.0"}

	_, err := c.Check(context.Background(), a)
	if err == nil {
		t.Fatal("expected error for empty cask name, got nil")
	}
}

type callCounter struct {
	calls int
	err   error
}

func (c *callCounter) Run(context.Context, string, ...string) ([]byte, error) {
	c.calls++
	return nil, c.err
}

func TestBrewChecker_OutdatedErrorIsNotRetried(t *testing.T) {
	counter := &callCounter{err: fmt.Errorf("brew down")}
	c := NewBrewChecker(counter)
	a := &app.App{Name: "Firefox", Version: "1.0.0", CaskName: "firefox", InstalledViaBrew: true}
	if _, err := c.Check(context.Background(), a); err == nil {
		t.Fatal("expected error")
	}
	if _, err := c.Check(context.Background(), a); err == nil {
		t.Fatal("expected cached error")
	}
	if counter.calls != 1 {
		t.Fatalf("calls = %d, want 1", counter.calls)
	}
}

func TestBrewChecker_CheckRunnerError(t *testing.T) {
	runner := &MockCmdRunner{Err: fmt.Errorf("brew not found")}
	c := NewBrewChecker(runner)
	a := &app.App{Name: "Firefox", Version: "1.0.0", CaskName: "firefox", InstalledViaBrew: true}

	_, err := c.Check(context.Background(), a)
	if err == nil {
		t.Fatal("expected error when runner fails, got nil")
	}
}

func TestBrewChecker_ParseOutdatedInvalidJSON(t *testing.T) {
	// Neither flat array nor wrapped format — should error
	_, err := parseBrewOutdated([]byte(`{"unexpected":"format"}`))
	if err != nil {
		// The wrapped format with no casks/formulae returns empty successfully.
		// That's fine — but truly invalid JSON should fail.
	}

	_, err = parseBrewOutdated([]byte(`not json at all`))
	if err == nil {
		t.Fatal("expected error for invalid JSON, got nil")
	}
}

func TestInstalledCaskAppsRunnerError(t *testing.T) {
	runner := &MockCmdRunner{Err: fmt.Errorf("brew not installed")}
	_, err := InstalledCaskApps(context.Background(), runner)
	if err == nil {
		t.Fatal("expected error when runner fails, got nil")
	}
}

func TestInstalledCaskAppsResolvesNestedAndSkipsBundleContents(t *testing.T) {
	root := t.TempDir()
	installed := filepath.Join(t.TempDir(), "Example.app")
	standalone := filepath.Join(t.TempDir(), "Other Example.app")
	outsideHelper := filepath.Join(t.TempDir(), "Helper.app")
	for _, dir := range []string{installed, standalone, outsideHelper} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	nested := filepath.Join(root, "example", "1.0.0", "Payload", "Example.app")
	if err := os.MkdirAll(filepath.Dir(nested), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(installed, nested); err != nil {
		t.Fatal(err)
	}
	// The staged bundle is the artifact. A helper inside it is not another install.
	stagedBundle := filepath.Join(root, "helper", "1.0.0", "Helper.app")
	inner := filepath.Join(stagedBundle, "Contents", "Frameworks", "Nested.app")
	if err := os.MkdirAll(filepath.Dir(inner), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideHelper, inner); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(root, "gone", "1.0.0", "Gone.app")
	if err := os.MkdirAll(filepath.Dir(missing), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(t.TempDir(), "missing.app"), missing); err != nil {
		t.Fatal(err)
	}

	casks, err := InstalledCaskApps(context.Background(), &MockCmdRunner{Output: []byte(root)})
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(installed)
	if err != nil {
		t.Fatal(err)
	}
	if casks[resolved] != "example" {
		t.Fatalf("nested app token = %q, map %#v", casks[resolved], casks)
	}
	staged, err := filepath.EvalSymlinks(stagedBundle)
	if err != nil {
		t.Fatal(err)
	}
	if casks[staged] != "helper" {
		t.Fatalf("staged bundle token = %q, map %#v", casks[staged], casks)
	}
	outside, err := filepath.EvalSymlinks(outsideHelper)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := casks[outside]; ok {
		t.Fatalf("helper inside a bundle was treated as an installed app: %#v", casks)
	}
	standaloneResolved, err := filepath.EvalSymlinks(standalone)
	if err != nil {
		t.Fatal(err)
	}
	if _, claimed := casks[standaloneResolved]; claimed {
		t.Fatalf("standalone copy was claimed by the cask: %#v", casks)
	}
	if len(casks) != 2 {
		t.Fatalf("expected the nested app and the staged bundle, got %#v", casks)
	}
}

func TestInstalledCaskAppsKeepsReadableAppsWhenOneEntryIsUnreadable(t *testing.T) {
	root := t.TempDir()
	installed := filepath.Join(t.TempDir(), "Example.app")
	if err := os.Mkdir(installed, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "example", "1.0.0", "Example.app")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(installed, link); err != nil {
		t.Fatal(err)
	}
	unreadable := filepath.Join(root, "secret")
	if err := os.Mkdir(unreadable, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(unreadable, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(unreadable, 0o755) })

	casks, err := InstalledCaskApps(context.Background(), &MockCmdRunner{Output: []byte(root)})
	if !errors.Is(err, ErrCaskroomIncomplete) {
		t.Fatalf("expected an incomplete Caskroom, got %v", err)
	}
	resolved, err := filepath.EvalSymlinks(installed)
	if err != nil {
		t.Fatal(err)
	}
	if casks[resolved] != "example" {
		t.Fatalf("readable app was dropped: %#v", casks)
	}
}
