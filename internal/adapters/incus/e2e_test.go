package incus

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"
	"time"

	"github.com/SLktEx/Hacocoon/internal/core"
	"github.com/SLktEx/Hacocoon/internal/host"
	"github.com/SLktEx/Hacocoon/internal/state"
	workspaceapp "github.com/SLktEx/Hacocoon/internal/workspace"
)

type e2eLoggingRunner struct {
	t     *testing.T
	inner host.Runner
}

func (r e2eLoggingRunner) Run(ctx context.Context, name string, args ...string) (host.Result, error) {
	result, err := r.inner.Run(ctx, name, args...)
	if err != nil {
		r.t.Logf("command failed: %s %s: %v\nstdout:\n%s\nstderr:\n%s", name, strings.Join(args, " "), err, result.Stdout, result.Stderr)
		r.logFailedIncusStart(ctx, name, args)
	}
	return result, err
}

func (r e2eLoggingRunner) logFailedIncusStart(ctx context.Context, name string, args []string) {
	if name != "incus" || len(args) < 1 || args[0] != "start" || len(args) < 2 {
		return
	}
	ref := args[1]
	project := ""
	for i := 2; i+1 < len(args); i++ {
		if args[i] == "--project" {
			project = args[i+1]
			break
		}
	}
	infoArgs := []string{"info", "--show-log", ref}
	if project != "" {
		infoArgs = append(infoArgs, "--project", project)
	}
	info, infoErr := r.inner.Run(ctx, "incus", infoArgs...)
	r.t.Logf("failed Incus start diagnostics: incus %s: %v\nstdout:\n%s\nstderr:\n%s", strings.Join(infoArgs, " "), infoErr, info.Stdout, info.Stderr)
}

func TestRealIncusWorkspaceLifecycleE2E(t *testing.T) {
	if os.Getenv("HACO_E2E_INCUS") != "1" {
		t.Skip("set HACO_E2E_INCUS=1 on a supported Incus host")
	}
	if goruntime.GOOS != "linux" {
		t.Skip("real Incus E2E requires Linux/WSL2")
	}
	if _, err := exec.LookPath("incus"); err != nil {
		t.Fatalf("incus CLI not found: %v", err)
	}

	ctx := context.Background()
	runner := e2eLoggingRunner{t: t, inner: host.ExecRunner{}}
	if result, err := runner.Run(ctx, "incus", "version"); err != nil {
		t.Fatalf("Incus daemon is not usable: %v\n%s", err, result.Stderr)
	}

	project := fmt.Sprintf("haco-e2e-%d", time.Now().UnixNano())
	runtimeAdapter := New(runner)
	runtimeAdapter.project = project
	var shellStdout bytes.Buffer
	var shellStderr bytes.Buffer

	if err := runtimeAdapter.ConfigureStorageProvider(func(context.Context) (map[string]string, error) {
		return map[string]string{"incus_pool": "default"}, nil
	}); err != nil {
		t.Fatalf("configure Incus storage provider: %v", err)
	}

	workspaceDir := filepath.Join(t.TempDir(), "workspace")
	if err := os.Mkdir(workspaceDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspaceDir, "host.txt"), []byte("from-host\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	uid, gid, ownerErr := workspaceOwnerIDs(workspaceDir)
	if ownerErr == nil {
		t.Logf("workspace ownership: uid=%d gid=%d", uid, gid)
	}
	for _, path := range []string{"/etc/subuid", "/etc/subgid"} {
		if content, readErr := os.ReadFile(path); readErr == nil {
			t.Logf("%s:\n%s", path, content)
		}
	}

	store := state.NewEnvironmentJSONStore(filepath.Join(t.TempDir(), "state", "environments.json"))
	provider, err := NewSandboxProvider(runtimeAdapter)
	if err != nil {
		t.Fatalf("create production Incus sandbox provider: %v", err)
	}
	service := workspaceapp.New(provider, store)
	instanceRef := "haco-demo"
	readonlyRef := "haco-readonly"
	defer func() {
		cleanupCtx := context.Background()
		_, _ = runner.Run(cleanupCtx, "incus", "delete", instanceRef, "--project", project, "--force")
		_, _ = runner.Run(cleanupCtx, "incus", "delete", readonlyRef, "--project", project, "--force")
		_, _ = runner.Run(cleanupCtx, "incus", "project", "delete", project)
	}()

	environment, err := service.Create(ctx, core.EnvironmentSpec{Name: "demo", WorkspacePath: workspaceDir})
	if err != nil {
		t.Fatalf("create environment: %v", err)
	}
	if environment.RuntimeRef != instanceRef {
		t.Fatalf("runtime ref = %q", environment.RuntimeRef)
	}

	readResult, err := service.Exec(ctx, "demo", core.ExecutionRequest{Argv: []string{"cat", "/workspace/host.txt"}})
	if err != nil || readResult.ExitCode != 0 || readResult.Stdout != "from-host\n" {
		t.Fatalf("host -> environment read result=%#v err=%v", readResult, err)
	}

	writeResult, err := service.Exec(ctx, "demo", core.ExecutionRequest{Argv: []string{"sh", "-c", "printf 'from-environment\\n' > /workspace/environment.txt"}})
	if err != nil || writeResult.ExitCode != 0 {
		t.Fatalf("environment write result=%#v err=%v", writeResult, err)
	}
	hostVisible, err := os.ReadFile(filepath.Join(workspaceDir, "environment.txt"))
	if err != nil {
		t.Fatalf("read host-visible environment file: %v", err)
	}
	if string(hostVisible) != "from-environment\n" {
		t.Fatalf("host-visible file = %q", hostVisible)
	}
	verifyRawBaseSSHCapabilityRefusal(t, ctx, runtimeAdapter, service, store, environment)

	exitResult, err := service.Exec(ctx, "demo", core.ExecutionRequest{Argv: []string{"sh", "-c", "printf 'stdout-ok'; printf 'stderr-ok' >&2; exit 17"}})
	if err == nil || exitResult.ExitCode != 17 || exitResult.Stdout != "stdout-ok" || exitResult.Stderr != "stderr-ok" {
		t.Fatalf("exit propagation result=%#v err=%v", exitResult, err)
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 17 {
		t.Fatalf("expected exit code 17, got %T %v", err, err)
	}

	if err := service.ShellStream(ctx, "demo", strings.NewReader("exit\n"), &shellStdout, &shellStderr); err != nil {
		t.Fatalf("shell connectivity: %v\nstderr=%s", err, shellStderr.String())
	}

	config, err := runner.Run(ctx, "incus", "config", "show", instanceRef, "--expanded", "--project", project)
	if err != nil {
		t.Fatalf("inspect Incus environment config: %v", err)
	}
	if !strings.Contains(config.Stdout, workspaceDir) {
		t.Fatalf("requested workspace is not present in expanded config:\n%s", config.Stdout)
	}
	for _, forbidden := range credentialExposureMarkers(t) {
		if forbidden != "" && strings.Contains(config.Stdout, forbidden) {
			t.Fatalf("unexpected credential/authority exposure marker %q in Incus config:\n%s", forbidden, config.Stdout)
		}
	}

	if err := service.Delete(ctx, "demo"); err != nil {
		t.Fatalf("delete environment: %v", err)
	}
	if _, err := store.GetEnvironment(ctx, "demo"); !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("metadata remains after delete: %v", err)
	}
	if _, err := runner.Run(ctx, "incus", "info", instanceRef, "--project", project); err == nil {
		t.Fatalf("Incus environment %s still exists after delete", instanceRef)
	}

	readonlyEnvironment, err := service.Create(ctx, core.EnvironmentSpec{Name: "readonly", WorkspacePath: workspaceDir, AccessMode: core.WorkspaceReadOnly})
	if err != nil {
		t.Fatalf("create read-only environment: %v", err)
	}
	if readonlyEnvironment.RuntimeRef != readonlyRef {
		t.Fatalf("read-only runtime ref = %q", readonlyEnvironment.RuntimeRef)
	}
	writeReadonly, err := service.Exec(ctx, "readonly", core.ExecutionRequest{Argv: []string{"sh", "-c", "touch /workspace/should-fail"}})
	if err == nil || writeReadonly.ExitCode == 0 {
		t.Fatalf("read-only workspace unexpectedly allowed write: result=%#v err=%v", writeReadonly, err)
	}
	if err := service.Delete(ctx, "readonly"); err != nil {
		t.Fatalf("delete read-only environment: %v", err)
	}
}

func credentialExposureMarkers(t *testing.T) []string {
	t.Helper()
	home, err := os.UserHomeDir()
	if err != nil {
		home = ""
	}
	markers := []string{
		"/var/lib/incus/unix.socket",
		"/var/lib/incus/unix.socket.user",
	}
	if home != "" {
		markers = append(markers, home+"/.ssh", home+"/.aws", home+"/.config/gh")
	}
	return markers
}
