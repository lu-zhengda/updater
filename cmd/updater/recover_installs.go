package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/lu-zhengda/updater/internal/installer"
	"github.com/mattn/go-isatty"
)

func recoverInstalls(ctx context.Context) {
	records, err := filepath.Glob(filepath.Join(installer.InstallsDir(), "*.json"))
	if err != nil || len(records) == 0 {
		return
	}
	ensurePath()
	for _, r := range installer.Recover(ctx, newRunner()) {
		title, body := "Restored "+r.Name, "Its update didn’t finish."
		if !r.Restored {
			title, body = "Couldn’t restore "+r.Name, "Reinstall "+r.Name+"."
		}
		if r.Cask != "" {
			body = "Run “brew reinstall --cask " + r.Cask + "”."
		}
		_, _ = fmt.Fprintf(os.Stderr, "%s. %s\n", title, body)
		if r.Err != nil {
			_, _ = fmt.Fprintf(os.Stderr, "  %s: %v\n", r.Path, r.Err)
		}
		if !isatty.IsTerminal(os.Stderr.Fd()) {
			notifyUser(ctx, title, "", body)
		}
	}
}
