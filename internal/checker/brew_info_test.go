package checker

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/lu-zhengda/updater/internal/app"
)

func TestBrewInfoChecker_CanCheck(t *testing.T) {
	checker := NewBrewInfoChecker(nil)

	tests := []struct {
		name string
		app  *app.App
		want bool
	}{
		{
			name: "app with cask name",
			app:  &app.App{CaskName: "1password"},
			want: true,
		},
		{
			name: "app without cask name",
			app:  &app.App{},
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := checker.CanCheck(tt.app); got != tt.want {
				t.Errorf("CanCheck() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestBrewInfoChecker_Check(t *testing.T) {
	jsonResp := `{"casks":[{"token":"1password","version":"8.10.60","url":"https://example.com/1password.zip","sha256":"abc123"}]}`
	runner := &MockCmdRunner{Output: []byte(jsonResp)}

	checker := NewBrewInfoChecker(runner)
	a := &app.App{
		Name:     "1Password",
		Version:  "8.10.50",
		CaskName: "1password",
	}

	result, err := checker.Check(context.Background(), a)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !result.HasUpdate {
		t.Error("expected HasUpdate to be true")
	}
	if result.LatestVersion != "8.10.60" {
		t.Errorf("LatestVersion = %q, want %q", result.LatestVersion, "8.10.60")
	}
	if result.Source != "brew-info" {
		t.Errorf("Source = %q, want %q", result.Source, "brew-info")
	}
	if result.CurrentVersion != "8.10.50" {
		t.Errorf("CurrentVersion = %q, want %q", result.CurrentVersion, "8.10.50")
	}
	if result.DownloadURL != "https://example.com/1password.zip" {
		t.Errorf("DownloadURL = %q, want cask url", result.DownloadURL)
	}
	if result.DownloadDigest != "sha256:abc123" {
		t.Errorf("DownloadDigest = %q, want %q", result.DownloadDigest, "sha256:abc123")
	}
}

func TestBrewInfoChecker_CheckCarriesManualPkgHint(t *testing.T) {
	jsonResp := `{"casks":[{"token":"datadog-agent","version":"7.86.1-1","url":"https://example.com/datadog-agent-7.86.1-1.arm64.dmg","sha256":"abc123","artifacts":[{"installer":[{"manual":"datadog-agent-7.86.1-1.arm64.pkg"}]}]}]}`
	runner := &MockCmdRunner{Output: []byte(jsonResp)}

	c := NewBrewInfoChecker(runner)
	a := &app.App{
		Name:     "Datadog Agent",
		Version:  "7.85.0",
		CaskName: "datadog-agent",
	}

	result, err := c.Check(context.Background(), a)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !result.HasUpdate {
		t.Fatal("expected HasUpdate to be true")
	}
	if result.InstallerPackage != "datadog-agent-7.86.1-1.arm64.pkg" {
		t.Errorf("InstallerPackage = %q, want %q", result.InstallerPackage, "datadog-agent-7.86.1-1.arm64.pkg")
	}
}

func TestBrewInfoChecker_CheckNoUpdate(t *testing.T) {
	jsonResp := `{"casks":[{"token":"1password","version":"8.10.50"}]}`
	runner := &MockCmdRunner{Output: []byte(jsonResp)}

	checker := NewBrewInfoChecker(runner)
	a := &app.App{
		Name:     "1Password",
		Version:  "8.10.50",
		CaskName: "1password",
	}

	result, err := checker.Check(context.Background(), a)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if result.HasUpdate {
		t.Error("expected HasUpdate to be false")
	}
}

func TestBrewInfoChecker_BuildVersions(t *testing.T) {
	for _, tt := range []struct {
		name, current, build, latest string
		wantUpdate                   bool
	}{
		{"Office same build", "16.113.4", "16.113.26100421", "16.113.26100421", false},
		{"Outlook older cask", "16.113.4", "16.113.26100421", "16.113.26091740", false},
		{"Office newer build", "16.113.4", "16.113.26100421", "16.113.26100500", true},
		{"Office newer minor", "16.113.4", "16.113.26100421", "16.114.26101000", true},
		{"Office older minor", "16.113.4", "16.113.26100421", "16.112.26090100", false},
		{"extra build component same", "1.2.3", "1.2.3.40", "1.2.3.40", false},
		{"extra build component older", "1.2.3", "1.2.3.40", "1.2.3.39", false},
		{"extra build component newer", "1.2.3", "1.2.3.40", "1.2.3.41", true},
		{"OneDrive same revision", "26.189.0928", "26189.0928.0009", "26.189.0928.0009", false},
		{"OneDrive older cask", "26.189.0928", "26189.0928.0009", "26.189.0928.0008", false},
		{"OneDrive newer revision", "26.189.0928", "26189.0928.0009", "26.189.0928.0010", true},
		{"OneDrive newer release", "26.189.0928", "26189.0928.0009", "26.190.1001.0001", true},
		{"coincidental build suffix", "26.189.0928", "99999.0928.0009", "26.189.0928.0009", true},
		{"different embedded release", "26.189.0928", "26189.0915.0009", "26.189.0928.0009", true},
		{"missing installed build", "16.113.4", "", "16.113.26100421", true},
		{"unrelated numeric build", "1.2.3", "88413", "1.2.4", true},
		{"unrelated dotted build", "1.2", "900.0.0", "1.3.0", true},
		{"short version cask with dotted build", "1.2.3", "1.2.3000", "1.2.4", true},
		{"short version cask with long build", "1.2.3", "1.2.30000", "1.2.4", true},
		{"short version already current", "1.2.3", "1.2.30000", "1.2.3", false},
		{"numeric build cask match", "1.2.3", "88413", "88413", false},
		{"composite cask still uses short version", "4.59.0", "218000", "4.60.1,218372", true},
		{"generic counter older", "3.7.2", "3.7.50321", "3.7.50320", false},
		{"generic counter newer", "3.7.2", "3.7.50321", "3.7.50322", true},
		{"two component counter older", "8.12", "8.705001", "8.705000", false},
		{"two component counter newer", "8.12", "8.705001", "8.705002", true},
		{"four component counter older", "2.4.6.8", "2.4.6.45678", "2.4.6.45677", false},
		{"four component counter newer", "2.4.6.8", "2.4.6.45678", "2.4.6.45679", true},
		{"multiple appended components older", "7.3", "7.3.12.5", "7.3.12.4", false},
		{"multiple appended components newer", "7.3", "7.3.12.5", "7.3.12.6", true},
		{"prerelease promotion with unrelated build", "2.1.0-beta.1", "70245", "2.1.0", true},
		{"unrelated hash build", "2.1.0", "abcdef01", "2.1.1", true},
		{"unrelated release prefix", "3.7.2", "9.7.50321", "3.7.50322", true},
		{"missing short version uses build", "", "725", "725", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			runner := &MockCmdRunner{Output: []byte(fmt.Sprintf(`{"casks":[{"version":%q}]}`, tt.latest))}
			a := &app.App{Name: "Example Editor", BundleID: "org.example.editor", Version: tt.current, Build: tt.build, CaskName: "example-editor"}
			result, err := NewBrewInfoChecker(runner).Check(context.Background(), a)
			if err != nil {
				t.Fatal(err)
			}
			if result.HasUpdate != tt.wantUpdate {
				t.Errorf("HasUpdate = %v, want %v (short %s, build %s, cask %s)", result.HasUpdate, tt.wantUpdate, tt.current, tt.build, tt.latest)
			}
		})
	}
}

func TestBrewInfoChecker_CompositeVersion(t *testing.T) {
	jsonResp := `{"casks":[{"token":"docker","version":"4.60.1,218372"}]}`
	runner := &MockCmdRunner{Output: []byte(jsonResp)}

	checker := NewBrewInfoChecker(runner)
	a := &app.App{
		Name:     "Docker",
		Version:  "4.59.0",
		CaskName: "docker",
	}

	result, err := checker.Check(context.Background(), a)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if result.LatestVersion != "4.60.1" {
		t.Errorf("LatestVersion = %q, want %q (should strip composite build)", result.LatestVersion, "4.60.1")
	}
	if !result.HasUpdate {
		t.Error("expected HasUpdate to be true")
	}
}

func TestBrewInfoChecker_CaskNotFound(t *testing.T) {
	runner := &MockCmdRunner{
		Err: fmt.Errorf("exit status 1"),
	}

	checker := NewBrewInfoChecker(runner)
	a := &app.App{
		Name:     "Unknown App",
		Version:  "1.0.0",
		CaskName: "nonexistent-cask",
	}

	_, err := checker.Check(context.Background(), a)
	if err == nil {
		t.Error("expected error for nonexistent cask")
	}
}

func TestParseBrewInfo(t *testing.T) {
	tests := []struct {
		name    string
		data    string
		want    brewCaskArtifact
		wantErr bool
	}{
		{
			name: "simple version",
			data: `{"casks":[{"token":"firefox","version":"134.0"}]}`,
			want: brewCaskArtifact{Version: "134.0"},
		},
		{
			name: "composite version",
			data: `{"casks":[{"token":"docker","version":"4.60.1,218372"}]}`,
			want: brewCaskArtifact{Version: "4.60.1"},
		},
		{
			name: "url and sha256",
			data: `{"casks":[{"token":"vscode","version":"1.130.0","url":"https://example.com/vscode.zip","sha256":"deadbeef"}]}`,
			want: brewCaskArtifact{
				Version:        "1.130.0",
				DownloadURL:    "https://example.com/vscode.zip",
				DownloadDigest: "sha256:deadbeef",
			},
		},
		{
			name: "sha256 no_check yields empty digest",
			data: `{"casks":[{"token":"chrome","version":"150.0","url":"https://example.com/chrome.dmg","sha256":"no_check"}]}`,
			want: brewCaskArtifact{
				Version:     "150.0",
				DownloadURL: "https://example.com/chrome.dmg",
			},
		},
		{
			name: "installer manual pkg hint",
			data: `{"casks":[{"token":"datadog-agent","version":"7.86.1-1","url":"https://example.com/datadog-agent.dmg","sha256":"deadbeef","artifacts":[{"uninstall":[{"pkgutil":"com.datadoghq.agent"}]},{"installer":[{"manual":"Datadog Agent Installer-7.86.1.pkg"}]}]}]}`,
			want: brewCaskArtifact{
				Version:          "7.86.1-1",
				DownloadURL:      "https://example.com/datadog-agent.dmg",
				DownloadDigest:   "sha256:deadbeef",
				InstallerPackage: "Datadog Agent Installer-7.86.1.pkg",
			},
		},
		{
			name: "installer manual ignores path traversal",
			data: `{"casks":[{"token":"evil","version":"1.0.0","url":"https://example.com/evil.dmg","artifacts":[{"installer":[{"manual":"../evil.pkg"}]}]}]}`,
			want: brewCaskArtifact{
				Version:     "1.0.0",
				DownloadURL: "https://example.com/evil.dmg",
			},
		},
		{
			name: "installer manual ignores nested path",
			data: `{"casks":[{"token":"nested","version":"1.0.0","url":"https://example.com/nested.dmg","artifacts":[{"installer":[{"manual":"sub/Installer.pkg"}]}]}]}`,
			want: brewCaskArtifact{
				Version:     "1.0.0",
				DownloadURL: "https://example.com/nested.dmg",
			},
		},
		{
			name: "installer manual ignores backslash path",
			data: `{"casks":[{"token":"winpath","version":"1.0.0","url":"https://example.com/win.dmg","artifacts":[{"installer":[{"manual":"sub\\Installer.pkg"}]}]}]}`,
			want: brewCaskArtifact{
				Version:     "1.0.0",
				DownloadURL: "https://example.com/win.dmg",
			},
		},
		{
			name: "installer manual ignores double dots in filename",
			data: `{"casks":[{"token":"dots","version":"1.0.0","url":"https://example.com/dots.dmg","artifacts":[{"installer":[{"manual":"foo..bar.pkg"}]}]}]}`,
			want: brewCaskArtifact{
				Version:     "1.0.0",
				DownloadURL: "https://example.com/dots.dmg",
			},
		},
		{
			name: "installer manual ignores non-pkg",
			data: `{"casks":[{"token":"other","version":"1.0.0","url":"https://example.com/other.dmg","artifacts":[{"installer":[{"manual":"Install.app"}]}]}]}`,
			want: brewCaskArtifact{
				Version:     "1.0.0",
				DownloadURL: "https://example.com/other.dmg",
			},
		},
		{
			name: "installer manual ignores bare extension and hidden pkg",
			data: `{"casks":[{"token":"hidden","version":"1.0.0","url":"https://example.com/hidden.dmg","artifacts":[{"installer":[{"manual":".pkg"},{"manual":".hidden.pkg"}]}]}]}`,
			want: brewCaskArtifact{
				Version:     "1.0.0",
				DownloadURL: "https://example.com/hidden.dmg",
			},
		},
		{
			name: "installer script entry skipped before valid manual pkg",
			data: `{"casks":[{"token":"mixed","version":"1.0.0","url":"https://example.com/mixed.dmg","artifacts":[{"installer":[{"script":{"executable":"setup.sh"}},{"manual":"App Installer.pkg"}]}]}]}`,
			want: brewCaskArtifact{
				Version:          "1.0.0",
				DownloadURL:      "https://example.com/mixed.dmg",
				InstallerPackage: "App Installer.pkg",
			},
		},
		{
			name:    "empty casks array",
			data:    `{"casks":[]}`,
			wantErr: true,
		},
		{
			name:    "invalid JSON",
			data:    `not json`,
			wantErr: true,
		},
		{
			name:    "empty version",
			data:    `{"casks":[{"token":"test","version":""}]}`,
			wantErr: true,
		},
		{
			name:    "comma only",
			data:    `{"casks":[{"version":","}]}`,
			wantErr: true,
		},
		{
			name:    "leading comma",
			data:    `{"casks":[{"version":",218372"}]}`,
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseBrewInfo([]byte(tt.data))
			if (err != nil) != tt.wantErr {
				t.Errorf("parseBrewInfo() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if got != tt.want {
				t.Errorf("parseBrewInfo() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestAppCaskMatches(t *testing.T) {
	firefox := &app.App{
		Name:     "Firefox",
		BundleID: "org.mozilla.firefox",
		Path:     "/Applications/Firefox.app",
	}

	t.Run("matching app cask", func(t *testing.T) {
		runner := &MockCmdRunner{Output: []byte(`{"casks":[{"token":"firefox","artifacts":[{"app":["Firefox.app"],"target":"/Applications/Firefox.app"}]}]}`)}
		if !AppCaskMatches(context.Background(), runner, "firefox", firefox) {
			t.Error("expected AppCaskMatches to return true")
		}
	})

	t.Run("cask does not exist", func(t *testing.T) {
		runner := &MockCmdRunner{Err: fmt.Errorf("exit status 1")}
		if AppCaskMatches(context.Background(), runner, "nonexistent", firefox) {
			t.Error("expected AppCaskMatches to return false")
		}
	})

	t.Run("CLI cask returned for an alias", func(t *testing.T) {
		runner := &MockCmdRunner{Output: []byte(`{"casks":[{"token":"tool","artifacts":[{"uninstall":[{"quit":"org.mozilla.firefox"}]},{"binary":["bin/tool"]}]}]}`)}
		if AppCaskMatches(context.Background(), runner, "old-tool", firefox) {
			t.Error("expected AppCaskMatches to reject a CLI cask")
		}
	})

	t.Run("unrelated app cask rejected", func(t *testing.T) {
		prism := &app.App{
			Name:     "Prism",
			BundleID: "dev.prism.manager",
			Version:  "1.3.3",
			Path:     "/Applications/Prism.app",
		}
		runner := &MockCmdRunner{Output: []byte(`{"casks":[{"token":"prism","version":"11.2.0","artifacts":[{"uninstall":[{"quit":"com.GraphPad.Prism"}]},{"app":["Prism 11.app"],"target":"/Applications/Prism 11.app"}]}]}`)}
		if AppCaskMatches(context.Background(), runner, "prism", prism) {
			t.Error("expected AppCaskMatches to reject unrelated Prism cask")
		}
	})
}

func TestCaskMatchesApp(t *testing.T) {
	const (
		prismCask   = `{"casks":[{"token":"prism","version":"11.2.0","artifacts":[{"uninstall":[{"quit":"com.GraphPad.Prism"}]},{"app":["Prism 11.app"],"target":"/Applications/Prism 11.app"},{"zap":[{"delete":["/Library/Application Support/GraphPad","/Library/GraphPad"],"trash":["~/Library/Caches/com.GraphPad.Prism","~/Library/Preferences/com.GraphPad.Prism.plist","~/Library/Saved Application State/com.GraphPad.Prism.savedState"]}]}]}]}`
		vscodeCask  = `{"casks":[{"token":"visual-studio-code","version":"1.99.0","artifacts":[{"uninstall":[{"launchctl":"com.microsoft.VSCode.ShipIt","quit":"com.microsoft.VSCode"}]},{"app":["Visual Studio Code.app"],"target":"/Applications/Visual Studio Code.app"}]}]}`
		thoriumCask = `{"casks":[{"token":"alex313031-thorium","version":"130.0","artifacts":[{"app":["Thorium.app",{"target":"Thorium Browser.app"}],"target":"/Applications/Thorium Browser.app"}]}]}`
		cursorCask  = `{"casks":[{"token":"grok-build-app","version":"2.0.0","artifacts":[{"app":["Grok Build.app"],"target":"/Applications/Grok Build.app"},{"binary":["/Applications/Grok Build.app/Contents/Resources/app/bin/code",{"target":"cursor"}],"target":"/opt/homebrew/bin/cursor"},{"zap":[{"trash":["~/.cursor","~/Library/Application Support/Cursor","~/Library/Caches/com.todesktop.230313mzl4w4u92","~/Library/Caches/com.todesktop.230313mzl4w4u92.ShipIt","~/Library/HTTPStorages/com.todesktop.230313mzl4w4u92","~/Library/Application Support/com.apple.sharedfilelist/com.apple.LSSharedFileList.ApplicationRecentDocuments/com.todesktop.230313mzl4w4u92.sfl*"]}]}]}]}`
	)

	tests := []struct {
		name string
		data string
		app  *app.App
		want bool
	}{
		{
			name: "Prism false positive rejected",
			data: prismCask,
			app: &app.App{
				Name:     "Prism",
				BundleID: "dev.prism.manager",
				Version:  "1.3.3",
				Path:     "/Applications/Prism.app",
			},
			want: false,
		},
		{
			name: "GraphPad Prism matches by app filename and bundle id",
			data: prismCask,
			app: &app.App{
				Name:     "Prism 11",
				BundleID: "com.GraphPad.Prism",
				Path:     "/Applications/Prism 11.app",
			},
			want: true,
		},
		{
			name: "Visual Studio Code matches by app filename",
			data: vscodeCask,
			app: &app.App{
				Name:     "Code",
				BundleID: "com.other.unrelated",
				Path:     "/Applications/Visual Studio Code.app",
			},
			want: true,
		},
		{
			name: "app filename match is case-insensitive",
			data: vscodeCask,
			app: &app.App{
				Name: "Code",
				Path: "/Applications/visual studio code.APP",
			},
			want: true,
		},
		{
			name: "app path without .app extension still matches",
			data: vscodeCask,
			app: &app.App{
				Name: "Code",
				Path: "/Applications/Visual Studio Code",
			},
			want: true,
		},
		{
			name: "empty path falls back to Name plus .app",
			data: vscodeCask,
			app: &app.App{
				Name: "Visual Studio Code",
			},
			want: true,
		},
		{
			name: "nested app artifact path uses base name",
			data: `{"casks":[{"token":"wezterm","artifacts":[{"app":["WezTerm-macos-20240203/WezTerm.app"],"target":"/Applications/WezTerm.app"}]}]}`,
			app: &app.App{
				Name: "WezTerm",
				Path: "/Applications/WezTerm.app",
			},
			want: true,
		},
		{
			name: "app artifact target object matches target name",
			data: thoriumCask,
			app: &app.App{
				Name: "Thorium Browser",
				Path: "/Applications/Thorium Browser.app",
			},
			want: true,
		},
		{
			name: "app artifact target object also matches source name",
			data: thoriumCask,
			app: &app.App{
				Name: "Thorium",
				Path: "/Applications/Thorium.app",
			},
			want: true,
		},
		{
			name: "app artifact sibling target matches when list only has source",
			data: `{"casks":[{"token":"example","artifacts":[{"app":["Source.app"],"target":"/Applications/Renamed Target.app"}]}]}`,
			app: &app.App{
				Name: "Renamed Target",
				Path: "/Applications/Renamed Target.app",
			},
			want: true,
		},
		{
			name: "artifact-type entry ending in .app matches source",
			data: `{"casks":[{"token":"isabelle","artifacts":[{"artifact":["Isabelle2025-2.app",{"target":"/Applications/Isabelle.app"}],"target":"/Applications/Isabelle.app"}]}]}`,
			app: &app.App{
				Name: "Isabelle2025-2",
				Path: "/Applications/Isabelle2025-2.app",
			},
			want: true,
		},
		{
			name: "artifact-type entry ending in .app matches target",
			data: `{"casks":[{"token":"isabelle","artifacts":[{"artifact":["Isabelle2025-2.app",{"target":"/Applications/Isabelle.app"}],"target":"/Applications/Isabelle.app"}]}]}`,
			app: &app.App{
				Name: "Isabelle",
				Path: "/Applications/Isabelle.app",
			},
			want: true,
		},
		{
			name: "artifact-type entry not ending in .app is rejected",
			data: `{"casks":[{"token":"prism","artifacts":[{"artifact":["Prism.qlgenerator",{"target":"/Library/QuickLook/Prism.qlgenerator"}],"target":"/Library/QuickLook/Prism.qlgenerator"}]}]}`,
			app: &app.App{
				Name: "Prism",
				Path: "/Applications/Prism.app",
			},
			want: false,
		},
		{
			name: "renamed app matches by uninstall quit string",
			data: vscodeCask,
			app: &app.App{
				Name:     "My Editor",
				BundleID: "com.microsoft.vscode",
				Path:     "/Applications/My Editor.app",
			},
			want: true,
		},
		{
			name: "renamed app matches by uninstall quit list",
			data: `{"casks":[{"token":"example","artifacts":[{"uninstall":[{"quit":["com.example.helper","com.Example.App"]}]},{"app":["Original.app"]}]}]}`,
			app: &app.App{
				Name:     "Renamed",
				BundleID: "com.example.app",
				Path:     "/Applications/Renamed.app",
			},
			want: true,
		},
		{
			name: "renamed app matches by uninstall launchctl string",
			data: vscodeCask,
			app: &app.App{
				Name:     "ShipIt",
				BundleID: "COM.MICROSOFT.VSCODE.SHIPIT",
				Path:     "/Applications/Other.app",
			},
			want: true,
		},
		{
			name: "renamed app matches by uninstall launchctl list",
			data: `{"casks":[{"token":"example","artifacts":[{"uninstall":[{"launchctl":["com.example.agent","com.example.app"]}]},{"app":["Original.app"]}]}]}`,
			app: &app.App{
				Name:     "Renamed",
				BundleID: "com.example.app",
				Path:     "/Applications/Renamed.app",
			},
			want: true,
		},
		{
			name: "renamed app matches by uninstall pkgutil exact",
			data: `{"casks":[{"token":"example","artifacts":[{"uninstall":[{"pkgutil":"com.example.app"}]},{"pkg":["Example.pkg"]}]}]}`,
			app: &app.App{
				Name:     "Renamed",
				BundleID: "com.example.app",
				Path:     "/Applications/Renamed.app",
			},
			want: true,
		},
		{
			name: "renamed app matches by uninstall pkgutil dot prefix",
			data: `{"casks":[{"token":"example","artifacts":[{"uninstall":[{"pkgutil":["com.other.pkg","com.Example.App.pkg"]}]},{"pkg":["Example.pkg"]}]}]}`,
			app: &app.App{
				Name:     "Renamed",
				BundleID: "com.example.app",
				Path:     "/Applications/Renamed.app",
			},
			want: true,
		},
		{
			name: "pkgutil prefix requires dot boundary",
			data: `{"casks":[{"token":"example","artifacts":[{"uninstall":[{"pkgutil":"com.example.app2"}]},{"pkg":["Example.pkg"]}]}]}`,
			app: &app.App{
				Name:     "Renamed",
				BundleID: "com.example.app",
				Path:     "/Applications/Renamed.app",
			},
			want: false,
		},
		{
			name: "empty bundle id does not match empty uninstall strings",
			data: `{"casks":[{"token":"example","artifacts":[{"uninstall":[{"quit":"","pkgutil":""}]},{"app":["Other.app"]}]}]}`,
			app: &app.App{
				Name: "Mine",
				Path: "/Applications/Mine.app",
			},
			want: false,
		},
		{
			name: "brew-installed app skips confirmation",
			data: prismCask,
			app: &app.App{
				Name:             "Prism",
				BundleID:         "dev.prism.manager",
				Path:             "/Applications/Prism.app",
				InstalledViaBrew: true,
			},
			want: true,
		},
		{
			name: "brew-installed app still rejects CLI-only cask",
			data: `{"casks":[{"token":"tool","artifacts":[{"binary":["bin/tool"]}]}]}`,
			app: &app.App{
				Name:             "Tool",
				Path:             "/Applications/Tool.app",
				InstalledViaBrew: true,
			},
			want: false,
		},
		{
			name: "nil app returns false",
			data: vscodeCask,
			app:  nil,
			want: false,
		},
		{
			name: "renamed product Cursor matches renamed cask Grok Build via zap trash bundle id",
			data: cursorCask,
			app: &app.App{
				Name:     "Cursor",
				BundleID: "com.todesktop.230313mzl4w4u92",
				Path:     "/Applications/Cursor.app",
			},
			want: true,
		},
		{
			name: "zap trash single string matches bundle id with dot suffix case-insensitively",
			data: `{"casks":[{"token":"example","artifacts":[{"app":["Other.app"]},{"zap":[{"trash":"~/Library/Preferences/COM.EXAMPLE.APP.plist"}]}]}]}`,
			app: &app.App{
				Name:     "Renamed",
				BundleID: "com.example.app",
				Path:     "/Applications/Renamed.app",
			},
			want: true,
		},
		{
			name: "zap delete single string matches exact bundle id base name",
			data: `{"casks":[{"token":"example","artifacts":[{"app":["Other.app"]},{"zap":[{"delete":"/Library/Caches/com.example.app"}]}]}]}`,
			app: &app.App{
				Name:     "Renamed",
				BundleID: "com.example.app",
				Path:     "/Applications/Renamed.app",
			},
			want: true,
		},
		{
			name: "zap delete list matches savedState suffix",
			data: `{"casks":[{"token":"example","artifacts":[{"app":["Other.app"]},{"zap":[{"delete":["/Library/Application Support/Other","~/Library/Saved Application State/com.example.app.savedState"]}]}]}]}`,
			app: &app.App{
				Name:     "Renamed",
				BundleID: "com.example.app",
				Path:     "/Applications/Renamed.app",
			},
			want: true,
		},
		{
			name: "zap trash suffix without dot boundary does not match",
			data: `{"casks":[{"token":"example","artifacts":[{"app":["Other.app"]},{"zap":[{"trash":["~/Library/Caches/com.todesktop.230313mzl4w4u92x"]}]}]}]}`,
			app: &app.App{
				Name:     "Cursor",
				BundleID: "com.todesktop.230313mzl4w4u92",
				Path:     "/Applications/Cursor.app",
			},
			want: false,
		},
		{
			name: "zap trash bundle id only in parent directory component does not match",
			data: `{"casks":[{"token":"example","artifacts":[{"app":["Other.app"]},{"zap":[{"trash":["~/Library/Caches/com.todesktop.230313mzl4w4u92/Cache.db","~/Library/Application Support/com.todesktop.230313mzl4w4u92/settings.json"]}]}]}]}`,
			app: &app.App{
				Name:     "Cursor",
				BundleID: "com.todesktop.230313mzl4w4u92",
				Path:     "/Applications/Cursor.app",
			},
			want: false,
		},
		{
			name: "zap rmdir is not treated as trash or delete",
			data: `{"casks":[{"token":"example","artifacts":[{"app":["Other.app"]},{"zap":[{"rmdir":"~/Library/Caches/com.todesktop.230313mzl4w4u92"}]}]}]}`,
			app: &app.App{
				Name:     "Cursor",
				BundleID: "com.todesktop.230313mzl4w4u92",
				Path:     "/Applications/Cursor.app",
			},
			want: false,
		},
		{
			name: "odd and malformed artifacts do not panic",
			data: `{"casks":[{"token":"weird","artifacts":[{"app":null,"target":"/Applications/Prism.app"},{"app":123},{"app":[null,42,{"target":99},{"other":"Prism.app"},["nested"]]},{"artifact":"not-an-array"},{"artifact":[null,{"target":false}]},{"uninstall":"not-a-list"},{"uninstall":[null,123,{"quit":456,"launchctl":{"bad":true},"pkgutil":[null,789]}]},{"zap":"not-a-list"},{"zap":[null,123,{"trash":456,"delete":{"bad":true}},{"trash":[null,789,"/","."]}]}]}]}`,
			app: &app.App{
				Name:     "Prism",
				BundleID: "dev.prism.manager",
				Path:     "/Applications/Prism.app",
			},
			want: false,
		},
		{
			name: "malformed JSON returns false",
			data: `not json`,
			app: &app.App{
				Name: "Prism",
				Path: "/Applications/Prism.app",
			},
			want: false,
		},
		{
			name: "cask with no artifacts rejected for non-brew app",
			data: `{"casks":[{"token":"prism","version":"11.2.0"}]}`,
			app: &app.App{
				Name:     "Prism",
				BundleID: "dev.prism.manager",
				Path:     "/Applications/Prism.app",
			},
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := caskMatchesApp([]byte(tt.data), tt.app); got != tt.want {
				t.Errorf("caskMatchesApp() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestBrewInfoChecker_PendingCaskTokens(t *testing.T) {
	t.Run("Prism false positive returns ErrNoMatchingCask", func(t *testing.T) {
		runner := &MultiMockCmdRunner{
			Responses: map[string]MockResponse{
				"brew info --cask --json=v2 prism": {
					Output: []byte(`{"casks":[{"token":"prism","version":"11.2.0","url":"https://example.com/prism11.dmg","artifacts":[{"uninstall":[{"quit":"com.GraphPad.Prism"}]},{"app":["Prism 11.app"],"target":"/Applications/Prism 11.app"}]}]}`),
				},
				"brew info --cask --json=v2 manager": {
					Err: fmt.Errorf("exit status 1"),
				},
			},
		}
		a := &app.App{
			Name:              "Prism",
			BundleID:          "dev.prism.manager",
			Version:           "1.3.3",
			Path:              "/Applications/Prism.app",
			PendingCaskTokens: []string{"prism", "manager"},
		}
		_, err := NewBrewInfoChecker(runner).Check(context.Background(), a)
		if !errors.Is(err, ErrNoMatchingCask) {
			t.Fatalf("Check() error = %v, want ErrNoMatchingCask", err)
		}
	})

	t.Run("skips mismatching first candidate and uses later matching candidate", func(t *testing.T) {
		runner := &MultiMockCmdRunner{
			Responses: map[string]MockResponse{
				"brew info --cask --json=v2 prism": {
					Output: []byte(`{"casks":[{"token":"prism","version":"11.2.0","url":"https://example.com/prism11.dmg","artifacts":[{"uninstall":[{"quit":"com.GraphPad.Prism"}]},{"app":["Prism 11.app"],"target":"/Applications/Prism 11.app"}]}]}`),
				},
				"brew info --cask --json=v2 prism-manager": {
					Output: []byte(`{"casks":[{"token":"prism-manager","version":"1.4.0","url":"https://example.com/prism-manager.dmg","artifacts":[{"uninstall":[{"quit":"dev.prism.manager"}]},{"app":["Prism.app"],"target":"/Applications/Prism.app"}]}]}`),
				},
			},
		}
		a := &app.App{
			Name:              "Prism",
			BundleID:          "dev.prism.manager",
			Version:           "1.3.3",
			Path:              "/Applications/Prism.app",
			PendingCaskTokens: []string{"prism", "prism-manager"},
		}
		res, err := NewBrewInfoChecker(runner).Check(context.Background(), a)
		if err != nil {
			t.Fatalf("Check() unexpected error: %v", err)
		}
		if !res.HasUpdate || res.LatestVersion != "1.4.0" || res.DownloadURL != "https://example.com/prism-manager.dmg" {
			t.Fatalf("Check() = %+v, want version 1.4.0 from prism-manager", res)
		}
	})
}

func TestBrewInfoChecker_Name(t *testing.T) {
	checker := NewBrewInfoChecker(nil)
	if got := checker.Name(); got != "brew-info" {
		t.Errorf("Name() = %q, want %q", got, "brew-info")
	}
}

func TestBrewInfoChecker_CheckEmptyCaskName(t *testing.T) {
	runner := &MockCmdRunner{Output: []byte(`{}`)}
	checker := NewBrewInfoChecker(runner)
	a := &app.App{Name: "NoName", Version: "1.0.0"}

	_, err := checker.Check(context.Background(), a)
	if err == nil {
		t.Fatal("expected error for empty cask name, got nil")
	}
}
