package installer

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func (s *sandbox) digest() string {
	s.t.Helper()
	digest, err := treeDigest(s.plan.App)
	if err != nil {
		s.t.Fatal(err)
	}
	return digest
}

func (s *sandbox) damage(name string) {
	s.t.Helper()
	if err := os.WriteFile(filepath.Join(s.plan.App, "Contents", name), []byte("changed"), 0o600); err != nil {
		s.t.Fatal(err)
	}
}

func TestFaultRecoveryBeforeSwapLeavesAppAlone(t *testing.T) {
	t.Parallel()
	for _, step := range []string{"ready", "swap"} {
		s := newSandbox(t, "direct", "new")
		s.plan.Kill = step
		runFault(t, s.plan)
		s.damage("Resources/data-1")
		mustStart(s.plan.App, filepath.Join(s.plan.Root, "app.pid"))
		before := s.digest()
		if r := s.nextStart(); r.Recovered != 0 || s.digest() != before {
			t.Errorf("killed at %s: recovery replaced a running app it had not swapped: %+v", step, r)
		}
		s.wantClean()
	}
}

func TestFaultRecoveryKeepsNewerApp(t *testing.T) {
	t.Parallel()
	for mode, step := range map[string]string{"tool": "tool done", "direct": "swapped"} {
		s := newSandbox(t, mode, "new")
		s.plan.Kill, s.plan.Brew = step, brewWorks
		runFault(t, s.plan)
		if err := os.RemoveAll(s.plan.App); err != nil {
			t.Fatal(err)
		}
		s.place("macos", s.plan.App)
		s.damage("Resources/data-1")
		before := s.digest()
		if r := s.nextStart(); r.Restored || s.digest() != before {
			t.Errorf("%s: recovery put an old copy over an app installed since: %+v", mode, r)
		}
		s.wantClean()
	}
}

func TestFaultRecoveryWaitsForRunningApp(t *testing.T) {
	t.Parallel()
	for mode, step := range map[string]string{"tool": "tool done", "direct": "swapped"} {
		s := newSandbox(t, mode, "new")
		s.plan.Kill, s.plan.Brew = step, brewWorks
		runFault(t, s.plan)
		mustStart(s.plan.App, filepath.Join(s.plan.Root, "app.pid"))
		s.damage("Info.plist")
		before := s.digest()
		if r := s.nextStart(); r.Recovered != 0 || !r.Busy || s.digest() != before {
			t.Errorf("%s: recovery replaced a running app: %+v", mode, r)
		}
		s.stopApps()
		if r := s.nextStart(); !r.Restored {
			t.Errorf("%s: recovery after the app quit = %+v", mode, r)
		}
		s.wantApp("after the app quit", "old")
		s.wantClean()
	}
}

func TestFaultCaskUninstalledAfterCrash(t *testing.T) {
	t.Parallel()
	for _, answer := range []string{"not installed", "no answer"} {
		s := newSandbox(t, "tool", "new")
		s.plan.Kill, s.plan.Brew = "tool done", brewWorks
		runFault(t, s.plan)
		if err := os.RemoveAll(s.plan.App); err != nil {
			t.Fatal(err)
		}
		if s.cask("", "Fixture.app"); answer == "no answer" {
			s.write("cask.json", "")
		}
		if r := s.nextStart(); r.Restored || !r.Damaged {
			t.Errorf("%s: got %+v, want the missing app reported", answer, r)
		}
		s.wantApp(answer, "missing")
		if answer == "no answer" {
			s.cask("1.0", "Fixture.app")
			if r := s.nextStart(); !r.Restored {
				t.Errorf("after Homebrew answered: got %+v, want restored", r)
			}
		}
		s.wantClean()
	}
}

func TestFaultNoCopyPossible(t *testing.T) {
	t.Parallel()
	for name, prepare := range map[string]func(s *sandbox) error{
		"missing app": func(s *sandbox) error { return os.RemoveAll(s.plan.App) },
		"dangling link": func(s *sandbox) error {
			if err := os.RemoveAll(s.plan.App); err != nil {
				return err
			}
			return os.Symlink(filepath.Join(s.plan.Root, "gone", "Fixture.app"), s.plan.App)
		},
		"link outside the Caskroom": func(s *sandbox) error {
			real := filepath.Join(s.plan.Root, "Fixture.app")
			if err := os.Rename(s.plan.App, real); err != nil {
				return err
			}
			return os.Symlink(real, s.plan.App)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newSandbox(t, "tool", "new")
			if err := prepare(s); err != nil {
				t.Fatal(err)
			}
			s.plan.Brew = `touch "$3/ran"; rm -rf "$1"; mkdir "$1"`
			ran := filepath.Join(s.plan.Root, "ran")
			if r := runFault(t, s.plan); r.Err == "" || exists(ran) {
				t.Errorf("unattended: got %+v, want a refused update", r)
			}
			s.wantClean()
			s.plan.Attend = true
			r := runFault(t, s.plan)
			if !exists(ran) {
				t.Errorf("manual: got %+v, want the update to run", r)
			}
			if name == "link outside the Caskroom" && !r.Damaged {
				t.Errorf("manual: got %+v, want the broken app reported", r)
			}
			s.wantClean()
		})
	}
}

func TestFaultFolderNamedCaskroom(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, "tool", "new")
	folder := filepath.Join(s.plan.Root, "Caskroom", "fixture")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	app := filepath.Join(folder, "Fixture.app")
	if err := os.Rename(s.plan.App, app); err != nil {
		t.Fatal(err)
	}
	s.plan.App, s.plan.Brew = app, brewFailsMissing
	if r := runFault(t, s.plan); !r.Restored {
		t.Errorf("got %+v, want restored", r)
	}
}

func TestFaultUnrelatedChildDoesNotHoldLock(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, "tool", "new")
	s.plan.Action["tool"], s.plan.Brew = "start helper", brewFailsMissing
	if r := runFault(t, s.plan); !r.Restored {
		t.Errorf("got %+v, want restored while an unrelated child runs", r)
	}
	s.wantApp("with an unrelated child", "old")
	s.wantClean()
}

func TestFaultSystemInstallerOutlivesUpdater(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, "tool", "new")
	if out, err := exec.Command("/bin/cp", filepath.Join(s.plan.New, "Contents", "MacOS", "Fixture"), filepath.Join(s.plan.Root, "installer")).CombinedOutput(); err != nil {
		t.Fatalf("cp: %s: %v", out, err)
	}
	s.plan.Kill = "inside"
	s.plan.Brew = `rm -rf "$1"; "$3/installer" wait >/dev/null 2>&1 3>&- & echo $! > "$3/installer.pid"; kill -9 $PPID`
	runFault(t, s.plan)
	if r := s.nextStart(); r.Recovered != 0 || !r.Busy {
		t.Errorf("recovery raced a system installer: %+v", r)
	}
	s.wantApp("while the installer runs", "missing")
	s.stopApps()
	if r := s.nextStart(); !r.Restored {
		t.Errorf("recovery after the installer = %+v", r)
	}
	s.wantApp("after the installer", "old")
	s.wantClean()
}

func TestFaultRollbackWithoutInstalledApp(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, "restore", "new")
	if err := os.RemoveAll(s.plan.App); err != nil {
		t.Fatal(err)
	}
	s.plan.Kill = "swap"
	runFault(t, s.plan)
	s.nextStart()
	s.wantApp("after a killed rollback", "missing")
	s.wantClean()
	s.plan.Kill = ""
	if r := runFault(t, s.plan); r.Err != "" {
		t.Errorf("rollback again: %s", r.Err)
	}
	s.wantApp("after a rollback", "old")
	if err := os.RemoveAll(s.plan.App); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/nonexistent/Fixture.app", s.plan.App); err != nil {
		t.Fatal(err)
	}
	if r := runFault(t, s.plan); !strings.Contains(r.Err, "broken link") {
		t.Errorf("dangling link: got %q", r.Err)
	}
	s.wantClean()
}

func TestFaultUndeletableOldApp(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, "direct", "new")
	locked := filepath.Join("Contents", "Resources", "data-0")
	if err := exec.Command("/usr/bin/chflags", "uchg", filepath.Join(s.plan.App, locked)).Run(); err != nil {
		t.Fatal(err)
	}
	r := runFault(t, s.plan)
	left := mustGlob(t, filepath.Join(filepath.Dir(s.plan.App), stagePrefix+"*"))
	records := mustGlob(t, filepath.Join(s.plan.Root, "state", "installs", "*"))
	for _, stage := range left {
		if err := exec.Command("/usr/bin/chflags", "-R", "nouchg", stage).Run(); err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(stage); err != nil {
			t.Fatal(err)
		}
	}
	if r.Err != "" || len(left) != 1 || len(records) != 0 {
		t.Errorf("got %+v, leftovers %v, records %v; want an update without a record", r, left, records)
	}
	s.wantApp("after the update", "new")
}

func TestFaultDirectChecksSignatureOnce(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, "direct", "new")
	if r := runFault(t, s.plan); r.Err != "" || r.Checks != 1 {
		t.Errorf("got %+v, want one check after the swap besides the verifier's", r)
	}
}

func TestLoadInstallRejectsBadRecords(t *testing.T) {
	for name, change := range map[string]func(in *install){
		"valid":         func(*install) {},
		"bundle dot":    func(in *install) { in.Bundle = "." },
		"bundle parent": func(in *install) { in.Bundle = ".." },
		"no bundle":     func(in *install) { in.Bundle = "" },
		"relative app":  func(in *install) { in.App, in.Stage = "Apps/A.app", "Apps/"+stagePrefix+"1" },
		"unclean app":   func(in *install) { in.App = "/nonexistent/Apps/../Apps/A.app" },
		"health":        func(in *install) { in.Health = 99 },
		"other folder":  func(in *install) { in.Stage = "/nonexistent/" + stagePrefix + "1" },
	} {
		in := &install{App: "/nonexistent/Apps/A.app", Stage: "/nonexistent/Apps/" + stagePrefix + "1", Bundle: "A.app", Health: healthSigned}
		change(in)
		data, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		record := recordPath(in.App)
		if err := os.WriteFile(record, data, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadInstall(record); (err == nil) != (name == "valid") {
			t.Errorf("%s: loadInstall = %v", name, err)
		}
		if err := os.Remove(record); err != nil {
			t.Fatal(err)
		}
	}
}

func TestUnattendedPackageChecksAuthorizationFirst(t *testing.T) {
	copied := false
	checkpoint = func(string) { copied = true }
	defer func() { checkpoint = func(string) {} }()
	app := filepath.Join(t.TempDir(), "Test.app")
	if err := os.Mkdir(app, 0o755); err != nil {
		t.Fatal(err)
	}
	inst := New(bundleVersionRunner(func(context.Context, string, ...string) ([]byte, error) {
		return nil, &exec.ExitError{Stderr: []byte("sudo: a password is required\n")}
	}), nil)
	inst.verifier = allowVerifier{}
	if err := inst.installPKG(t.Context(), "test.pkg", app); !errors.Is(err, ErrPackageAuthorization) || copied {
		t.Errorf("got %v, copied = %v; want a refusal before the app is copied", err, copied)
	}
}

func TestDamagedJournalBlocksReplacementAndSurvivesRecovery(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "Fixture.app")
	record := recordPath(path)
	t.Cleanup(func() { _ = os.Remove(record) })
	in := install{App: path, Stage: filepath.Join(dir, stagePrefix+"fixture"), Bundle: "Fixture.app", Tool: true, Health: healthRunnable, Ready: 42}
	valid, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	for _, data := range [][]byte{nil, valid[:1], valid[:len(valid)/2], valid[:len(valid)-1], []byte("null"), []byte("{}")} {
		if err := os.WriteFile(record, data, 0600); err != nil {
			t.Fatal(err)
		}
		claim, err := claimApp(path)
		if err != nil {
			t.Fatal(err)
		}
		err = claim.settleEarlier(t.Context(), nil, false)
		claim.release()
		if !errors.Is(err, ErrRecordUnreadable) {
			t.Errorf("%d bytes: new install allowed, got %v", len(data), err)
		}
		for range 2 {
			recovered, busy := Recover(t.Context(), nil)
			left, err := os.ReadFile(record)
			if busy || len(recovered) != 0 || err != nil || string(left) != string(data) {
				t.Errorf("%d bytes: busy=%t recovered=%v record=%q err=%v", len(data), busy, recovered, left, err)
				break
			}
		}
	}
}

func TestRestoreAfterUnusableStage(t *testing.T) {
	for _, missing := range []bool{true, false} {
		s := newSandbox(t, "restore", "new")
		if missing {
			if err := os.RemoveAll(s.plan.App); err != nil {
				t.Fatal(err)
			}
		} else {
			if err := os.RemoveAll(filepath.Join(s.plan.App, "Contents", "MacOS")); err != nil {
				t.Fatal(err)
			}
		}
		in := install{App: s.plan.App, Name: "Fixture", Bundle: "Fixture.app", Stage: filepath.Join(filepath.Dir(s.plan.App), stagePrefix+"interrupted"), Tool: true, Health: healthRunnable, Ready: 42}
		data, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		s.write(filepath.Join("state", "installs", filepath.Base(recordPath(in.App))), string(data))
		if result := runFault(t, s.plan); result.Err != "" {
			t.Fatalf("restore with missing=%v: %+v", missing, result)
		}
		s.wantApp("after first restore", "old")
		s.wantClean()
	}
}
