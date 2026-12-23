package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/lu-zhengda/updater/internal/installer"
	"github.com/mattn/go-isatty"
)

var (
	recoverLimit = 2 * time.Minute
	recoverRetry = time.Minute
	recoverWaits atomic.Bool
)

func recoverUntilIdle() {
	if !recoverInstalls(context.Background()) || !recoverWaits.CompareAndSwap(false, true) {
		return
	}
	go func() {
		for busy := true; busy; busy = recoverInstalls(context.Background()) {
			time.Sleep(recoverRetry)
		}
		recoverWaits.Store(false)
	}()
}

func recoverInstalls(ctx context.Context) (busy bool) {
	records, err := filepath.Glob(filepath.Join(installer.InstallsDir(), "*.json"))
	if err != nil || len(records) == 0 {
		return false
	}
	ensurePath()
	limited, cancel := context.WithTimeout(ctx, recoverLimit)
	defer cancel()
	recovered, busy := installer.Recover(limited, newRunner())
	for _, r := range recovered {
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
	return busy
}
