package installer

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func (s *sandbox) linkApp(real string) {
	s.t.Helper()
	if err := errors.Join(os.MkdirAll(filepath.Dir(real), 0o755), os.Rename(s.plan.App, real), os.Symlink(real, s.plan.App)); err != nil {
		s.t.Fatal(err)
	}
}

func TestFaultRollbackOfLinkedApp(t *testing.T) {
	t.Parallel()
	for _, kill := range []string{"", "swap", "swapped", "verified"} {
		t.Run(kill, func(t *testing.T) {
			t.Parallel()
			s := newSandbox(t, "back up", "new")
			link, real := s.plan.App, filepath.Join(s.plan.Root, "Real", "Fixture.app")
			s.linkApp(real)
			if r := runFault(t, s.plan); r.Err != "" {
				t.Fatalf("backup failed: %s", r.Err)
			}
			if err := os.RemoveAll(real); err != nil {
				t.Fatal(err)
			}
			s.place("new", real)
			s.plan.Mode, s.plan.Kill = "roll back", kill
			if r := runFault(t, s.plan); r.Err != "" {
				t.Errorf("rollback failed: %s", r.Err)
			}
			if r := s.nextStart(); r.Recovered != 0 {
				t.Errorf("recovery = %+v", r)
			}
			if target, err := os.Readlink(link); err != nil || target != real {
				t.Errorf("the link now points to %q: %v", target, err)
			}
			s.wantClean()
			want := "old"
			if kill == "swap" {
				want = "new"
			}
			s.plan.App = real
			s.wantApp("after the rollback", want)
			if stages := mustGlob(t, filepath.Join(filepath.Dir(real), stagePrefix+"*")); len(stages) != 0 {
				t.Errorf("leftovers: %v", stages)
			}
		})
	}
}

func TestFaultRollbackRefusesLinkedBackup(t *testing.T) {
	t.Parallel()
	for _, missing := range []bool{false, true} {
		s := newSandbox(t, "restore", "new")
		target, want := s.plan.App, "new"
		if missing {
			target, want = s.plan.Copy, "missing"
			if err := os.RemoveAll(s.plan.App); err != nil {
				t.Fatal(err)
			}
		}
		s.plan.Copy = filepath.Join(s.plan.Root, "backup.app")
		if err := os.Symlink(target, s.plan.Copy); err != nil {
			t.Fatal(err)
		}
		if r := runFault(t, s.plan); !strings.Contains(r.Err, "not an app folder") {
			t.Errorf("got %+v, want a refused backup", r)
		}
		s.wantApp("after the refused rollback", want)
		s.wantClean()
	}
}

func TestFaultRollbackRefusesUnexecutableBackup(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, "restore", "new")
	s.plan.Copy = filepath.Join(s.fix.dir, "locked", "Fixture.app")
	if r := runFault(t, s.plan); !strings.Contains(r.Err, "incomplete") {
		t.Errorf("got %+v, want a refused backup", r)
	}
	s.wantApp("after the refused rollback", "new")
	s.wantClean()
}

func TestFaultUndoLeavesOtherInstallAlone(t *testing.T) {
	t.Parallel()
	const other, inPlace = "install another version", "update in place"
	for name, tt := range map[string]struct {
		actions map[string]string
		want    string
	}{
		"replaced after the swap":             {map[string]string{"swapped": other}, "macos"},
		"replaced after a failed check":       {map[string]string{"swapped": "corrupt app", "undo": other}, "macos"},
		"replaced while the old version runs": {map[string]string{"swap": "open app", "swapped": other}, "macos"},
		"updated while the old version runs":  {map[string]string{"swap": "open app", "swapped": inPlace}, "macos"},
		"replaced before the undo":            {map[string]string{"swap": "open app", "undo": other}, "macos"},
		"updated after a failed check":        {map[string]string{"swapped": "corrupt app", "undo": inPlace}, "macos"},
		"updated before the undo":             {map[string]string{"swap": "open app", "undo": inPlace}, "macos"},
		"deleted after the swap":              {map[string]string{"swapped": "delete app"}, "missing"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newSandbox(t, "direct", "new")
			s.plan.Action = tt.actions
			if r := runFault(t, s.plan); !strings.Contains(r.Err, "changed during the update") || r.Restored || r.Rollback {
				t.Errorf("got %+v, want a failure that asks for no rollback", r)
			}
			s.wantApp("after the update", tt.want)
			s.stopApps()
			if r := s.nextStart(); r.Recovered != 0 {
				t.Errorf("recovery = %+v", r)
			}
			s.wantApp("after the next start", tt.want)
			s.wantClean()
		})
	}
}

func TestFaultPutBackLeavesOtherInstallAlone(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct{ brew, action string }{
		"broken":           {brewFailsHalf, "install another version"},
		"missing":          {brewFailsMissing, "install another version"},
		"updated in place": {brewFailsHalf, "update in place"},
	} {
		for _, crashed := range []bool{false, true} {
			s := newSandbox(t, "tool", "new")
			s.plan.Brew = tt.brew
			if crashed {
				s.plan.Kill = "tool done"
				runFault(t, s.plan)
				s.plan.Mode, s.plan.Kill = "recover", ""
			}
			s.plan.Action["put back"] = tt.action
			if r := runFault(t, s.plan); !r.Busy || r.Restored {
				t.Errorf("%s, crashed=%v: got %+v, want busy", name, crashed, r)
			}
			s.wantApp(name, "macos")
			if r := s.nextStart(); r.Recovered != 0 {
				t.Errorf("%s, crashed=%v: recovery = %+v", name, crashed, r)
			}
			s.wantApp(name+" after the next start", "macos")
			s.wantClean()
		}
	}
}

func TestFaultTwoManualUpdatersWithoutCopy(t *testing.T) {
	t.Parallel()
	const hold = `; touch "$3/paused"; while [ ! -e "$3/go" ]; do sleep 0.05; done; `
	for name, tt := range map[string]struct {
		prepare func(s *sandbox)
		brew    string
	}{
		"moved aside by the first": {func(*sandbox) {}, `mv "$1" "$3/Moved.app"` + hold + `mv "$3/Moved.app" "$1"`},
		"missing from the start": {func(s *sandbox) {
			if err := os.RemoveAll(s.plan.App); err != nil {
				s.t.Fatal(err)
			}
		}, `true` + hold + `cp -R "$2" "$1"`},
		"link removed by the first": {func(s *sandbox) {
			s.linkApp(filepath.Join(s.plan.Root, "Real", "Fixture.app"))
		}, `rm "$1"` + hold + `ln -s "$3/Real/Fixture.app" "$1"`},
		"cask link removed by the first": {func(s *sandbox) {
			s.linkApp(filepath.Join(s.plan.Root, "Caskroom", "fixture", "1.0", "Fixture.app"))
		}, `rm "$1"` + hold + `ln -s "$3/Caskroom/fixture/1.0/Fixture.app" "$1"`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newSandbox(t, "tool", "new")
			tt.prepare(s)
			s.plan.Attend, s.plan.Brew = true, tt.brew
			finish := startFault(t, s.plan)
			waitFor(t, filepath.Join(s.plan.Root, "paused"))
			second := s.plan
			second.Brew = `touch "$3/ran"`
			for _, mode := range []string{"tool", "direct"} {
				second.Mode = mode
				if r := runFault(t, second); !r.Busy || exists(filepath.Join(s.plan.Root, "ran")) {
					t.Errorf("second %s update: got %+v, want busy", mode, r)
				}
			}
			if r := s.nextStart(); !r.Busy || r.Recovered != 0 {
				t.Errorf("recovery during the update = %+v, want busy", r)
			}
			s.write("go", "")
			if r, _ := finish(); r.Err != "" {
				t.Errorf("first update failed: %s", r.Err)
			}
			if !runnableBundle(s.plan.App) {
				t.Error("the app is not usable after the first update")
			}
			s.wantClean()
		})
	}
}

func TestFaultManualUpdateNeedsLock(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, "tool", "new")
	s.write("state", "not a folder")
	s.plan.Attend, s.plan.Brew = true, `touch "$3/ran"`
	if r := runFault(t, s.plan); r.Err == "" || exists(filepath.Join(s.plan.Root, "ran")) {
		t.Errorf("got %+v, want a refused update", r)
	}
	s.wantApp("without a lock", "old")
}
