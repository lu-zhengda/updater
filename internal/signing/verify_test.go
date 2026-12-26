package signing

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/lu-zhengda/updater/internal/architecture"
	"howett.net/plist"
)

// lipoVerifyArchArgs is the argv lipo must receive. The executable is the
// input file; every non-option after -verify_arch is an architecture name.
func lipoVerifyArchArgs(binary string) []string {
	arch := architecture.Native()
	if arch == "amd64" {
		arch = "x86_64"
	}
	return []string{binary, "-verify_arch", arch}
}

func writeInfoPlist(t *testing.T, bundle, id, version, minimum string) {
	t.Helper()
	data, err := plist.Marshal(map[string]string{
		"CFBundleIdentifier": id, "CFBundleShortVersionString": version, "LSMinimumSystemVersion": minimum,
	}, plist.XMLFormat)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(bundle, "Contents"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bundle, "Contents", "Info.plist"), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestReplacementInfo(t *testing.T) {
	for _, tt := range []struct{ name, id, version, minimum, want string }{
		{"newer", "com.example.app", "2.0", "11.0", ""},
		{"same version", "com.example.app", "1.5", "", ""},
		{"older", "com.example.app", "1.4", "", "older than installed"},
		{"other bundle ID", "com.example.other", "2.0", "", "does not match installed bundle ID"},
		{"newer macOS", "com.example.app", "2.0", "99.0", "needs macOS 99.0"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			installed, candidate := filepath.Join(t.TempDir(), "A.app"), filepath.Join(t.TempDir(), "A.app")
			writeInfoPlist(t, installed, "com.example.app", "1.5", "")
			writeInfoPlist(t, candidate, tt.id, tt.version, tt.minimum)
			err := checkReplacementInfo(installed, candidate)
			if (tt.want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), tt.want)) {
				t.Fatalf("got %v, want %q", err, tt.want)
			}
		})
	}
}

func TestParseCodeIdentity(t *testing.T) {
	output := `Executable=/Applications/Test.app/Contents/MacOS/Test
Identifier=com.example.test
TeamIdentifier=AB12CD34EF
Authority=Developer ID Application: Example (AB12CD34EF)
`
	got := parseCodeIdentity(output)
	if got.Identifier != "com.example.test" || got.TeamID != "AB12CD34EF" || got.Executable != "/Applications/Test.app/Contents/MacOS/Test" {
		t.Fatalf("parseCodeIdentity() = %#v", got)
	}
}

func TestVerifyReplacementAppWithoutBundleExecutable(t *testing.T) {
	for _, failAt := range []string{"", "signature", "architecture", "gatekeeper"} {
		t.Run(failAt, func(t *testing.T) {
			candidate := filepath.Join(t.TempDir(), "Muse.app")
			binary := filepath.Join(candidate, "Contents", "MacOS", "Muse")
			if err := os.MkdirAll(filepath.Dir(binary), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(binary, nil, 0o755); err != nil {
				t.Fatal(err)
			}
			writeInfoPlist(t, candidate, "com.meta.endo", "2.0", "")
			resolved, err := filepath.EvalSymlinks(binary)
			if err != nil {
				t.Fatal(err)
			}
			architectureChecked, gatekeeperChecked := false, false
			v := &Verifier{run: func(_ context.Context, name string, args ...string) ([]byte, error) {
				switch name {
				case "/usr/bin/codesign":
					if args[0] == "--verify" && failAt == "signature" {
						return nil, fmt.Errorf("modified code")
					}
					return []byte("Identifier=com.meta.endo\nTeamIdentifier=V9WTTPBFK9\nExecutable=" + binary + "\n"), nil
				case "/usr/bin/plutil":
					return nil, fmt.Errorf("no value at key path CFBundleExecutable")
				case "/usr/bin/lipo":
					architectureChecked = true
					if !slices.Equal(args, lipoVerifyArchArgs(resolved)) {
						t.Fatalf("lipo argv = %#v, want %#v", args, lipoVerifyArchArgs(resolved))
					}
					if failAt == "architecture" {
						return nil, fmt.Errorf("missing native slice")
					}
					return nil, nil
				case "/usr/sbin/spctl":
					gatekeeperChecked = true
					if failAt == "gatekeeper" {
						return nil, fmt.Errorf("not notarized")
					}
					return nil, nil
				default:
					return nil, fmt.Errorf("unexpected command %s", name)
				}
			}}
			err = v.VerifyReplacementApp(context.Background(), "/nonexistent/Applications/Muse.app", candidate)
			if (err != nil) != (failAt != "") {
				t.Fatalf("unexpected verification result: %v", err)
			}
			if failAt == "" && (!architectureChecked || !gatekeeperChecked) {
				t.Fatal("missing executable metadata must not skip architecture or Gatekeeper checks")
			}
		})
	}
}

func TestSignedExecutableFallbackRejectsEscapes(t *testing.T) {
	root := t.TempDir()
	bundle := filepath.Join(root, "Muse.app")
	macOS := filepath.Join(bundle, "Contents", "MacOS")
	if err := os.MkdirAll(macOS, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(root, "external")
	if err := os.WriteFile(outside, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(macOS, "Muse")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	v := &Verifier{run: func(context.Context, string, ...string) ([]byte, error) {
		return nil, fmt.Errorf("missing plist entry")
	}}
	for _, path := range []string{"", outside, link, "relative/path", macOS} {
		if got, err := v.appExecutable(context.Background(), bundle, CodeIdentity{Executable: path}); err == nil {
			t.Fatalf("accepted unsafe executable %q as %q", path, got)
		}
	}
}

func TestParseInstallerTeamID(t *testing.T) {
	output := `Package "Test.pkg":
   Status: signed by a developer certificate issued by Apple for distribution
   Certificate Chain:
    1. Developer ID Installer: Example Corp (AB12CD34EF)
    2. Developer ID Certification Authority
`
	if got := parseInstallerTeamID(output); got != "AB12CD34EF" {
		t.Fatalf("parseInstallerTeamID() = %q, want AB12CD34EF", got)
	}
}

func TestParseInstallerTeamIDRejectsNonDeveloperID(t *testing.T) {
	if got := parseInstallerTeamID("1. Apple Development: Example (AB12CD34EF)"); got != "" {
		t.Fatalf("parseInstallerTeamID() = %q, want empty", got)
	}
}

func TestVerifyReplacementAppRejectsDifferentTeam(t *testing.T) {
	candidate := filepath.Join(t.TempDir(), "Candidate.app")
	if err := os.Mkdir(candidate, 0o755); err != nil {
		t.Fatal(err)
	}
	verifier := &Verifier{run: func(_ context.Context, name string, args ...string) ([]byte, error) {
		if name == "/usr/bin/codesign" && len(args) > 0 && args[0] == "--verify" {
			return nil, nil
		}
		path := args[len(args)-1]
		if path == "/nonexistent/Applications/Installed.app" {
			return []byte("Identifier=com.example.app\nTeamIdentifier=AB12CD34EF\n"), nil
		}
		if path == candidate {
			return []byte("Identifier=com.example.app\nTeamIdentifier=ZZ98YY76XX\n"), nil
		}
		return nil, fmt.Errorf("unexpected command: %s %v", name, args)
	}}

	err := verifier.VerifyReplacementApp(context.Background(), "/nonexistent/Applications/Installed.app", candidate)
	if err == nil || !strings.Contains(err.Error(), "does not match installed Team ID") {
		t.Fatalf("expected Team ID mismatch, got %v", err)
	}
}

func TestVerifyReplacementAppAcceptsMatchingNotarizedIdentity(t *testing.T) {
	candidate := filepath.Join(t.TempDir(), "Candidate.app")
	writeInfoPlist(t, candidate, "com.example.app", "2.0", "")
	verifier := &Verifier{run: func(_ context.Context, name string, args ...string) ([]byte, error) {
		switch name {
		case "/usr/bin/codesign":
			if len(args) > 0 && args[0] == "--verify" {
				return nil, nil
			}
			return []byte("Identifier=com.example.app\nTeamIdentifier=AB12CD34EF\n"), nil
		case "/usr/bin/plutil":
			return []byte("Candidate"), nil
		case "/usr/bin/lipo":
			return nil, nil
		case "/usr/sbin/spctl":
			return []byte("accepted\nsource=Notarized Developer ID"), nil
		default:
			return nil, fmt.Errorf("unexpected command: %s %v", name, args)
		}
	}}

	if err := verifier.VerifyReplacementApp(context.Background(), "/nonexistent/Applications/Installed.app", candidate); err != nil {
		t.Fatalf("expected matching notarized app to pass: %v", err)
	}
}

func TestVerifyReplacementAppRejectsWrongArchitecture(t *testing.T) {
	candidate := filepath.Join(t.TempDir(), "Candidate.app")
	if err := os.Mkdir(candidate, 0o755); err != nil {
		t.Fatal(err)
	}
	checked := false
	verifier := &Verifier{run: func(_ context.Context, name string, args ...string) ([]byte, error) {
		switch name {
		case "/usr/bin/codesign":
			return []byte("Identifier=com.example.app\nTeamIdentifier=AB12CD34EF\n"), nil
		case "/usr/bin/plutil":
			return []byte("Candidate"), nil
		case "/usr/bin/lipo":
			checked = true
			binary := filepath.Join(candidate, "Contents", "MacOS", "Candidate")
			if !slices.Equal(args, lipoVerifyArchArgs(binary)) {
				t.Fatalf("lipo argv = %#v, want %#v", args, lipoVerifyArchArgs(binary))
			}
			return nil, fmt.Errorf("missing native architecture")
		default:
			t.Fatalf("must stop before Gatekeeper after architecture failure: %s", name)
			return nil, nil
		}
	}}
	err := verifier.VerifyReplacementApp(context.Background(), "/nonexistent/Applications/Installed.app", candidate)
	if !checked || err == nil || !strings.Contains(err.Error(), "does not support native architecture") {
		t.Fatalf("wrong architecture must be rejected: %v", err)
	}
}

func TestVerifyReplacementAppLipoVerifyArchArgumentOrder(t *testing.T) {
	candidate := filepath.Join(t.TempDir(), "Candidate.app")
	writeInfoPlist(t, candidate, "com.example.app", "2.0", "")
	binary := filepath.Join(candidate, "Contents", "MacOS", "Candidate")
	var got []string
	verifier := &Verifier{run: func(_ context.Context, name string, args ...string) ([]byte, error) {
		switch name {
		case "/usr/bin/codesign":
			if len(args) > 0 && args[0] == "--verify" {
				return nil, nil
			}
			return []byte("Identifier=com.example.app\nTeamIdentifier=AB12CD34EF\n"), nil
		case "/usr/bin/plutil":
			return []byte("Candidate"), nil
		case "/usr/bin/lipo":
			got = append([]string(nil), args...)
			return nil, nil
		case "/usr/sbin/spctl":
			return nil, nil
		default:
			return nil, fmt.Errorf("unexpected command: %s %v", name, args)
		}
	}}

	if err := verifier.VerifyReplacementApp(context.Background(), "/nonexistent/Applications/Installed.app", candidate); err != nil {
		t.Fatalf("VerifyReplacementApp: %v", err)
	}
	arch := architecture.Native()
	if arch == "amd64" {
		arch = "x86_64"
	}
	want := []string{binary, "-verify_arch", arch}
	if !slices.Equal(got, want) {
		t.Fatalf("lipo argv = %#v, want %#v", got, want)
	}
}

func TestReplacementRequiresEveryGate(t *testing.T) {
	dir := t.TempDir()
	installed, candidate := filepath.Join(dir, "Old.app"), filepath.Join(dir, "New.app")
	writeInfoPlist(t, installed, "example.app", "1", "")
	for mask := range 64 {
		id, team, version := "example.app", "TEAM1", "2"
		if mask&1 != 0 {
			id = "example.other"
		}
		if mask&2 != 0 {
			team = "TEAM2"
		}
		if mask&4 != 0 {
			version = "0.9"
		}
		writeInfoPlist(t, candidate, id, version, "")
		v := NewVerifierWithRunner(func(_ context.Context, name string, args ...string) ([]byte, error) {
			switch filepath.Base(name) {
			case "codesign":
				if args[0] == "--verify" {
					if mask&8 != 0 {
						return nil, fmt.Errorf("verification failed")
					}
					return nil, nil
				}
				if args[len(args)-1] == installed {
					return []byte("Identifier=example.app\nTeamIdentifier=TEAM1\n"), nil
				}
				return fmt.Appendf(nil, "Identifier=%s\nTeamIdentifier=%s\n", id, team), nil
			case "plutil":
				return []byte("New"), nil
			case "lipo":
				if mask&16 != 0 {
					return nil, fmt.Errorf("unsupported CPU")
				}
			case "spctl":
				if mask&32 != 0 {
					return nil, fmt.Errorf("assessment failed")
				}
			default:
				t.Fatalf("unexpected command %s", name)
			}
			return nil, nil
		})
		if err := v.VerifyReplacementApp(t.Context(), installed, candidate); (err == nil) != (mask == 0) {
			t.Fatalf("failed gates %06b: %v", mask, err)
		}
	}
}
