package installer

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"howett.net/plist"
)

type diskImage struct {
	Path     string `plist:"image-path"`
	Entities []struct {
		Device  string `plist:"dev-entry"`
		Content string `plist:"content-hint"`
		Mount   string `plist:"mount-point"`
	} `plist:"system-entities"`
}

func (image diskImage) paths() (mount, target string) {
	for _, entity := range image.Entities {
		if mount == "" && entity.Mount != "" {
			mount = entity.Mount
		}
		if strings.HasSuffix(entity.Content, "_partition_scheme") && entity.Device != "" {
			target = entity.Device
		} else if number, ok := strings.CutPrefix(entity.Device, "/dev/disk"); ok && target == "" {
			if _, err := strconv.ParseUint(number, 10, 32); err == nil {
				target = entity.Device
			}
		}
	}
	if target == "" {
		target = mount
	}
	return mount, target
}

func attachmentPaths(data []byte) (string, string) {
	var image diskImage
	if _, err := plist.Unmarshal(data, &image); err != nil {
		return "", ""
	}
	return image.paths()
}

func (inst *Installer) cleanupPartialAttach(ctx context.Context, dmgPath, target string) error {
	if target != "" {
		return inst.detachDMG(ctx, target)
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	output, err := inst.runner.Run(cleanup, "hdiutil", "info", "-plist")
	if err != nil {
		return fmt.Errorf("failed to check for a partial mount: %w", err)
	}
	var info struct {
		Images []diskImage `plist:"images"`
	}
	if _, err := plist.Unmarshal(output, &info); err != nil {
		return fmt.Errorf("failed to read disk image inventory: %w", err)
	}
	source, err := os.Stat(dmgPath)
	if err != nil {
		return err
	}
	for _, image := range info.Images {
		file, err := os.Stat(image.Path)
		if err != nil || !os.SameFile(source, file) {
			continue
		}
		_, device := image.paths()
		if device == "" {
			return fmt.Errorf("attached disk image has no detach target")
		}
		return inst.detachDMG(ctx, device)
	}
	return nil
}
