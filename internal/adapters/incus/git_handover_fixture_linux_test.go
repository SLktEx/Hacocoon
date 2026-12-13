//go:build linux

package incus

import (
	"archive/tar"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/SLktEx/Hacocoon/internal/host"
)

func gitHandoverTestRun(t *testing.T, args ...string) (host.Result, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return (host.ExecRunner{MaxOutputBytes: 64 << 10}).RunWithInput(ctx, []byte{}, args[0], args[1:]...)
}

func TestGitHandoverActorsUseRealLocalGitAndKeepDirtyState(t *testing.T) {
	root := t.TempDir()
	for _, directory := range []string{"repo", "home", "cache", "tmp"} {
		if err := os.Mkdir(filepath.Join(root, directory), 0755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "core.hooksPath")
	t.Setenv("GIT_CONFIG_VALUE_0", "/not-the-fixture")
	environment := []string{"/usr/bin/env", "-i"}
	for _, value := range gitHandoverEnvironmentValues {
		environment = append(environment, strings.ReplaceAll(value, "/work/", root+"/"))
	}
	// Only the mount/UID assertions are native-only. Run the exact editing,
	// commit and shell-test body through separate local processes with real Git.
	body := "set -efu\nroot=$1\nphase=$2\n" + gitHandoverActor[strings.Index(gitHandoverActor, `cd "$root/repo"`):]
	var head string
	for _, phase := range []string{"a0", "b0", "a1", "b1", "resumed"} {
		result, err := gitHandoverTestRun(t, append(append([]string(nil), environment...), "/bin/sh", "-ec", body, "--", root, phase)...)
		if err != nil || result.ExitCode != 0 || result.Stdout != "ACTOR_OK\n" {
			t.Fatalf("actor %s failed: exit=%d", phase, result.ExitCode)
		}
		git := func(args ...string) string {
			t.Helper()
			cmd := append(append([]string(nil), environment...), "/usr/bin/git", "-C", filepath.Join(root, "repo"))
			out, err := gitHandoverTestRun(t, append(cmd, args...)...)
			if err != nil {
				t.Fatal("real local Git observation failed")
			}
			return out.Stdout
		}
		current := git("rev-parse", "HEAD")
		if !gitHandoverHeadPattern.MatchString(current) || head != "" && current != head || git("branch", "--show-current") != "handover\n" || git("status", "--porcelain=v1") != gitHandoverDirty {
			t.Fatal("actor lost branch, original HEAD or dirty tracked/untracked state")
		}
		head = current
	}
	for name, want := range map[string]string{
		"repo/notes.txt": "A\nB\nA\nB\ncontinued\n", "home/sentinel": "private-home\n", "cache/sentinel": "shared-cache\n",
	} {
		got, err := os.ReadFile(filepath.Join(root, name))
		if err != nil || string(got) != want {
			t.Fatal("successive actor lost untracked work or private cache/home sentinel")
		}
	}
}

func makeGitHandoverFiles(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, directory := range []string{"repo", "repo/.git", "home", "cache"} {
		if err := os.Mkdir(filepath.Join(root, directory), 0755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"repo/.git/HEAD", "repo/.git/config", "repo/.git/index", "repo/calc.sh", "repo/test.sh", "repo/notes.txt", "home/sentinel", "cache/sentinel"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("fixture\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func readGitHandoverTestFiles(t *testing.T, root string, uid int) (host.Result, error) {
	t.Helper()
	return gitHandoverTestRun(t, "python3", "-I", "-c", gitHandoverFiles, root,
		strconv.Itoa(uid), strconv.Itoa(os.Getgid()), strconv.Itoa(os.Getuid()))
}

func TestGitHandoverFileObserverRejectsChangedOwnershipAndLinks(t *testing.T) {
	root := makeGitHandoverFiles(t)
	result, err := readGitHandoverTestFiles(t, root, os.Getuid())
	var hashes map[string]string
	if err != nil || json.Unmarshal([]byte(result.Stdout), &hashes) != nil || len(hashes) != 8 {
		t.Fatal("valid bounded workspace files were not observed")
	}
	if _, err := readGitHandoverTestFiles(t, root, os.Getuid()+1); err == nil {
		t.Fatal("foreign file owner accepted")
	}
	for _, kind := range []string{"symlink", "hardlink", "fifo", "directory", "empty", "oversized", "git_directory_link"} {
		t.Run(kind, func(t *testing.T) {
			root := makeGitHandoverFiles(t)
			path := filepath.Join(root, "repo", "notes.txt")
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			var err error
			switch kind {
			case "symlink":
				err = os.Symlink(filepath.Join(root, "home", "sentinel"), path)
			case "hardlink":
				err = os.Link(filepath.Join(root, "home", "sentinel"), path)
			case "fifo":
				result, runErr := gitHandoverTestRun(t, "mkfifo", path)
				if runErr != nil || result.ExitCode != 0 {
					t.Fatal("FIFO fixture creation failed")
				}
			case "directory":
				err = os.Mkdir(path, 0700)
			case "empty":
				err = os.WriteFile(path, nil, 0600)
			case "oversized":
				err = os.WriteFile(path, make([]byte, 65537), 0600)
			case "git_directory_link":
				if err := os.WriteFile(path, []byte("fixture\n"), 0600); err != nil {
					t.Fatal(err)
				}
				err = os.Rename(filepath.Join(root, "repo", ".git"), filepath.Join(root, "retained-git"))
				if err == nil {
					err = os.Symlink(filepath.Join(root, "retained-git"), filepath.Join(root, "repo", ".git"))
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			out, readErr := readGitHandoverTestFiles(t, root, os.Getuid())
			if readErr == nil || out.Stdout != "" {
				t.Fatal("unsafe workspace file was accepted or exposed")
			}
		})
	}
}

func TestGitHandoverPublicImageIncludesOnlyGitShellAndLibraries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runtime.tar")
	info, err := os.Stat("/usr/bin/git")
	if err != nil {
		t.Fatal(err)
	}
	// Some developer sandboxes map public /usr files to nobody. The real native
	// invocation above always requires UID 0 in the custom Base's namespace.
	owner := strconv.FormatUint(uint64(info.Sys().(*syscall.Stat_t).Uid), 10)
	if result, err := gitHandoverTestRun(t, "python3", "-I", "-c", gitHandoverImageArchive, path, owner); err != nil || result.Stdout != "" {
		t.Fatal("public Git runtime archive assembly failed")
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	archive := tar.NewReader(file)
	found := map[string]bool{}
	for {
		header, err := archive.Next()
		if err == io.EOF {
			break
		}
		if err != nil || header.Typeflag != tar.TypeReg || header.Size < 1 {
			t.Fatal("public runtime archive contains nonregular data")
		}
		name := header.Name
		if name != "bin/sh" && name != "usr/bin/git" && !strings.HasPrefix(name, "lib/") && !strings.HasPrefix(name, "lib64/") && !strings.HasPrefix(name, "usr/lib/") {
			t.Fatal("public runtime archive includes configuration or other private paths")
		}
		found[name] = true
	}
	if !found["bin/sh"] || !found["usr/bin/git"] {
		t.Fatal("public runtime archive omits required tools")
	}
}

func TestGitHandoverDockerObservationRejectsForeignContainer(t *testing.T) {
	owner, image, id := strings.Repeat("b", 32), "sha256:"+strings.Repeat("c", 64), strings.Repeat("a", 64)
	row := map[string]any{
		"Id": id, "Name": "/haco-git-" + owner, "Image": image, "RestartCount": 0, "Created": "2026-12-13T01:02:03Z",
		"Config": map[string]any{"Image": image, "User": "1000:1000", "WorkingDir": "/work/repo", "OpenStdin": true, "Labels": map[string]any{"org.hacocoon.git-handover": owner}, "Env": gitHandoverEnvironmentValues},
		"HostConfig": map[string]any{"NetworkMode": "none", "ReadonlyRootfs": true, "Privileged": false, "AutoRemove": false,
			"RestartPolicy": map[string]any{"Name": "no", "MaximumRetryCount": 0}, "CapDrop": []string{"ALL"}, "SecurityOpt": []string{"no-new-privileges"}},
		"State":  map[string]any{"Running": true, "Paused": false, "Restarting": false, "Dead": false, "OOMKilled": false, "Status": "running", "StartedAt": "2026-12-13T01:02:04Z"},
		"Mounts": []any{map[string]any{"Type": "bind", "Source": "/workspace/git-" + owner, "Destination": "/work", "RW": true}},
	}
	for _, tc := range []struct {
		name  string
		path  []string
		value any
	}{
		{"valid", nil, nil}, {"foreign_cid", []string{"Id"}, strings.Repeat("d", 64)},
		{"root_user", []string{"Config", "User"}, "0:0"},
		{"foreign_owner", []string{"Config", "Labels", "org.hacocoon.git-handover"}, "foreign"},
		{"credential_env", []string{"Config", "Env"}, append(append([]string(nil), gitHandoverEnvironmentValues...), "GITHUB_TOKEN=synthetic")},
		{"network", []string{"HostConfig", "NetworkMode"}, "host"},
		{"writable_root", []string{"HostConfig", "ReadonlyRootfs"}, false},
		{"privileged", []string{"HostConfig", "Privileged"}, true},
		{"autorestart", []string{"HostConfig", "RestartPolicy", "Name"}, "always"},
		{"foreign_mount", []string{"Mounts"}, []any{map[string]any{"Type": "bind", "Source": "/", "Destination": "/work", "RW": true}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data, _ := json.Marshal(row)
			var current map[string]any
			if err := json.Unmarshal(data, &current); err != nil {
				t.Fatal(err)
			}
			if len(tc.path) > 0 {
				target := current
				for _, key := range tc.path[:len(tc.path)-1] {
					target = target[key].(map[string]any)
				}
				target[tc.path[len(tc.path)-1]] = tc.value
			}
			data, _ = json.Marshal([]any{current})
			// Exercise the real projection/parser with only Docker's read response
			// substituted. No local management socket or daemon is accessed.
			wrapper := "import subprocess,sys,types\nraw=sys.argv[1].encode()\ndef read(*a,**kw):\n kw['stdout'].write(raw)\n return types.SimpleNamespace(returncode=0)\nsubprocess.run=read\nsys.argv=sys.argv[1:]\n" + gitHandoverInspect
			out, err := gitHandoverTestRun(t, "python3", "-I", "-c", wrapper, string(data), id, "haco-git-"+owner, owner, image, "/workspace/git-"+owner, "1")
			if (err == nil) != (tc.name == "valid") || tc.name != "valid" && out.Stdout != "" {
				t.Fatal("container ownership or isolation validation changed")
			}
			if tc.name == "valid" {
				var projection map[string]string
				if json.Unmarshal([]byte(out.Stdout), &projection) != nil || !reflect.DeepEqual(projection, map[string]string{"created": "2026-12-13T01:02:03Z", "started": "2026-12-13T01:02:04Z"}) {
					t.Fatal("fixed identity projection changed")
				}
			}
		})
	}
}
