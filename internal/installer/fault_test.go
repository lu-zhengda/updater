package installer

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/lu-zhengda/updater/internal/checker"
	"howett.net/plist"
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
		{"no execute access", "locked", "", "", "not executable"},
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
	for _, action := range []string{"corrupt app", "remove execute access"} {
		t.Run(action, func(t *testing.T) {
			t.Parallel()
			s := newSandbox(t, "direct", "new")
			s.plan.Action["swapped"] = action
			if r := runFault(t, s.plan); !r.Restored {
				t.Errorf("got %+v, want the previous version back", r)
			}
			s.wantApp("after the failed check", "old")
			s.wantClean()

			s = newSandbox(t, "direct", "new")
			s.plan.Action["swap"], s.plan.Action["swapped"] = "open app", action
			if r := runFault(t, s.plan); !r.Restored {
				t.Errorf("got %+v, want the previous version back while it runs", r)
			}
			s.wantApp("after the failed check while the old version runs", "old")
			s.wantClean()

			s = newSandbox(t, "direct", "new")
			s.plan.Action["swapped"] = action
			s.plan.Kill = "swapped"
			runFault(t, s.plan)
			if r := s.nextStart(); !r.Restored {
				t.Errorf("recovery = %+v, want restored", r)
			}
			s.wantApp("after the next start", "old")
			s.wantClean()
		})
	}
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

func TestFaultBadRecords(t *testing.T) {
	t.Parallel()
	s := newSandbox(t, "direct", "new")
	s.write("state/installs/broken.json", "{")
	s.write("state/installs/hostile.json", `{"app":"`+s.plan.App+`","stage":"`+filepath.Join(s.plan.Root, "home")+`","bundle":"Fixture.app"}`)
	if r := s.nextStart(); r.Recovered != 0 {
		t.Errorf("recovery = %+v", r)
	}
	s.wantApp("after recovery", "old")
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
		{"reports success before its child is done", `rm -rf "$1"; (sleep 1; cp -R "$2" "$1") >/dev/null 2>&1 & exit 0`, "new", false},
		{"reports success without execute access", brewWorks + `; chmod 644 "$1/Contents/MacOS/Fixture"`, "old", true},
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
		s.cask("2.0", name)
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

type faultVolume struct {
	image, mount, device string
	nodes                []string
	attached             bool
}

func attachVolume(t *testing.T, format string) *faultVolume {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	v := &faultVolume{image: filepath.Join(dir, "disk.dmg"), mount: filepath.Join(dir, "volume")}
	hdiutil(t, "create", "-size", "48m", "-fs", format, "-volname", "UpdaterFault", v.image)
	t.Cleanup(func() {
		if held, err := v.release(time.Second); err != nil {
			t.Errorf("detach %s: %v", v.detachTarget(), err)
		} else if held {
			heldImages.Store(v.image, true)
			reportHeldImage(t, fmt.Sprintf("%s: %s is unmounted but still attached, something holds the device open:\n%s", t.Name(), v.detachTarget(), v.holders()))
		}
	})
	v.attach(t)
	return v
}

func (v *faultVolume) attach(t *testing.T) {
	t.Helper()
	out := hdiutil(t, "attach", "-plist", "-nobrowse", "-owners", "on", "-mountpoint", v.mount, v.image)
	v.attached = true
	v.device, v.nodes = "", nil
	var info struct {
		Entities []struct {
			Device  string `plist:"dev-entry"`
			Content string `plist:"content-hint"`
		} `plist:"system-entities"`
	}
	if _, err := plist.Unmarshal(out, &info); err != nil {
		t.Fatalf("decode hdiutil attach: %v", err)
	}
	for _, entity := range info.Entities {
		if name, ok := strings.CutPrefix(entity.Device, "/dev/disk"); ok {
			v.nodes = append(v.nodes, entity.Device, "/dev/rdisk"+name)
		}
		if v.device == "" && strings.HasSuffix(entity.Content, "_partition_scheme") {
			v.device = entity.Device
		}
	}
}

func (v *faultVolume) detachTarget() string {
	return cmp.Or(v.device, v.mount)
}

func (v *faultVolume) detach(t *testing.T) {
	t.Helper()
	if held, err := v.release(time.Second); err != nil || held {
		t.Fatalf("detach %s: held=%t: %v", v.detachTarget(), held, err)
	}
}

func (v *faultVolume) release(delay time.Duration) (held bool, err error) {
	if !v.attached {
		return false, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := detachImage(ctx, &checker.RealCmdRunner{}, v.detachTarget(), delay); err != nil {
		if mounted, statErr := v.mounted(); statErr != nil || mounted || !detachBusy(err) {
			return false, errors.Join(err, statErr)
		}
		return true, nil
	}
	v.attached = false
	return false, nil
}

func (v *faultVolume) mounted() (bool, error) {
	var root, parent syscall.Stat_t
	if err := syscall.Stat(filepath.Dir(v.mount), &parent); err != nil {
		return false, err
	}
	if err := syscall.Stat(v.mount, &root); errors.Is(err, syscall.ENOENT) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	return root.Dev != parent.Dev, nil
}

func reportHeldImage(t *testing.T, report string) {
	t.Helper()
	t.Log(report)
	summary := os.Getenv("GITHUB_STEP_SUMMARY")
	if summary == "" {
		return
	}
	f, err := os.OpenFile(summary, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Logf("step summary: %v", err)
		return
	}
	_, err = fmt.Fprintf(f, "```\n%s\n```\n", report)
	if err := errors.Join(err, f.Close()); err != nil {
		t.Logf("step summary: %v", err)
	}
}

func (v *faultVolume) holders() string {
	nodes := slices.DeleteFunc(slices.Clone(v.nodes), func(node string) bool { return !exists(node) })
	if len(nodes) == 0 {
		return "no device nodes left"
	}
	command := append([]string{"/usr/sbin/lsof", "-nPw", "-Fpcn", "--"}, nodes...)
	if os.Getenv("GITHUB_ACTIONS") == "true" {
		command = append([]string{"/usr/bin/sudo", "-n"}, command...)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, command[0], command[1:]...).Output()
	return fmt.Sprintf("%slsof: %v", holdersOf(string(out), nodes), err)
}

func holdersOf(lsof string, nodes []string) string {
	var pid, name string
	var report strings.Builder
	for line := range strings.Lines(lsof) {
		line = strings.TrimSuffix(line, "\n")
		if value, ok := strings.CutPrefix(line, "p"); ok {
			pid, name = value, ""
		} else if value, ok := strings.CutPrefix(line, "c"); ok {
			name = value
		} else if value, ok := strings.CutPrefix(line, "n"); ok && slices.Contains(nodes, value) {
			fmt.Fprintf(&report, "%s %s %s\n", name, pid, value)
		}
	}
	return report.String()
}

func TestHoldersOfReportsOnlyOwnDevices(t *testing.T) {
	lsof := "p41\ncmds\nf3\nn/dev/rdisk4\nfcwd\nn/private/dev/disk4/secret\nn/dev/disk44\np42\ncother\nn/Users/name/project\n"
	if got, want := holdersOf(lsof, []string{"/dev/disk4", "/dev/rdisk4"}), "mds 41 /dev/rdisk4\n"; got != want {
		t.Fatalf("holders = %q, want %q", got, want)
	}
}

func TestFaultHeldDevice(t *testing.T) {
	t.Parallel()
	v := attachVolume(t, "APFS")
	device, err := os.Open(strings.Replace(v.device, "/dev/disk", "/dev/rdisk", 1))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = device.Close() }()
	if held, err := v.release(0); err != nil || !held || !v.attached {
		t.Fatalf("held device: held=%t attached=%t err=%v", held, v.attached, err)
	}
	if mounted, err := v.mounted(); err != nil || mounted {
		t.Fatalf("held device: mounted=%t err=%v", mounted, err)
	}
	if got, want := v.holders(), fmt.Sprintf(" %d %s\n", os.Getpid(), device.Name()); !strings.Contains(got, want) {
		t.Fatalf("holders = %q, want %q", got, want)
	}
}

func hdiutil(t *testing.T, args ...string) []byte {
	t.Helper()
	var stderr bytes.Buffer
	var out []byte
	var err error
	for attempt := range 6 {
		stderr.Reset()
		cmd := exec.Command("/usr/bin/hdiutil", args...)
		cmd.Stderr = &stderr
		if out, err = cmd.Output(); err == nil || !strings.Contains(stderr.String(), "busy") {
			break
		}
		time.Sleep(time.Duration(attempt+1) * time.Second)
	}
	if err != nil {
		t.Fatalf("hdiutil %s: %s: %v", args[0], stderr.String(), err)
	}
	return out
}

const (
	imageSize = 48 << 20
	brewFills = `v=$(dirname "$(dirname "$1")"); root=$3; self=$4; fill() { ` + fillEnv + `="$v" "$self" && touch "$root/full"; }; `
)

func fillImage(volume string, leave uint64) error {
	var root, parent syscall.Stat_t
	var disk syscall.Statfs_t
	if err := errors.Join(syscall.Stat(volume, &root), syscall.Stat(filepath.Dir(volume), &parent), syscall.Statfs(volume, &disk)); err != nil {
		return err
	}
	if size := disk.Blocks * uint64(disk.Bsize); root.Dev == parent.Dev || size > imageSize {
		return fmt.Errorf("%s is not a small test image (%d bytes)", volume, size)
	}
	f, err := os.CreateTemp(volume, "filler-*")
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	block := make([]byte, 1<<20)
	for i := range block {
		block[i] = byte(i * 7)
	}
	for written := 0; written < imageSize; {
		if err := syscall.Statfs(volume, &disk); err != nil {
			return err
		}
		free := disk.Bavail * uint64(disk.Bsize)
		if leave > 0 && free <= leave {
			return nil
		}
		if leave > 0 {
			block = block[:min(uint64(len(block)), max(free-leave, 4096))]
		}
		n, err := f.Write(block)
		written += n
		if err = errors.Join(err, f.Sync()); errors.Is(err, syscall.ENOSPC) {
			if len(block) <= 4096 {
				return nil
			}
			block = block[:len(block)/4]
		} else if err != nil {
			return err
		}
	}
	return fmt.Errorf("%s never filled up", volume)
}

func emptyImage(t *testing.T, volume string) {
	t.Helper()
	for _, name := range mustGlob(t, filepath.Join(volume, "filler-*")) {
		if err := os.Remove(name); err != nil {
			t.Fatal(err)
		}
	}
}

func TestFillImageOnlyFillsImages(t *testing.T) {
	dir := t.TempDir()
	if err := fillImage(dir, 0); err == nil || len(mustGlob(t, filepath.Join(dir, "*"))) != 0 {
		t.Fatalf("wrote outside a test image: %v", err)
	}
}

func TestFaultDiskFull(t *testing.T) {
	t.Parallel()
	volume := attachVolume(t, "APFS").mount
	s := newSandboxIn(t, "tool", "new", volume)
	full, ran := filepath.Join(s.plan.Root, "full"), filepath.Join(s.plan.Root, "ran")
	run := func(name string, leave uint64, test func(t *testing.T)) {
		t.Run(name, func(t *testing.T) {
			s.t = t
			emptyImage(t, volume)
			if leave > 0 {
				must(fillImage(volume, leave))
			}
			test(t)
		})
		s.t = t
	}
	run("brew half way", 0, func(t *testing.T) {
		s.plan.Brew = brewFills + `fill; rm -rf "$1/Contents/MacOS"; cp -R "$2" "$v/New.app" 2>/dev/null && touch "$3/ran"; rm -rf "$1" "$v/New.app" "$v"/filler-*; exit 1`
		if r := runFault(t, s.plan); !r.Restored || !exists(full) || exists(ran) {
			t.Errorf("got %+v, want restored after brew ran out of space", r)
		}
		s.wantApp("after brew ran out of space", "old")
		s.wantClean()
	})
	run("still full at the restore", 0, func(t *testing.T) {
		s.plan.Brew = `rm -f "$3/full"; ` + brewFills + `rm -rf "$1"; fill; exit 1`
		if r := runFault(t, s.plan); !exists(full) || r.Restored || !r.Damaged || !r.Full || !strings.Contains(r.Err, stagePrefix) {
			t.Errorf("got %+v, want a damaged app and the place of its copy", r)
		}
		s.wantApp("on the full disk", "missing")
		if r := s.nextStart(); r.Restored || !r.Damaged {
			t.Errorf("recovery on the full disk = %+v", r)
		}
		emptyImage(t, volume)
		if r := s.nextStart(); !r.Restored {
			t.Errorf("recovery with free space = %+v", r)
		}
		s.wantApp("after space was freed", "old")
		s.wantClean()
	})
	run("little space left", 3<<20, func(t *testing.T) {
		s.plan.Brew = `touch "$3/ran"`
		for _, mode := range []string{"tool", "direct"} {
			s.plan.Mode = mode
			if r := runFault(t, s.plan); !r.Full || exists(ran) {
				t.Errorf("unattended %s: got %+v, want a refused update", mode, r)
			}
			s.wantApp(mode, "old")
			s.wantClean()
		}
		s.plan.Mode = "tool"
		real := filepath.Join(volume, "Caskroom", "fixture", "Fixture.app")
		must(errors.Join(os.MkdirAll(filepath.Dir(real), 0o755), os.Rename(s.plan.App, real), os.Symlink(real, s.plan.App)))
		if r := runFault(t, s.plan); !r.Full || exists(ran) {
			t.Errorf("unattended linked cask: got %+v, want a refused update", r)
		}
		must(errors.Join(os.Remove(s.plan.App), os.Rename(real, s.plan.App)))
	})
	run("full while staging", 64<<10, func(t *testing.T) {
		s.plan.Mode, s.plan.Attend = "direct", true
		if r := runFault(t, s.plan); !r.Full {
			t.Errorf("got %+v, want no space left", r)
		}
		s.wantApp("after staging ran out of space", "old")
		s.wantClean()
	})
	for _, dir := range []string{"tmp", "state"} {
		run(dir+" volume", 0, func(t *testing.T) {
			s := newSandbox(t, "direct", "new")
			link := filepath.Join(s.plan.Root, dir)
			if err := errors.Join(os.RemoveAll(link), os.MkdirAll(filepath.Join(volume, dir, "installs"), 0o755), os.Symlink(filepath.Join(volume, dir), link), fillImage(volume, 0)); err != nil {
				t.Fatal(err)
			}
			if r := runFault(t, s.plan); !r.Full {
				t.Errorf("got %+v, want no space left", r)
			}
			s.wantApp("after the disk filled up", "old")
			s.wantClean()
		})
	}
}

func TestFaultCleanupAfterUnmount(t *testing.T) {
	v := attachVolume(t, "APFS")
	if out, err := exec.Command("/usr/sbin/diskutil", "unmount", v.mount).CombinedOutput(); err != nil {
		t.Fatalf("unmount: %s: %v", out, err)
	}
}

func TestFaultOtherVolume(t *testing.T) {
	t.Parallel()
	volume := attachVolume(t, "APFS")
	s := newSandboxIn(t, "direct", "new", volume.mount)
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

	volume.detach(t)
	s.nextStart()
	if len(mustGlob(t, filepath.Join(s.plan.Root, "state", "installs", "*.json"))) != 1 {
		t.Error("recovery forgot an app on an ejected volume")
	}
	volume.attach(t)
	s.nextStart()
	s.wantApp("after the volume came back", "new")
	s.wantClean()
}

func TestFaultVolumeWithoutAtomicSwap(t *testing.T) {
	t.Parallel()
	s := newSandboxIn(t, "direct", "new", attachVolume(t, "HFS+").mount)
	if r := runFault(t, s.plan); !strings.Contains(r.Err, "failed to swap") {
		t.Errorf("got %+v, want a refused swap", r)
	}
	s.wantApp("after the refused swap", "old")
	s.plan.Mode, s.plan.Brew = "tool", brewFailsHalf
	if r := runFault(t, s.plan); r.Err == "" || r.Damaged {
		t.Errorf("unattended brew: got %+v, want a refused update", r)
	}
	s.wantApp("after the refused update", "old")
	s.plan.Attend = true
	if r := runFault(t, s.plan); !r.Damaged {
		t.Errorf("manual brew: got %+v, want the damage reported", r)
	}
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
