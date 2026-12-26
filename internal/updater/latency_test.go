package updater

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/lu-zhengda/updater/internal/app"
	"github.com/lu-zhengda/updater/internal/checker"
)

type lookupProbe struct {
	calls   atomic.Int32
	release chan struct{}
}

func (r *lookupProbe) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	if args[0] != "outdated" {
		return nil, errors.New("unexpected command")
	}
	r.calls.Add(1)
	if r.release != nil {
		<-r.release
	} else {
		time.Sleep(time.Second)
	}
	if name == "brew" {
		return []byte("[]"), nil
	}
	return []byte("{}"), nil
}

func TestSharedLookupLeavesCapacity(t *testing.T) {
	t.Setenv("HOMEBREW_NO_AUTO_UPDATE", "1")
	for _, pkg := range []app.App{
		{Source: app.SourceBrew, InstalledViaBrew: true, CaskName: "test"},
		{Source: app.SourceBrewFormula, FormulaName: "test"},
		{Source: app.SourceNpm, NpmPackage: "test"},
		{Source: app.SourcePnpm, PnpmPackage: "test"},
	} {
		t.Run(string(pkg.Source), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				runner := &lookupProbe{release: make(chan struct{})}
				first, second := pkg, pkg
				independent := &app.App{Source: app.SourceSetapp}
				launch := make(chan struct{})
				other := &mockChecker{name: "managed", canCheck: func(*app.App) bool { <-launch; return true }, result: &checker.UpdateResult{App: independent, Source: "managed"}}
				checks := BuildCheckers(runner, "")
				checks[slices.IndexFunc(checks, func(c checker.Checker) bool { return c.Name() == "managed" })] = other
				var completed atomic.Bool
				done := make(chan []*checker.UpdateResult, 1)
				go func() {
					done <- CheckAllProgress(t.Context(), []*app.App{&first, &second, independent}, checks, 2, func(r *checker.UpdateResult) {
						if r.App == independent {
							completed.Store(true)
						}
					})
				}()
				synctest.Wait()
				close(launch)
				synctest.Wait()
				if !completed.Load() {
					t.Error("independent check stalled behind one shared command")
				}
				close(runner.release)
				results := <-done
				if len(results) != 3 || runner.calls.Load() != 1 {
					t.Fatalf("results=%d shared commands=%d", len(results), runner.calls.Load())
				}
				for _, r := range results {
					if r.Failed() {
						t.Fatalf("check failed: %v", r.Error)
					}
				}
			})
		})
	}
}

type inventoryProbe struct{}

func (inventoryProbe) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	time.Sleep(time.Second)
	switch name {
	case "npm":
		return []byte(`{"dependencies":{"one":{"version":"1.0"}}}`), nil
	case "cargo":
		return []byte("two v2.0.0:\n    two\n"), nil
	default:
		return nil, errors.New("offline")
	}
}

func TestIndependentInventoriesOverlapInSourceOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		var warnings []string
		apps := discoverPackages(t.Context(), inventoryProbe{}, func(source string, _ error) { warnings = append(warnings, source) })
		if elapsed := time.Since(start); elapsed != time.Second {
			t.Errorf("independent commands took %s of virtual time", elapsed)
		}
		if len(apps) != 2 || apps[0].Name != "one" || apps[1].Name != "two" {
			t.Errorf("unexpected inventory: %+v", apps)
		}
		if !slices.Equal(warnings, []string{BrewFormulaeInventory, BrewCLICaskInventory, "pnpm packages", "pipx applications", "uv tools"}) {
			t.Errorf("warnings: %v", warnings)
		}
	})
}

func TestSharedLookupRespectsScanLimit(t *testing.T) {
	t.Setenv("HOMEBREW_NO_AUTO_UPDATE", "1")
	for limit := 1; limit <= 4; limit++ {
		synctest.Test(t, func(t *testing.T) {
			var apps []*app.App
			for range 8 {
				apps = append(apps,
					&app.App{Source: app.SourceBrew, CaskName: "test", InstalledViaBrew: true},
					&app.App{Source: app.SourceBrewFormula, FormulaName: "test"},
					&app.App{Source: app.SourceNpm, NpmPackage: "test"},
					&app.App{Source: app.SourcePnpm, PnpmPackage: "test"})
			}
			start := time.Now()
			runner := &lookupProbe{}
			results := CheckAll(t.Context(), apps, BuildCheckers(runner, ""), limit)
			want := time.Duration((4+limit-1)/limit) * time.Second
			if elapsed := time.Since(start); elapsed != want || len(results) != len(apps) || runner.calls.Load() != 4 {
				t.Fatalf("limit=%d: %d results, %d calls, virtual time %v, want %v", limit, len(results), runner.calls.Load(), elapsed, want)
			}
		})
	}
}
