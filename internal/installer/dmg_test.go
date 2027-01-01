package installer

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lu-zhengda/updater/internal/checker"
	"howett.net/plist"
)

func TestDiskImageAttachmentPaths(t *testing.T) {
	const mount = "/Volumes/Example & Tools"
	volume := map[string]string{"mount-point": mount, "dev-entry": "/dev/disk9s1"}
	disk := map[string]string{"content-hint": "GUID_partition_scheme", "dev-entry": "/dev/disk9"}
	for _, format := range []int{plist.XMLFormat, plist.BinaryFormat} {
		for _, entities := range [][]map[string]string{{volume, disk}, {disk, volume}} {
			data, err := plist.Marshal(map[string]any{"system-entities": entities, "other": "/Volumes/Unrelated"}, format)
			if err != nil {
				t.Fatal(err)
			}
			if path, target := attachmentPaths(data); path != mount || target != "/dev/disk9" {
				t.Fatalf("mount=%q target=%q", path, target)
			}
		}
	}
}

func TestPartialAttachCleanup(t *testing.T) {
	for _, mode := range []string{"install", "inspect"} {
		for _, state := range []string{"disk only", "plain disk", "truncated plain disk", "truncated", "unattached"} {
			t.Run(mode+"/"+state, func(t *testing.T) {
				dir := t.TempDir()
				image, other := filepath.Join(dir, "sample.dmg"), filepath.Join(dir, "other.dmg")
				for _, path := range []string{image, other} {
					if err := os.WriteFile(path, nil, 0600); err != nil {
						t.Fatal(err)
					}
				}
				disk := func(path, device string) map[string]any {
					return map[string]any{"image-path": path, "system-entities": []map[string]string{{"content-hint": "GUID_partition_scheme", "dev-entry": device}}}
				}
				target := disk(image, "/dev/disk9")
				if state == "plain disk" || state == "truncated plain disk" {
					target["system-entities"] = []map[string]string{{"dev-entry": "/dev/disk9", "volume-kind": "hfs"}}
				}
				images := []map[string]any{disk(other, "/dev/disk8")}
				if state != "unattached" {
					images = append(images, target)
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				var detached []string
				runner := bundleVersionRunner(func(runCtx context.Context, name string, args ...string) ([]byte, error) {
					if name != "hdiutil" || runCtx.Err() != nil {
						t.Fatalf("unexpected command or canceled cleanup: %s", name)
					}
					switch args[0] {
					case "attach":
						cancel()
						if state == "disk only" || state == "plain disk" {
							data, err := plist.Marshal(target, plist.XMLFormat)
							if err != nil {
								t.Fatal(err)
							}
							return data, context.Canceled
						}
						return []byte("<plist><dict>"), context.Canceled
					case "info":
						if state == "disk only" {
							t.Fatal("already have the disk device")
						}
						return plist.Marshal(map[string]any{"images": images}, plist.XMLFormat)
					case "detach":
						detached = append(detached, args[1])
						return nil, nil
					default:
						t.Fatalf("unexpected command %s", args[0])
						return nil, nil
					}
				})
				inst := New(runner, nil)
				var err error
				if mode == "install" {
					err = inst.installDMG(ctx, image, filepath.Join(dir, "Sample.app"), "Sample", "", nil)
				} else {
					_, err = inst.readDMGBundleVersion(ctx, image, "org.example.sample")
				}
				var want []string
				if state != "unattached" {
					want = []string{"/dev/disk9"}
				}
				if !errors.Is(err, context.Canceled) || !slices.Equal(detached, want) {
					t.Fatalf("error=%v detached=%v want=%v", err, detached, want)
				}
			})
		}
	}
}

func TestPersistentDetachFailureStopsInstall(t *testing.T) {
	old := dmgDetachRetryDelay
	dmgDetachRetryDelay = 0
	t.Cleanup(func() { dmgDetachRetryDelay = old })
	for _, name := range []string{"Sample.pkg", "Sample.app"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			dst := filepath.Join(root, "Sample.app")
			if err := os.Mkdir(dst, 0700); err != nil {
				t.Fatal(err)
			}
			busy := errors.New("device busy")
			attempts := 0
			runner := bundleVersionRunner(func(_ context.Context, cmd string, args ...string) ([]byte, error) {
				switch cmd {
				case "hdiutil":
					if args[0] == "attach" {
						return mountPlist(t, "/Volumes/Sample"), nil
					}
					attempts++
					return nil, busy
				case "ls":
					return []byte(name), nil
				case "cp":
					return nil, nil
				default:
					t.Fatalf("continued after failed detach: %s", cmd)
					return nil, nil
				}
			})
			err := New(runner, nil).installDMG(t.Context(), "sample.dmg", dst, "Sample", "", nil)
			if !errors.Is(err, busy) || attempts != 4 || MayRequireRollback(err) {
				t.Fatalf("err=%v attempts=%d", err, attempts)
			}
			if entries, err := os.ReadDir(root); err != nil || len(entries) != 1 || entries[0].Name() != "Sample.app" {
				t.Fatal("staging changed the install directory")
			}
		})
	}
}

func TestDetachImageRetries(t *testing.T) {
	const plain, force = "detach /dev/disk9 -quiet", "detach /dev/disk9 -force -quiet"
	for _, tc := range []struct {
		name     string
		failures int
		exit     int
		plain    int
		force    int
		wantErr  bool
	}{
		{"free", 0, 16, 1, 0, false},
		{"busy twice", 2, 16, 3, 0, false},
		{"busy until forced", 3, 16, 3, 1, false},
		{"busy while forced", 5, 16, 3, 3, false},
		{"always busy", 99, 16, 3, 4, true},
		{"forced detach fails for another reason", 99, 1, 3, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			log := filepath.Join(dir, "calls")
			script := fmt.Sprintf("#!/bin/sh\necho \"$*\" >>'%s'\n[ \"$(wc -l <'%s')\" -gt %d ] || exit %d\n", log, log, tc.failures, tc.exit)
			if err := os.WriteFile(filepath.Join(dir, "hdiutil"), []byte(script), 0o700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", dir+":/usr/bin:/bin")
			err := detachImage(t.Context(), &checker.RealCmdRunner{}, "/dev/disk9", 0)
			if (err != nil) != tc.wantErr {
				t.Errorf("error = %v, want error %t", err, tc.wantErr)
			}
			data, err := os.ReadFile(log)
			if err != nil {
				t.Fatal(err)
			}
			want := slices.Concat(slices.Repeat([]string{plain}, tc.plain), slices.Repeat([]string{force}, tc.force))
			if got := strings.Split(strings.TrimSpace(string(data)), "\n"); !slices.Equal(got, want) {
				t.Errorf("calls = %q, want %q", got, want)
			}
		})
	}
}

func TestDetachImageStopsWaitingWhenCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	busy := errors.New("Resource busy")
	calls := 0
	runner := bundleVersionRunner(func(context.Context, string, ...string) ([]byte, error) {
		calls++
		cancel()
		return nil, busy
	})
	if err := detachImage(ctx, runner, "/dev/disk9", time.Hour); !errors.Is(err, busy) || !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("err=%v calls=%d", err, calls)
	}
}

func TestDetachImageErrorWhenTimeRunsOut(t *testing.T) {
	for _, tc := range []struct {
		name, second string
		wantBusy     bool
		wantErr      string
	}{
		{"interrupted try keeps the busy answer", "exec sleep 30", true, "exit status 16"},
		{"finished try reports its own failure", "sleep 2 & exit 1", false, "exit status 1"},
		{"try ended by another signal reports it", "sleep 2 & kill -TERM $$", false, "signal: terminated"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			second := filepath.Join(dir, "second")
			script := fmt.Sprintf("#!/bin/sh\n[ -e '%s' ] || { touch '%s'; exit 16; }\ntouch '%s.started'\n%s\n", second, second, second, tc.second)
			if err := os.WriteFile(filepath.Join(dir, "hdiutil"), []byte(script), 0o700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", dir+":/usr/bin:/bin")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			real := &checker.RealCmdRunner{}
			calls := 0
			runner := bundleVersionRunner(func(ctx context.Context, name string, args ...string) ([]byte, error) {
				if calls++; calls == 2 {
					go func() {
						for !exists(second + ".started") {
							time.Sleep(5 * time.Millisecond)
						}
						time.Sleep(500 * time.Millisecond)
						cancel()
					}()
				}
				return real.Run(ctx, name, args...)
			})
			err := detachImage(ctx, runner, "/dev/disk9", time.Millisecond)
			if err == nil || ctx.Err() == nil || calls != 2 || detachBusy(err) != tc.wantBusy {
				t.Fatalf("err=%v busy=%t calls=%d, want busy %t", err, detachBusy(err), calls, tc.wantBusy)
			}
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.Error() != tc.wantErr {
				t.Fatalf("err=%v, want %s", err, tc.wantErr)
			}
		})
	}
}
