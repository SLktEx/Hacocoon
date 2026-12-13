//go:build linux

package incus

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	basebuild "github.com/SLktEx/Hacocoon/internal/base/build"
	"github.com/SLktEx/Hacocoon/internal/core"
	"github.com/SLktEx/Hacocoon/internal/host"
	"github.com/SLktEx/Hacocoon/internal/state"
	persistentresource "github.com/SLktEx/Hacocoon/internal/storage/resource"
	"github.com/SLktEx/Hacocoon/internal/workspace"
)

var gitHandoverHeadPattern = regexp.MustCompile(`^[a-f0-9]{40}\n$`)
var gitHandoverVersionPattern = regexp.MustCompile(`^git version [0-9]+\.[0-9]+\.[0-9]+(?:\.[0-9]+)?\n$`)
var gitHandoverLifetimePattern = regexp.MustCompile(`^20[0-9]{2}-[0-9T:.-]+Z$`)

const gitHandoverEnvironment = "packer-git-verify"
const gitHandoverDirty = " M calc.sh\n M test.sh\n?? notes.txt\n"

var gitHandoverEnvironmentValues = []string{
	"PATH=/usr/bin:/bin", "HOME=/work/home", "XDG_CONFIG_HOME=/work/home",
	"XDG_CACHE_HOME=/work/cache", "TMPDIR=/work/tmp", "LC_ALL=C",
	"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_SYSTEM=/dev/null", "GIT_CONFIG_GLOBAL=/dev/null",
	"GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0",
	"GIT_AUTHOR_DATE=2000-01-01T00:00:00Z", "GIT_COMMITTER_DATE=2000-01-01T00:00:00Z",
}

type gitHandoverFixture struct {
	t                *testing.T
	ctx              context.Context
	binary, socket   string
	image, owner     string
	container, path  string
	created, started string
	phase            string
	head             string
}

func (f *gitHandoverFixture) call(args ...string) string {
	f.t.Helper()
	ctx, cancel := context.WithTimeout(f.ctx, 30*time.Second)
	defer cancel()
	argv := append([]string{"HACO_CONTROL_SOCKET=" + f.socket, f.binary}, args...)
	result, err := (host.ExecRunner{MaxOutputBytes: 64 << 10}).RunWithInput(ctx, []byte{}, "/usr/bin/env", argv...)
	if err != nil || result.ExitCode != 0 || result.StdoutTruncated || result.StderrTruncated {
		f.t.Fatalf("local Git fixture ordinary CLI failed; phase=%s exit=%d runner_error=%t", f.phase, result.ExitCode, err != nil)
	}
	return result.Stdout
}

func (f *gitHandoverFixture) guest(args ...string) string {
	f.t.Helper()
	return f.call(append([]string{"exec", gitHandoverEnvironment, "--"}, args...)...)
}

func (f *gitHandoverFixture) docker(args ...string) string {
	f.t.Helper()
	return f.guest(append([]string{"/usr/local/bin/docker", "--host", "unix:///run/docker.sock"}, args...)...)
}

func (f *gitHandoverFixture) git(args ...string) string {
	f.t.Helper()
	return f.docker(append([]string{"exec", "--user", "1000:1000", "--workdir", "/work/repo", f.container, "/usr/bin/git", "--no-pager"}, args...)...)
}

func (f *gitHandoverFixture) inspect(running, sameStart bool) {
	f.t.Helper()
	state := "0"
	if running {
		state = "1"
	}
	raw := f.guest("python3", "-I", "-c", gitHandoverInspect,
		f.container, "haco-git-"+f.owner, f.owner, f.image, f.path, state)
	var observed struct {
		Created string `json:"created"`
		Started string `json:"started"`
	}
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if len(raw) > 1024 || decoder.Decode(&observed) != nil || decoder.Decode(new(any)) != io.EOF || !gitHandoverLifetimePattern.MatchString(observed.Created) || !gitHandoverLifetimePattern.MatchString(observed.Started) {
		f.t.Fatal("local Git container lifetime observation unavailable")
	}
	if f.created != "" && observed.Created != f.created || sameStart && f.started != "" && observed.Started != f.started {
		f.t.Fatal("local Git container was replaced or unexpectedly restarted")
	}
	f.created, f.started = observed.Created, observed.Started
}

func (f *gitHandoverFixture) launch() {
	f.t.Helper()
	f.phase = "launch"
	f.guest("/bin/sh", "-ec", `test ! -e "$1"; test ! -L "$1"; mkdir -m 0755 -- "$1"; install -d -m 0755 -o 1000 -g 1000 "$1/repo" "$1/home" "$1/cache" "$1/tmp"`, "--", f.path)
	args := []string{"run", "--detach", "--interactive", "--pull", "never", "--restart", "no",
		"--name", "haco-git-" + f.owner, "--label", "org.hacocoon.git-handover=" + f.owner,
		"--network", "none", "--read-only", "--cap-drop", "ALL", "--security-opt", "no-new-privileges",
		"--memory", "64m", "--pids-limit", "32", "--cpus", "1", "--user", "1000:1000", "--workdir", "/work/repo",
		"--mount", "type=bind,src=" + f.path + ",dst=/work"}
	for _, value := range gitHandoverEnvironmentValues {
		args = append(args, "--env", value)
	}
	args = append(args, f.image, "/bin/sh")
	f.container = strings.TrimSpace(f.docker(args...))
	if !baseFingerprintPattern.MatchString(f.container) {
		f.t.Fatal("local Git container identity unavailable; fixture retained")
	}
	f.inspect(true, false)
}

func (f *gitHandoverFixture) actor(phase string) {
	f.t.Helper()
	switch phase {
	case "a0", "b0", "a1", "b1", "resumed":
	default:
		f.t.Fatal("unexpected local Git actor phase")
	}
	f.phase = phase
	f.inspect(true, true)
	if output := f.docker("exec", "--user", "1000:1000", "--workdir", "/work/repo", f.container,
		"/bin/sh", "-ec", gitHandoverActor, "--", "/work", "1000", phase); output != "ACTOR_OK\n" {
		f.t.Fatal("local Git actor did not return its exact success receipt")
	}
	head := f.git("rev-parse", "HEAD")
	if !gitHandoverHeadPattern.MatchString(head) || f.head != "" && head != f.head || f.git("branch", "--show-current") != "handover\n" {
		f.t.Fatal("successive local Git actor changed the original HEAD or branch")
	}
	f.head = head
	f.inspect(true, true)
}

type gitHandoverState struct {
	Branch, Head, Status, GitVersion string
	Hashes                           map[string]string
}

func (f *gitHandoverFixture) observe() gitHandoverState {
	f.t.Helper()
	f.inspect(true, true)
	result := gitHandoverState{Branch: f.git("branch", "--show-current"), Head: f.git("rev-parse", "HEAD"),
		Status: f.git("status", "--porcelain=v1"), GitVersion: f.git("--version")}
	if result.Branch != "handover\n" || result.Head != f.head || result.Status != gitHandoverDirty || !gitHandoverVersionPattern.MatchString(result.GitVersion) || f.git("remote") != "" {
		f.t.Fatal("local Git branch, HEAD, dirty state, version or remote changed")
	}
	raw := f.guest("python3", "-I", "-c", gitHandoverFiles, f.path, "1000", "1000", "0")
	if len(raw) > 2048 || json.Unmarshal([]byte(raw), &result.Hashes) != nil || len(result.Hashes) != 8 {
		f.t.Fatal("local Git file ownership/hash observation unavailable")
	}
	for _, name := range []string{"repo/.git/HEAD", "repo/.git/config", "repo/.git/index", "repo/calc.sh", "repo/test.sh", "repo/notes.txt", "home/sentinel", "cache/sentinel"} {
		if !baseFingerprintPattern.MatchString(result.Hashes[name]) {
			f.t.Fatal("local Git file digest invalid")
		}
	}
	return result
}

func (f *gitHandoverFixture) restart() {
	f.t.Helper()
	f.phase = "restart"
	f.inspect(true, true)
	previousStart := f.started
	f.call("env", "stop", gitHandoverEnvironment)
	f.call("env", "start", gitHandoverEnvironment)
	f.guest("/bin/sh", "-ec", `test "$(systemctl show --property=ActiveState --value docker.service)" = inactive
test "$(systemctl show --property=ActiveState --value hacocoon-docker-containerd.service)" = inactive
systemctl start docker.service`)
	f.inspect(false, true)
	if output := f.docker("start", f.container); strings.TrimSpace(output) != f.container {
		f.t.Fatal("local Git exact container restart was unconfirmed")
	}
	f.inspect(true, false)
	if f.started == previousStart {
		f.t.Fatal("local Git explicit restart did not establish a new running lifetime")
	}
}

func (f *gitHandoverFixture) cleanup() {
	f.t.Helper()
	f.phase = "cleanup"
	f.inspect(true, true)
	if output := f.docker("stop", "--timeout", "1", f.container); strings.TrimSpace(output) != f.container {
		f.t.Fatal("local Git exact container stop was unconfirmed")
	}
	f.inspect(false, true)
	if output := f.docker("rm", f.container); strings.TrimSpace(output) != f.container {
		f.t.Fatal("local Git exact container removal was unconfirmed")
	}
	if output := f.docker("container", "ls", "--all", "--no-trunc", "--quiet", "--filter", "id="+f.container); output != "" {
		f.t.Fatal("local Git removed container remains present")
	}
}

// Add a normal custom developer Base, rather than installing Git into the
// already-accepted standard Base or changing managed Git/Broker permissions.
func buildGitHandoverBase(t *testing.T, ctx context.Context, r *Runtime) basebuild.Result {
	t.Helper()
	const destination = "/root/packer-git-handover"
	command := func(args ...string) {
		t.Helper()
		out, err := r.runner.Run(ctx, "incus", args...)
		if err != nil || out.ExitCode != 0 || out.StdoutTruncated || out.StderrTruncated {
			t.Fatal("custom Git context staging failed; fixed context retained")
		}
	}
	command("exec", trustedHostName, "--project", r.project, "--", "mkdir", "-m", "0700", destination)
	directory := t.TempDir()
	for name, value := range map[string][]byte{
		"base.pkr.hcl": trustedHostOpenSSHPacker,
		"setup.sh":     append(append([]byte(nil), trustedHostOpenSSHSetup...), []byte(gitHandoverProvision)...),
	} {
		path := filepath.Join(directory, name)
		if err := os.WriteFile(path, value, 0600); err != nil {
			t.Fatal(err)
		}
		command("file", "push", path, trustedHostName+destination+"/"+name, "--project", r.project,
			"--uid", "0", "--gid", "0", "--mode", "0644")
	}
	args := packerFixtureBuildArgs(r.project, "packer-git-tools")
	args[len(args)-1] = destination
	out, err := r.runner.Run(ctx, "incus", args...)
	var result basebuild.Result
	if json.Unmarshal([]byte(out.Stdout), &result) != nil || err != nil || out.ExitCode != 0 || out.StdoutTruncated || out.StderrTruncated || result.State != "ready" || result.Base.Name != "packer-git-tools" || result.Base.Revision == "" || result.Builder != "" {
		packerNestedFailureDiagnostics(t, ctx, r.runner, r.project, result.Builder)
		t.Fatalf("custom Git Base build failed; %s", packerFailureSummary(result))
	}
	command("exec", trustedHostName, "--project", r.project, "--", "rm", "-r", "--", destination)
	return result
}

func verifyPackerGitHandover(t *testing.T, ctx context.Context, r *Runtime, envs *workspace.Service, resources *persistentresource.Service, catalog *state.EnvironmentJSONStore, directory, binary, socket string) core.BaseName {
	t.Helper()
	base := buildGitHandoverBase(t, ctx, r)
	t.Log("PASS explicit custom Git developer Base built/imported through normal Packer; shipped default Base unchanged")
	work := filepath.Join(directory, "git-workspace")
	if err := os.Mkdir(work, 0755); err != nil {
		t.Fatal(err)
	}
	resource, err := resources.Create(ctx, "oci:packer-git", OCIStoreKind)
	if err != nil {
		t.Fatal(err)
	}
	environment, err := envs.Create(ctx, core.EnvironmentSpec{Name: gitHandoverEnvironment, Base: base.Base.Name,
		WorkspacePath: work, DeferStart: true, PersistentResource: resource.ID, ExpectedResource: resource.Ref()})
	if err != nil {
		t.Fatal(err)
	}
	generation, err := catalog.EnvironmentInstance(ctx, environment)
	if err != nil || environment.Base == nil || environment.Base.Revision != base.Base.Revision || environment.PersistentResource != resource.Ref() {
		t.Fatal("custom Git Environment identity unavailable")
	}
	if err := envs.StartForWorkspace(ctx, environment.Name, environment.Workspace.ID); err != nil {
		t.Fatal(err)
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		t.Fatal(err)
	}
	calls, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	f := gitHandoverFixture{t: t, ctx: calls, binary: binary, socket: socket, owner: hex.EncodeToString(nonce[:]), phase: "prepare"}
	f.path = "/workspace/git-" + f.owner
	f.guest("/bin/sh", "-ec", `test "$(systemctl show --property=ActiveState --value docker.service)" = inactive
systemctl start docker.service
test -x /usr/bin/git`)
	tag := "hacocoon-git-" + f.owner + ":local"
	f.guest("/bin/sh", "-ec", `existing=$(docker --host unix:///run/docker.sock image ls --quiet --filter "reference=$1")
test -z "$existing"
directory=$(mktemp -d)
trap 'rm -rf "$directory"' 0 HUP INT TERM
python3 -I - "$directory/rootfs.tar" 0 <<'PY'
`+gitHandoverImageArchive+`
PY
docker --host unix:///run/docker.sock image import "$directory/rootfs.tar" "$1"`, "--", tag)
	f.image = strings.TrimSpace(f.docker("image", "inspect", "--format", "{{.Id}}", tag))
	if !strings.HasPrefix(f.image, "sha256:") || !baseFingerprintPattern.MatchString(strings.TrimPrefix(f.image, "sha256:")) {
		t.Fatal("custom Git offline image identity unavailable")
	}
	f.launch()
	for _, actor := range []string{"a0", "b0", "a1", "b1"} {
		f.actor(actor)
	}
	before := f.observe()
	f.restart()
	if after := f.observe(); !reflect.DeepEqual(before, after) {
		t.Fatal("Git branch/HEAD/dirty files/ownership/tool/cache changed across restart")
	}
	f.actor("resumed")
	after := f.observe()
	if before.Head != after.Head || before.Hashes["repo/notes.txt"] == after.Hashes["repo/notes.txt"] {
		t.Fatal("resumed Git actor did not continue the same dirty work")
	}
	for name, hash := range before.Hashes {
		if name != "repo/notes.txt" && hash != after.Hashes[name] {
			t.Fatal("resumed local Git actor changed retained files or cache unexpectedly")
		}
	}
	current, err := envs.Get(ctx, environment.Name)
	currentGeneration, generationErr := catalog.EnvironmentInstance(ctx, environment)
	if err != nil || generationErr != nil || currentGeneration != generation || current.RuntimeRef != environment.RuntimeRef || current.Workspace != environment.Workspace || !reflect.DeepEqual(current.Base, environment.Base) || current.PersistentResource != environment.PersistentResource {
		t.Fatal("local Git handover changed its canonical Environment or Workspace identity")
	}
	f.cleanup()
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
	encoded, err := json.Marshal(after)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(encoded)
	t.Logf("PASS local Git CLI actors A-B-A-B and explicit same-container restart; environments=1 containers=1 uid=1000 gid=1000 concurrent_commands=1 AI_inferences=0 branch=handover head=%s dirty_tracked=2 untracked=1 state_sha256=%x Git=%s; same Workspace/Base/OCI/generation, file/config/index owner, home/cache and exact cleanup verified; VSCode/Codex not exercised", strings.TrimSpace(after.Head), digest, strings.TrimSpace(after.GitVersion))
	return base.Base.Name
}
