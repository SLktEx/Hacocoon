package incus

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/SLktEx/Hacocoon/internal/core"
)

// Query the same guest command lookup used by SSH preparation, without running
// a package manager, generating keys or reserving a connection grant.
const managedSSHCapabilityScript = `set -eu
if ! command -v sshd >/dev/null 2>&1; then
 printf '%s\n' missing-sshd
elif ! command -v ssh-keygen >/dev/null 2>&1; then
 printf '%s\n' missing-ssh-keygen
else
 printf '%s\n' ready
fi
`

func (r *Runtime) requireManagedSSHCapability(ctx context.Context, ref string) error {
	probe, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	result, err := r.runner.Run(probe, "incus", "exec", ref, "--project", r.project, "--", "sh", "-ceu", managedSSHCapabilityScript)
	// Child output and runner errors may contain arbitrary guest text. Preserve
	// only fixed context causes; an observation failure is not proven absence.
	cause := probe.Err()
	if cause == nil {
		switch {
		case errors.Is(err, context.Canceled):
			cause = context.Canceled
		case errors.Is(err, context.DeadlineExceeded):
			cause = context.DeadlineExceeded
		}
	}
	if err != nil || cause != nil || result.ExitCode != 0 || result.StdoutTruncated || result.StderrTruncated {
		return fmt.Errorf("cannot inspect OpenSSH capability in %s: %w", ref, errors.Join(core.ErrRuntimeUnavailable, cause))
	}
	switch result.Stdout {
	case "ready\n":
		return nil
	case "missing-sshd\n":
		return fmt.Errorf("selected Base lacks sshd; prepare an OpenSSH Base with haco base build: %w", core.ErrUnsupported)
	case "missing-ssh-keygen\n":
		return fmt.Errorf("selected Base lacks ssh-keygen; prepare an OpenSSH Base with haco base build: %w", core.ErrUnsupported)
	default:
		return fmt.Errorf("cannot inspect OpenSSH capability in %s: %w", ref, core.ErrRuntimeUnavailable)
	}
}
