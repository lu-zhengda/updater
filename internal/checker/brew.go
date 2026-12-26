package checker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"github.com/lu-zhengda/updater/internal/app"
	"github.com/lu-zhengda/updater/internal/version"
)

type brewOutdatedItem struct {
	Name           string `json:"name"`
	CurrentVersion string `json:"current_version"`
}

type brewOutdated struct {
	runner CmdRunner
	cask   bool
	once   sync.Once
	items  []brewOutdatedItem
	err    error
}

// BrewChecker checks for Homebrew Cask updates.
type BrewChecker struct{ brewOutdated }

// NewBrewChecker creates a new BrewChecker with the given command runner.
// If runner is nil, a RealCmdRunner is used.
func NewBrewChecker(runner CmdRunner) *BrewChecker {
	if runner == nil {
		runner = &RealCmdRunner{}
	}
	return &BrewChecker{brewOutdated{runner: runner, cask: true}}
}

// Name returns the checker's display name.
func (b *BrewChecker) Name() string {
	return "brew"
}

// CanCheck returns true if the app was installed via brew and has a cask name.
func (b *BrewChecker) CanCheck(a *app.App) bool {
	return a.CaskName != "" && a.InstalledViaBrew
}

// Check runs `brew outdated --cask --greedy --json` once per checker and looks for the app's cask.
func (b *BrewChecker) Check(ctx context.Context, a *app.App) (*UpdateResult, error) {
	if a.CaskName == "" {
		return nil, fmt.Errorf("failed to check brew update: no cask name for %s", a.Name)
	}

	return b.check(ctx, a, b.Name(), a.CaskName)
}

// LoadOutdated reads the shared Homebrew inventory once per scan.
func (b *brewOutdated) LoadOutdated(ctx context.Context) {
	b.once.Do(func() {
		args := []string{"outdated", "--formula", "--json"}
		if b.cask {
			args = []string{"outdated", "--cask", "--greedy", "--json"}
		}
		output, err := b.runner.Run(ctx, "brew", args...)
		if err != nil {
			b.err = fmt.Errorf("failed to run brew outdated: %w", err)
			return
		}
		b.items, b.err = parseBrewOutdated(output, b.cask)
	})
}

func (b *brewOutdated) check(ctx context.Context, a *app.App, source, name string) (*UpdateResult, error) {
	b.LoadOutdated(ctx)
	cask := b.cask
	if b.err != nil {
		return nil, b.err
	}
	result := &UpdateResult{App: a, Source: source, CurrentVersion: a.Version, LatestVersion: a.Version}
	var latest string
	var ambiguous bool
	for _, item := range b.items {
		if item.Name == name {
			latest, ambiguous = item.CurrentVersion, false
			break
		}
		if cask && (item.Name == path.Base(name) || path.Base(item.Name) == name) {
			ambiguous = latest != ""
			latest = item.CurrentVersion
		}
	}
	if ambiguous {
		return nil, fmt.Errorf("multiple outdated casks match %q", name)
	}
	if latest != "" {
		result.LatestVersion = latest
		result.HasUpdate = version.IsNewer(a.Version, latest) || cask && a.IsBrewCLICask()
		result.IsMajorUpdate = version.IsMajorUpgrade(a.Version, latest)
	}
	return result, nil
}

func parseBrewOutdated(data []byte, cask bool) ([]brewOutdatedItem, error) {
	var items []brewOutdatedItem
	if err := json.Unmarshal(data, &items); err != nil {
		var wrapper struct {
			Formulae []brewOutdatedItem `json:"formulae"`
			Casks    []brewOutdatedItem `json:"casks"`
		}
		if err := json.Unmarshal(data, &wrapper); err != nil {
			return nil, fmt.Errorf("failed to parse brew outdated output: %w", err)
		}
		items = wrapper.Formulae
		if cask {
			items = wrapper.Casks
		}
	}
	if items == nil {
		return nil, errors.New("missing list in brew outdated output")
	}
	for _, item := range items {
		if strings.TrimSpace(item.Name) == "" || strings.TrimSpace(item.CurrentVersion) == "" {
			return nil, errors.New("missing name or version in brew outdated output")
		}
	}
	return items, nil
}

// ErrCaskroomIncomplete means at least one Caskroom entry could not be read.
// The map still contains every app artifact that could be resolved.
var ErrCaskroomIncomplete = errors.New("homebrew caskroom could not be read completely")

// InstalledCaskApps maps the resolved paths of installed cask app artifacts to their tokens.
// Homebrew moves an app to its install location and leaves a symlink at the staged
// source, which is <token>/<version>/<app>.app or a nested source such as
// <token>/<version>/Payload/<app>.app. A readable app is recorded even when another
// entry cannot be read; that partial result returns ErrCaskroomIncomplete.
func InstalledCaskApps(ctx context.Context, runner CmdRunner) (map[string]string, error) {
	output, err := runner.Run(ctx, "brew", "--caskroom")
	if err != nil {
		return nil, fmt.Errorf("failed to locate Homebrew Caskroom: %w", err)
	}
	root := strings.TrimSpace(string(output))
	if root == "" {
		return nil, nil
	}
	if !filepath.IsAbs(root) {
		return nil, fmt.Errorf("invalid Homebrew Caskroom path %q", root)
	}
	casks := make(map[string]string)
	var incomplete bool
	err = fs.WalkDir(os.DirFS(root), ".", func(rel string, entry fs.DirEntry, err error) error {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if err != nil {
			if rel == "." && errors.Is(err, fs.ErrNotExist) {
				return fs.SkipAll
			}
			if rel == "." {
				return err
			}
			incomplete = true
			return nil
		}
		name := entry.Name()
		if rel != "." && strings.HasPrefix(name, ".") {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		depth := strings.Count(rel, "/")
		if depth >= 2 && filepath.Ext(name) == ".app" {
			resolved, evalErr := filepath.EvalSymlinks(filepath.Join(root, rel))
			if evalErr != nil && !errors.Is(evalErr, fs.ErrNotExist) {
				incomplete = true
			}
			if evalErr == nil {
				token, _, _ := strings.Cut(rel, "/")
				if previous, ok := casks[resolved]; ok && previous != token {
					token = ""
				}
				casks[resolved] = token
			}
			// Helper apps live inside the bundle. They are not separate installs.
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		// A version directory can contain a couple of container folders before the app.
		if entry.IsDir() && depth >= 5 {
			return fs.SkipDir
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to inspect Homebrew Caskroom: %w", err)
	}
	if incomplete {
		return casks, fmt.Errorf("failed to inspect Homebrew Caskroom: %w", ErrCaskroomIncomplete)
	}
	return casks, nil
}
