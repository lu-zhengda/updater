package main

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"

	"github.com/lu-zhengda/updater/internal/app"
	"github.com/lu-zhengda/updater/internal/checker"
	"github.com/lu-zhengda/updater/internal/config"
	"github.com/lu-zhengda/updater/internal/history"
	"github.com/lu-zhengda/updater/internal/installer"
)

func TestDeferredReader(t *testing.T) {
	if os.Getenv("UPDATER_TEST_READER") == "1" {
		_, _ = fmt.Fprintln(os.Stdout, "ready")
		if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
			t.Fatal(err)
		}
	}
}

func startBundleProcess(t *testing.T, path string) (int, func()) {
	t.Helper()
	bin := filepath.Join(path, "Contents", "MacOS", "reader")
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(bin); os.IsNotExist(err) {
		source, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		if err := exec.Command("cp", source, bin).Run(); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command(bin, "-test.run=^TestDeferredReader$")
	cmd.Env = append(os.Environ(), "UPDATER_TEST_READER=1", "GORACE=atexit_sleep_ms=0")
	return startFixtureProcess(t, cmd)
}

func startFixtureProcess(t *testing.T, cmd *exec.Cmd) (int, func()) {
	t.Helper()
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exit := sync.OnceFunc(func() {
		_ = in.Close()
		if err := cmd.Wait(); err != nil {
			t.Errorf("fixture did not exit normally: %v", err)
		}
	})
	t.Cleanup(exit)
	var ready string
	if _, err := fmt.Fscanln(out, &ready); err != nil || ready != "ready" {
		t.Fatalf("fixture startup: %v", err)
	}
	return cmd.Process.Pid, exit
}

func assertNoInstall(t *testing.T, n *recordingNotifier) {
	t.Helper()
	entries, err := history.List(history.DefaultPath())
	if err != nil || len(entries) != 0 || len(n.notices) != 0 {
		t.Fatalf("expected quiet deferral, got %d history entries, %d notices, error %v", len(entries), len(n.notices), err)
	}
}

func TestRunningBundleUsesExecutablePath(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "Chat (A)+.app")
	other := filepath.Join(dir, "Chat (A)+.app.old")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	startBundleProcess(t, other)
	if pid := runningBundlePID(target, 0); pid != 0 {
		t.Fatalf("different bundle matched pid %d", pid)
	}
	pid, exit := startBundleProcess(t, target)
	link := filepath.Join(dir, "Alias.app")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if runningBundlePID(link, 0) != pid || runningBundlePID(target, pid) != pid {
		t.Fatal("missed executable in target bundle")
	}
	exit()
	if runningBundlePID(link, pid) != 0 || runningBundlePID(target, 0) != 0 {
		t.Fatal("dead process still matched")
	}
}

func TestRunningUpdateCLIAndSchedule(t *testing.T) {
	cmd, out, runner, apps := setupSelectorUpdate(t, &config.Config{ScheduledAutoUpdate: true})
	a := apps[0]
	a.Path = filepath.Join(t.TempDir(), "Chat.app")
	writeFakeAppPlist(t, a.Path, a.BundleID, a.Version)
	withStubbedPipeline(t, apps[:1])
	newRunner = func() checker.CmdRunner { return runner }
	n := &recordingNotifier{}
	useNotifier(t, n)
	pid, exit := startBundleProcess(t, a.Path)
	flagBundleID = a.BundleID
	if err := runUpdate(cmd, nil); err != nil || out.Len() != 0 {
		t.Fatalf("auto: %v, output %q", err, out)
	}
	flagDryRun, flagDryRunJSON = true, true
	if err := runUpdate(cmd, nil); err != nil || strings.TrimSpace(out.String()) != "[]" {
		t.Fatalf("dry run: %v, output %q", err, out)
	}
	oldAuto, oldJSON := flagAutoUpdate, flagNotifyJSON
	flagAutoUpdate, flagNotifyJSON = true, true
	t.Cleanup(func() { flagAutoUpdate, flagNotifyJSON = oldAuto, oldJSON })
	out.Reset()
	if err := runNotify(cmd, nil); err != nil || !strings.Contains(out.String(), "\"notified\": false") {
		t.Fatalf("notify: %v, output %q", err, out)
	}
	assertNoInstall(t, n)
	if len(runner.installs) > 0 || runningBundlePID(a.Path, pid) != pid {
		t.Fatal("automatic update disturbed running app")
	}
	exit()
	out.Reset()
	if err := runUpdate(cmd, nil); err != nil || !strings.Contains(out.String(), "upgrade --cask --no-quit microsoft-teams") {
		t.Fatalf("incorrect plan: %v, output %q", err, out)
	}
	flagDryRun, flagDryRunJSON = false, false
	if err := runUpdate(cmd, nil); err != nil || !slices.Equal(runner.installs, []string{"upgrade --cask --no-quit microsoft-teams"}) {
		t.Fatalf("auto after exit: %v, installs %v", err, runner.installs)
	}
}

func TestMenuRetriesOnlyAfterLastProcessExits(t *testing.T) {
	_, _, runner, apps := setupSelectorUpdate(t, &config.Config{YOLOMode: true})
	a := apps[0]
	a.Path = filepath.Join(t.TempDir(), "Chat.app")
	writeFakeAppPlist(t, a.Path, a.BundleID, a.Version)
	n := &recordingNotifier{}
	useNotifier(t, n)
	_, exit := startBundleProcess(t, a.Path)
	m := &menubarApp{notified: make(map[string]string)}
	remaining, err := m.runCheck(t.Context())
	if err != nil || len(remaining) != 1 || len(m.deferred) != 1 || !slices.Equal(m.pendingIDs(), []string{a.BundleID}) {
		t.Fatalf("got %d remaining, %d deferred, pending %v, error %v", len(remaining), len(m.deferred), m.pendingIDs(), err)
	}
	if !slices.Equal(runner.installs, []string{"upgrade --cask libreoffice"}) {
		t.Fatalf("an unrelated update was blocked: %v", runner.installs)
	}
	n.notices = nil
	m.notifyNewUpdates(remaining)
	m.retryExited(t.Context())
	other, quit := startBundleProcess(t, a.Path)
	exit()
	m.retryExited(t.Context())
	if d := m.deferred[remaining[0]]; d == nil || d.pid != other || len(runner.installs) != 1 || len(n.notices) != 0 {
		t.Fatalf("did not quietly re-arm after relaunch: %+v, installs %v", d, runner.installs)
	}
	quit()
	m.updating = true
	m.retryExited(t.Context())
	m.updating = false
	if len(runner.installs) != 1 {
		t.Fatal("retry overlapped a manual update")
	}
	m.retryExited(t.Context())
	m.retryExited(t.Context())
	if len(m.deferred) != 0 || len(m.pendingIDs()) != 0 || !slices.Equal(runner.installs, []string{"upgrade --cask libreoffice", "upgrade --cask --no-quit microsoft-teams"}) {
		t.Fatalf("want one retry, pending %v, installs %v", m.pendingIDs(), runner.installs)
	}
	cache := readCheckCache()
	if cache == nil || len(cache.Entries) != 2 || cache.Entries[0].Status != "ok" || cache.Entries[1].Status != "ok" {
		t.Fatalf("stale cache after retry: %+v", cache)
	}
}

func TestAutomaticInstallerRevalidates(t *testing.T) {
	for _, change := range []string{"pin", "ignore", "manual", "notify-only", "disabled", "remapped", "different app", "version", "build", "removed", "relaunch"} {
		t.Run(change, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			a := &app.App{BundleID: "test.chat", Version: "1.0", Path: filepath.Join(t.TempDir(), "Chat.app")}
			writeFakeAppPlist(t, a.Path, a.BundleID, a.Version)
			cfg := &config.Config{YOLOMode: true, ScheduledAutoUpdate: true}
			if err := cfg.Save(config.DefaultPath()); err != nil {
				t.Fatal(err)
			}
			base := installer.New(&checker.MockCmdRunner{}, nil)
			inst := automaticInstaller(base, a, cfg, false)
			if base.BeforeInstall != nil || inst.BeforeInstall() != nil {
				t.Fatal("guard leaked across targets or blocked an eligible update")
			}
			late := *cfg
			switch change {
			case "pin":
				late.Pin(a.BundleID)
			case "ignore":
				late.Ignore(a.BundleID)
			case "manual", "notify-only":
				late.SetPolicy(a.BundleID, change)
			case "disabled":
				late.YOLOMode = false
			case "remapped":
				late.GitHubMappings = map[string]string{a.BundleID: "org/repo"}
			case "different app":
				writeFakeAppPlist(t, a.Path, "test.other", a.Version)
			case "version":
				writeFakeAppPlist(t, a.Path, a.BundleID, "2.0")
			case "build":
				a.Build = "42"
			case "removed":
				if err := os.RemoveAll(a.Path); err != nil {
					t.Fatal(err)
				}
			case "relaunch":
				startBundleProcess(t, a.Path)
			}
			if err := late.Save(config.DefaultPath()); err != nil {
				t.Fatal(err)
			}
			d, ok := errors.AsType[*deferredUpdate](inst.BeforeInstall())
			if !ok || (d.pid > 0) != (change == "relaunch") {
				t.Fatalf("expected quiet deferral, got %+v", d)
			}
		})
	}
}

func TestAutomaticUpdateExcludesConcurrentInstaller(t *testing.T) {
	cfg := &config.Config{YOLOMode: true}
	_, _, runner, apps := setupSelectorUpdate(t, cfg)
	a := apps[0]
	a.Path = filepath.Join(t.TempDir(), "Chat.app")
	writeFakeAppPlist(t, a.Path, a.BundleID, a.Version)
	other, err := os.Open(a.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Close() }()
	if err := syscall.Flock(int(other.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	n := &recordingNotifier{}
	useNotifier(t, n)
	r := &checker.UpdateResult{App: a, HasUpdate: true, Source: "brew", CurrentVersion: a.Version, LatestVersion: "1.1.0"}
	autoUpdateAfterNotify(t.Context(), cfg, []*checker.UpdateResult{r})
	if !r.HasUpdate || len(runner.installs) != 0 {
		t.Fatal("overlapping automatic installs")
	}
	assertNoInstall(t, n)
}

func TestManualUpdateWaitsOnlyForMatchingRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := &menubarApp{retryID: "chat", retryDone: make(chan struct{})}
		if !m.beginUpdate([]string{"mail"}) {
			t.Fatal("unrelated manual update blocked")
		}
		m.finishUpdate()
		started := make(chan bool, 1)
		go func() { started <- m.beginUpdate([]string{"mail", "chat"}) }()
		synctest.Wait()
		if len(started) != 0 {
			t.Fatal("manual update overlapped a retry")
		}
		close(m.retryDone)
		if !<-started {
			t.Fatal("lost manual update after retry")
		}
	})
}

func TestDeferredFailureDoesNotReopenAndRecordsGenuineError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	for _, source := range []string{"github", "mas", "brew"} {
		t.Run(source, func(t *testing.T) {
			cfg := &config.Config{YOLOMode: true}
			_, _, _, apps := setupSelectorUpdate(t, cfg)
			a := apps[0]
			a.Path = filepath.Join(t.TempDir(), "Chat.app")
			a.MASID = "42"
			writeFakeAppPlist(t, a.Path, a.BundleID, a.Version)
			runner := &yoloRunner{MultiMockCmdRunner: checker.MultiMockCmdRunner{Responses: map[string]checker.MockResponse{
				"brew upgrade --cask --no-quit microsoft-teams": {Err: errors.New("unavailable")},
			}}}
			newRunner = func() checker.CmdRunner { return runner }
			n := &recordingNotifier{}
			useNotifier(t, n)
			r := &checker.UpdateResult{App: a, HasUpdate: true, Source: source, CurrentVersion: a.Version, LatestVersion: "1.1.0", DownloadURL: srv.URL + "/Chat.dmg"}
			batch := backgroundBatch{waiting: make(deferredUpdates), retryAfterQuit: true}
			batch.apply(t.Context(), cfg, []*checker.UpdateResult{r})
			if d := batch.waiting[r]; !r.HasUpdate || (d != nil && d.pid > 0) {
				t.Fatal("failed attempt must stay pending until a fresh check")
			}
			for _, call := range runner.calls {
				if !strings.HasPrefix(call, "brew upgrade --cask --no-quit ") && call != "mas upgrade 42" {
					t.Fatalf("unexpected command %q", call)
				}
			}
			if source == "mas" {
				assertNoInstall(t, n)
				return
			}
			entries, err := history.List(history.DefaultPath())
			if err != nil || len(entries) != 1 || entries[0].Success || len(n.notices) != 1 {
				t.Fatalf("expected 1 durable failure entry and 1 notice, got entries=%+v notices=%+v err=%v", entries, n.notices, err)
			}
		})
	}
}
