package installer

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

const (
	brewWorks        = `rm -rf "$1"; cp -R "$2" "$1"`
	brewFailsMissing = `rm -rf "$1"; exit 1`
	brewFailsHalf    = `rm -rf "$1/Contents/MacOS" "$1/Contents/Resources/data-2"; exit 1`
)

func TestFaultDirectKilledAtEveryStep(t *testing.T) {
	t.Parallel()
	for step, want := range map[string]string{
		"downloading": "old", "recorded": "old", "staging": "old", "copying": "old", "copied": "old",
		"half copied": "old", "ready": "old", "swap": "old", "swapped": "new", "verified": "new",
		"discarding": "new", "half discarding": "new", "discarded": "new",
	} {
		t.Run(step, func(t *testing.T) {
			t.Parallel()
			s := newSandbox(t, "direct", "new")
			if s.plan.Kill = step; step == "downloading" {
				s.plan.Kill, s.plan.Serve = "", "kill"
			}
			runFault(t, s.plan)
			s.wantApp("right after the kill", want)
			if r := s.nextStart(); r.Recovered != 0 {
				t.Errorf("nothing was lost, but recovery reported %+v", r)
			}
			s.wantApp("after the next start", want)
			s.wantClean()
		})
	}
}

func TestFaultDirectRetryAfterKill(t *testing.T) {
	t.Parallel()
	for _, step := range []string{"half copied", "swap", "swapped"} {
		t.Run(step, func(t *testing.T) {
			t.Parallel()
			s := newSandbox(t, "direct", "new")
			s.plan.Kill = step
			runFault(t, s.plan)
			s.plan.Kill = ""
			if r := runFault(t, s.plan); r.Err != "" {
				t.Errorf("the next update failed: %s", r.Err)
			}
			s.wantApp("after the next update", "new")
			s.wantClean()
		})
	}
}

func TestFaultDirectBadDownload(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ name, download, serve, digest, want string }{
		{"complete", "new", "", "", ""},
		{"connection drops", "new", "short", "", "failed to write download"},
		{"truncated without an error", "new", "cut", "", "failed to extract ZIP"},
		{"corrupt bytes", "new", "corrupt", "", "failed"},
		{"wrong digest", "new", "", "sha256:00", "digest mismatch"},
		{"other signing team", "team", "", "", "Team ID"},
		{"other bundle ID", "id", "", "", "does not match installed"},
		{"changed after signing", "tampered", "", "", "invalid code signature"},
		{"older version", "older", "", "", "older than installed"},
		{"needs newer macOS", "macos", "", "", "needs macOS 99.0"},
		{"other architecture", "arch", "", "", "native architecture"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := newSandbox(t, "direct", tt.download)
			s.plan.Serve, s.plan.Digest = tt.serve, tt.digest
			r := runFault(t, s.plan)
			if (tt.want == "") != (r.Err == "") || !strings.Contains(r.Err, tt.want) {
				t.Errorf("error = %q, want %q", r.Err, tt.want)
			}
			if tt.want == "" {
				s.wantApp("after the update", "new")
			} else {
				s.wantApp("after the bad download", "old")
			}
			s.wantClean()
		})
	}
}

func TestFaultAppOpenedDuringSwap(t *testing.T) {
	t.Parallel()
	for _, unattended := range []bool{true, false} {
		s := newSandbox(t, "direct", "new")
		s.plan.Defer = unattended
		s.plan.Action["swap"] = "open app"
		r := runFault(t, s.plan)
		if r.Deferred != unattended || r.Opened == unattended {
			t.Errorf("unattended=%v: got %+v", unattended, r)
		}
		s.wantApp("while the old version runs", "old")
		s.wantClean()
	}

	s := newSandbox(t, "direct", "new")
	s.plan.Action["swap"], s.plan.Action["swapped"] = "open app", "open app"
	if r := runFault(t, s.plan); r.Err != "" {
		t.Errorf("update failed: %s", r.Err)
	}
	s.wantApp("while both versions run", "new")
	s.nextStart()
	if old, _ := filepath.Glob(filepath.Join(filepath.Dir(s.plan.App), ".updater-*", "ready", "*.app")); len(old) != 1 {
		t.Error("deleted the old version while it was running")
	}
	s.stopApps()
	s.nextStart()
	s.wantApp("after the old version quit", "new")
	s.wantClean()
}

func TestFaultAppChangedDuringUpdate(t *testing.T) {
	t.Parallel()
	for action, want := range map[string]string{"delete app": "missing", "move app": "missing", "replace app": "new"} {
		t.Run(action, func(t *testing.T) {
			t.Parallel()
			s := newSandbox(t, "direct", "new")
			s.plan.Action["swap"] = action
			if r := runFault(t, s.plan); r.Err == "" {
				t.Error("update reported success")
			}
			s.wantApp("after the update", want)
			if moved := filepath.Join(s.plan.Root, "Moved.app"); action == "move app" {
				if digest, err := treeDigest(moved); err != nil || digest != s.fix.trees["old"] {
					t.Errorf("the moved app changed: %v", err)
				}
			}
			s.wantClean()
		})
	}
	t.Run("deleted after a crash", func(t *testing.T) {
		s := newSandbox(t, "direct", "new")
		s.plan.Kill = "swapped"
		runFault(t, s.plan)
		if err := os.RemoveAll(s.plan.App); err != nil {
			t.Fatal(err)
		}
		s.nextStart()
		s.wantApp("the user removed it", "missing")
		s.wantClean()
	})
}

func TestFaultNewVersionDamagedInPlace(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, "direct", "new")
	s.plan.Action["swapped"] = "corrupt app"
	if r := runFault(t, s.plan); !r.Restored {
		t.Errorf("got %+v, want the previous version back", r)
	}
	s.wantApp("after the failed check", "old")
	s.wantClean()

	s = newSandbox(t, "direct", "new")
	s.plan.Action["swapped"] = "corrupt app"
	s.plan.Kill = "swapped"
	runFault(t, s.plan)
	if r := s.nextStart(); !r.Restored {
		t.Errorf("recovery = %+v, want restored", r)
	}
	s.wantApp("after the next start", "old")
	s.wantClean()
}

func TestFaultUndoFails(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("requires an unprivileged account")
	}
	for name, tt := range map[string]struct {
		step, action, after string
		restored            bool
	}{
		"damaged": {"swapped", "corrupt app and lock folder", "old", true},
		"opened":  {"swap", "open app", "new", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newSandbox(t, "direct", "new")
			s.plan.Action[tt.step] = tt.action
			if name == "opened" {
				s.plan.Action["swapped"] = "lock folder"
			}
			r := runFault(t, s.plan)
			if err := os.Chmod(filepath.Dir(s.plan.App), 0o755); err != nil {
				t.Fatal(err)
			}
			if r.Restored || r.Opened || !r.Rollback {
				t.Errorf("got %+v, want a failure that still needs a rollback", r)
			}
			s.stopApps()
			if r := s.nextStart(); r.Restored != tt.restored {
				t.Errorf("recovery = %+v, want restored=%v", r, tt.restored)
			}
			s.wantApp("after the next start", tt.after)
			s.wantClean()
		})
	}
}

func TestFaultRollbackFromUnusableBackup(t *testing.T) {
	t.Parallel()
	for name, prepare := range map[string]func(string) error{
		"app missing": os.RemoveAll,
		"app broken":  func(app string) error { return os.RemoveAll(filepath.Join(app, "Contents", "MacOS")) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newSandbox(t, "restore", "new")
			if err := prepare(s.plan.App); err != nil {
				t.Fatal(err)
			}
			want := s.version()
			s.plan.Copy = filepath.Join(s.plan.Root, "backup", "Fixture.app")
			if err := os.MkdirAll(s.plan.Copy, 0o755); err != nil {
				t.Fatal(err)
			}
			if r := runFault(t, s.plan); r.Err == "" {
				t.Error("an empty backup was restored")
			}
			s.wantApp("after the refused rollback", want)
			s.wantClean()
		})
	}
}

func TestFaultTargetNotWritable(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("requires an unprivileged account")
	}
	for _, mode := range []string{"direct", "tool"} {
		s := newSandbox(t, mode, "new")
		s.plan.Brew = `touch "$3/ran"`
		apps := filepath.Dir(s.plan.App)
		if err := os.Chmod(apps, 0o555); err != nil {
			t.Fatal(err)
		}
		r := runFault(t, s.plan)
		if err := os.Chmod(apps, 0o755); err != nil {
			t.Fatal(err)
		}
		if !r.Denied || exists(filepath.Join(s.plan.Root, "ran")) {
			t.Errorf("%s: got %+v, want a refused update", mode, r)
		}
		s.wantApp(mode, "old")
		s.wantClean()
	}
}

func TestFaultTwoUpdaters(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"direct", "tool"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			s := newSandbox(t, mode, "new")
			s.plan.Brew = brewWorks
			first := s.plan
			first.Pause = "ready"
			finish := startFault(t, first)
			waitFor(t, filepath.Join(s.plan.Root, "paused"))
			if r := runFault(t, s.plan); !r.Busy {
				t.Errorf("second updater: got %+v, want busy", r)
			}
			if r := s.nextStart(); r.Recovered != 0 {
				t.Errorf("recovery touched a running update: %+v", r)
			}
			s.wantApp("while the first updater works", "old")
			s.write("go", "")
			if r, _ := finish(); r.Err != "" {
				t.Errorf("first updater failed: %s", r.Err)
			}
			s.wantApp("after the first updater", "new")
			s.wantClean()
		})
	}
}

func TestFaultLeftovers(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, "direct", "new")
	apps := filepath.Dir(s.plan.App)
	old, recent := filepath.Join(apps, stagePrefix+"123"), filepath.Join(apps, stagePrefix+"456")
	for _, dir := range []string{old, recent} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		s.place("old", filepath.Join(dir, "Fixture.app"))
	}
	past := time.Now().Add(-2 * staleStageAge)
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatal(err)
	}
	s.write("state/installs/broken.json", "{")
	s.write("state/installs/hostile.json", `{"app":"`+s.plan.App+`","stage":"`+filepath.Join(s.plan.Root, "home")+`","bundle":"Fixture.app"}`)
	s.nextStart()
	if r := runFault(t, s.plan); r.Err != "" {
		t.Errorf("update failed: %s", r.Err)
	}
	if exists(old) || !exists(recent) {
		t.Error("only the leftover older than a day may go")
	}
	if err := os.RemoveAll(recent); err != nil {
		t.Fatal(err)
	}
	s.wantApp("after the update", "new")
	s.wantClean()
}

func TestFaultRollbackKilledAtEveryStep(t *testing.T) {
	t.Parallel()
	for step, want := range map[string]string{
		"": "old", "recorded": "new", "staging": "new", "copying": "new", "copied": "new", "ready": "new",
		"swap": "new", "swapped": "old", "verified": "old", "discarding": "old", "discarded": "old",
	} {
		t.Run(step, func(t *testing.T) {
			t.Parallel()
			s := newSandbox(t, "restore", "new")
			s.plan.Kill = step
			runFault(t, s.plan)
			s.wantApp("right after the kill", want)
			s.nextStart()
			s.wantApp("after the next start", want)
			s.wantClean()
		})
	}
}

func TestFaultToolBreaksApp(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, brew, want string
		restored         bool
	}{
		{"works", brewWorks, "new", false},
		{"fails before any change", `exit 1`, "old", false},
		{"fails after the new version is in", brewWorks + `; exit 1`, "new", false},
		{"fails with the app missing", brewFailsMissing, "old", true},
		{"fails with the app half written", brewFailsHalf, "old", true},
		{"fails with an empty app", `rm -rf "$1"; mkdir "$1"; exit 1`, "old", true},
		{"reports success with the app missing", `rm -rf "$1"`, "old", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := newSandbox(t, "tool", "new")
			s.plan.Brew = tt.brew
			if r := runFault(t, s.plan); r.Restored != tt.restored {
				t.Errorf("got %+v, want restored=%v", r, tt.restored)
			}
			s.wantApp("after the installer", tt.want)
			s.wantClean()
		})
	}
}

func TestFaultToolKilledAtEveryStep(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ step, brew, now, later string }{
		{"recorded", brewWorks, "old", "old"},
		{"staging", brewWorks, "old", "old"},
		{"copied", brewWorks, "old", "old"},
		{"ready", brewWorks, "old", "old"},
		{"tool", brewWorks, "old", "old"},
		{"inside", `rm -rf "$1"; kill -9 $PPID`, "missing", "old"},
		{"inside", `rm -rf "$1/Contents/MacOS"; kill -9 $PPID`, "incomplete", "old"},
		{"inside", brewWorks + `; kill -9 $PPID`, "new", "new"},
		{"tool done", brewWorks, "new", "new"},
		{"tool done", brewFailsMissing, "missing", "old"},
		{"restored", brewFailsMissing, "old", "old"},
		{"discarding", brewWorks, "new", "new"},
		{"half discarding", brewWorks, "new", "new"},
		{"discarded", brewWorks, "new", "new"},
	} {
		t.Run(tt.step+" "+tt.now, func(t *testing.T) {
			t.Parallel()
			s := newSandbox(t, "tool", "new")
			s.plan.Kill, s.plan.Brew = tt.step, tt.brew
			runFault(t, s.plan)
			s.wantApp("right after the kill", tt.now)
			r := s.nextStart()
			if r.Restored != (tt.now != tt.later) {
				t.Errorf("recovery = %+v", r)
			}
			s.wantApp("after the next start", tt.later)
			s.wantClean()
		})
	}
}

func TestFaultRecoveryKilled(t *testing.T) {
	t.Parallel()
	for _, step := range []string{"restored", "discarding", "discarded"} {
		s := newSandbox(t, "tool", "new")
		s.plan.Kill, s.plan.Brew = "tool done", brewFailsMissing
		runFault(t, s.plan)
		again := s.plan
		again.Mode, again.Kill = "recover", step
		runFault(t, again)
		s.wantApp("recovery killed at "+step, "old")
		s.nextStart()
		s.wantApp("after another start", "old")
		s.wantClean()
	}
}

func TestFaultToolOutlivesUpdater(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, "tool", "new")
	s.plan.Kill = "inside"
	s.plan.Brew = `rm -rf "$1"; kill -9 $PPID; while [ ! -e "$3/go" ]; do sleep 0.05; done; cp -R "$2" "$1"; touch "$3/finished"`
	runFault(t, s.plan)
	if r := s.nextStart(); r.Recovered != 0 {
		t.Errorf("recovery interfered with a running installer: %+v", r)
	}
	s.wantApp("while the installer runs", "missing")
	s.write("go", "")
	waitFor(t, filepath.Join(s.plan.Root, "finished"))
	time.Sleep(200 * time.Millisecond)
	s.nextStart()
	s.wantApp("after the installer finished", "new")
	s.wantClean()
}

func TestFaultCaskRenamesApp(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]string{"Renamed.app": "missing", "Fixture.app": "old"} {
		s := newSandbox(t, "tool", "new")
		s.write("cask.json", `{"casks":[{"token":"fixture","artifacts":[{"app":["`+name+`"]}]}]}`)
		s.plan.Brew = `rm -rf "$1"`
		if r := runFault(t, s.plan); r.Restored != (want == "old") {
			t.Errorf("cask installs %s: got %+v", name, r)
		}
		s.wantApp("cask installs "+name, want)
		s.wantClean()
	}
}

func TestFaultCaskLinkedOutOfCaskroom(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, "tool", "new")
	room := filepath.Join(s.plan.Root, "Caskroom", "fixture")
	for _, version := range []string{"1.0", "2.0"} {
		if err := os.MkdirAll(filepath.Join(room, version), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Rename(s.plan.App, filepath.Join(room, "1.0", "Fixture.app")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(room, "1.0", "Fixture.app"), s.plan.App); err != nil {
		t.Fatal(err)
	}
	s.plan.Brew = `room="$3/Caskroom/fixture"; cp -R "$2" "$room/2.0/"; rm -rf "$1" "$room/1.0"; ln -s "$room/2.0/Fixture.app" "$1"`
	if r := runFault(t, s.plan); r.Err != "" {
		t.Errorf("a normal upgrade failed: %s", r.Err)
	}
	if err := exec.Command(filepath.Join(s.plan.App, "Contents", "MacOS", "Fixture")).Run(); err != nil {
		t.Errorf("the upgraded app does not launch: %v", err)
	}
	s.wantClean()
}

func attachVolume(t *testing.T, format, size string) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	image, mount := filepath.Join(dir, "disk.dmg"), filepath.Join(dir, "volume")
	hdiutil(t, "create", "-size", size, "-fs", format, "-volname", "UpdaterFault", image)
	attachImage(t, image, mount)
	return mount
}

func attachImage(t *testing.T, image, mount string) {
	t.Helper()
	hdiutil(t, "attach", "-nobrowse", "-owners", "on", "-mountpoint", mount, image)
	t.Cleanup(func() {
		if _, err := os.Stat(filepath.Join(mount, "Applications")); err == nil {
			hdiutil(t, "detach", "-force", mount)
		}
	})
}

func hdiutil(t *testing.T, args ...string) {
	t.Helper()
	var out []byte
	var err error
	for attempt := range 6 {
		if out, err = exec.Command("/usr/bin/hdiutil", args...).CombinedOutput(); err == nil || !strings.Contains(string(out), "busy") {
			break
		}
		time.Sleep(time.Duration(attempt+1) * time.Second)
	}
	if err != nil {
		t.Fatalf("hdiutil %s: %s: %v", args[0], out, err)
	}
}

func fillVolume(t *testing.T, dir string, leave uint64) {
	t.Helper()
	f, err := os.CreateTemp(dir, "filler-*")
	if errors.Is(err, syscall.ENOSPC) {
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	block := make([]byte, 64<<10)
	for i := range block {
		block[i] = byte(i * 7)
	}
	for {
		var stat syscall.Statfs_t
		if err := syscall.Statfs(dir, &stat); err != nil {
			t.Fatal(err)
		}
		if stat.Bavail*uint64(stat.Bsize) <= leave {
			return
		}
		if _, err := f.Write(block); err != nil {
			return
		}
		if err := f.Sync(); err != nil {
			return
		}
	}
}

func TestFaultDiskFull(t *testing.T) {
	t.Parallel()
	volume := attachVolume(t, "APFS", "48m")
	s := newSandboxIn(t, "direct", "new", volume)
	for _, dir := range []string{"tmp", "state/installs"} {
		if err := os.MkdirAll(filepath.Join(volume, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	fillVolume(t, volume, 12<<20)
	t.Run("brew half way", func(t *testing.T) {
		s.t = t
		s.plan.Mode = "tool"
		s.plan.Brew = `rm -rf "$1"; d=$(dirname "$1"); for i in 1 2; do cat /dev/zero > "$d/more$i"; sync; done 2>/dev/null; cp -R "$2" "$1"; code=$?; rm -f "$d"/more*; exit $code`
		r := runFault(t, s.plan)
		s.wantApp("after brew ran out of space", "old", "new")
		if s.version() == "old" && !r.Restored {
			t.Errorf("got %+v, want restored", r)
		}
		s.wantClean()
	})
	t.Run("app volume", func(t *testing.T) {
		s.t = t
		s.plan.Mode = "direct"
		fillVolume(t, volume, 128<<10)
		before := s.version()
		if r := runFault(t, s.plan); r.Err == "" {
			t.Error("the update fitted on a full disk")
		}
		s.wantApp("after the disk filled up", before)
		s.wantClean()
	})
	for _, dir := range []string{"tmp", "state"} {
		t.Run(dir+" volume", func(t *testing.T) {
			s := newSandbox(t, "direct", "new")
			full := filepath.Join(volume, dir)
			link := filepath.Join(s.plan.Root, dir)
			if err := os.RemoveAll(link); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(full, link); err != nil {
				t.Fatal(err)
			}
			fillVolume(t, volume, 0)
			want := "new"
			if r := runFault(t, s.plan); r.Err != "" {
				want = "old"
			}
			s.wantApp("after the disk filled up", want)
			s.wantClean()
		})
	}
}

func TestFaultOtherVolume(t *testing.T) {
	t.Parallel()
	volume := attachVolume(t, "APFS", "24m")
	s := newSandboxIn(t, "direct", "new", volume)
	target := s.plan.App
	s.plan.App = filepath.Join(s.plan.Root, "Applications", "Fixture.app")
	if err := os.MkdirAll(filepath.Dir(s.plan.App), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, s.plan.App); err != nil {
		t.Fatal(err)
	}
	s.plan.Kill = "swapped"
	runFault(t, s.plan)
	if info, err := os.Lstat(s.plan.App); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the link to the other volume was replaced: %v", err)
	}
	s.plan.App = target
	s.wantApp("right after the kill", "new")

	hdiutil(t, "detach", volume)
	s.nextStart()
	if len(mustGlob(t, filepath.Join(s.plan.Root, "state", "installs", "*.json"))) != 1 {
		t.Error("recovery forgot an app on an ejected volume")
	}
	attachImage(t, filepath.Join(filepath.Dir(volume), "disk.dmg"), volume)
	s.nextStart()
	s.wantApp("after the volume came back", "new")
	s.wantClean()
}

func TestFaultVolumeWithoutAtomicSwap(t *testing.T) {
	t.Parallel()
	s := newSandboxIn(t, "direct", "new", attachVolume(t, "HFS+", "24m"))
	if r := runFault(t, s.plan); !strings.Contains(r.Err, "failed to swap") {
		t.Errorf("got %+v, want a refused swap", r)
	}
	s.wantApp("after the refused swap", "old")
	s.wantClean()
}

func mustGlob(t *testing.T, pattern string) []string {
	t.Helper()
	matches, err := filepath.Glob(pattern)
	if err != nil {
		t.Fatal(err)
	}
	return matches
}
