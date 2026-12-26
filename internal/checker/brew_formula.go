package checker

import (
	"context"
	"fmt"
	"path"
	"strings"

	"github.com/lu-zhengda/updater/internal/app"
)

// BrewFormulaChecker checks for Homebrew formula updates.
type BrewFormulaChecker struct{ brewOutdated }

// NewBrewFormulaChecker creates a new BrewFormulaChecker with the given command runner.
// If runner is nil, a RealCmdRunner is used.
func NewBrewFormulaChecker(runner CmdRunner) *BrewFormulaChecker {
	if runner == nil {
		runner = &RealCmdRunner{}
	}
	return &BrewFormulaChecker{brewOutdated{runner: runner}}
}

// Name returns the checker's display name.
func (b *BrewFormulaChecker) Name() string {
	return "formula"
}

// CanCheck returns true if the app is a brew formula.
func (b *BrewFormulaChecker) CanCheck(a *app.App) bool {
	return a.FormulaName != "" && a.Source == app.SourceBrewFormula
}

// Check looks up the app's formula in the cached outdated list.
func (b *BrewFormulaChecker) Check(ctx context.Context, a *app.App) (*UpdateResult, error) {
	if a.FormulaName == "" {
		return nil, fmt.Errorf("failed to check formula update: no formula name for %s", a.Name)
	}

	return b.check(ctx, a, b.Name(), a.FormulaName)
}

// ListInstalledFormulae maps qualified formula names to installed versions.
func ListInstalledFormulae(ctx context.Context, runner CmdRunner) (map[string]string, error) {
	output, err := runner.Run(ctx, "brew", "list", "--formula", "--versions")
	if err != nil {
		return nil, fmt.Errorf("failed to run brew list --formula --versions: %w", err)
	}

	formulae := make(map[string]string)
	for _, line := range strings.Split(string(output), "\n") {
		// Format: "name version [version...]". Keep the last listed version.
		parts := strings.Fields(line)
		if len(parts) >= 2 {
			formulae[parts[0]] = parts[len(parts)-1]
		}
	}

	// Homebrew reports tap names from the installed kegs, but disallows
	// --full-name and --versions in the same invocation.
	names, err := runner.Run(ctx, "brew", "list", "--formula", "--full-name")
	if err != nil {
		return nil, fmt.Errorf("failed to run brew list --formula --full-name: %w", err)
	}
	for _, fullName := range strings.Fields(string(names)) {
		name := path.Base(fullName)
		if installed, ok := formulae[name]; ok && name != fullName {
			delete(formulae, name)
			formulae[fullName] = installed
		}
	}
	return formulae, nil
}
