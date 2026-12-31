package checker

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"

	"github.com/lu-zhengda/updater/internal/app"
)

// ErrOpenedExternally is returned by executeUpdate when the update action
// opens an external app or settings pane instead of performing the update directly.
var ErrOpenedExternally = errors.New("opened externally")

// ErrUpdateScheduled means a detached helper owns the update and its history.
var ErrUpdateScheduled = errors.New("self-update started; Updater will restart when ready")

// UpdateResult holds the outcome of checking a single app for updates.
type UpdateResult struct {
	App              *app.App
	Source           string
	CurrentVersion   string
	LatestVersion    string
	DownloadURL      string
	DownloadDigest   string // optional "sha256:<hex>" or "sha512:<base64>"
	InstallerPackage string // optional bare .pkg filename inside a DMG
	ReleaseNotes     string
	NativeUpgrade    bool // offers replacing an Intel-only app with an ARM-capable build
	HasUpdate        bool
	IsMajorUpdate    bool // true when latest has a higher major version
	StaleSource      bool // true when the source's latest is older than installed
	Error            error
	failureReason    string
	Unverified       bool // the source failed; HasUpdate false is not an answer
	// Explicit override provenance is copied from the checked app when present.
	SourceOverrideActive bool
	SourceOverrideKind   string
}

// Failed reports that the check did not learn whether an update exists.
func (r *UpdateResult) Failed() bool {
	return r.Error != nil || r.Unverified
}

// Checker is implemented by each update source (Sparkle, Brew, MAS, GitHub).
type Checker interface {
	Name() string
	CanCheck(a *app.App) bool
	Check(ctx context.Context, a *app.App) (*UpdateResult, error)
}

// CmdRunner abstracts shell command execution for testability.
type CmdRunner interface {
	Run(ctx context.Context, name string, args ...string) ([]byte, error)
}

// RealCmdRunner executes real shell commands.
type RealCmdRunner struct{}

// Run returns stdout and captures stderr in ExitError without displaying it.
func (r *RealCmdRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	if name == "brew" && Diagnostic(ctx) {
		cmd.Env = append(cmd.Environ(), "HOMEBREW_NO_AUTO_UPDATE=1")
	}
	if f, ok := ctx.Value(inheritedFile{}).(*os.File); ok {
		cmd.ExtraFiles = []*os.File{f}
	}
	return cmd.Output()
}

type inheritedFile struct{}

// WithInheritedFile returns a context whose commands inherit f. A lock on f then
// lasts until they, and the children that keep the descriptor, exit.
func WithInheritedFile(ctx context.Context, f *os.File) context.Context {
	return context.WithValue(ctx, inheritedFile{}, f)
}

// MockCmdRunner returns canned responses for testing.
type MockCmdRunner struct {
	Output []byte
	Err    error
}

// Run returns the pre-configured output and error.
func (m *MockCmdRunner) Run(_ context.Context, _ string, _ ...string) ([]byte, error) {
	return m.Output, m.Err
}

// MultiMockCmdRunner returns different responses based on the command.
// Keys are "name arg1 arg2 ..." strings.
type MultiMockCmdRunner struct {
	Responses map[string]MockResponse
}

// MockResponse holds a single command's output and error.
type MockResponse struct {
	Output []byte
	Err    error
}

// Run looks up the command key and returns its pre-configured response.
// Falls back to empty output and nil error if no match is found.
func (m *MultiMockCmdRunner) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	key := name
	if len(args) > 0 {
		key = name + " " + strings.Join(args, " ")
	}
	if resp, ok := m.Responses[key]; ok {
		return resp.Output, resp.Err
	}
	return nil, nil
}
