//go:build windows && (amd64 || arm64)

// haco-wsl is an internal Windows installation/continuation helper, not another user-facing CLI.
package wslcli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"time"

	"github.com/SLktEx/Hacocoon/internal/logging"
	"github.com/SLktEx/Hacocoon/internal/platform/wsl/reclaim"
	"github.com/SLktEx/Hacocoon/internal/storage/reclamation"
)

func run(ctx context.Context, args []string, stdout, stderr io.Writer, enroll func(context.Context, string) error) int {
	if len(args) != 2 || args[0] != "enroll" {
		fmt.Fprintln(stderr, "Internal Windows helper requires enroll and an exact registration GUID.")
		return 2
	}
	logger, err := logging.NewFromEnv(stderr)
	if err != nil {
		fmt.Fprintln(stderr, "Invalid logging configuration.")
		return 2
	}
	if err := enroll(ctx, args[1]); errors.Is(err, wslreclaim.ErrWorkerTaskEnrollment) {
		logger.Warn("Windows reclamation task unavailable; rerun the installer to enable reclamation in restricted sessions", "component", "host", "operation", "enroll_wsl_task", "error", err)
	} else if err != nil {
		logger.Error("Windows installation enrollment failed", "component", "host", "operation", "enroll_wsl", "error", err)
		return 1
	}
	fmt.Fprintln(stdout, "Managed WSL enrollment complete.")
	return 0
}

type helperActions struct {
	prepare           func(context.Context, string) (wslreclaim.PreparedStatus, error)
	review            func(context.Context, string, string) error
	interruptedReview func(context.Context, string, string) error
	enroll            func(context.Context, string) error
	launch            func(context.Context, string, string) (int, error)
	worker            func(context.Context, string, string) error
	scheduledWorker   func(context.Context, string, string) error
	status            func(context.Context, string, string) (wslreclaim.PreparedStatus, error)
	latest            func(context.Context, string) (wslreclaim.PreparedStatus, error)
}

func dispatch(ctx context.Context, args []string, stdout, stderr io.Writer, actions helperActions) int {
	if len(args) == 0 || args[0] == "enroll" {
		return run(ctx, args, stdout, stderr, actions.enroll)
	}
	statusRequest := args[0] == "_status" && (len(args) == 2 || len(args) == 3)
	operationRequest := len(args) == 3 && (args[0] == "_launch" || args[0] == "_continue" || args[0] == "_scheduled-continue" || args[0] == "_review-failed" || args[0] == "_review-interrupted")
	prepareRequest := args[0] == "_prepare" && len(args) == 2
	if !statusRequest && !operationRequest && !prepareRequest {
		fmt.Fprintln(stderr, "Invalid internal Windows helper arguments.")
		return 2
	}
	logger, err := logging.NewFromEnv(stderr)
	if err != nil {
		fmt.Fprintln(stderr, "Invalid logging configuration.")
		return 2
	}
	if prepareRequest {
		prepared, prepareErr := actions.prepare(ctx, args[1])
		if prepareErr != nil {
			failure := wslreclaim.PreparationFailure(prepareErr)
			logger.Error("Windows continuation preparation failed", "component", "host", "operation", "prepare_wsl_worker", "stage", failure.Stage, "native_error", failure.NativeError, "error", prepareErr)
			_ = json.NewEncoder(stdout).Encode(reclamation.InvocationFailureReceipt{Failure: failure})
			return 1
		}
		if err := json.NewEncoder(stdout).Encode(prepared); err != nil {
			logger.Error("Prepared operation output failed; inspect the retained result", "component", "host", "operation", "prepare_wsl_worker", "error", err)
			return 1
		}
		return 0
	}
	if args[0] == "_review-interrupted" {
		if err := actions.interruptedReview(ctx, args[1], args[2]); err != nil {
			logger.Error("Interrupted reclamation review failed", "component", "host", "operation", "review_wsl_interruption", "error", err)
			return 1
		}
		fmt.Fprintln(stdout, "Interrupted result retained with unknown outcome; the old handoff is retired. No new operation was started.")
		return 0
	}
	if args[0] == "_review-failed" {
		if err := actions.review(ctx, args[1], args[2]); err != nil {
			logger.Error("Failed reclamation review failed", "component", "host", "operation", "review_wsl_failure", "error", err)
			return 1
		}
		fmt.Fprintln(stdout, "Failed result retained; a new operation may now be prepared.")
		return 0
	}
	if args[0] == "_status" {
		var status wslreclaim.PreparedStatus
		var readErr error
		if len(args) == 2 {
			status, readErr = actions.latest(ctx, args[1])
		} else {
			status, readErr = actions.status(ctx, args[1], args[2])
		}
		if readErr != nil {
			logger.Error("Windows continuation status failed", "component", "host", "operation", "inspect_wsl_worker", "error", readErr)
			return 1
		}
		if err := json.NewEncoder(stdout).Encode(status); err != nil {
			logger.Error("Windows continuation status output failed", "component", "host", "operation", "inspect_wsl_worker", "error", err)
			return 1
		}
		return 0
	}
	operation := "continue_wsl"
	var pid int
	if args[0] == "_launch" {
		operation = "launch_wsl_worker"
		pid, err = actions.launch(ctx, args[1], args[2])
	} else if args[0] == "_scheduled-continue" {
		err = actions.scheduledWorker(ctx, args[1], args[2])
	} else {
		err = actions.worker(ctx, args[1], args[2])
	}
	if err != nil {
		fields := []any{"component", "host", "operation", operation, "error", err}
		if args[0] == "_launch" {
			stage, nativeCode := wslreclaim.WorkerLaunchFailure(err)
			_ = json.NewEncoder(stdout).Encode(reclamation.InvocationFailureReceipt{Failure: reclamation.InvocationFailure{Phase: "launch", Stage: stage, NativeError: nativeCode}})
			fields = append(fields, "stage", stage)
			if nativeCode != 0 {
				fields = append(fields, "native_error", nativeCode)
			}
		}
		logger.Error("Windows continuation failed", fields...)
		return 1
	}
	if args[0] == "_launch" {
		fmt.Fprintf(stdout, "Dispatched Windows worker %d; inspect the prepared operation for completion.\n", pid)
	}
	// Worker stdout is its startup channel and is closed before WSL shutdown.
	// Completion is available only through the persisted operation status.
	return 0
}

func Main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	code := dispatch(ctx, os.Args[1:], os.Stdout, os.Stderr, helperActions{prepare: wslreclaim.PrepareWorker, latest: wslreclaim.ReadLatestPreparedStatus, review: wslreclaim.ReviewFailedOperation, interruptedReview: wslreclaim.ReviewInterruptedOperation, enroll: wslreclaim.EnrollInstallation, launch: wslreclaim.LaunchPreparedWorker, worker: wslreclaim.ExecutePreparedWorker, scheduledWorker: wslreclaim.ExecuteScheduledWorker, status: wslreclaim.ReadPreparedStatus})
	cancel()
	stop()
	os.Exit(code)
}
