//go:build linux

package incus

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	basebuild "github.com/SLktEx/Hacocoon/internal/base/build"
	"github.com/SLktEx/Hacocoon/internal/core"
	persistentresource "github.com/SLktEx/Hacocoon/internal/storage/resource"
	"github.com/SLktEx/Hacocoon/internal/workspace"
)

// Extend the required Packer acceptance test in its private project/catalog.
// Build the shipped recipe through normal Host tooling; do not supplement the
// guest's packages, runtime configuration or Policy. Failed resources remain
// owned and available for the parent fixture's diagnostics.
func verifyPackerManagedDockerBase(t *testing.T, ctx context.Context, r *Runtime, envs *workspace.Service, resources *persistentresource.Service, directory, binary, socket, detachedDriver string, inputs selfBuildInputs) core.BaseName {
	t.Helper()
	const base core.BaseName = "packer-docker-tools"
	args := packerFixtureBuildArgs(r.project, base)
	args[len(args)-1] = trustedHostOpenSSHBaseBuildDir
	output, runErr := r.runner.Run(ctx, "incus", args...)
	var built basebuild.Result
	if json.Unmarshal([]byte(output.Stdout), &built) != nil {
		t.Fatal("managed Base build did not return a complete result")
	}
	if runErr != nil || output.ExitCode != 0 || output.StdoutTruncated || built.State != "ready" || built.Base.Name != base || built.Base.Revision == "" || built.Builder != "" {
		packerNestedFailureDiagnostics(t, ctx, r.runner, r.project, built.Builder)
		t.Fatalf("managed Base build failed; %s", packerFailureSummary(built))
	}
	t.Log("PASS shipped OpenSSH/nerdctl/Docker Base recipe built and imported through normal Packer entry")

	work := filepath.Join(directory, "docker-workspace")
	if err := os.Mkdir(work, 0755); err != nil {
		t.Fatal(err)
	}
	resource, err := resources.Create(ctx, "oci:packer-docker", OCIStoreKind)
	if err != nil {
		t.Fatal(err)
	}
	environment, err := envs.Create(ctx, core.EnvironmentSpec{
		Name: "packer-docker-verify", Base: base, WorkspacePath: work, DeferStart: true,
		PersistentResource: resource.ID, ExpectedResource: resource.Ref(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if environment.Base == nil || environment.Base.Revision != built.Base.Revision || environment.PersistentResource != resource.Ref() {
		t.Fatal("managed Base Environment did not retain its exact Image and OCI owner")
	}
	if err := envs.StartForWorkspace(ctx, environment.Name, environment.Workspace.ID); err != nil {
		t.Fatal(err)
	}
	guest := func(stage, script string) string {
		t.Helper()
		commandContext, cancel := context.WithTimeout(ctx, 3*time.Minute)
		defer cancel()
		result, err := envs.ExecForWorkspace(commandContext, environment.Name, environment.Workspace.ID, core.ExecutionRequest{Argv: []string{"/bin/sh", "-ec", script}})
		if err != nil || result.ExitCode != 0 || result.StdoutTruncated || result.StderrTruncated {
			t.Fatalf("managed Docker %s failed; exit=%d categories=%v", stage, result.ExitCode, packerFailureCategories(&result))
		}
		return strings.TrimSpace(result.Stdout)
	}
	assertStopped := func() {
		t.Helper()
		guest("inactive services", `test "$(systemctl is-enabled docker.service)" = disabled
test "$(systemctl show --property=ActiveState --value docker.service)" = inactive
test "$(systemctl show --property=ActiveState --value hacocoon-docker-containerd.service)" = inactive`)
	}
	startDocker := func() {
		t.Helper()
		guest("explicit start", "systemctl start docker.service")
		info := guest("info", "docker --host unix:///run/docker.sock info --format '{{.ServerVersion}} {{.DockerRootDir}}'")
		if info != "29.10.2 /var/lib/hacocoon-oci/docker" {
			t.Fatal("Docker did not report the pinned runtime and managed data root")
		}
		guest("runtime separation", `systemctl is-active --quiet hacocoon-docker-containerd.service
test -S /run/docker/containerd/containerd.sock
test -S /run/containerd/containerd.sock
test "$(stat -c '%u:%g' /run/docker.sock)" = 0:0
test ! -S /var/lib/incus/unix.socket
test ! -S /run/hacocoon/control.sock
test ! -S /var/lib/hacocoon-control.sock
test ! -S /var/lib/packer-fixture.sock`)
	}
	assertStopped()
	startDocker()
	guest("preinstalled OpenSSH", "test -x /usr/sbin/sshd; /usr/sbin/sshd -t")
	guest("offline image import", managedDockerOfflineImage)
	image := guest("image identity", "docker --host unix:///run/docker.sock image inspect --format '{{.Id}}' hacocoon-docker-smoke:local")
	if !strings.HasPrefix(image, "sha256:") || !baseFingerprintPattern.MatchString(strings.TrimPrefix(image, "sha256:")) {
		t.Fatal("offline Docker image has no complete content identity")
	}
	guest("non-root workload", managedDockerNonRootWorkload)
	if owner := guest("workload ownership", "stat -c '%u:%g' /workspace/nonroot/probe"); owner != "1000:1000" {
		t.Fatal("Docker workload did not write as the non-root user")
	}
	selfBuildReceipt := verifyManagedDockerSelfBuild(t, ctx, r, environment, inputs, guest)
	verifyManagedDockerDetached(t, ctx, r, environment, directory, binary, socket, image, detachedDriver)
	guest("explicit stop", "systemctl stop docker.service")
	assertStopped()
	startDocker()
	if err := envs.StopForWorkspace(ctx, environment.Name, environment.Workspace.ID); err != nil {
		t.Fatal(err)
	}
	if err := envs.StartForWorkspace(ctx, environment.Name, environment.Workspace.ID); err != nil {
		t.Fatal(err)
	}
	assertStopped()
	if after := inspectManagedDockerSelfBuild(t, guest); after != selfBuildReceipt {
		t.Fatal("self-build artifacts or their ownership changed across Environment restart")
	}
	t.Log("PASS Hacocoon self-built binary and core test receipt retained with the same hashes and UID/GID 1000 after Environment restart")
	if contents := guest("retained Workspace", "cat /workspace/nonroot/probe"); contents != "uid=1000" {
		t.Fatal("non-root Workspace output did not survive Environment restart")
	}
	startDocker()
	if after := guest("retained image", "docker --host unix:///run/docker.sock image inspect --format '{{.Id}}' hacocoon-docker-smoke:local"); after != image {
		t.Fatal("Docker image identity did not survive Environment restart")
	}
	guest("continued non-root workload", managedDockerNonRootWorkload)
	if contents := guest("continued Workspace", "cat /workspace/nonroot/probe"); contents != "uid=1000\nuid=1000" {
		t.Fatal("resumed non-root workload did not continue the same Workspace")
	}
	if err := envs.StopForWorkspace(ctx, environment.Name, environment.Workspace.ID); err != nil {
		t.Fatal(err)
	}
	if err := envs.Delete(ctx, environment.Name); err != nil {
		t.Fatal(err)
	}
	if err := resources.Delete(ctx, resource.ID); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(work); err != nil {
		t.Fatal(err)
	}
	t.Log("PASS managed Docker start/info, offline UID 1000 workload, explicit stop, Environment restart without Docker autostart, retained image/Workspace, explicit continuation and owned cleanup")
	return base
}

// Keep the ordinary CLI/controller/Incus execution path in this private fixture.
// This driver owns only local caller processes and three exact Docker identities;
// the parent retains failed Environments and performs canonical cleanup on success.
func verifyManagedDockerDetached(t *testing.T, ctx context.Context, r *Runtime, environment core.Environment, directory, binary, socket, image, driver string) {
	t.Helper()
	// Validation branch only: five minutes of real offline core tests, plus the
	// existing three-minute observation/cleanup allowance. No workflow changes.
	ctx, cancel := context.WithTimeout(ctx, 8*time.Minute)
	defer cancel()
	transcript, err := os.CreateTemp(directory, "detached-result-")
	if err != nil {
		t.Fatal("detached fixture capture unavailable")
	}
	defer func() {
		if err := transcript.Close(); err != nil {
			t.Error("detached fixture capture close failed")
		}
		if err := os.Remove(transcript.Name()); err != nil {
			t.Error("detached fixture capture cleanup failed")
		}
	}()
	command := exec.CommandContext(ctx, "python3", driver, binary, environment.Name, r.project, environment.RuntimeRef, image, "core-300")
	command.Env = append(os.Environ(), "HACO_CONTROL_SOCKET="+socket)
	command.Stdout, command.Stderr = transcript, io.Discard
	// Let the driver's existing exact-child cleanup run before bounded fallback.
	command.Cancel = func() error { return command.Process.Signal(os.Interrupt) }
	command.WaitDelay = 45 * time.Second
	runErr := command.Run()
	if _, err := transcript.Seek(0, io.SeekStart); err != nil {
		t.Fatal("detached fixture capture unreadable")
	}
	var receipt struct {
		State              string `json:"state"`
		Phase              string `json:"phase"`
		CompletedExit      int    `json:"completed_exit_code"`
		WaiterCancelExit   int    `json:"waiter_cancel_exit_code"`
		StoppedExit        int    `json:"stopped_exit_code"`
		ArtifactsRecovered int    `json:"artifacts_recovered"`
		ContainersRemoved  int    `json:"containers_removed"`
		WorkloadUID        int    `json:"workload_uid"`
		AIInferences       *int   `json:"ai_inferences"`
		CoreWork           *struct {
			ElapsedCS     int    `json:"elapsed_cs"`
			AfterCallerMS int    `json:"after_caller_ms"`
			Rounds        int    `json:"rounds"`
			CorePassed    int    `json:"core_passed"`
			CoreSHA256    string `json:"core_sha256"`
		} `json:"core_work"`
	}
	data, readErr := io.ReadAll(io.LimitReader(transcript, 4097))
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	if readErr != nil || len(data) > 4096 || decoder.Decode(&receipt) != nil || decoder.Decode(new(any)) != io.EOF {
		t.Fatal("detached fixture result unavailable or malformed")
	}
	if runErr != nil || receipt.State != "succeeded" || receipt.Phase != "complete" || receipt.CompletedExit != 17 || receipt.WaiterCancelExit != 130 || (receipt.StoppedExit != 23 && receipt.StoppedExit != 137) || receipt.ArtifactsRecovered != 2 || receipt.ContainersRemoved != 3 || receipt.WorkloadUID != 1000 || receipt.AIInferences == nil || *receipt.AIInferences != 0 {
		phase := receipt.Phase
		switch phase {
		case "prepare", "launch_complete", "launch_cancel", "launch_sentinel", "waiter_cancel", "recover_complete", "cancel_container", "recover_sentinel", "cleanup", "complete":
		default:
			phase = "unknown"
		}
		t.Fatalf("managed Docker detached fixture failed; phase=%s", phase)
	}
	core := receipt.CoreWork
	if core == nil || core.ElapsedCS < 30000 || core.ElapsedCS > 42000 || core.AfterCallerMS < 300000 || core.AfterCallerMS > 420000 || core.Rounds < 1 || core.Rounds > 999999 || core.CorePassed < 1 || core.CorePassed > 999999 || !baseFingerprintPattern.MatchString(core.CoreSHA256) {
		t.Fatal("five-minute detached core execution receipt unavailable")
	}
	t.Logf("PASS detached offline core tests after launching CLI returned: elapsed_centiseconds=%d after_caller_milliseconds=%d rounds=%d last_round_core_passed=%d core_receipt_sha256=%s; same exact container/lifetime, read-only public source/SDK, UID1000, network none, exit17, separate stdout/stderr/artifact recovery and exact cleanup; AI inferences=0", core.ElapsedCS, core.AfterCallerMS, core.Rounds, core.CorePassed, core.CoreSHA256)
	t.Logf("PASS managed Docker detached caller exit, independent inspect/logs/artifact recovery, UID 1000, exit 17, wait caller cancellation 130 with container retained, exact container stop exit %d, sentinel retained and three exact container removals; AI inferences=0", receipt.StoppedExit)
}

// Normal go test runs from the package directory. Precompiled native tests may
// run elsewhere, so the maintained runner supplies an explicit absolute path.
func resolveManagedDockerDetachedDriver(path string) (string, error) {
	if path == "" {
		var err error
		path, err = filepath.Abs(filepath.Join("..", "..", "..", "tools", "environment_docker_detached.py"))
		if err != nil {
			return "", errors.New("detached fixture driver working directory unavailable")
		}
	}
	if !filepath.IsAbs(path) {
		return "", errors.New("detached fixture driver must be absolute")
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", errors.New("detached fixture driver must be an existing regular file; set HACO_E2E_DOCKER_DETACHED_DRIVER")
	}
	return path, nil
}

// Assemble only the public distro shell and its libraries already in the Base.
// No registry, credential, Policy exception or helper-package install is needed.
const managedDockerOfflineImage = `rootfs=$(mktemp)
trap 'rm -f "$rootfs"' 0 HUP INT TERM
python3 -I - "$rootfs" <<'PY'
import os, subprocess, sys, tarfile
dependencies = subprocess.check_output(['ldd', '/bin/sh'], text=True)
if 'not found' in dependencies:
    raise SystemExit('public shell dependency missing')
paths = {'/bin/sh'}
for field in dependencies.split():
    if field.startswith('/'):
        if not os.path.isfile(field):
            raise SystemExit('public shell dependency is not a file')
        paths.add(field)
with tarfile.open(sys.argv[1], 'w', dereference=True) as archive:
    for path in sorted(paths):
        archive.add(path, arcname=path.lstrip('/'), recursive=False)
PY
docker --host unix:///run/docker.sock image import "$rootfs" hacocoon-docker-smoke:local
install -d -m 0755 -o 1000 -g 1000 /workspace/nonroot
`

const managedDockerNonRootWorkload = `docker --host unix:///run/docker.sock run --rm --pull never --network none --read-only --cap-drop ALL --security-opt no-new-privileges --user 1000:1000 --mount type=bind,src=/workspace/nonroot,dst=/work hacocoon-docker-smoke:local /bin/sh -ec '
actual_uid=
while IFS=: read -r key value; do
  if test "$key" = Uid; then
    set -- $value
    test "$1" = 1000 && test "$2" = 1000
    actual_uid=$2
    break
  fi
done < /proc/self/status
test "$actual_uid" = 1000
printf "uid=%s\n" "$actual_uid" >> /work/probe
'
`
