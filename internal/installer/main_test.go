package installer

import (
	"fmt"
	"os"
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
	InstallsDir = func() string { return dir }
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}
