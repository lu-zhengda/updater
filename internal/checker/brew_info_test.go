package checker

import (
	"context"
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

func TestAppCaskExists(t *testing.T) {
	t.Run("cask exists", func(t *testing.T) {
		runner := &MockCmdRunner{Output: []byte(`{"casks":[{"token":"firefox"}]}`)}
		if !AppCaskExists(context.Background(), runner, "firefox") {
			t.Error("expected AppCaskExists to return true")
		}
	})

	t.Run("cask does not exist", func(t *testing.T) {
		runner := &MockCmdRunner{Err: fmt.Errorf("exit status 1")}
		if AppCaskExists(context.Background(), runner, "nonexistent") {
			t.Error("expected AppCaskExists to return false")
		}
	})

	t.Run("CLI cask returned for an alias", func(t *testing.T) {
		runner := &MockCmdRunner{Output: []byte(`{"casks":[{"token":"tool","artifacts":[{"binary":["bin/tool"]}]}]}`)}
		if AppCaskExists(context.Background(), runner, "old-tool") {
			t.Error("expected AppCaskExists to reject a CLI cask")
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
