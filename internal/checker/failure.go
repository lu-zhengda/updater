package checker

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"net"
	"os/exec"
	"strings"
)

type httpStatusError int

func (s httpStatusError) Error() string { return fmt.Sprintf("status %d", int(s)) }

func (r *UpdateResult) FailureReason() string {
	if r.failureReason != "" {
		return r.failureReason
	}
	if r.Source == "mas" && r.Error == nil {
		return "Lookup unavailable"
	}
	return failureReason(r.Error)
}

func failureReason(err error) string {
	var status httpStatusError
	var network net.Error
	var xmlError *xml.SyntaxError
	var jsonError *json.SyntaxError
	var command *exec.ExitError
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &network) && network.Timeout():
		return "Timed out"
	case errors.Is(err, context.Canceled):
		return "Check canceled"
	case errors.As(err, &status):
		return fmt.Sprintf("HTTP %d", int(status))
	case errors.Is(err, ErrGitHubReleaseNotFound):
		return "Release not found"
	case errors.As(err, &xmlError), errors.As(err, &jsonError):
		return "Invalid update data"
	case network != nil:
		return "Connection failed"
	case errors.Is(err, exec.ErrNotFound):
		return "Tool not installed"
	case errors.As(err, &command):
		return "Command failed"
	case err != nil && strings.Contains(err.Error(), "source(s) returned stale data"):
		return "Outdated feed"
	case err != nil && strings.HasPrefix(err.Error(), "no checker could provide"):
		return "No update source"
	case err != nil && (strings.HasPrefix(err.Error(), "failed to parse") || strings.HasPrefix(err.Error(), "failed to check sparkle update: no")):
		return "Invalid update data"
	default:
		return "Check failed"
	}
}
