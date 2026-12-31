package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/lu-zhengda/updater/internal/useragent"
	"github.com/mattn/go-isatty"
	"github.com/spf13/cobra"
)

// Set via -ldflags at build time (-X main.version=...). Also mirrored onto
// useragent.Version so outbound HTTP requests carry the same build version.
var version = "dev"

func init() {
	if useragent.Version == "dev" && version != "dev" {
		useragent.Version = version
	} else if version == "dev" && useragent.Version != "dev" {
		version = useragent.Version
	} else if version != "dev" {
		useragent.Version = version
	}
	rootCmd.Version = version
}

var rootCmd = &cobra.Command{
	Use:               "updater",
	Short:             "macOS app update manager",
	Long:              "Discover installed macOS apps, check for updates, and update them from multiple sources.",
	Version:           version,
	CompletionOptions: cobra.CompletionOptions{},
	// Launch TUI when invoked with no subcommand.
	RunE: runUI,
}

// runningFromAppBundle reports whether this process was launched from inside
// a macOS .app bundle (Updater.app) rather than as a plain CLI binary.
func runningFromAppBundle() bool {
	exe, err := os.Executable()
	return err == nil && strings.Contains(exe, ".app/Contents/MacOS/")
}

func main() {
	// A killed `brew upgrade` can remove Updater.app. The next launch restores
	// the ditto backup when that backup is still beside the app, and removes
	// stage directories that recovery does not need.
	recoverLauncherBundle()

	// Launched as Updater.app (Finder, `open`, login item): run the menu bar
	// app. In a terminal (stdin is a TTY) the same bundle binary keeps its
	// CLI/TUI behavior, so "Open Terminal UI" can exec it. LaunchServices may
	// pass a legacy -psn_* process serial argument; treat that as no args.
	if runningFromAppBundle() && !isatty.IsTerminal(os.Stdin.Fd()) &&
		(len(os.Args) <= 1 || strings.HasPrefix(os.Args[1], "-psn")) {
		if err := runMenubarApp(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	if err := rootCmd.Execute(); err != nil {
		if failure, ok := err.(*appCheckFailure); ok {
			os.Exit(failure.code)
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
