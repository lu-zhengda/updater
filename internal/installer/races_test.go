package installer

import (
	"bytes"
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

func TestFaultToolOutlivesCommand(t *testing.T) {
	t.Parallel()
	const (
		hold    = `while [ ! -e "$3/go" ]; do [ -d "$3" ] || exit; sleep 0.05; done; `
		done    = `; touch "$3/finished"`
		restore = `mv "$3/Aside.app" "$1"`
		// platform: kill returns before the process is gone, so Updater could still finish its update.
		gone = `; while [ $(ps -o ppid= -p $$) -eq $PPID ]; do sleep 0.05; done`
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
		"brew works, its child too":   {link, `mv "$1" "$3/Aside.app"; (` + hold + restore + done + `) >/dev/null 2>&1 & exit 0`, false, true},
		"missing app, brew works":     {remove, `(` + hold + `cp -R "$2" "$1"` + done + `) >/dev/null 2>&1 & exit 0`, false, false},
		"copied app, brew works":      {func(*sandbox) {}, `rm -rf "$1"; (` + hold + `cp -R "$2" "$1"` + done + `) >/dev/null 2>&1 & exit 0`, false, false},
		"copied app, brew fails":      {func(*sandbox) {}, `rm -rf "$1"; (` + hold + `cp -R "$2" "$1"` + done + `) >/dev/null 2>&1 & exit 1`, false, false},
		"system installer":            {remove, `"$3/installer" wait >/dev/null 2>&1 3>&- & echo $! > "$3/installer.pid"; (` + hold + `kill -9 $(cat "$3/installer.pid"); cp -R "$2" "$1"` + done + `) >/dev/null 2>&1 3>&- & exec 3>&-; kill -9 $PPID` + gone, true, false},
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

func TestFaultInPlaceUpdateStopsSwap(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"restore", "direct"} {
		for _, step := range []string{"copied", "ready", "swap"} {
			t.Run(mode+" "+step, func(t *testing.T) {
				t.Parallel()
				s := newSandbox(t, mode, "new")
				s.plan.Action[step] = "update in place"
				if r := runFault(t, s.plan); !strings.Contains(r.Err, "changed during the update") || r.Restored || r.Rollback {
					t.Errorf("got %+v, want a refused swap", r)
				}
				s.wantApp("after the refused swap", "macos")
				if r := s.nextStart(); r.Recovered != 0 {
					t.Errorf("recovery = %+v", r)
				}
				s.wantApp("after the next start", "macos")
				s.wantClean()
			})
		}
	}
}

func TestObserveSeesRewrittenFile(t *testing.T) {
	app := filepath.Join(t.TempDir(), "Fixture.app")
	name := filepath.Join(app, "Contents", "Info.plist")
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(data []byte) snapshot {
		date := time.Unix(1, 0)
		if err := os.WriteFile(name, data, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(name, date, date); err != nil {
			t.Fatal(err)
		}
		seen, err := observe(app)
		if err != nil || seen.inode == 0 {
			t.Fatalf("observe = %v, %v", seen, err)
		}
		return seen
	}
	before := write([]byte("1.0"))
	if data, err := os.ReadFile(name); err != nil || !bytes.Equal(data, []byte("1.0")) {
		t.Fatalf("read %q, %v", data, err)
	}
	if again, err := observe(app); err != nil || again != before {
		t.Errorf("an untouched app looks changed: %v", err)
	}
	if write([]byte("2.0")) == before {
		t.Error("a file rewritten with the same size and date was not seen")
	}
}

func TestFaultFinishedToolIgnoresOtherSystemInstaller(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, "tool", "new")
	if out, err := exec.Command("/bin/cp", filepath.Join(s.plan.New, "Contents", "MacOS", "Fixture"), filepath.Join(s.plan.Root, "installer")).CombinedOutput(); err != nil {
		t.Fatalf("cp: %s: %v", out, err)
	}
	s.plan.Brew = `"$3/installer" wait >/dev/null 2>&1 3>&- & echo $! > "$3/installer.pid"; ` + brewWorks
	if r := runFault(t, s.plan); r.Err != "" {
		t.Errorf("got %+v, want success while another app is being installed", r)
	}
	s.wantApp("after the update", "new")
	s.wantClean()
}

func TestFaultUnreadableRecordKeepsCopy(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("requires an unprivileged account")
	}
	for _, mode := range []string{"tool", "direct", "restore", "recover"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			s := newSandbox(t, "tool", "new")
			s.plan.Attend, s.plan.Kill, s.plan.Brew = true, "tool done", brewFailsMissing
			runFault(t, s.plan)
			records := mustGlob(t, filepath.Join(s.plan.Root, "state", "installs", "*.json"))
			if len(records) != 1 {
				t.Fatalf("records = %v", records)
			}
			before, err := os.ReadFile(records[0])
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(records[0], 0); err != nil {
				t.Fatal(err)
			}
			second := s.plan
			second.Mode, second.Kill, second.Brew = mode, "", `touch "$3/ran"`
			for range 2 {
				r := runFault(t, second)
				if refused := strings.Contains(r.Err, "cannot be read"); refused == (mode == "recover") || r.Busy != (mode == "recover") {
					t.Errorf("got %+v, want nothing done while the record cannot be read", r)
				}
			}
			if exists(filepath.Join(s.plan.Root, "ran")) {
				t.Error("the installer ran over an unreadable record")
			}
			s.wantApp("while the record cannot be read", "missing")
			if err := os.Chmod(records[0], 0o600); err != nil {
				t.Fatalf("the record is gone: %v", err)
			}
			if after, err := os.ReadFile(records[0]); err != nil || !bytes.Equal(before, after) {
				t.Errorf("the record changed: %v", err)
			}
			if r := s.nextStart(); !r.Restored {
				t.Errorf("recovery = %+v, want the saved copy back", r)
			}
			s.wantApp("after the record can be read", "old")
			s.wantClean()
		})
	}
}
