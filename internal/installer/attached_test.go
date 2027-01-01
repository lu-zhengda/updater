package installer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lu-zhengda/updater/internal/checker"
	"howett.net/plist"
)

const leaveEnv = "UPDATER_LEAVE_IMAGE"

var heldImages sync.Map

type attachedImage struct {
	Path     string `plist:"image-path"`
	Entities []struct {
		Device string `plist:"dev-entry"`
	} `plist:"system-entities"`
}

func attachedImages(dir string) ([]attachedImage, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/bin/hdiutil", "info", "-plist").Output()
	if err != nil {
		return nil, fmt.Errorf("hdiutil info: %w", err)
	}
	var info struct {
		Images []attachedImage `plist:"images"`
	}
	if _, err := plist.Unmarshal(out, &info); err != nil {
		return nil, fmt.Errorf("decode hdiutil info: %w", err)
	}
	var found []attachedImage
	for _, image := range info.Images {
		if strings.HasPrefix(image.Path, "/var/") {
			image.Path = "/private" + image.Path
		}
		if strings.HasPrefix(image.Path, dir+"/") {
			found = append(found, image)
		}
	}
	return found, nil
}

func requireNoImages(dir string) error {
	if runtime.GOOS != "darwin" {
		return nil
	}
	images, err := attachedImages(dir)
	if err != nil {
		return err
	}
	var left []error
	for _, image := range images {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		detachErr := errors.New("no device")
		if len(image.Entities) > 0 {
			detachErr = detachImage(ctx, &checker.RealCmdRunner{}, image.Entities[0].Device, time.Second)
		}
		cancel()
		if _, held := heldImages.Load(image.Path); held {
			_, _ = fmt.Fprintf(os.Stderr, "another process held %s attached; detach now: %v\n", image.Path, detachErr)
			continue
		}
		left = append(left, fmt.Errorf("a test left %s attached; detach now: %v", image.Path, detachErr))
	}
	return errors.Join(left...)
}

func plainImage(t *testing.T, source string) string {
	t.Helper()
	image := filepath.Join(t.TempDir(), "plain.dmg")
	hdiutilOnce(t, "makehybrid", "-quiet", "-hfs", "-hfs-volume-name", "Updater version test", "-o", image, source)
	return image
}

func hdiutilOnce(t *testing.T, args ...string) {
	t.Helper()
	if out, err := exec.Command("/usr/bin/hdiutil", args...).CombinedOutput(); err != nil {
		t.Fatalf("hdiutil %s: %s: %v", args[0], out, err)
	}
}

func TestLeaveImageAttached(t *testing.T) {
	if os.Getenv(leaveEnv) == "" {
		t.Skip("runs only under TestRunFailsWhenImageStaysAttached")
	}
	hdiutilOnce(t, "attach", "-nomount", plainImage(t, t.TempDir()))
}

func TestRunFailsWhenImageStaysAttached(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("disk images require macOS")
	}
	t.Parallel()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestLeaveImageAttached$")
	cmd.Env = append(os.Environ(), leaveEnv+"=1", "TMPDIR="+root)
	out, err := cmd.CombinedOutput()
	if exit, ok := errors.AsType[*exec.ExitError](err); !ok || exit.ExitCode() != 1 {
		t.Errorf("run that left an image attached: %v, want exit status 1", err)
	}
	if !bytes.Contains(out, []byte("PASS\n")) || !bytes.Contains(out, []byte("a test left "+root)) {
		t.Errorf("output does not name the image:\n%s", out)
	}
	if images, err := attachedImages(root); err != nil || len(images) != 0 {
		t.Errorf("still attached: %+v, %v", images, err)
	}
}
