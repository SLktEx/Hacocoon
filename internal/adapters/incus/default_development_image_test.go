package incus

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	basebuild "github.com/SLktEx/Hacocoon/internal/base/build"
	"github.com/SLktEx/Hacocoon/internal/core"
	"github.com/SLktEx/Hacocoon/internal/host"
	"github.com/SLktEx/Hacocoon/internal/host/recipes"
)

const initialImageTestHost = "12345678-1234-1234-1234-123456789abc"
const initialImageTestOperation = "0123456789abcdef0123456789abcdef"

type initialDevelopmentRunner func(context.Context, string, ...string) (host.Result, error)

func (r initialDevelopmentRunner) Run(ctx context.Context, command string, args ...string) (host.Result, error) {
	return r(ctx, command, args...)
}

func initialDevelopmentProvider(t *testing.T, other initialDevelopmentRunner) *BaseProvider {
	t.Helper()
	runner := initialDevelopmentRunner(func(ctx context.Context, command string, args ...string) (host.Result, error) {
		if command != "incus" {
			t.Errorf("build escaped Incus: %q", command)
			return host.Result{}, core.ErrInvalidArgument
		}
		if isConfigGet(args, trustedHostRoleKey) {
			return host.Result{Stdout: trustedHostRoleValue}, nil
		}
		if isConfigGet(args, "volatile.uuid") {
			return host.Result{Stdout: initialImageTestHost}, nil
		}
		return other(ctx, command, args...)
	})
	return &BaseProvider{Runtime: New(runner), sources: map[core.BaseName]string{}}
}

func initialDevelopmentName() core.BaseName {
	return core.BaseName(string(developmentImageName) + "-" + initialImageTestOperation)
}

func TestInitialDevelopmentImageNameFitsNativeAlias(t *testing.T) {
	name := initialDevelopmentName()
	if !basebuild.NamePattern.MatchString(string(name)) || !strings.HasSuffix(string(name), "-"+initialImageTestOperation) {
		t.Fatalf("initial Image must preserve its complete operation identity: %q", name)
	}
	// PublishBase adds this prefix before imageAliasesPost validates the name.
	// Incus shared/validate.IsAPIName limits the full native alias to 64 bytes:
	// https://github.com/lxc/incus/blob/v7.0.2/shared/validate/validate.go
	alias := builtBasePrefix + string(name)
	if len(alias) > 64 {
		t.Fatalf("initial Image alias is %d bytes; Incus permits at most 64", len(alias))
	}
}

func initialDevelopmentOutput() host.Result {
	data, _ := json.Marshal(basebuild.Result{Base: core.BaseInfo{Name: initialDevelopmentName(), Revision: core.BaseRevision("sha256:" + strings.Repeat("a", 64))}, State: "ready"})
	return host.Result{Stdout: string(data)}
}

func TestInitialDevelopmentBuildUsesOnlyPreparedHostAndCanonicalPackerCLI(t *testing.T) {
	var calls int
	provider := initialDevelopmentProvider(t, func(ctx context.Context, _ string, args ...string) (host.Result, error) {
		calls++
		prefix := []string{"exec", trustedHostName, "--project", defaultProject, "--", "/usr/bin/systemd-run"}
		if len(args) < len(prefix) || !reflect.DeepEqual(args[:len(prefix)], prefix) {
			t.Errorf("unexpected execution target: %q", args)
		}
		joined := strings.Join(args, "\n")
		for _, want := range []string{
			"--unit=haco-initial-image-" + initialImageTestOperation,
			"--description=Hacocoon initial image " + initialImageTestOperation,
			"--collect", "--wait", "--pipe", "--quiet", "--expand-environment=no", "--service-type=exec",
			"--working-directory=/root", "--setenv=HOME=/root", "--setenv=HACO_CONTROL_SOCKET=" + trustedHostControlSocket,
			"--property=KillMode=control-group", "--property=TimeoutStopSec=45s",
		} {
			if !strings.Contains("\n"+joined+"\n", "\n"+want+"\n") {
				t.Errorf("missing worker constraint %q", want)
			}
		}
		wantCommand := []string{trustedHostProductClientPath, "base", "build", "--json", "--name", string(initialDevelopmentName()), trustedHostOpenSSHBaseBuildDir}
		if !reflect.DeepEqual(args[len(args)-len(wantCommand):], wantCommand) {
			t.Errorf("not the shipped recipe through normal Packer import: %q", args)
		}
		var lifetime int
		for _, arg := range args {
			if value, ok := strings.CutPrefix(arg, "--property=RuntimeMaxSec="); ok {
				lifetime, _ = strconv.Atoi(strings.TrimSuffix(value, "s"))
			}
		}
		if lifetime < 110 || lifetime > 120 {
			t.Errorf("missing cleanup reserve: %d", lifetime)
		}
		if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) < 230*time.Second {
			t.Error("result pipe did not retain the bounded collection grace")
		}
		return initialDevelopmentOutput(), nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	result, err := provider.buildInitialDevelopmentImage(ctx, initialImageTestOperation, initialImageTestHost, initialDevelopmentName())
	if err != nil || result.State != "ready" || result.Base.Name != initialDevelopmentName() || calls != 1 {
		t.Fatal("initial Packer call failed or repeated", result, err, calls)
	}
}

func TestInitialDevelopmentBuildRejectsUnownedOrUnboundedStart(t *testing.T) {
	for _, scenario := range []string{"operation", "name", "operator-mapping", "host", "no-deadline", "short-deadline", "canceled"} {
		t.Run(scenario, func(t *testing.T) {
			calls := 0
			provider := initialDevelopmentProvider(t, func(context.Context, string, ...string) (host.Result, error) {
				calls++
				return host.Result{}, nil
			})
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
			defer cancel()
			operation, expectedHost, image := initialImageTestOperation, initialImageTestHost, initialDevelopmentName()
			switch scenario {
			case "operation":
				operation = "--foreign"
			case "name":
				image = developmentImageName
			case "operator-mapping":
				provider.sources[image] = "images:foreign"
			case "host":
				expectedHost = "87654321-4321-4321-4321-abcdef123456"
			case "no-deadline":
				ctx = context.Background()
			case "short-deadline":
				var stop context.CancelFunc
				ctx, stop = context.WithTimeout(context.Background(), time.Second)
				defer stop()
			case "canceled":
				cancel()
			}
			if _, err := provider.buildInitialDevelopmentImage(ctx, operation, expectedHost, image); err == nil || calls != 0 {
				t.Fatal("unowned/unbounded launch allowed", err, calls)
			}
		})
	}
}

func TestInitialDevelopmentCancelCollectsResultAfterStoppingOnlyExactWorker(t *testing.T) {
	for _, initiallyAbsent := range []bool{false, true} {
		t.Run(strconv.FormatBool(initiallyAbsent), func(t *testing.T) {
			started, stopped := make(chan struct{}), make(chan struct{})
			var queries, stops atomic.Int32
			provider := initialDevelopmentProvider(t, func(ctx context.Context, _ string, args ...string) (host.Result, error) {
				if len(args) > 5 && args[5] == "/usr/bin/systemd-run" {
					close(started)
					select {
					case <-stopped:
						if ctx.Err() != nil {
							t.Error("result pipe killed before existing CLI cancellation completed")
						}
						return initialDevelopmentOutput(), nil
					case <-ctx.Done():
						return host.Result{}, ctx.Err()
					}
				}
				if len(args) < 8 || args[5] != "/usr/bin/systemctl" || args[7] != "haco-initial-image-"+initialImageTestOperation+".service" {
					t.Errorf("cancel targeted an unrelated operation: %q", args)
					return host.Result{}, core.ErrInvalidArgument
				}
				switch args[6] {
				case "show":
					if queries.Add(1) == 1 && initiallyAbsent {
						return host.Result{Stdout: "LoadState=not-found\nActiveState=inactive\nDescription=missing\nTransient=no\n"}, nil
					}
					return host.Result{Stdout: "LoadState=loaded\nActiveState=active\nDescription=Hacocoon initial image " + initialImageTestOperation + "\nTransient=yes\n"}, nil
				case "stop":
					if stops.Add(1) == 1 {
						close(stopped)
					}
					return host.Result{}, nil
				default:
					return host.Result{}, core.ErrInvalidArgument
				}
			})
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
			defer cancel()
			done := make(chan error, 1)
			go func() {
				_, err := provider.buildInitialDevelopmentImage(ctx, initialImageTestOperation, initialImageTestHost, initialDevelopmentName())
				done <- err
			}()
			<-started
			cancel()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) || !errors.Is(err, core.ErrRecoveryRequired) || stops.Load() != 1 {
					t.Fatal("cancel result lost or wrong worker stopped", err, queries.Load(), stops.Load())
				}
			case <-time.After(3 * time.Second):
				t.Fatal("cancel did not finish after exact worker stop")
			}
		})
	}
}

func TestInitialDevelopmentStopRefusesForeignOrMalformedOwnership(t *testing.T) {
	// Fixtures use the upstream systemctl show machine-readable property
	// contract. v259 show_one returns 0 for not-found/inactive (unlike status),
	// and bus-print-properties renders boolean properties with yes_no().
	// https://github.com/systemd/systemd/blob/v259/src/systemctl/systemctl-show.c
	// https://github.com/systemd/systemd/blob/v259/src/shared/bus-print-properties.c
	good := "LoadState=loaded\nActiveState=active\nDescription=Hacocoon initial image " + initialImageTestOperation + "\nTransient=yes\n"
	for _, scenario := range []string{"description", "persistent", "duplicate", "unknown-state", "truncated", "error", "nonzero", "absent-with-error", "absent-malformed", "identity", "unit"} {
		t.Run(scenario, func(t *testing.T) {
			stops := 0
			provider := initialDevelopmentProvider(t, func(_ context.Context, _ string, args ...string) (host.Result, error) {
				if len(args) >= 7 && args[6] == "stop" {
					stops++
					return host.Result{}, nil
				}
				result := host.Result{Stdout: good}
				switch scenario {
				case "description":
					result.Stdout = strings.ReplaceAll(good, initialImageTestOperation, "foreign")
				case "persistent":
					result.Stdout = strings.ReplaceAll(good, "Transient=yes", "Transient=no")
				case "duplicate":
					result.Stdout += "Transient=yes\n"
				case "unknown-state":
					result.Stdout = strings.ReplaceAll(good, "ActiveState=active", "ActiveState=unknown")
				case "truncated":
					result.StdoutTruncated = true
				case "error":
					return result, errors.New("private backend output")
				case "nonzero":
					result.ExitCode = 1
				case "absent-with-error":
					return host.Result{Stdout: "LoadState=not-found\nActiveState=inactive\nDescription=missing\nTransient=no\n", ExitCode: 1}, errors.New("private backend output")
				case "absent-malformed":
					result.Stdout = "LoadState=not-found\nActiveState=inactive\nUnknown=missing\nForeign=no\n"
				}
				return result, nil
			})
			unit, expectedHost := "haco-initial-image-"+initialImageTestOperation, initialImageTestHost
			switch scenario {
			case "identity":
				expectedHost = "87654321-4321-4321-4321-abcdef123456"
			case "unit":
				unit = "foreign.service"
			}
			if err := provider.stopInitialDevelopmentImage(context.Background(), unit, initialImageTestOperation, expectedHost); err == nil || errors.Is(err, core.ErrNotFound) || stops != 0 || strings.Contains(err.Error(), "private backend output") {
				t.Fatal("foreign or uncertain worker stopped", err, stops)
			}
		})
	}
}

func TestInitialDevelopmentResultRejectsUnconfirmedAndPrivateOutput(t *testing.T) {
	reasons := map[string]string{
		"exit": "nonzero", "run-error": "canceled", "command-error": "command_error", "timeout": "timeout",
		"invalid-json": "malformed", "null": "unexpected", "empty": "unexpected", "no-output": "empty",
		"extra-json": "malformed", "unknown-field": "malformed", "truncated": "truncated",
		"oversized": "oversized", "private-output": "unexpected",
	}
	for _, scenario := range []string{"valid", "exit", "run-error", "command-error", "timeout", "invalid-json", "null", "empty", "no-output", "extra-json", "unknown-field", "truncated", "oversized", "private-output"} {
		t.Run(scenario, func(t *testing.T) {
			output := initialDevelopmentOutput()
			output.Stderr, output.StderrBytes, output.StderrTruncated = "SECRET stderr", 9000, true
			var runErr error
			switch scenario {
			case "exit":
				output.ExitCode = 1
			case "run-error":
				runErr = context.Canceled
			case "command-error":
				runErr = errors.New("SECRET backend error")
			case "timeout":
				runErr = context.DeadlineExceeded
			case "invalid-json":
				output.Stdout = "SECRET\n"
			case "null":
				output.Stdout = "null"
			case "empty":
				output.Stdout = "{}"
			case "no-output":
				output.Stdout = ""
				output.ExitCode = 203
			case "extra-json":
				output.Stdout += "{}"
			case "unknown-field":
				output.Stdout = `{"secret":"SECRET"}`
			case "truncated":
				output.StdoutTruncated = true
			case "oversized":
				output.Stdout += strings.Repeat(" ", 64<<10)
			case "private-output":
				output.Stdout = `{"execution":{"stdout":"SECRET"}}`
			}
			result, err := initialDevelopmentBuildResult(output, runErr)
			if scenario == "valid" {
				if err != nil || result.State != "ready" {
					t.Fatal(result, err)
				}
			} else if !errors.Is(err, core.ErrRecoveryRequired) || strings.Contains(err.Error(), "SECRET") || result.Execution != nil {
				t.Fatal("unconfirmed or private result accepted", result, err)
			}
			if scenario != "valid" {
				d, ok := recipes.InitialImageFailureDetails(err)
				if !ok || d.Phase != "result" || d.Reason != reasons[scenario] || d.ExitCode != output.ExitCode || d.StdoutBytes != int64(len(output.Stdout)) || d.StderrBytes != 9000 || d.StdoutTruncated != output.StdoutTruncated || !d.StderrTruncated {
					t.Fatal("missing bounded result diagnosis", d, ok)
				}
			}
		})
	}
}
