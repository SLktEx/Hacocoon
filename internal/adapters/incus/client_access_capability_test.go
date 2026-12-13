package incus

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/SLktEx/Hacocoon/internal/core"
	"github.com/SLktEx/Hacocoon/internal/host"
)

func TestSSHMissingServerRefusesBeforeGrantOrGuestMutation(t *testing.T) {
	runner := &fakeRunner{run: func(context.Context, int, string, []string) (host.Result, error) {
		return host.Result{Stdout: "missing-sshd\n"}, nil
	}}
	connection, err := New(runner).PrepareSSHAccess(context.Background(), "haco-demo", core.SSHAccessRequest{PublicKey: testHostPublicKey})
	if !errors.Is(err, core.ErrUnsupported) || connection != (core.ClientConnection{}) {
		t.Fatalf("missing server was not explicitly refused: connection=%+v err=%v", connection, err)
	}
	if !strings.Contains(err.Error(), "haco base build") || len(runner.calls) != 1 || runner.calls[0].args[0] != "exec" {
		t.Fatalf("missing capability mutated a grant or did not explain Base preparation: calls=%d err=%v", len(runner.calls), err)
	}
}

func TestSSHCapabilityObservationSeparatesMissingAndUnavailable(t *testing.T) {
	private := "private-guest-response"
	for _, tc := range []struct {
		name        string
		output      host.Result
		err         error
		unsupported bool
		cause       error
	}{
		{name: "missing key generator", output: host.Result{Stdout: "missing-ssh-keygen\n"}, unsupported: true},
		{name: "empty"},
		{name: "unknown", output: host.Result{Stdout: private}},
		{name: "extra", output: host.Result{Stdout: "ready\n" + private}},
		{name: "oversized", output: host.Result{Stdout: strings.Repeat(private, 2000)}},
		{name: "failed plausible absence", output: host.Result{Stdout: "missing-sshd\n", ExitCode: 1}},
		{name: "stdout truncated", output: host.Result{Stdout: "ready\n", StdoutTruncated: true}},
		{name: "stderr truncated", output: host.Result{Stdout: "ready\n", Stderr: private, StderrTruncated: true}},
		{name: "runner failed", output: host.Result{Stdout: "missing-sshd\n", Stderr: private}, err: errors.New(private)},
		{name: "canceled", output: host.Result{Stdout: "ready\n"}, err: errors.Join(errors.New(private), context.Canceled), cause: context.Canceled},
		{name: "deadline", output: host.Result{Stdout: "ready\n"}, err: errors.Join(errors.New(private), context.DeadlineExceeded), cause: context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner := &fakeRunner{run: func(ctx context.Context, _ int, command string, args []string) (host.Result, error) {
				deadline, ok := ctx.Deadline()
				if !ok || time.Until(deadline) > 10*time.Second || command != "incus" || args[0] != "exec" || args[len(args)-1] != managedSSHCapabilityScript {
					t.Fatal("capability check is not a bounded read-only guest command")
				}
				return tc.output, tc.err
			}}
			connection, err := New(runner).PrepareSSHAccess(context.Background(), "haco-demo", core.SSHAccessRequest{PublicKey: testHostPublicKey})
			if err == nil || connection != (core.ClientConnection{}) || len(runner.calls) != 1 || strings.Contains(err.Error(), private) {
				t.Fatalf("unexpected observation result: connection=%+v calls=%d err=%v", connection, len(runner.calls), err)
			}
			if errors.Is(err, core.ErrUnsupported) != tc.unsupported || errors.Is(err, core.ErrRuntimeUnavailable) == tc.unsupported || tc.cause != nil && !errors.Is(err, tc.cause) {
				t.Fatalf("wrong capability classification: %v", err)
			}
		})
	}
}

func TestSSHCapabilityProbeKeepsParentCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	runner := &fakeRunner{run: func(ctx context.Context, _ int, _ string, _ []string) (host.Result, error) {
		if !errors.Is(ctx.Err(), context.Canceled) {
			t.Fatal("probe lost caller cancellation")
		}
		return host.Result{Stdout: "ready\n"}, nil
	}}
	_, err := New(runner).PrepareSSHAccess(ctx, "haco-demo", core.SSHAccessRequest{PublicKey: testHostPublicKey})
	if !errors.Is(err, context.Canceled) || !errors.Is(err, core.ErrRuntimeUnavailable) || len(runner.calls) != 1 {
		t.Fatal("canceled observation installed a grant or lost cancellation", err)
	}
}
