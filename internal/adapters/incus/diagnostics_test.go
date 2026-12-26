package incus

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/SLktEx/Hacocoon/internal/diagnostics"
	"github.com/SLktEx/Hacocoon/internal/host"
)

var diagnosticStorage = BtrfsLoopPoolSpec{Name: "haco-local-default", MountOptions: "compress=zstd:3,noatime,nodiscard"}

func diagnosticHostState() trustedHostNetworkState {
	state := ownedTrustedNetworkState()
	state.Status = "Running"
	state.Devices["root"]["pool"] = diagnosticStorage.Name
	state.Config[trustedHostControlEnvKey] = trustedHostControlSocket
	state.Config["environment.HACO_CLIENT_MODE"] = "controller"
	state.Devices[trustedHostControlDevice] = map[string]string{
		"type": "proxy", "bind": "instance", "listen": "unix:" + trustedHostControlSocket,
		"connect": "unix:" + defaultPhysicalHostControlSocket, "mode": "0600", "uid": "0", "gid": "0",
	}
	return state
}

func diagnosticFixture(t *testing.T, name string, args []string) host.Result {
	t.Helper()
	if name != "incus" {
		return storageDiagnosticFixture(t, name, args)
	}
	switch {
	case reflect.DeepEqual(args, []string{"query", "/1.0"}):
		return jsonResult(map[string]any{"api_version": "1.0", "auth": "trusted", "environment": map[string]string{"server_version": "7.0.2"}})
	case reflect.DeepEqual(args, []string{"storage", "list", "--project", "default", "--format", "json"}):
		return jsonResult([]any{map[string]any{"name": diagnosticStorage.Name, "driver": "btrfs", "status": "Created", "config": map[string]string{"btrfs.mount_options": diagnosticStorage.MountOptions, "source": diagnosticBackingFile}}})
	case reflect.DeepEqual(args, []string{"query", "/1.0/instances/haco-host?project=hacocoon"}):
		return jsonResult(diagnosticHostState())
	case reflect.DeepEqual(args, []string{"network", "list", "--project", "default", "--format", "json"}):
		return jsonResult([]trustedNetwork{ownedTrustedNetwork()})
	case len(args) == 13 && reflect.DeepEqual(args[:12], []string{"exec", "haco-host", "--project", "hacocoon", "--", "env", "-i", "PATH=/usr/sbin:/usr/bin:/sbin:/bin", "timeout", "5", "/bin/sh", "-ec"}) && args[12] == trustedNetworkStartupProbe:
		return host.Result{}
	case len(args) == 13 && reflect.DeepEqual(args[:12], []string{"exec", "haco-host", "--project", "hacocoon", "--", "env", "-i", "PATH=/usr/sbin:/usr/bin:/sbin:/bin", "timeout", "4", "/bin/sh", "-ec"}):
		if !strings.Contains(args[12], "https://github.com") || !strings.Contains(args[12], "curl -q ") {
			t.Fatalf("unexpected probe: %v", args)
		}
		return host.Result{}
	default:
		t.Fatalf("diagnosis attempted unexpected/mutating command: incus %v", args)
		return host.Result{}
	}
}

func TestHostDiagnosticsReadOnlyAndBounded(t *testing.T) {
	runner := &fakeRunner{run: func(ctx context.Context, _ int, name string, args []string) (host.Result, error) {

		deadline, ok := ctx.Deadline()
		limit := 5 * time.Second
		if args[0] == "exec" {
			limit = 10 * time.Second
		}
		if !ok || time.Until(deadline) > limit {
			t.Fatal("probe lacks server-side deadline")
		}
		return diagnosticFixture(t, name, args), nil
	}}
	runtime := New(runner)
	if err := runtime.ConfigureStorageProvider(func(context.Context) (map[string]string, error) {
		t.Fatal("diagnosis invoked lazy storage creation")
		return nil, nil
	}); err != nil {
		t.Fatal(err)
	}
	report, err := runtime.DiagnoseHost(context.Background(), diagnosticStorage)
	if err != nil || !report.Healthy() || len(runner.calls) != 11 {
		t.Fatalf("report=%+v err=%v calls=%v", report, err, runner.calls)
	}
}

func TestHostDiagnosticsAcceptLTSPatchUpdates(t *testing.T) {
	for _, version := range []string{"7.0.2", "7.0.9", "7.0.10", "7.0.99"} {
		t.Run(version, func(t *testing.T) {
			runner := &fakeRunner{run: func(_ context.Context, _ int, name string, args []string) (host.Result, error) {
				if name == "incus" && reflect.DeepEqual(args, []string{"query", "/1.0"}) {
					return jsonResult(map[string]any{"api_version": "1.0", "auth": "trusted", "environment": map[string]string{"server_version": version}}), nil
				}
				return diagnosticFixture(t, name, args), nil
			}}
			report, err := New(runner).DiagnoseHost(context.Background(), diagnosticStorage)
			if err != nil || !report.Healthy() || !strings.Contains(report.Checks[0].Summary, version) {
				t.Fatalf("report=%+v err=%v", report, err)
			}
		})
	}
}

func TestHostDiagnosticsRejectUnsupportedOrUntrustedVersionBeforeOtherProbes(t *testing.T) {
	for _, version := range []string{"6.0.5", "7.0.0", "7.0.1", "7.1.0", "8.0.1", "", "7.0.1-dev", "7.0.1\n7.0.2", "\x1b[31m7.0.1", strings.Repeat("7", 200)} {
		t.Run(version, func(t *testing.T) {
			runner := &fakeRunner{run: func(_ context.Context, _ int, name string, args []string) (host.Result, error) {
				if name != "incus" || !reflect.DeepEqual(args, []string{"query", "/1.0"}) {
					t.Fatal("probed resources after unsupported runtime")
				}
				return jsonResult(map[string]any{"api_version": "1.0", "auth": "trusted", "environment": map[string]string{"server_version": version}}), nil
			}}
			report, err := New(runner).DiagnoseHost(context.Background(), diagnosticStorage)
			if err != nil || report.Healthy() || report.Checks[0].Status != diagnostics.Failed || len(runner.calls) != 1 {
				t.Fatalf("report=%+v err=%v", report, err)
			}
			if strings.Contains(report.Checks[0].Summary, "\x1b") || len(report.Checks[0].Summary) > 256 {
				t.Fatal("unbounded backend text escaped")
			}
			for _, check := range report.Checks[1:] {
				if check.Status != diagnostics.Skipped {
					t.Fatalf("unexpected check: %+v", check)
				}
			}
		})
	}
}

func TestHostDiagnosticsFailClosedWithoutExecutingUnownedOrMisconfiguredHost(t *testing.T) {
	for _, scenario := range []string{"unowned", "stopped", "profile", "extra-nic", "wrong-proxy", "wrong-client", "unowned-network"} {
		t.Run(scenario, func(t *testing.T) {
			runner := &fakeRunner{run: func(_ context.Context, _ int, name string, args []string) (host.Result, error) {
				if args[0] == "exec" {
					t.Fatal("executed host after failed ownership/configuration check")
				}
				if strings.HasPrefix(args[1], "/1.0/instances/") {
					state := diagnosticHostState()
					switch scenario {
					case "unowned":
						state.Config[trustedHostRoleKey] = "environment"
					case "stopped":
						state.Status = "Stopped"
					case "profile":
						state.Profiles = []string{"default"}
					case "extra-nic":
						state.Devices["extra"] = trustedHostNIC("incusbr0")
					case "wrong-proxy":
						state.Devices[trustedHostControlDevice]["connect"] = "unix:/var/lib/incus/unix.socket"
					case "wrong-client":
						state.Config["environment.HACO_CLIENT_MODE"] = "local"
					}
					return jsonResult(state), nil
				}
				if args[0] == "network" && scenario == "unowned-network" {
					network := ownedTrustedNetwork()
					delete(network.Config, environmentNetworkOwnerKey)
					return jsonResult([]trustedNetwork{network}), nil
				}
				return diagnosticFixture(t, name, args), nil
			}}
			report, err := New(runner).DiagnoseHost(context.Background(), diagnosticStorage)
			if err != nil || report.Healthy() || report.Checks[5].Status != diagnostics.Skipped {
				t.Fatalf("report=%+v err=%v", report, err)
			}
		})
	}
}

func TestHostDiagnosticsRejectMalformedInventoriesAndHideProviderOutput(t *testing.T) {
	for _, target := range []string{"runtime", "storage", "trusted_host", "trusted_network", "trusted_connectivity"} {
		t.Run(target, func(t *testing.T) {
			secret := "Bearer provider-secret"
			runner := &fakeRunner{run: func(_ context.Context, _ int, name string, args []string) (host.Result, error) {
				match := target == "runtime" && args[1] == "/1.0" ||
					target == "storage" && args[0] == "storage" ||
					target == "trusted_host" && strings.HasPrefix(args[1], "/1.0/instances/") ||
					target == "trusted_network" && args[0] == "network" ||
					target == "trusted_connectivity" && args[0] == "exec"
				if match {
					return host.Result{Stdout: secret, Stderr: secret, StdoutTruncated: true}, errors.New(secret)
				}
				return diagnosticFixture(t, name, args), nil
			}}
			report, err := New(runner).DiagnoseHost(context.Background(), diagnosticStorage)
			if err != nil || report.Healthy() {
				t.Fatalf("report=%+v err=%v", report, err)
			}
			if err := report.Validate(); err != nil {
				t.Fatalf("failed diagnostic lacks a valid next action: %v", err)
			}
			for _, check := range report.Checks {
				if check.Name == target && (check.Status != diagnostics.Failed || check.Action == "") {
					t.Fatalf("failure lacks cause/action: %+v", check)
				}
				if check.Status != diagnostics.OK && (strings.Contains(check.Summary, " is available ") || strings.HasSuffix(check.Summary, " succeed") || strings.HasSuffix(check.Summary, " match")) {
					t.Fatalf("failure displayed a success predicate: %+v", check)
				}
			}
			output, _ := json.Marshal(report)
			if strings.Contains(string(output), secret) {
				t.Fatal("raw provider output leaked")
			}
			if target == "runtime" && len(runner.calls) != 1 {
				t.Fatal("continued after unavailable runtime")
			}
		})
	}
}

func TestHostDiagnosticsRejectStorageDriftWithoutRepair(t *testing.T) {
	runner := &fakeRunner{run: func(_ context.Context, _ int, name string, args []string) (host.Result, error) {
		if args[0] == "storage" {
			return jsonResult([]any{map[string]any{"name": diagnosticStorage.Name, "driver": "dir", "status": "Created"}}), nil
		}
		return diagnosticFixture(t, name, args), nil
	}}
	report, err := New(runner).DiagnoseHost(context.Background(), diagnosticStorage)
	if err != nil || report.Checks[1].Status != diagnostics.Failed {
		t.Fatalf("report=%+v err=%v", report, err)
	}
}

func TestHostDiagnosticsRejectsAmbiguousSuccessfulInventory(t *testing.T) {
	for _, scenario := range []string{"null-api", "truncated-api", "duplicate-pool", "duplicate-network", "truncated-host"} {
		t.Run(scenario, func(t *testing.T) {
			runner := &fakeRunner{run: func(_ context.Context, _ int, name string, args []string) (host.Result, error) {
				result := diagnosticFixture(t, name, args)
				switch {
				case scenario == "null-api" && args[1] == "/1.0":
					result.Stdout = "null"
				case scenario == "truncated-api" && args[1] == "/1.0":
					result.StdoutTruncated = true
				case scenario == "duplicate-pool" && args[0] == "storage",
					scenario == "duplicate-network" && args[0] == "network":
					var items []json.RawMessage
					if err := json.Unmarshal([]byte(result.Stdout), &items); err != nil {
						t.Fatal(err)
					}
					result = jsonResult(append(items, items[0]))
				case scenario == "truncated-host" && strings.HasPrefix(args[1], "/1.0/instances/"):
					result.StdoutTruncated = true
				}
				return result, nil
			}}
			report, err := New(runner).DiagnoseHost(context.Background(), diagnosticStorage)
			if err != nil || report.Healthy() {
				t.Fatalf("accepted ambiguous inventory: %+v err=%v", report, err)
			}
		})
	}
}

func TestHostDiagnosticConnectivityFailureStageIsSelectedWithoutGuestOutput(t *testing.T) {
	for _, tc := range []struct {
		code    int
		summary string
	}{
		{21, "Trusted-host IPv4 DNS lookup for github.com failed"},
		{22, "Trusted-host default IPv4 route is unavailable"},
		{23, "Trusted-host HTTPS to github.com failed after DNS and route checks passed"},
		{124, "Trusted-host DNS, default route or HTTPS probe failed or timed out"},
	} {
		t.Run(tc.summary, func(t *testing.T) {
			runner := &fakeRunner{run: func(_ context.Context, _ int, name string, args []string) (host.Result, error) {
				if args[0] == "exec" && args[len(args)-1] != trustedNetworkStartupProbe {
					script := args[len(args)-1]
					for _, marker := range []string{"|| exit 21", "|| exit 22", "|| exit 23"} {
						if !strings.Contains(script, marker) {
							t.Fatalf("missing failure marker: %s", marker)
						}
					}
					return host.Result{ExitCode: tc.code, Stdout: "secret", Stderr: "secret"}, errors.New("secret")
				}
				return diagnosticFixture(t, name, args), nil
			}}
			report, err := New(runner).DiagnoseHost(context.Background(), diagnosticStorage)
			if err != nil || report.Validate() != nil || report.Healthy() || report.Checks[5].Summary != tc.summary || report.Checks[5].Action == "" {
				t.Fatalf("report=%+v error=%v", report, err)
			}
			raw, _ := json.Marshal(report)
			if strings.Contains(string(raw), "secret") {
				t.Fatal("guest output leaked into diagnostics")
			}
		})
	}
}

func TestHostStartupFailureOrCancellationNeverRunsExternalProbe(t *testing.T) {
	for _, canceled := range []bool{false, true} {
		ctx, cancel := context.WithCancel(context.Background())
		calls := 0
		runner := &fakeRunner{run: func(_ context.Context, _ int, name string, args []string) (host.Result, error) {
			if args[0] != "exec" {
				return diagnosticFixture(t, name, args), nil
			}
			calls++
			if args[len(args)-1] != trustedNetworkStartupProbe {
				t.Fatal("external probe ran before network startup")
			}
			if canceled {
				cancel()
				return host.Result{}, context.Canceled
			}
			return host.Result{ExitCode: 124, Stderr: "private guest details"}, errors.New("private guest details")
		}}
		report, err := New(runner).DiagnoseHost(ctx, diagnosticStorage)
		cancel()
		if err != nil || report.Validate() != nil || report.Healthy() || calls != 1 {
			t.Fatalf("report=%+v calls=%d err=%v", report, calls, err)
		}
		if report.Checks[5].Summary != "Trusted-host DNS service and default IPv4 route did not become ready" || report.Checks[5].Action == "" {
			t.Fatalf("startup failure was misclassified: %+v", report.Checks[5])
		}
		raw, _ := json.Marshal(report)
		if strings.Contains(string(raw), "private guest") {
			t.Fatal("startup output leaked")
		}
	}
}
