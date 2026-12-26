package installer

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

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
