package installer

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestMain(m *testing.M) {
	if volume := os.Getenv(fillEnv); volume != "" {
		must(fillImage(volume, 0))
		return
	}
	if os.Getenv(faultChildEnv) != "" {
		runFaultChild()
		return
	}
	dir, err := os.MkdirTemp("", "updater-installs-*")
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	tmp, err := testTempDir(filepath.Join(dir, "tmp"))
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	InstallsDir = func() string { return dir }
	code := m.Run()
	if err := requireNoImages(tmp); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "FAIL:", err)
		code = max(code, 1)
	}
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

func testTempDir(dir string) (string, error) {
	if err := os.Mkdir(dir, 0o700); err != nil {
		return "", err
	}
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", err
	}
	return dir, os.Setenv("TMPDIR", dir)
}
