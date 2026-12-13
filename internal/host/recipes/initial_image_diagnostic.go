package recipes

import (
	"context"
	"errors"

	"github.com/SLktEx/Hacocoon/internal/host"
)

// InitialImageDiagnostic describes this one setup-owned operation without
// retaining command output, arguments, paths or arbitrary backend errors.
type InitialImageDiagnostic struct {
	Phase           string `json:"phase"`
	Reason          string `json:"reason"`
	ExitCode        int    `json:"exit_code"`
	StdoutBytes     int64  `json:"stdout_bytes"`
	StderrBytes     int64  `json:"stderr_bytes"`
	StdoutTruncated bool   `json:"stdout_truncated"`
	StderrTruncated bool   `json:"stderr_truncated"`
	BuildStage      string `json:"build_stage,omitempty"`
	BuildState      string `json:"build_state,omitempty"`
}

func (d InitialImageDiagnostic) Valid() bool {
	switch d.Phase {
	case "receipt", "prepare", "build", "result", "publication", "cleanup", "unknown":
	default:
		return false
	}
	switch d.BuildStage {
	case "", "prepare", "fmt", "init", "validate", "project", "build", "export", "import", "cleanup":
	default:
		return false
	}
	switch d.BuildState {
	case "", "ready", "failed", "recovery-required", "cleanup-required", "publication-unconfirmed":
	default:
		return false
	}
	switch d.Reason {
	case "pending", "open_failed", "read_failed", "save_failed", "invalid", "retained",
		"host_identity", "name_conflict", "image_inspection", "invalid_request", "source_conflict",
		"canceled", "timeout", "missing_deadline", "insufficient_time", "empty", "truncated",
		"oversized", "malformed", "unexpected", "nonzero", "command_error", "unconfirmed",
		"not_ready", "image_changed", "ownership", "unknown":
	default:
		return false
	}
	return d.ExitCode >= -1 && d.ExitCode <= 255 && d.StdoutBytes >= 0 && d.StderrBytes >= 0
}

// InitialImageFailure keeps the existing recovery-required error boundary.
// Only the fixed diagnostic projection can enter the private receipt or logs.
func InitialImageFailure(phase, reason string, output *host.Result, cause error) error {
	d := InitialImageDiagnostic{Phase: phase, Reason: reason, ExitCode: -1}
	if output != nil {
		d.ExitCode = output.ExitCode
		d.StdoutBytes, d.StderrBytes = output.StdoutBytes, output.StderrBytes
		if d.StdoutBytes == 0 {
			d.StdoutBytes = int64(len(output.Stdout))
		}
		if d.StderrBytes == 0 {
			d.StderrBytes = int64(len(output.Stderr))
		}
		d.StdoutTruncated, d.StderrTruncated = output.StdoutTruncated, output.StderrTruncated
	}
	switch {
	case errors.Is(cause, context.Canceled):
		d.Reason = "canceled"
	case errors.Is(cause, context.DeadlineExceeded):
		d.Reason = "timeout"
	}
	if !d.Valid() {
		d = InitialImageDiagnostic{Phase: "unknown", Reason: "unknown", ExitCode: -1}
	}
	return &initialImageFailure{cause: cause, diagnostic: d}
}

func InitialImageFailureDetails(err error) (InitialImageDiagnostic, bool) {
	var failure *initialImageFailure
	if errors.As(err, &failure) && failure.diagnostic.Valid() {
		return failure.diagnostic, true
	}
	return InitialImageDiagnostic{}, false
}
