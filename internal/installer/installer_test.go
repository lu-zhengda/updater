package installer

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/lu-zhengda/updater/internal/checker"
	"github.com/lu-zhengda/updater/internal/useragent"
)

func TestFilenameFromResponse(t *testing.T) {
	tests := []struct {
		name        string
		contentDisp string
		url         string
		want        string
	}{
		{
			name:        "from content-disposition",
			contentDisp: `attachment; filename="App-2.0.dmg"`,
			url:         "https://example.com/download",
			want:        "App-2.0.dmg",
		},
		{
			name:        "from content-disposition unquoted",
			contentDisp: `attachment; filename=App-2.0.zip`,
			url:         "https://example.com/download",
			want:        "App-2.0.zip",
		},
		{
			name:        "from URL",
			contentDisp: "",
			url:         "https://example.com/releases/App-2.0.dmg",
			want:        "App-2.0.dmg",
		},
		{
			name:        "from URL with query",
			contentDisp: "",
			url:         "https://example.com/releases/App.pkg?token=abc",
			want:        "App.pkg",
		},
		{
			name:        "fallback",
			contentDisp: "",
			url:         "https://example.com/",
			want:        "download",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := &http.Response{Header: http.Header{}}
			if tt.contentDisp != "" {
				resp.Header.Set("Content-Disposition", tt.contentDisp)
			}
			got, err := filenameFromResponse(resp, tt.url)
			if err != nil {
				t.Fatalf("filenameFromResponse() error: %v", err)
			}
			if got != tt.want {
				t.Errorf("filenameFromResponse() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestFilenameFromResponseRejectsTraversal(t *testing.T) {
	resp := &http.Response{Header: http.Header{}}
	resp.Header.Set("Content-Disposition", `attachment; filename="../../outside.dmg"`)
	if _, err := filenameFromResponse(resp, "https://example.com/download"); err == nil {
		t.Fatal("expected traversal filename to be rejected")
	}
}

func TestExtractMountPoint(t *testing.T) {
	tests := []struct {
		name   string
		output string
		want   string
	}{
		{
			name:   "simple volume path",
			output: "/Volumes/MyApp",
			want:   "/Volumes/MyApp",
		},
		{
			name:   "plist format",
			output: "<string>/Volumes/MyApp 2.0</string>",
			want:   "/Volumes/MyApp 2.0",
		},
		{
			name:   "multiline with volume",
			output: "some preamble\n/dev/disk5\n/Volumes/MyApp\n",
			want:   "/Volumes/MyApp",
		},
		{
			name:   "no volume",
			output: "some output without volume info",
			want:   "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := extractMountPoint(tt.output)
			if got != tt.want {
				t.Errorf("extractMountPoint() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestFindAppInVolume(t *testing.T) {
	tests := []struct {
		name    string
		ls      string
		appName string
		want    string
	}{
		{
			name:    "exact match",
			ls:      "MyApp.app\nREADME.txt\n",
			appName: "MyApp",
			want:    "/vol/MyApp.app",
		},
		{
			name:    "case insensitive match",
			ls:      "myapp.app\n",
			appName: "MyApp",
			want:    "/vol/myapp.app",
		},
		{
			name:    "fallback to first app",
			ls:      "Other.app\n",
			appName: "MyApp",
			want:    "/vol/Other.app",
		},
		{
			name:    "no apps",
			ls:      "README.txt\nLICENSE\n",
			appName: "MyApp",
			want:    "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runner := &checker.MockCmdRunner{Output: []byte(tt.ls)}
			got := findAppInVolume(context.Background(), runner, "/vol", tt.appName)
			if got != tt.want {
				t.Errorf("findAppInVolume() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestDownload(t *testing.T) {
	var gotUA string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUA = r.Header.Get("User-Agent")
		w.Header().Set("Content-Disposition", `attachment; filename="test.dmg"`)
		w.Write([]byte("fake dmg content"))
	}))
	defer ts.Close()

	runner := &checker.MockCmdRunner{}
	inst := New(runner, ts.Client())

	tmpDir := t.TempDir()
	path, err := inst.download(context.Background(), ts.URL+"/download", tmpDir, "")
	if err != nil {
		t.Fatalf("download failed: %v", err)
	}

	if path == "" {
		t.Fatal("expected non-empty path")
	}

	// Verify content was written.
	content, err := readFile(path)
	if err != nil {
		t.Fatalf("failed to read downloaded file: %v", err)
	}
	if string(content) != "fake dmg content" {
		t.Errorf("content = %q, want %q", string(content), "fake dmg content")
	}
	if useragent.IsGoDefault(gotUA) {
		t.Fatalf("download User-Agent %q is empty or Go default", gotUA)
	}
}

func TestDownload_HTTPError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer ts.Close()

	inst := New(&checker.MockCmdRunner{}, ts.Client())
	_, err := inst.download(context.Background(), ts.URL+"/missing", t.TempDir(), "")
	if err == nil {
		t.Fatal("expected error for 404")
	}
}

func TestDownloadRejectsInsecureRedirect(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://example.com/update.dmg", http.StatusFound)
	}))
	defer ts.Close()

	inst := New(&checker.MockCmdRunner{}, ts.Client())
	_, err := inst.download(context.Background(), ts.URL, t.TempDir(), "")
	if err == nil || !strings.Contains(err.Error(), "URL must use HTTPS") {
		t.Fatalf("expected insecure redirect rejection, got %v", err)
	}
}

func TestDownload_FilenameFromRedirectTarget(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/latest", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/artifact.zip", http.StatusFound)
	})
	mux.HandleFunc("/artifact.zip", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("zip content"))
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()

	inst := New(&checker.MockCmdRunner{}, ts.Client())
	path, err := inst.download(context.Background(), ts.URL+"/latest", t.TempDir(), "")
	if err != nil {
		t.Fatalf("download failed: %v", err)
	}
	if got := filepath.Base(path); got != "artifact.zip" {
		t.Errorf("filename = %q, want %q (from redirect target)", got, "artifact.zip")
	}
}

func TestDownload_VerifiesDigest(t *testing.T) {
	payload := []byte("verified payload")
	sum := sha256.Sum256(payload)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Disposition", `attachment; filename="test.zip"`)
		_, _ = w.Write(payload)
	}))
	defer ts.Close()

	inst := New(&checker.MockCmdRunner{}, ts.Client())
	if _, err := inst.download(context.Background(), ts.URL, t.TempDir(), fmt.Sprintf("sha256:%x", sum)); err != nil {
		t.Fatalf("expected matching digest: %v", err)
	}
	if _, err := inst.download(context.Background(), ts.URL, t.TempDir(), "sha256:"+strings.Repeat("0", 64)); err == nil {
		t.Fatal("expected digest mismatch")
	}
}

func TestInstallFormatDetection(t *testing.T) {
	// Verify that Install dispatches to the correct handler based on extension.
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/app.dmg":
			w.Write([]byte("dmg"))
		case r.URL.Path == "/app.zip":
			w.Write([]byte("zip"))
		case r.URL.Path == "/app.exe":
			w.Write([]byte("exe"))
		}
	}))
	defer ts.Close()

	runner := &checker.MultiMockCmdRunner{
		Responses: map[string]checker.MockResponse{
			// DMG commands will fail — that's fine, we're testing format detection.
		},
	}

	inst := New(runner, ts.Client())

	// Unsupported format should error.
	err := inst.Install(context.Background(), ts.URL+"/app.exe", "/nonexistent/Applications/Test.app", "Test", "", nil)
	if err == nil {
		t.Fatal("expected error for unsupported format")
	}
	if !strings.Contains(err.Error(), "unsupported file format") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestInstallDMG_MountFails(t *testing.T) {
	dmgPath := filepath.Join(t.TempDir(), "test.dmg")
	if err := os.WriteFile(dmgPath, []byte("fake"), 0o644); err != nil {
		t.Fatal(err)
	}

	runner := &checker.MultiMockCmdRunner{
		Responses: map[string]checker.MockResponse{
			fmt.Sprintf("hdiutil attach -nobrowse -plist %s", dmgPath): {
				Err: fmt.Errorf("corrupt DMG"),
			},
		},
	}

	inst := New(runner, nil)
	err := inst.installDMG(context.Background(), dmgPath, "/nonexistent/Applications/Test.app", "Test", "", nil)
	if err == nil {
		t.Fatal("expected error when mount fails")
	}
	if !strings.Contains(err.Error(), "failed to mount DMG") {
		t.Errorf("error = %q, want containing 'failed to mount DMG'", err.Error())
	}
}

func TestInstallDMG_NoMountPoint(t *testing.T) {
	dmgPath := filepath.Join(t.TempDir(), "test.dmg")
	if err := os.WriteFile(dmgPath, []byte("fake"), 0o644); err != nil {
		t.Fatal(err)
	}

	runner := &checker.MultiMockCmdRunner{
		Responses: map[string]checker.MockResponse{
			fmt.Sprintf("hdiutil attach -nobrowse -plist %s", dmgPath): {
				Output: []byte("no volume info here\n"),
			},
		},
	}

	inst := New(runner, nil)
	err := inst.installDMG(context.Background(), dmgPath, "/nonexistent/Applications/Test.app", "Test", "", nil)
	if err == nil {
		t.Fatal("expected error when no mount point found")
	}
	if !strings.Contains(err.Error(), "failed to find mount point") {
		t.Errorf("error = %q, want containing 'failed to find mount point'", err.Error())
	}
}

func TestInstallDMG_NoAppInVolume(t *testing.T) {
	dmgPath := filepath.Join(t.TempDir(), "test.dmg")
	if err := os.WriteFile(dmgPath, []byte("fake"), 0o644); err != nil {
		t.Fatal(err)
	}

	mountPoint := "/Volumes/TestApp"
	runner := &checker.MultiMockCmdRunner{
		Responses: map[string]checker.MockResponse{
			fmt.Sprintf("hdiutil attach -nobrowse -plist %s", dmgPath): {
				Output: []byte(mountPoint + "\n"),
			},
			"ls " + mountPoint: {
				Output: []byte("README.txt\nLICENSE\n"),
			},
			"hdiutil detach " + mountPoint + " -quiet": {},
		},
	}

	inst := New(runner, nil)
	err := inst.installDMG(context.Background(), dmgPath, "/nonexistent/Applications/Test.app", "Test", "", nil)
	if err == nil {
		t.Fatal("expected error when no .app found in volume")
	}
	if !strings.Contains(err.Error(), "no .app bundle or .pkg installer found in DMG") {
		t.Errorf("error = %q, want containing 'no .app bundle or .pkg installer found in DMG'", err.Error())
	}
}

func TestInstallZIP_DittoFails(t *testing.T) {
	zipPath := filepath.Join(t.TempDir(), "test.zip")
	if err := os.WriteFile(zipPath, []byte("fake"), 0o644); err != nil {
		t.Fatal(err)
	}

	runner := &dittoFailRunner{}
	inst := New(runner, nil)
	err := inst.installZIP(context.Background(), zipPath, "/nonexistent/Applications/Test.app", "Test", nil)
	if err == nil {
		t.Fatal("expected error when ditto fails")
	}
	if !strings.Contains(err.Error(), "failed to extract ZIP") {
		t.Errorf("error = %q, want containing 'failed to extract ZIP'", err.Error())
	}
}

func TestInstallZIP_NoAppFound(t *testing.T) {
	zipPath := filepath.Join(t.TempDir(), "test.zip")
	if err := os.WriteFile(zipPath, []byte("fake"), 0o644); err != nil {
		t.Fatal(err)
	}

	runner := &noAppZIPRunner{}
	inst := New(runner, nil)
	err := inst.installZIP(context.Background(), zipPath, "/nonexistent/Applications/Test.app", "Test", nil)
	if err == nil {
		t.Fatal("expected error when no .app found")
	}
	if !strings.Contains(err.Error(), "no .app bundle found in ZIP") {
		t.Errorf("error = %q, want containing 'no .app bundle found in ZIP'", err.Error())
	}
}

func TestInstallPKGAuthorization(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Disposition", `attachment; filename="vendor's update.pkg"`)
		_, _ = w.Write([]byte("fake package"))
	}))
	defer srv.Close()
	app := filepath.Join(t.TempDir(), "Test.app")
	if err := os.Mkdir(app, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name       string
		prompt     bool
		reject     bool
		output     string
		commandErr error
		wantErr    string
		wantAuth   bool
		rollback   bool
	}{
		{name: "manual success", prompt: true, output: "installed\n"},
		{name: "manual cancellation", prompt: true, output: "-128: User canceled.\n", wantErr: "cancelled", wantAuth: true},
		{name: "manual install failure", prompt: true, output: "1: package script failed\n", wantErr: "package script failed", rollback: true},
		{name: "unattended success"},
		{name: "unattended requires a password", commandErr: &exec.ExitError{Stderr: []byte("sudo: a password is required\n")}, wantErr: "run the update manually", wantAuth: true},
		{name: "untrusted package", prompt: true, reject: true, wantErr: "security verification"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			runner := bundleVersionRunner(func(_ context.Context, name string, args ...string) ([]byte, error) {
				if len(args) > 1 && args[1] == "-l" {
					return []byte(tc.output), nil
				}
				calls++
				if tc.reject {
					t.Fatal("untrusted package reached authorization")
				}
				if tc.prompt {
					if name != "/usr/bin/osascript" || len(args) != 3 || !slices.Equal(args[:2], []string{"-e", authorizePackageScript}) || filepath.Base(args[2]) != "vendor's update.pkg" {
						t.Fatalf("expected a native prompt with the package path passed separately, got %s %q", name, args)
					}
				} else if name != "/usr/bin/sudo" || len(args) != 6 || !slices.Equal(args[:3], []string{"-n", "/usr/sbin/installer", "-pkg"}) || filepath.Base(args[3]) != "vendor's update.pkg" || !slices.Equal(args[4:], []string{"-target", "/"}) {
					t.Fatalf("expected unattended installer, got %s %q", name, args)
				}
				return []byte(tc.output), tc.commandErr
			})
			inst := New(runner, srv.Client())
			inst.AllowAuthorizationPrompt = tc.prompt
			inst.verifier = allowVerifier{}
			if tc.reject {
				inst.verifier = rejectVerifier{}
			}
			err := inst.Install(t.Context(), srv.URL+"/latest", app, "Test", "", func() {
				t.Fatal("package update must leave the app running until the vendor installer takes over")
			})
			if (err == nil) != (tc.wantErr == "") || err != nil && !strings.Contains(err.Error(), tc.wantErr) ||
				errors.Is(err, ErrPackageAuthorization) != tc.wantAuth || MayRequireRollback(err) != tc.rollback || (!tc.reject && calls != 1) {
				t.Fatalf("install returned %v (rollback=%t, authorization=%t, calls=%d)", err, MayRequireRollback(err), errors.Is(err, ErrPackageAuthorization), calls)
			}
		})
	}
}

type allowVerifier struct{}

func (allowVerifier) VerifyReplacementApp(context.Context, string, string) error   { return nil }
func (allowVerifier) VerifyInstallerPackage(context.Context, string, string) error { return nil }

type rejectVerifier struct{}

func (rejectVerifier) VerifyReplacementApp(context.Context, string, string) error {
	return fmt.Errorf("identity mismatch")
}
func (rejectVerifier) VerifyInstallerPackage(context.Context, string, string) error {
	return fmt.Errorf("identity mismatch")
}

// dittoFailRunner fails on ditto commands.
type dittoFailRunner struct{}

func (r *dittoFailRunner) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	if name == "ditto" {
		return nil, fmt.Errorf("ditto: extraction failed")
	}
	return nil, nil
}

// noAppZIPRunner succeeds on ditto but returns no .app in ls output.
type noAppZIPRunner struct{}

func (r *noAppZIPRunner) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	if name == "ls" {
		return []byte("README.txt\nLICENSE\n"), nil
	}
	return nil, nil
}

func signTestApp(t *testing.T, app string) {
	t.Helper()
	fix, err := buildFixtures()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(app, "Contents", "MacOS"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Contents/Info.plist", "Contents/MacOS/Fixture"} {
		if out, err := exec.Command("/bin/cp", filepath.Join(fix.dir, "new", "Fixture.app", name), filepath.Join(app, name)).CombinedOutput(); err != nil {
			t.Fatalf("cp: %s: %v", out, err)
		}
	}
	if out, err := exec.Command("/usr/bin/codesign", "--force", "--sign", "-", app).CombinedOutput(); err != nil {
		t.Fatalf("codesign: %s: %v", out, err)
	}
}

func readFile(path string) ([]byte, error) {
	return os.ReadFile(path)
}

// TestReplaceAppReplacesExistingBundle uses the real command runner and a real
// filesystem: replacing an existing .app must swap the bundle, not nest the
// new bundle inside the old one (the `cp -a src existing-dir` trap).
func TestReplaceAppReplacesExistingBundle(t *testing.T) {
	tmp := t.TempDir()

	writeBundle := func(path, version string) {
		if err := os.MkdirAll(filepath.Join(path, "Contents", "Resources"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, "Contents", "Resources", "version.txt"), []byte(version), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	src := filepath.Join(tmp, "extracted", "Test.app")
	dst := filepath.Join(tmp, "Applications", "Test.app")
	writeBundle(src, "2.0")
	writeBundle(dst, "1.0")
	signTestApp(t, src)

	inst := New(&checker.RealCmdRunner{}, nil)
	inst.verifier = allowVerifier{}
	if err := inst.replaceApp(context.Background(), src, dst, nil); err != nil {
		t.Fatalf("replaceApp failed: %v", err)
	}

	got, err := os.ReadFile(filepath.Join(dst, "Contents", "Resources", "version.txt"))
	if err != nil {
		t.Fatalf("failed to read installed version: %v", err)
	}
	if string(got) != "2.0" {
		t.Errorf("installed version = %q, want 2.0 (old bundle not replaced)", got)
	}
	if _, err := os.Stat(filepath.Join(dst, "Test.app")); !os.IsNotExist(err) {
		t.Error("new bundle was nested inside the old bundle instead of replacing it")
	}
	if matches, err := filepath.Glob(filepath.Join(filepath.Dir(dst), ".updater-staging-*")); err != nil || len(matches) != 0 {
		t.Error("staging directory was left behind")
	}
}

func TestReplaceAppPermissionDeniedLeavesOriginalIntact(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("requires an unprivileged account")
	}
	src := filepath.Join(t.TempDir(), "Test.app")
	parent := t.TempDir()
	dst := filepath.Join(parent, "Test.app")
	for _, path := range []string{src, dst} {
		if err := os.Mkdir(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	signTestApp(t, src)
	original := filepath.Join(dst, "original")
	if err := os.WriteFile(original, []byte("keep me"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(parent, 0o755) })
	inst := New(&checker.RealCmdRunner{}, nil)
	inst.verifier = allowVerifier{}
	err := inst.replaceApp(t.Context(), src, dst, func() {
		if err := os.Chmod(parent, 0o555); err != nil {
			t.Fatal(err)
		}
	})
	if !errors.Is(err, ErrAppManagement) || MayRequireRollback(err) {
		t.Fatalf("expected app management guidance without rollback, got %v", err)
	}
	if contents, err := os.ReadFile(original); err != nil || string(contents) != "keep me" {
		t.Fatalf("installed app was modified: %q, %v", contents, err)
	}
}

type appVerifierFunc func(context.Context, string, string) error

func (f appVerifierFunc) VerifyReplacementApp(ctx context.Context, installed, candidate string) error {
	return f(ctx, installed, candidate)
}

func (f appVerifierFunc) VerifyInstallerPackage(context.Context, string, string) error {
	return fmt.Errorf("unexpected package verification")
}

func TestReplaceAppNormalizesStagedMetadataBeforeVerification(t *testing.T) {
	for _, reject := range []bool{false, true} {
		t.Run(fmt.Sprintf("reject=%v", reject), func(t *testing.T) {
			root := t.TempDir()
			src := filepath.Join(root, "download", "Muse.app")
			dst := filepath.Join(root, "Applications", "Muse.app")
			for _, path := range []string{src, dst} {
				if err := os.MkdirAll(path, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(dst, "old"), []byte("original"), 0o600); err != nil {
				t.Fatal(err)
			}
			runner := &checker.RealCmdRunner{}
			ctx := context.Background()
			run := func(args ...string) string {
				t.Helper()
				out, err := runner.Run(ctx, "/usr/bin/xattr", args...)
				if err != nil {
					t.Fatalf("xattr %v: %v", args, err)
				}
				return string(out)
			}
			resources := filepath.Join(src, "Contents", "Resources")
			if err := os.MkdirAll(resources, 0o755); err != nil {
				t.Fatal(err)
			}
			payload := filepath.Join(resources, "payload")
			if err := os.WriteFile(payload, []byte("new"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(resources, "readonly"), []byte("signed code"), 0o444); err != nil {
				t.Fatal(err)
			}
			// Recursive cleanup must not follow a bundle link to an external file.
			outside := filepath.Join(root, "external")
			if err := os.WriteFile(outside, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, filepath.Join(resources, "link")); err != nil {
				t.Fatal(err)
			}
			signTestApp(t, src)
			run("-wx", "com.apple.FinderInfo", "0000000000000000000000000000000000000000000000000000000000000001", src)
			run("-w", "com.apple.ResourceFork", "metadata", payload)
			run("-w", "com.apple.quarantine", "0083;12345678;Updater;", src)
			run("-w", "com.apple.ResourceFork", "external metadata", outside)
			verified := false
			inst := New(runner, nil)
			inst.verifier = appVerifierFunc(func(_ context.Context, installed, candidate string) error {
				verified = true
				if installed != dst || candidate == src || filepath.Base(candidate) != "Muse.app" {
					t.Fatalf("must verify the staged bundle with its original name: %s", candidate)
				}
				attrs := run(candidate) + run(filepath.Join(candidate, "Contents", "Resources", "payload"))
				if strings.Contains(attrs, "com.apple.FinderInfo") || strings.Contains(attrs, "com.apple.ResourceFork") || !strings.Contains(attrs, "com.apple.quarantine") {
					t.Fatalf("unexpected staged attributes: %s", attrs)
				}
				if _, err := os.Stat(filepath.Join(installed, "old")); err != nil {
					t.Fatal("installed app changed before verification")
				}
				if reject {
					return fmt.Errorf("invalid signature")
				}
				return nil
			})
			err := inst.replaceApp(ctx, src, dst, nil)
			if !verified || (err != nil) != reject || MayRequireRollback(err) {
				t.Fatalf("verified=%v, error=%v", verified, err)
			}
			if reject {
				if _, err := os.Stat(filepath.Join(dst, "old")); err != nil {
					t.Fatal("verification failure modified the installed app")
				}
			} else if attrs := run(dst); strings.Contains(attrs, "com.apple.FinderInfo") || !strings.Contains(attrs, "com.apple.quarantine") {
				t.Fatalf("installed app did not retain verified metadata: %s", attrs)
			}
			if !strings.Contains(run(src), "com.apple.FinderInfo") || strings.TrimSpace(run("-p", "com.apple.ResourceFork", outside)) != "external metadata" {
				t.Fatal("normalization modified the source bundle or external symlink target")
			}
			if matches, err := filepath.Glob(filepath.Join(filepath.Dir(dst), ".updater-staging-*")); err != nil || len(matches) != 0 {
				t.Fatal("staging directory was left behind")
			}
		})
	}
}

func TestVerificationFailureDoesNotRequireRollback(t *testing.T) {
	dmgPath := filepath.Join(t.TempDir(), "test.dmg")
	if err := os.WriteFile(dmgPath, []byte("fake"), 0o600); err != nil {
		t.Fatal(err)
	}
	mountPoint := "/Volumes/TestApp"
	runner := &checker.MultiMockCmdRunner{Responses: map[string]checker.MockResponse{
		fmt.Sprintf("hdiutil attach -nobrowse -plist %s", dmgPath): {Output: []byte(mountPoint + "\n")},
		"ls " + mountPoint: {Output: []byte("TestApp.app\n")},
	}}
	inst := New(runner, nil)
	inst.verifier = rejectVerifier{}
	err := inst.installDMG(context.Background(), dmgPath, filepath.Join(t.TempDir(), "TestApp.app"), "TestApp", "", nil)
	if err == nil || !strings.Contains(err.Error(), "security verification") {
		t.Fatalf("expected security verification error, got %v", err)
	}
	if MayRequireRollback(err) {
		t.Fatal("verification failure must not trigger rollback of the healthy installed app")
	}
}

func TestMayRequireRollback(t *testing.T) {
	if MayRequireRollback(fmt.Errorf("download failed")) {
		t.Fatal("ordinary pre-install errors must not request rollback")
	}
	err := &installError{err: fmt.Errorf("move failed"), mayHaveModified: true}
	if !MayRequireRollback(err) {
		t.Fatal("post-mutation install error must request rollback")
	}
}

type pkgVerifierFunc func(context.Context, string, string) error

func (f pkgVerifierFunc) VerifyReplacementApp(context.Context, string, string) error {
	return fmt.Errorf("unexpected app verification")
}

func (f pkgVerifierFunc) VerifyInstallerPackage(ctx context.Context, installed, pkgPath string) error {
	return f(ctx, installed, pkgPath)
}

func rewriteMountArgs(args []string, mountPoint, realMount string) []string {
	prefix := mountPoint + string(os.PathSeparator)
	mapped := make([]string, len(args))
	for i, arg := range args {
		if arg == mountPoint {
			mapped[i] = realMount
			continue
		}
		if rest, ok := strings.CutPrefix(arg, prefix); ok {
			mapped[i] = filepath.Join(realMount, rest)
			continue
		}
		mapped[i] = arg
	}
	return mapped
}

func TestInstallDMG_PkgOnly(t *testing.T) {
	for _, tc := range []struct {
		name       string
		prompt     bool
		output     string
		commandErr error
		wantErr    string
		wantAuth   bool
		rollback   bool
	}{
		{name: "manual prompt success", prompt: true, output: "installed\n"},
		{name: "manual prompt cancelled", prompt: true, output: "-128: User canceled.\n", wantErr: "cancelled", wantAuth: true},
		{name: "unattended sudo password required", prompt: false, commandErr: &exec.ExitError{Stderr: []byte("sudo: a password is required\n")}, wantErr: "run the update manually", wantAuth: true},
		{name: "unattended sudo multiline stderr", prompt: false, commandErr: &exec.ExitError{Stderr: []byte("sudo: a terminal is required\nsudo: a password is required\n")}, wantErr: "run the update manually", wantAuth: true},
		{name: "unattended sudo success", prompt: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dmgPath := filepath.Join(t.TempDir(), "datadog-agent.dmg")
			if err := os.WriteFile(dmgPath, []byte("fake dmg"), 0o600); err != nil {
				t.Fatal(err)
			}
			mountPoint := "/Volumes/Datadog Agent 7.86.1"
			pkgName := "Datadog Agent Installer-7.86.1.pkg"
			app := filepath.Join(t.TempDir(), "Datadog Agent.app")
			if err := os.Mkdir(app, 0o755); err != nil {
				t.Fatal(err)
			}
			var steps []string
			var copiedDst string
			var verifiedPkg string
			detachCount := 0

			runner := bundleVersionRunner(func(_ context.Context, name string, args ...string) ([]byte, error) {
				switch name {
				case "hdiutil":
					if len(args) > 0 && args[0] == "attach" {
						steps = append(steps, "attach")
						return []byte("<string>" + mountPoint + "</string>\n"), nil
					}
					if len(args) > 0 && args[0] == "detach" {
						detachCount++
						steps = append(steps, "detach")
						if len(args) < 3 || args[1] != mountPoint || args[2] != "-quiet" {
							t.Fatalf("unexpected detach args: %q", args)
						}
						return nil, nil
					}
				case "ls":
					steps = append(steps, "ls")
					if len(args) != 1 || args[0] != mountPoint {
						t.Fatalf("unexpected ls args: %q", args)
					}
					return []byte(pkgName + "\nREADME.txt\n"), nil
				case "cp":
					steps = append(steps, "cp")
					if len(args) != 4 || args[0] != "-a" || args[1] != "--" || args[2] != filepath.Join(mountPoint, pkgName) {
						t.Fatalf("unexpected cp args: %q", args)
					}
					copiedDst = args[3]
					if filepath.Base(copiedDst) != pkgName {
						t.Fatalf("copied basename = %q, want %q", filepath.Base(copiedDst), pkgName)
					}
					return nil, nil
				case "/usr/bin/osascript":
					steps = append(steps, "osascript")
					if !tc.prompt {
						t.Fatal("unexpected osascript call when prompt is disabled")
					}
					if len(args) != 3 || !slices.Equal(args[:2], []string{"-e", authorizePackageScript}) || args[2] != copiedDst {
						t.Fatalf("unexpected osascript args: %q", args)
					}
					return []byte(tc.output), tc.commandErr
				case "/usr/bin/sudo":
					steps = append(steps, "sudo")
					if tc.prompt {
						t.Fatal("unexpected sudo call when prompt is enabled")
					}
					if args[1] == "-l" {
						steps = steps[:len(steps)-1]
						return nil, nil
					}
					wantArgs := []string{"-n", "/usr/sbin/installer", "-pkg", copiedDst, "-target", "/"}
					if !slices.Equal(args, wantArgs) {
						t.Fatalf("sudo args = %q, want %q", args, wantArgs)
					}
					return []byte(tc.output), tc.commandErr
				}
				t.Fatalf("unexpected command: %s %q", name, args)
				return nil, nil
			})

			inst := New(runner, nil)
			inst.AllowAuthorizationPrompt = tc.prompt
			inst.verifier = pkgVerifierFunc(func(_ context.Context, installed, pkgPath string) error {
				steps = append(steps, "verify")
				verifiedPkg = pkgPath
				if installed != app {
					t.Fatalf("verified installed path = %q", installed)
				}
				return nil
			})

			err := inst.installDMG(t.Context(), dmgPath, app, "Datadog Agent", pkgName, func() {
				t.Fatal("package install from DMG must not invoke beforeReplace")
			})

			if (err == nil) != (tc.wantErr == "") || (err != nil && !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("installDMG() error = %v, want substring %q", err, tc.wantErr)
			}
			if errors.Is(err, ErrPackageAuthorization) != tc.wantAuth {
				t.Fatalf("ErrPackageAuthorization = %v, want %v (err=%v)", errors.Is(err, ErrPackageAuthorization), tc.wantAuth, err)
			}
			if MayRequireRollback(err) != tc.rollback {
				t.Fatalf("MayRequireRollback = %v, want %v", MayRequireRollback(err), tc.rollback)
			}
			if detachCount != 1 {
				t.Fatalf("detach count = %d, want 1", detachCount)
			}
			if verifiedPkg == "" || verifiedPkg != copiedDst {
				t.Fatalf("verifiedPkg = %q, copiedDst = %q", verifiedPkg, copiedDst)
			}
			wantStep := "sudo"
			if tc.prompt {
				wantStep = "osascript"
			}
			wantOrder := []string{"attach", "ls", "cp", "detach", "verify", wantStep}
			if !slices.Equal(steps, wantOrder) {
				t.Fatalf("execution order = %v, want %v", steps, wantOrder)
			}
			if _, statErr := os.Stat(filepath.Dir(copiedDst)); !os.IsNotExist(statErr) {
				t.Fatalf("temp pkg dir %q was not cleaned up", filepath.Dir(copiedDst))
			}
		})
	}
}

func TestInstallDMG_PkgSelection(t *testing.T) {
	tests := []struct {
		name       string
		mountPoint string
		ls         string
		appName    string
		pkgHint    string
		wantPkg    string
		wantErr    string
	}{
		{
			name:       "hint selects exact pkg among multiple",
			mountPoint: "/Volumes/Datadog Agent 7.86.1",
			ls:         "Uninstall.pkg\ndatadog-agent-7.86.1-1.arm64.pkg\nOther.pkg\n",
			appName:    "Datadog Agent",
			pkgHint:    "datadog-agent-7.86.1-1.arm64.pkg",
			wantPkg:    "datadog-agent-7.86.1-1.arm64.pkg",
		},
		{
			name:       "hint with spaces",
			mountPoint: "/Volumes/Vendor Disk Image",
			ls:         "Helper.pkg\nDatadog Agent Installer-7.86.1.pkg\n",
			appName:    "Other",
			pkgHint:    "Datadog Agent Installer-7.86.1.pkg",
			wantPkg:    "Datadog Agent Installer-7.86.1.pkg",
		},
		{
			name:       "malicious hint ignored and falls back to single pkg",
			mountPoint: "/Volumes/Vendor",
			ls:         "App.pkg\n",
			appName:    "App",
			pkgHint:    "../evil.pkg",
			wantPkg:    "App.pkg",
		},
		{
			name:       "path separator hint ignored and matches app name",
			mountPoint: "/Volumes/Vendor",
			ls:         "datadog-agent-7.86.1-1.arm64.pkg\nUninstall.pkg\n",
			appName:    "Datadog Agent",
			pkgHint:    "nested/Uninstall.pkg",
			wantPkg:    "datadog-agent-7.86.1-1.arm64.pkg",
		},
		{
			name:       "exact app name match beats other pkg",
			mountPoint: "/Volumes/Tool",
			ls:         "Tool.pkg\nTool Uninstaller.pkg\n",
			appName:    "Tool",
			wantPkg:    "Tool.pkg",
		},
		{
			name:       "single top-level pkg fallback when name differs",
			mountPoint: "/Volumes/Disk",
			ls:         "Installer-v2.pkg\nREADME.txt\n",
			appName:    "Unrelated Name",
			wantPkg:    "Installer-v2.pkg",
		},
		{
			name:       "multiple unrelated pkgs return error",
			mountPoint: "/Volumes/Disk",
			ls:         "Alpha.pkg\nBeta.pkg\n",
			appName:    "Gamma",
			wantErr:    "multiple .pkg installers found in DMG",
		},
		{
			name:       "multiple prefix-matching pkgs return error",
			mountPoint: "/Volumes/Disk",
			ls:         "MyApp-arm64.pkg\nMyApp-x86_64.pkg\n",
			appName:    "MyApp",
			wantErr:    "multiple .pkg installers found in DMG",
		},
		{
			name:       "uninstaller excluded so install pkg is selected",
			mountPoint: "/Volumes/Tool",
			ls:         "Install.pkg\nTool Uninstaller.pkg\n",
			appName:    "Tool",
			wantPkg:    "Install.pkg",
		},
		{
			name:       "uninstaller excluded leaving multiple installers returns error",
			mountPoint: "/Volumes/Tool",
			ls:         "Install.pkg\nHelper.pkg\nTool Uninstaller.pkg\n",
			appName:    "Tool",
			wantErr:    "multiple .pkg installers found in DMG",
		},
		{
			name:       "uninstaller as only pkg is rejected",
			mountPoint: "/Volumes/Tool",
			ls:         "Tool Uninstaller.pkg\n",
			appName:    "Tool",
			wantErr:    "no .app bundle or .pkg installer found in DMG",
		},
		{
			name:       "remove and removal pkgs as only pkgs are rejected",
			mountPoint: "/Volumes/Tool",
			ls:         "Remove Tool.pkg\nTool Removal.pkg\n",
			appName:    "Tool",
			wantErr:    "no .app bundle or .pkg installer found in DMG",
		},
		{
			name:       "explicit hint still wins over uninstaller filter",
			mountPoint: "/Volumes/Tool",
			ls:         "Install.pkg\nTool Uninstaller.pkg\n",
			appName:    "Tool",
			pkgHint:    "Tool Uninstaller.pkg",
			wantPkg:    "Tool Uninstaller.pkg",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dmgPath := filepath.Join(t.TempDir(), "test.dmg")
			if err := os.WriteFile(dmgPath, []byte("dmg"), 0o600); err != nil {
				t.Fatal(err)
			}
			var gotCopiedSrc string
			detached := false
			installed := false

			runner := bundleVersionRunner(func(_ context.Context, name string, args ...string) ([]byte, error) {
				switch name {
				case "hdiutil":
					if args[0] == "attach" {
						return []byte("<string>" + tt.mountPoint + "</string>\n"), nil
					}
					if args[0] == "detach" {
						detached = true
						return nil, nil
					}
				case "ls":
					return []byte(tt.ls), nil
				case "cp":
					gotCopiedSrc = args[2]
					return nil, nil
				case "/usr/bin/osascript":
					installed = true
					return []byte("installed\n"), nil
				}
				return nil, nil
			})

			inst := New(runner, nil)
			inst.AllowAuthorizationPrompt = true
			inst.verifier = allowVerifier{}

			err := inst.installDMG(t.Context(), dmgPath, "/nonexistent/Applications/Test.app", tt.appName, tt.pkgHint, nil)
			if !detached {
				t.Fatal("expected DMG to be detached")
			}
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("error = %v, want substring %q", err, tt.wantErr)
				}
				if gotCopiedSrc != "" || installed {
					t.Fatalf("ambiguous DMG must not copy (%q) or install (%v)", gotCopiedSrc, installed)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			wantSrc := filepath.Join(tt.mountPoint, tt.wantPkg)
			if gotCopiedSrc != wantSrc {
				t.Errorf("copied src = %q, want %q", gotCopiedSrc, wantSrc)
			}
			if !installed {
				t.Error("expected package installer to run")
			}
		})
	}
}

func TestInstallDMG_AppStillPreferredOverPkg(t *testing.T) {
	root := t.TempDir()
	realMount := filepath.Join(root, "mount")
	mountPoint := "/Volumes/DualApp"
	srcApp := filepath.Join(realMount, "Test.app")
	if err := os.MkdirAll(filepath.Join(srcApp, "Contents", "Resources"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcApp, "Contents", "Resources", "version.txt"), []byte("2.0"), 0o600); err != nil {
		t.Fatal(err)
	}
	signTestApp(t, srcApp)
	if err := os.WriteFile(filepath.Join(realMount, "Extra.pkg"), []byte("pkg"), 0o600); err != nil {
		t.Fatal(err)
	}
	dstApp := filepath.Join(root, "Applications", "Test.app")
	if err := os.MkdirAll(filepath.Join(dstApp, "Contents", "Resources"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dstApp, "Contents", "Resources", "version.txt"), []byte("1.0"), 0o600); err != nil {
		t.Fatal(err)
	}
	dmgPath := filepath.Join(root, "test.dmg")
	if err := os.WriteFile(dmgPath, []byte("dmg"), 0o600); err != nil {
		t.Fatal(err)
	}

	realRunner := &checker.RealCmdRunner{}
	detached := false
	beforeCalled := false
	runner := bundleVersionRunner(func(ctx context.Context, name string, args ...string) ([]byte, error) {
		switch name {
		case "hdiutil":
			if args[0] == "attach" {
				return []byte(mountPoint + "\n"), nil
			}
			if args[0] == "detach" {
				detached = true
				return nil, nil
			}
		case "/usr/bin/osascript", "/usr/bin/sudo":
			t.Fatalf("unexpected pkg install command %s when .app is present", name)
		}
		return realRunner.Run(ctx, name, rewriteMountArgs(args, mountPoint, realMount)...)
	})

	inst := New(runner, nil)
	inst.AllowAuthorizationPrompt = true
	inst.verifier = allowVerifier{}
	if err := inst.installDMG(t.Context(), dmgPath, dstApp, "Test", "Extra.pkg", func() { beforeCalled = true }); err != nil {
		t.Fatalf("installDMG() error: %v", err)
	}
	if !detached || !beforeCalled {
		t.Fatalf("detached=%v beforeCalled=%v, want both true", detached, beforeCalled)
	}
	got, err := os.ReadFile(filepath.Join(dstApp, "Contents", "Resources", "version.txt"))
	if err != nil || string(got) != "2.0" {
		t.Fatalf("installed version = %q (%v), want 2.0", got, err)
	}
}

func TestInstallDMG_PkgCopyAndInstallFailureCleanup(t *testing.T) {
	t.Run("copy failure detaches and cleans temp dir", func(t *testing.T) {
		dmgPath := filepath.Join(t.TempDir(), "test.dmg")
		if err := os.WriteFile(dmgPath, []byte("dmg"), 0o600); err != nil {
			t.Fatal(err)
		}
		mountPoint := "/Volumes/FailCopy"
		var stagedDir string
		detachCount := 0
		verifyCalled := false

		runner := bundleVersionRunner(func(_ context.Context, name string, args ...string) ([]byte, error) {
			switch name {
			case "hdiutil":
				if args[0] == "attach" {
					return []byte(mountPoint + "\n"), nil
				}
				detachCount++
				return nil, nil
			case "ls":
				return []byte("App.pkg\n"), nil
			case "cp":
				stagedDir = filepath.Dir(args[3])
				return nil, fmt.Errorf("disk full")
			default:
				t.Fatalf("unexpected command after copy failure: %s %q", name, args)
				return nil, nil
			}
		})

		inst := New(runner, nil)
		inst.AllowAuthorizationPrompt = true
		inst.verifier = pkgVerifierFunc(func(context.Context, string, string) error {
			verifyCalled = true
			return nil
		})
		err := inst.installDMG(t.Context(), dmgPath, "/nonexistent/Applications/App.app", "App", "", nil)
		if err == nil || !strings.Contains(err.Error(), "failed to copy DMG package") {
			t.Fatalf("error = %v, want copy failure", err)
		}
		if MayRequireRollback(err) || verifyCalled || detachCount != 1 {
			t.Fatalf("rollback=%v verifyCalled=%v detachCount=%d", MayRequireRollback(err), verifyCalled, detachCount)
		}
		if stagedDir == "" {
			t.Fatal("expected cp to receive staged path")
		}
		if _, statErr := os.Stat(stagedDir); !os.IsNotExist(statErr) {
			t.Fatalf("temp dir %q left behind after copy failure", stagedDir)
		}
	})

	t.Run("verification failure detaches once and cleans temp dir", func(t *testing.T) {
		dmgPath := filepath.Join(t.TempDir(), "test.dmg")
		if err := os.WriteFile(dmgPath, []byte("dmg"), 0o600); err != nil {
			t.Fatal(err)
		}
		mountPoint := "/Volumes/BadSig"
		var stagedDir string
		detachCount := 0

		runner := bundleVersionRunner(func(_ context.Context, name string, args ...string) ([]byte, error) {
			switch name {
			case "hdiutil":
				if args[0] == "attach" {
					return []byte(mountPoint + "\n"), nil
				}
				detachCount++
				return nil, nil
			case "ls":
				return []byte("App.pkg\n"), nil
			case "cp":
				stagedDir = filepath.Dir(args[3])
				return nil, nil
			default:
				t.Fatalf("unexpected command after verification failure: %s %q", name, args)
				return nil, nil
			}
		})

		inst := New(runner, nil)
		inst.AllowAuthorizationPrompt = true
		inst.verifier = rejectVerifier{}
		err := inst.installDMG(t.Context(), dmgPath, "/nonexistent/Applications/App.app", "App", "", nil)
		if err == nil || !strings.Contains(err.Error(), "security verification") {
			t.Fatalf("error = %v, want security verification failure", err)
		}
		if MayRequireRollback(err) || detachCount != 1 {
			t.Fatalf("rollback=%v detachCount=%d", MayRequireRollback(err), detachCount)
		}
		if _, statErr := os.Stat(stagedDir); !os.IsNotExist(statErr) {
			t.Fatalf("temp dir %q left behind after verification failure", stagedDir)
		}
	})

	t.Run("installer failure detaches once and cleans temp dir", func(t *testing.T) {
		dmgPath := filepath.Join(t.TempDir(), "test.dmg")
		if err := os.WriteFile(dmgPath, []byte("dmg"), 0o600); err != nil {
			t.Fatal(err)
		}
		mountPoint := "/Volumes/FailInstall"
		var stagedDir string
		detachCount := 0

		runner := bundleVersionRunner(func(_ context.Context, name string, args ...string) ([]byte, error) {
			switch name {
			case "hdiutil":
				if args[0] == "attach" {
					return []byte(mountPoint + "\n"), nil
				}
				detachCount++
				return nil, nil
			case "ls":
				return []byte("App.pkg\n"), nil
			case "cp":
				stagedDir = filepath.Dir(args[3])
				return nil, nil
			case "/usr/bin/osascript":
				return []byte("1: installer script failed\n"), nil
			}
			return nil, nil
		})

		inst := New(runner, nil)
		inst.AllowAuthorizationPrompt = true
		inst.verifier = allowVerifier{}
		err := inst.installDMG(t.Context(), dmgPath, "/nonexistent/Applications/App.app", "App", "", nil)
		if err == nil || !strings.Contains(err.Error(), "installer script failed") {
			t.Fatalf("error = %v, want installer failure", err)
		}
		if !MayRequireRollback(err) || detachCount != 1 {
			t.Fatalf("rollback=%v detachCount=%d", MayRequireRollback(err), detachCount)
		}
		if _, statErr := os.Stat(stagedDir); !os.IsNotExist(statErr) {
			t.Fatalf("temp dir %q left behind after install failure", stagedDir)
		}
	})
}

func TestInstallDMG_RealFilesRejectsSymlinkAndCleansTempDir(t *testing.T) {
	t.Run("real file with spaces is copied and cleaned up", func(t *testing.T) {
		root := t.TempDir()
		realMount := filepath.Join(root, "Datadog Agent 7.86.1")
		mountPoint := "/Volumes/Datadog Agent 7.86.1"
		if err := os.MkdirAll(realMount, 0o755); err != nil {
			t.Fatal(err)
		}
		pkgName := "Datadog Agent Installer-7.86.1.pkg"
		realPkg := filepath.Join(realMount, pkgName)
		if err := os.WriteFile(realPkg, []byte("pkg-bytes"), 0o600); err != nil {
			t.Fatal(err)
		}
		realRunner := &checker.RealCmdRunner{}
		if _, err := realRunner.Run(t.Context(), "/usr/bin/xattr", "-w", "com.apple.quarantine", "0083;12345678;Updater;", realPkg); err != nil {
			t.Fatalf("xattr write failed: %v", err)
		}
		dmgPath := filepath.Join(root, "datadog.dmg")
		if err := os.WriteFile(dmgPath, []byte("dmg"), 0o600); err != nil {
			t.Fatal(err)
		}

		var stagedPath string
		detached := false
		runner := bundleVersionRunner(func(ctx context.Context, name string, args ...string) ([]byte, error) {
			switch name {
			case "hdiutil":
				if args[0] == "attach" {
					return []byte("<string>" + mountPoint + "</string>\n"), nil
				}
				detached = true
				return nil, nil
			case "/usr/bin/osascript":
				stagedPath = args[2]
				got, err := os.ReadFile(stagedPath)
				if err != nil || string(got) != "pkg-bytes" {
					t.Fatalf("staged pkg missing or wrong content: %q (%v)", got, err)
				}
				return []byte("installed\n"), nil
			}
			return realRunner.Run(ctx, name, rewriteMountArgs(args, mountPoint, realMount)...)
		})

		inst := New(runner, nil)
		inst.AllowAuthorizationPrompt = true
		inst.verifier = pkgVerifierFunc(func(ctx context.Context, _, pkgPath string) error {
			if !detached {
				t.Fatal("DMG must be detached before VerifyInstallerPackage runs")
			}
			got, err := os.ReadFile(pkgPath)
			if err != nil || string(got) != "pkg-bytes" {
				t.Fatalf("staged pkg unreadable during verification: %q (%v)", got, err)
			}
			attrs, err := realRunner.Run(ctx, "/usr/bin/xattr", pkgPath)
			if err != nil || !strings.Contains(string(attrs), "com.apple.quarantine") {
				t.Fatalf("staged pkg did not preserve quarantine xattr: %q (%v)", attrs, err)
			}
			return nil
		})
		if err := inst.installDMG(t.Context(), dmgPath, "/nonexistent/Applications/Datadog Agent.app", "Datadog Agent", pkgName, nil); err != nil {
			t.Fatalf("installDMG() error: %v", err)
		}
		if stagedPath == "" {
			t.Fatal("expected staged pkg path")
		}
		if _, err := os.Stat(filepath.Dir(stagedPath)); !os.IsNotExist(err) {
			t.Fatalf("staged temp dir %q not cleaned up", filepath.Dir(stagedPath))
		}
	})

	t.Run("symlink pkg in real volume is rejected before copy", func(t *testing.T) {
		root := t.TempDir()
		mountPoint := filepath.Join(root, "Symlink Volume")
		if err := os.MkdirAll(mountPoint, 0o755); err != nil {
			t.Fatal(err)
		}
		outside := filepath.Join(root, "outside.pkg")
		if err := os.WriteFile(outside, []byte("outside"), 0o600); err != nil {
			t.Fatal(err)
		}
		linkPkg := filepath.Join(mountPoint, "Evil.pkg")
		if err := os.Symlink(outside, linkPkg); err != nil {
			t.Fatal(err)
		}
		danglingPkg := filepath.Join(mountPoint, "Dangling.pkg")
		if err := os.Symlink(filepath.Join(root, "missing.pkg"), danglingPkg); err != nil {
			t.Fatal(err)
		}

		runner := bundleVersionRunner(func(_ context.Context, name string, args ...string) ([]byte, error) {
			t.Fatalf("symlink pkg must not invoke %s %q", name, args)
			return nil, nil
		})
		inst := New(runner, nil)
		for _, src := range []string{linkPkg, danglingPkg} {
			if _, err := inst.stageDMGPackage(t.Context(), mountPoint, src, t.TempDir()); err == nil || !strings.Contains(err.Error(), "symbolic link") {
				t.Fatalf("stageDMGPackage(%q) = %v, want symbolic link rejection", src, err)
			}
		}

		bundlePkg := filepath.Join(mountPoint, "Bundle.pkg")
		if err := os.MkdirAll(filepath.Join(bundlePkg, "Contents"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(bundlePkg, "Contents", "payload")); err != nil {
			t.Fatal(err)
		}
		if _, err := inst.stageDMGPackage(t.Context(), mountPoint, bundlePkg, t.TempDir()); err == nil || !strings.Contains(err.Error(), "symbolic links") {
			t.Fatalf("stageDMGPackage(bundle with nested symlink) = %v, want symbolic link rejection", err)
		}
	})

	t.Run("post-copy symlink staged pkg is rejected", func(t *testing.T) {
		root := t.TempDir()
		mountPoint := "/Volumes/SwapTest"
		outside := filepath.Join(root, "outside.pkg")
		if err := os.WriteFile(outside, []byte("outside"), 0o600); err != nil {
			t.Fatal(err)
		}
		dmgPath := filepath.Join(root, "swap.dmg")
		if err := os.WriteFile(dmgPath, []byte("dmg"), 0o600); err != nil {
			t.Fatal(err)
		}
		detached := false
		var stagedDir string
		runner := bundleVersionRunner(func(_ context.Context, name string, args ...string) ([]byte, error) {
			switch name {
			case "hdiutil":
				if args[0] == "attach" {
					return []byte(mountPoint + "\n"), nil
				}
				detached = true
				return nil, nil
			case "ls":
				return []byte("Evil.pkg\n"), nil
			case "cp":
				stagedDir = filepath.Dir(args[3])
				return nil, os.Symlink(outside, args[3])
			default:
				t.Fatalf("staged symlink must not reach %s %q", name, args)
				return nil, nil
			}
		})
		inst := New(runner, nil)
		inst.AllowAuthorizationPrompt = true
		inst.verifier = allowVerifier{}
		err := inst.installDMG(t.Context(), dmgPath, "/nonexistent/Applications/Evil.app", "Evil", "Evil.pkg", nil)
		if err == nil || !strings.Contains(err.Error(), "symbolic link") {
			t.Fatalf("error = %v, want symbolic link rejection", err)
		}
		if !detached {
			t.Fatal("expected DMG to be detached")
		}
		if _, statErr := os.Stat(stagedDir); !os.IsNotExist(statErr) {
			t.Fatalf("staged temp dir %q left behind", stagedDir)
		}
	})
}

func TestInstallDMG_DetachRetryAndForceFallback(t *testing.T) {
	origDelay := dmgDetachRetryDelay
	dmgDetachRetryDelay = 0
	t.Cleanup(func() { dmgDetachRetryDelay = origDelay })

	t.Run("busy detach succeeds on retry without force", func(t *testing.T) {
		dmgPath := filepath.Join(t.TempDir(), "test.dmg")
		if err := os.WriteFile(dmgPath, []byte("dmg"), 0o600); err != nil {
			t.Fatal(err)
		}
		mountPoint := "/Volumes/RetryTest"
		var detachCalls [][]string
		runner := bundleVersionRunner(func(_ context.Context, name string, args ...string) ([]byte, error) {
			switch name {
			case "hdiutil":
				if args[0] == "attach" {
					return []byte(mountPoint + "\n"), nil
				}
				detachCalls = append(detachCalls, append([]string(nil), args...))
				if len(detachCalls) == 1 {
					return nil, fmt.Errorf("hdiutil: detach failed - Resource busy")
				}
				return nil, nil
			case "ls":
				return []byte("App.pkg\n"), nil
			case "cp":
				return nil, nil
			case "/usr/bin/osascript":
				return []byte("installed\n"), nil
			}
			return nil, nil
		})
		inst := New(runner, nil)
		inst.AllowAuthorizationPrompt = true
		inst.verifier = allowVerifier{}
		if err := inst.installDMG(t.Context(), dmgPath, "/nonexistent/Applications/App.app", "App", "", nil); err != nil {
			t.Fatalf("installDMG() error: %v", err)
		}
		if len(detachCalls) != 2 {
			t.Fatalf("detach calls = %d (%v), want 2", len(detachCalls), detachCalls)
		}
		if slices.Contains(detachCalls[1], "-force") {
			t.Fatalf("unexpected -force on successful retry: %v", detachCalls[1])
		}
	})

	t.Run("persistent busy detach falls back to force", func(t *testing.T) {
		dmgPath := filepath.Join(t.TempDir(), "test.dmg")
		if err := os.WriteFile(dmgPath, []byte("dmg"), 0o600); err != nil {
			t.Fatal(err)
		}
		mountPoint := "/Volumes/ForceTest"
		var detachCalls [][]string
		runner := bundleVersionRunner(func(_ context.Context, name string, args ...string) ([]byte, error) {
			switch name {
			case "hdiutil":
				if args[0] == "attach" {
					return []byte(mountPoint + "\n"), nil
				}
				detachCalls = append(detachCalls, append([]string(nil), args...))
				if !slices.Contains(args, "-force") {
					return nil, fmt.Errorf("hdiutil: detach failed - Resource busy")
				}
				return nil, nil
			case "ls":
				return []byte("App.pkg\n"), nil
			case "cp":
				return nil, nil
			case "/usr/bin/osascript":
				return []byte("installed\n"), nil
			}
			return nil, nil
		})
		inst := New(runner, nil)
		inst.AllowAuthorizationPrompt = true
		inst.verifier = allowVerifier{}
		if err := inst.installDMG(t.Context(), dmgPath, "/nonexistent/Applications/App.app", "App", "", nil); err != nil {
			t.Fatalf("installDMG() error: %v", err)
		}
		if len(detachCalls) != 4 || !slices.Equal(detachCalls[3], []string{"detach", mountPoint, "-force", "-quiet"}) {
			t.Fatalf("detach calls = %v, want 3 quiet retries then -force", detachCalls)
		}
	})
}

func TestBeforeInstallDefersAfterVerification(t *testing.T) {
	for _, pkg := range []bool{false, true} {
		t.Run(fmt.Sprintf("package=%t", pkg), func(t *testing.T) {
			dir := t.TempDir()
			dst := filepath.Join(dir, "Target.app")
			if err := os.Mkdir(dst, 0o755); err != nil {
				t.Fatal(err)
			}
			original, err := os.Stat(dst)
			if err != nil {
				t.Fatal(err)
			}
			verified := false
			verify := func(context.Context, string, string) error {
				verified = true
				return nil
			}
			deferred := errors.New("deferred")
			inst := New(&checker.MockCmdRunner{}, nil)
			inst.BeforeInstall = func() error {
				if !verified {
					t.Fatal("final guard ran before verification")
				}
				return deferred
			}
			if pkg {
				inst.verifier = pkgVerifierFunc(verify)
				err = inst.installPKG(t.Context(), "fixture.pkg", dst)
			} else {
				inst.verifier = appVerifierFunc(verify)
				inst.runner = &checker.RealCmdRunner{}
				src := filepath.Join(t.TempDir(), "Target.app")
				if err := os.Mkdir(src, 0o755); err != nil {
					t.Fatal(err)
				}
				signTestApp(t, src)
				err = inst.replaceApp(t.Context(), src, dst, func() { t.Fatal("asked a running app to quit") })
			}
			if !errors.Is(err, deferred) || MayRequireRollback(err) {
				t.Fatalf("unexpected install result: %v", err)
			}
			after, err := os.Stat(dst)
			if err != nil || !os.SameFile(original, after) {
				t.Fatal("replaced the installed bundle")
			}
			if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
				t.Fatalf("unexpected staging leftovers: %v %v", entries, err)
			}
		})
	}
}
