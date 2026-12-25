package installer

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFaultRollbackLeavesOtherInstallAlone(t *testing.T) {
	t.Parallel()
	for _, start := range []string{"new", "missing"} {
		for _, step := range []string{"recorded", "staging", "copied", "ready", "swap"} {
			t.Run(start+" "+step, func(t *testing.T) {
				t.Parallel()
				s := newSandbox(t, "restore", "new")
				if start == "missing" {
					if err := os.RemoveAll(s.plan.App); err != nil {
						t.Fatal(err)
					}
				}
				s.plan.Action[step] = "install another version"
				if r := runFault(t, s.plan); !strings.Contains(r.Err, "changed during the update") || r.Restored || r.Rollback {
					t.Errorf("got %+v, want a refused rollback", r)
				}
				s.wantApp("after the rollback", "macos")
				if r := s.nextStart(); r.Recovered != 0 {
					t.Errorf("recovery = %+v", r)
				}
				s.wantApp("after the next start", "macos")
				s.wantClean()
			})
		}
	}
	for _, step := range []string{"copied", "ready"} {
		t.Run("deleted "+step, func(t *testing.T) {
			t.Parallel()
			s := newSandbox(t, "restore", "new")
			s.plan.Action[step] = "delete app"
			if r := runFault(t, s.plan); r.Err == "" {
				t.Error("rollback reported success over a deleted app")
			}
			s.wantApp("after the rollback", "missing")
			s.wantClean()
		})
	}
}

func TestFaultToolOutlivesUpdaterWithoutCopy(t *testing.T) {
	t.Parallel()
	const (
		hold    = `while [ ! -e "$3/go" ]; do sleep 0.05; done; `
		done    = `; touch "$3/finished"`
		restore = `mv "$3/Aside.app" "$1"`
	)
	caskroom := func(s *sandbox) string {
		return filepath.Join(s.plan.Root, "Caskroom", "fixture", "1.0", "Fixture.app")
	}
	link := func(s *sandbox) { s.linkApp(caskroom(s)) }
	remove := func(s *sandbox) {
		if err := os.RemoveAll(s.plan.App); err != nil {
			s.t.Fatal(err)
		}
	}
	for name, tt := range map[string]struct {
		prepare func(s *sandbox)
		brew    string
		killed  bool
		linked  bool
	}{
		"missing app":                 {remove, `kill -9 $PPID; ` + hold + `cp -R "$2" "$1"` + done, true, false},
		"cask link":                   {link, `mv "$1" "$3/Aside.app"; kill -9 $PPID; ` + hold + restore + done, true, true},
		"other link":                  {func(s *sandbox) { s.linkApp(filepath.Join(s.plan.Root, "Real", "Fixture.app")) }, `mv "$1" "$3/Aside.app"; kill -9 $PPID; ` + hold + restore + done, true, false},
		"cask link, old version gone": {link, `mv "$1" "$3/Aside.app"; mv "$3/Caskroom/fixture/1.0" "$3/Caskroom/fixture/2.0"; kill -9 $PPID; ` + hold + `ln -s "$3/Caskroom/fixture/2.0/Fixture.app" "$1"` + done, true, true},
		"brew fails, its child works": {link, `mv "$1" "$3/Aside.app"; (` + hold + restore + done + `) >/dev/null 2>&1 & exit 1`, false, true},
		"system installer":            {remove, `"$3/installer" wait >/dev/null 2>&1 3>&- & echo $! > "$3/installer.pid"; (` + hold + `kill -9 $(cat "$3/installer.pid"); cp -R "$2" "$1"` + done + `) >/dev/null 2>&1 3>&- & kill -9 $PPID`, true, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newSandbox(t, "tool", "new")
			tt.prepare(s)
			if out, err := exec.Command("/bin/cp", filepath.Join(s.plan.New, "Contents", "MacOS", "Fixture"), filepath.Join(s.plan.Root, "installer")).CombinedOutput(); err != nil {
				t.Fatalf("cp: %s: %v", out, err)
			}
			s.plan.Attend, s.plan.Brew = true, tt.brew
			if r, killed := startFault(t, s.plan)(); killed != tt.killed || !killed && !strings.Contains(r.Err, "still running") {
				t.Errorf("first update: killed = %v, got %+v", killed, r)
			}
			ran := filepath.Join(s.plan.Root, "ran")
			second := s.plan
			second.Brew = `touch "$3/ran"`
			apps := []string{s.plan.App}
			if tt.linked {
				apps = append(apps, caskroom(s))
			}
			for _, app := range apps {
				for _, mode := range []string{"tool", "direct", "restore"} {
					second.App, second.Mode = app, mode
					if r := runFault(t, second); !r.Busy || exists(ran) {
						t.Errorf("second %s update of %s: got %+v, want busy", mode, app, r)
					}
				}
			}
			if r := s.nextStart(); !r.Busy || r.Recovered != 0 {
				t.Errorf("recovery while the installer runs = %+v, want busy", r)
			}
			s.write("go", "")
			waitFor(t, filepath.Join(s.plan.Root, "finished"))
			time.Sleep(200 * time.Millisecond)
			if r := s.nextStart(); r.Busy || r.Recovered != 0 {
				t.Errorf("recovery after the installer = %+v", r)
			}
			if !runnableBundle(s.plan.App) {
				t.Error("the app is not usable after the installer")
			}
			s.wantClean()
			second.App, second.Mode = s.plan.App, "tool"
			if r := runFault(t, second); r.Err != "" || !exists(ran) {
				t.Errorf("update after the installer: got %+v, want it to run", r)
			}
			s.wantClean()
		})
	}
}

func TestFaultManualUpdateKeepsEarlierCopy(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("requires an unprivileged account")
	}
	s := newSandbox(t, "tool", "new")
	s.plan.Attend, s.plan.Kill, s.plan.Brew = true, "tool done", brewFailsMissing
	runFault(t, s.plan)
	apps := filepath.Dir(s.plan.App)
	if err := os.Chmod(apps, 0); err != nil {
		t.Fatal(err)
	}
	s.plan.Kill, s.plan.Brew = "", `touch "$3/ran"`
	r := runFault(t, s.plan)
	if err := os.Chmod(apps, 0o755); err != nil {
		t.Fatal(err)
	}
	if r.Err == "" || exists(filepath.Join(s.plan.Root, "ran")) {
		t.Errorf("got %+v, want a refused update while the earlier one is unsettled", r)
	}
	if r := s.nextStart(); !r.Restored {
		t.Errorf("recovery = %+v, want the saved copy back", r)
	}
	s.wantApp("after the next start", "old")
	s.wantClean()
}
