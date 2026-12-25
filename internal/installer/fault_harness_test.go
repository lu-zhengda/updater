package installer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/lu-zhengda/updater/internal/checker"
	"github.com/lu-zhengda/updater/internal/signing"
	"howett.net/plist"
)

const (
	faultChildEnv = "UPDATER_FAULT_CHILD"
	fillEnv       = "UPDATER_FAULT_FILL"
	fixtureID     = "com.example.fixture"
	fixtureTeam   = "TEAM000001"
)

type faultPlan struct {
	Mode   string
	Root   string
	App    string
	Zip    string
	Digest string
	Copy   string
	New    string
	Brew   string
	Kill   string
	Pause  string
	Action map[string]string
	Serve  string
	Attend bool
	Defer  bool
}

type faultResult struct {
	Err       string
	Busy      bool
	Opened    bool
	Deferred  bool
	Restored  bool
	Damaged   bool
	Denied    bool
	Rollback  bool
	Full      bool
	Recovered int
	Checks    int
}

type faultRunner struct{ plan *faultPlan }

// BackupManager runs backup.Manager, which this package cannot import.
var BackupManager func(ctx context.Context, runner checker.CmdRunner, dir, app string, restore bool) error

func (r faultRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	real := &checker.RealCmdRunner{}
	switch name {
	case "brew":
		if args[0] == "info" {
			return os.ReadFile(filepath.Join(r.plan.Root, "cask.json"))
		}
		return real.Run(ctx, "/bin/sh", "-c", r.plan.Brew, "brew", r.plan.App, r.plan.New, r.plan.Root, os.Args[0])
	case "cp":
		if r.plan.Kill == "copying" {
			dst := filepath.Join(args[len(args)-1], "Contents")
			if err := os.MkdirAll(dst, 0o755); err != nil {
				return nil, err
			}
			if _, err := real.Run(ctx, "cp", filepath.Join(args[len(args)-2], "Contents", "Info.plist"), dst); err != nil {
				return nil, err
			}
			killSelf()
		}
	}
	return real.Run(ctx, name, args...)
}

func fixtureVerifier() *signing.Verifier {
	return signing.NewVerifierWithRunner(func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if name == "/usr/sbin/spctl" {
			return nil, nil
		}
		out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
		if len(args) > 0 && args[0] == "--display" {
			team, readErr := os.ReadFile(filepath.Join(args[len(args)-1], "Contents", "Resources", "team"))
			if readErr == nil {
				out = []byte(strings.ReplaceAll(string(out), "TeamIdentifier=not set", "TeamIdentifier="+string(team)))
			}
		}
		return out, err
	})
}

func killSelf() {
	_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
	select {}
}

func (p *faultPlan) at(step string) {
	switch action := p.Action[step]; action {
	case "":
	case "open app":
		mustStart(p.App, filepath.Join(p.Root, step+".pid"))
	case "start helper":
		mustStart(p.New, filepath.Join(p.Root, "helper.pid"))
	case "delete app":
		must(os.RemoveAll(p.App))
	case "move app":
		must(os.Rename(p.App, filepath.Join(p.Root, "Moved.app")))
	case "replace app":
		must(os.RemoveAll(p.App))
		must(exec.Command("/bin/cp", "-ac", p.New, p.App).Run())
	case "install another version":
		must(os.RemoveAll(p.App))
		must(exec.Command("/bin/cp", "-ac", filepath.Join(filepath.Dir(filepath.Dir(p.New)), "macos", "Fixture.app"), p.App).Run())
	case "update in place":
		must(os.RemoveAll(filepath.Join(p.App, "Contents")))
		must(exec.Command("/bin/cp", "-ac", filepath.Join(filepath.Dir(filepath.Dir(p.New)), "macos", "Fixture.app", "Contents"), p.App).Run())
	case "remove execute access":
		must(os.Chmod(filepath.Join(p.App, "Contents", "MacOS", "Fixture"), 0o644))
	case "corrupt app", "corrupt app and lock folder":
		must(os.WriteFile(filepath.Join(p.App, "Contents", "Resources", "data-1"), []byte("damaged"), 0o600))
		if action != "corrupt app" {
			must(os.Chmod(filepath.Dir(p.App), 0o555))
		}
	case "lock folder":
		must(os.Chmod(filepath.Dir(p.App), 0o555))
	default:
		panic("unknown action " + action)
	}
	if p.Kill == "half "+step {
		stages, _ := filepath.Glob(filepath.Join(filepath.Dir(p.App), ".updater-staging-*", "*", "*.app", "Contents"))
		for _, contents := range stages {
			must(os.RemoveAll(filepath.Join(contents, "MacOS")))
		}
		killSelf()
	}
	if p.Kill == step {
		killSelf()
	}
	if p.Pause == step {
		must(os.WriteFile(filepath.Join(p.Root, "paused"), nil, 0o600))
		for !exists(filepath.Join(p.Root, "go")) {
			time.Sleep(10 * time.Millisecond)
		}
	}
}

func must(err error) {
	if err != nil {
		panic(err)
	}
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func mustStart(app, pidFile string) {
	cmd := exec.Command(filepath.Join(app, "Contents", "MacOS", "Fixture"), "wait")
	out, err := cmd.StdoutPipe()
	must(err)
	must(cmd.Start())
	_, err = out.Read(make([]byte, 1))
	must(err)
	must(os.WriteFile(pidFile, []byte(fmt.Sprint(cmd.Process.Pid)), 0o600))
}

func (p *faultPlan) serve() *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		data, err := os.ReadFile(p.Zip)
		must(err)
		switch p.Serve {
		case "short":
			w.Header().Set("Content-Length", fmt.Sprint(len(data)))
			data = data[:len(data)/2]
		case "cut":
			data = data[:len(data)/2]
		case "corrupt":
			for i := len(data) / 3; i < len(data)/3+64; i++ {
				data[i] ^= 0xff
			}
		case "kill":
			_, _ = w.Write(data[:len(data)/2])
			w.(http.Flusher).Flush()
			killSelf()
		}
		_, _ = w.Write(data)
	}))
}

func runFaultChild() {
	var plan faultPlan
	must(json.Unmarshal([]byte(os.Getenv(faultChildEnv)), &plan))
	InstallsDir = func() string { return filepath.Join(plan.Root, "state", "installs") }
	toolExitWait, restoreWait = 5*time.Second, 2*time.Second
	systemInstallers = []string{filepath.Join(plan.Root, "installer")}
	minFreeSpace = 4 << 20
	var result faultResult
	checkpoint = func(step string) {
		if step == "codesign" {
			result.Checks++
		}
		plan.at(step)
	}
	ctx := context.Background()
	inst := New(faultRunner{&plan}, nil)
	inst.verifier = fixtureVerifier()
	inst.AllowAuthorizationPrompt = plan.Attend
	deferred := errors.New("deferred")
	if plan.Defer {
		inst.BeforeInstall = func() error {
			if exists(filepath.Join(plan.Root, "swap.pid")) {
				return deferred
			}
			return nil
		}
	}
	var err error
	switch plan.Mode {
	case "direct":
		srv := plan.serve()
		defer srv.Close()
		err = inst.Install(ctx, srv.URL+"/Fixture.zip", plan.App, "Fixture", plan.Digest, nil)
	case "tool":
		err = inst.KeepCopy(ctx, AppBundle{Path: plan.App, Name: "Fixture", Cask: "fixture"}, func(ctx context.Context) error {
			_, err := inst.runner.Run(ctx, "brew", "upgrade")
			return err
		})
	case "restore":
		err = RestoreCopy(ctx, inst.runner, plan.Copy, plan.App)
	case "back up", "roll back":
		err = BackupManager(ctx, inst.runner, filepath.Join(plan.Root, "backups"), plan.App, plan.Mode == "roll back")
	case "recover":
		recovered, busy := Recover(ctx, inst.runner)
		result.Busy = busy
		for _, r := range recovered {
			result.Recovered++
			result.Restored = r.Restored
			err = errors.Join(err, r.Err)
		}
	default:
		panic("unknown mode " + plan.Mode)
	}
	if err != nil {
		result.Err = err.Error()
	}
	result.Busy = result.Busy || errors.Is(err, ErrInstallBusy)
	result.Opened = errors.Is(err, ErrAppOpened)
	result.Deferred = errors.Is(err, deferred)
	result.Restored = result.Restored || errors.Is(err, ErrRestored)
	result.Damaged = errors.Is(err, ErrAppDamaged)
	result.Denied = errors.Is(err, ErrAppManagement)
	result.Rollback = MayRequireRollback(err)
	exit, ok := errors.AsType[*exec.ExitError](err)
	result.Full = errors.Is(err, syscall.ENOSPC) || errors.Is(err, ErrDiskSpace) || ok && strings.Contains(string(exit.Stderr), "No space left")
	must(json.NewEncoder(os.Stdout).Encode(result))
}

func startFault(t *testing.T, plan faultPlan) func() (faultResult, bool) {
	t.Helper()
	data, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	cmd := exec.CommandContext(ctx, os.Args[0])
	cmd.WaitDelay = time.Second
	cmd.Env = append(os.Environ(), faultChildEnv+"="+string(data), "HOME="+filepath.Join(plan.Root, "home"), "GORACE=atexit_sleep_ms=0")
	if tmp := filepath.Join(plan.Root, "tmp"); exists(tmp) {
		cmd.Env = append(cmd.Env, "TMPDIR="+tmp)
	}
	var out, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Start(); err != nil {
		cancel()
		t.Fatal(err)
	}
	return func() (faultResult, bool) {
		t.Helper()
		defer cancel()
		err := cmd.Wait()
		if exit, ok := errors.AsType[*exec.ExitError](err); ok {
			if status, ok := exit.Sys().(syscall.WaitStatus); ok && status.Signal() == syscall.SIGKILL && ctx.Err() == nil {
				return faultResult{}, true
			}
		}
		var result faultResult
		if jsonErr := json.Unmarshal([]byte(out.String()), &result); jsonErr != nil {
			t.Fatalf("child failed: %v %v\n%s", err, jsonErr, stderr.String())
		}
		return result, false
	}
}

func runFault(t *testing.T, plan faultPlan) faultResult {
	t.Helper()
	result, killed := startFault(t, plan)()
	if want := plan.Kill != "" || plan.Serve == "kill"; killed != want {
		t.Fatalf("killed = %v, want %v (step %q never reached?): %+v", killed, want, plan.Kill, result)
	}
	return result
}

type fixtures struct {
	dir   string
	trees map[string]string
}

var buildFixtures = sync.OnceValues(func() (*fixtures, error) {
	dir, err := os.MkdirTemp(InstallsDir(), "fixtures-*")
	if err != nil {
		return nil, err
	}
	f := &fixtures{dir: dir, trees: map[string]string{}}
	source := filepath.Join(dir, "main.c")
	if err := os.WriteFile(source, []byte("#include <unistd.h>\nint main(int c, char **v) { if (c > 1) { write(1, \"!\", 1); sleep(60); } return 0; }\n"), 0o600); err != nil {
		return nil, err
	}
	other := "x86_64"
	native := "arm64"
	if runtime.GOARCH == "amd64" {
		native, other = other, native
	}
	for _, arch := range []string{native, other} {
		if out, err := exec.Command("/usr/bin/cc", "-w", "-arch", arch, "-o", filepath.Join(dir, arch), source).CombinedOutput(); err != nil {
			return nil, fmt.Errorf("cc: %s: %w", out, err)
		}
	}
	for _, v := range []struct{ name, id, version, team, minimum, arch string }{
		{"old", fixtureID, "1.0", fixtureTeam, "", native},
		{"new", fixtureID, "2.0", fixtureTeam, "11.0", native},
		{"team", fixtureID, "2.0", "TEAM000002", "", native},
		{"id", "com.example.other", "2.0", fixtureTeam, "", native},
		{"older", fixtureID, "0.9", fixtureTeam, "", native},
		{"macos", fixtureID, "2.0", fixtureTeam, "99.0", native},
		{"arch", fixtureID, "2.0", fixtureTeam, "", other},
		{"tampered", fixtureID, "2.0", fixtureTeam, "", native},
		{"locked", fixtureID, "2.0", fixtureTeam, "10.15", native},
	} {
		app := filepath.Join(dir, v.name, "Fixture.app")
		if err := writeFixture(app, filepath.Join(dir, v.arch), v.id, v.version, v.team, v.minimum); err != nil {
			return nil, err
		}
		if v.name == "tampered" {
			if err := os.WriteFile(filepath.Join(app, "Contents", "Resources", "data-1"), []byte("changed after signing"), 0o600); err != nil {
				return nil, err
			}
		}
		if v.name == "locked" {
			if err := os.Chmod(filepath.Join(app, "Contents", "MacOS", "Fixture"), 0o644); err != nil {
				return nil, err
			}
		}
		if out, err := exec.Command("/usr/bin/ditto", "-ck", "--keepParent", app, filepath.Join(dir, v.name+".zip")).CombinedOutput(); err != nil {
			return nil, fmt.Errorf("ditto: %s: %w", out, err)
		}
		if f.trees[v.name], err = treeDigest(app); err != nil {
			return nil, err
		}
	}
	return f, nil
})

func writeFixture(app, binary, id, version, team, minimum string) error {
	info := map[string]string{
		"CFBundleIdentifier": id, "CFBundleExecutable": "Fixture", "CFBundlePackageType": "APPL",
		"CFBundleShortVersionString": version, "CFBundleVersion": version,
	}
	if minimum != "" {
		info["LSMinimumSystemVersion"] = minimum
	}
	data, err := plist.Marshal(info, plist.XMLFormat)
	if err != nil {
		return err
	}
	files := map[string][]byte{"Contents/Info.plist": data, "Contents/Resources/team": []byte(team)}
	for i := range 4 {
		files[fmt.Sprintf("Contents/Resources/data-%d", i)] = []byte(strings.Repeat(version+" resource\n", 5000))
	}
	for name, data := range files {
		path := filepath.Join(app, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Join(app, "Contents", "MacOS"), 0o755); err != nil {
		return err
	}
	if out, err := exec.Command("/bin/cp", binary, filepath.Join(app, "Contents", "MacOS", "Fixture")).CombinedOutput(); err != nil {
		return fmt.Errorf("cp: %s: %w", out, err)
	}
	if out, err := exec.Command("/usr/bin/codesign", "--force", "--sign", "-", app).CombinedOutput(); err != nil {
		return fmt.Errorf("codesign: %s: %w", out, err)
	}
	return nil
}

func treeDigest(root string) (string, error) {
	sum := sha256.New()
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintln(sum, rel, entry.Type())
		if entry.Type().IsRegular() {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			_, _ = sum.Write(data)
		}
		return nil
	})
	return hex.EncodeToString(sum.Sum(nil)), err
}

type sandbox struct {
	t    *testing.T
	fix  *fixtures
	plan faultPlan
	user string
}

func newSandbox(t *testing.T, mode, download string) *sandbox {
	t.Helper()
	return newSandboxIn(t, mode, download, "")
}

func newSandboxIn(t *testing.T, mode, download, volume string) *sandbox {
	t.Helper()
	fix, err := buildFixtures()
	if err != nil {
		t.Fatal(err)
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	apps := filepath.Join(root, "Applications")
	if volume != "" {
		apps = filepath.Join(volume, "Applications")
	}
	s := &sandbox{t: t, fix: fix, plan: faultPlan{
		Mode: mode, Root: root, App: filepath.Join(apps, "Fixture.app"),
		Zip: filepath.Join(fix.dir, download+".zip"), New: filepath.Join(fix.dir, download, "Fixture.app"),
		Copy: filepath.Join(fix.dir, "old", "Fixture.app"), Action: map[string]string{},
	}}
	s.write("home/Library/Application Support/Fixture/library.db", "user data")
	s.write("home/Library/Preferences/com.example.fixture.plist", "user settings")
	s.write("home/Documents/letter.txt", "user document")
	for _, dir := range []string{apps, filepath.Join(root, "tmp")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	s.place("old", s.plan.App)
	if mode == "restore" {
		if err := os.RemoveAll(s.plan.App); err != nil {
			t.Fatal(err)
		}
		s.place("new", s.plan.App)
	}
	s.cask("1.0", "Fixture.app")
	s.place("old", filepath.Join(apps, "Neighbour.app"))
	if err := os.WriteFile(filepath.Join(apps, "Notes.txt"), []byte("user file"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.user = s.userData()
	t.Cleanup(s.stopApps)
	return s
}

func (s *sandbox) write(name, data string) {
	s.t.Helper()
	path := filepath.Join(s.plan.Root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		s.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		s.t.Fatal(err)
	}
}

func (s *sandbox) cask(installed, app string) {
	s.t.Helper()
	s.write("cask.json", `{"casks":[{"token":"fixture","installed":"`+installed+`","artifacts":[{"app":["`+app+`"]}]}]}`)
}

func (s *sandbox) place(name, dst string) {
	s.t.Helper()
	if out, err := exec.Command("/bin/cp", "-ac", filepath.Join(s.fix.dir, name, "Fixture.app"), dst).CombinedOutput(); err != nil {
		s.t.Fatalf("cp: %s: %v", out, err)
	}
}

func (s *sandbox) userData() string {
	s.t.Helper()
	apps := filepath.Dir(s.plan.App)
	home, err := treeDigest(filepath.Join(s.plan.Root, "home"))
	neighbour, neighbourErr := treeDigest(filepath.Join(apps, "Neighbour.app"))
	notes, notesErr := os.ReadFile(filepath.Join(apps, "Notes.txt"))
	if err := errors.Join(err, neighbourErr, notesErr); err != nil {
		s.t.Fatalf("user data is damaged: %v", err)
	}
	return home + neighbour + string(notes)
}

func (s *sandbox) stopApps() {
	pids, _ := filepath.Glob(filepath.Join(s.plan.Root, "*.pid"))
	for _, name := range pids {
		var pid int
		if data, err := os.ReadFile(name); err == nil {
			if _, err := fmt.Sscan(string(data), &pid); err == nil && pid > 1 {
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
		}
		_ = os.Remove(name)
	}
}

func (s *sandbox) version() string {
	s.t.Helper()
	digest, err := treeDigest(s.plan.App)
	if errors.Is(err, os.ErrNotExist) {
		return "missing"
	}
	if err != nil {
		s.t.Fatal(err)
	}
	for name, tree := range s.fix.trees {
		if tree != digest {
			continue
		}
		if out, err := exec.Command("/usr/bin/codesign", "--verify", "--deep", "--strict", s.plan.App).CombinedOutput(); err != nil {
			return "invalid signature: " + string(out)
		}
		if err := exec.Command(filepath.Join(s.plan.App, "Contents", "MacOS", "Fixture")).Run(); err != nil {
			return "does not launch: " + err.Error()
		}
		return name
	}
	return "incomplete"
}

func (s *sandbox) wantApp(when string, versions ...string) {
	s.t.Helper()
	got := s.version()
	for _, want := range versions {
		if got == want {
			return
		}
	}
	s.t.Errorf("%s: app at its path is %q, want %v", when, got, versions)
}

func (s *sandbox) wantClean() {
	s.t.Helper()
	stages, _ := filepath.Glob(filepath.Join(filepath.Dir(s.plan.App), ".updater-*"))
	state, _ := filepath.Glob(filepath.Join(s.plan.Root, "state", "installs", "*"))
	if len(stages)+len(state) != 0 {
		s.t.Errorf("leftovers: %v %v", stages, state)
	}
	if s.userData() != s.user {
		s.t.Error("user data changed")
	}
}

func (s *sandbox) nextStart() faultResult {
	s.t.Helper()
	plan := s.plan
	plan.Mode, plan.Kill, plan.Pause, plan.Serve, plan.Action = "recover", "", "", "", nil
	return runFault(s.t, plan)
}

func waitFor(t *testing.T, path string) {
	t.Helper()
	for deadline := time.Now().Add(time.Minute); !exists(path); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%s never appeared", path)
		}
	}
}
