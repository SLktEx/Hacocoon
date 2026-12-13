package incus

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestDefaultBaseDockerPreparationPreservesManagedRootsWhileActive(t *testing.T) {
	root, trace := prepareDefaultBaseDockerFixture(t)
	config := filepath.Join(root, "etc/docker/daemon.json")
	before, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	var values map[string]any
	if err := json.Unmarshal(before, &values); err != nil {
		t.Fatal(err)
	}
	if values["data-root"] != "/var/lib/hacocoon-oci/docker" || values["exec-root"] != "/run/docker" || values["containerd"] != "/run/docker/containerd/containerd.sock" || values["group"] != "root" {
		t.Fatalf("Docker must use the managed Store and its own transient socket: %s", before)
	}
	if _, configured := values["storage-driver"]; configured {
		t.Fatal("the Base must leave storage driver selection to Docker")
	}

	// The same guard used during Environment creation must accept the Base's
	// configuration even after an explicit start, without rewriting user data.
	script := strings.ReplaceAll(strings.ReplaceAll(persistentDockerConfiguration, "/etc/", root+"/etc/"), "/var/lib/docker", root+"/var/lib/docker")
	script = strings.ReplaceAll(script, "info.st_uid != 0 or ", "") // non-root fixture; production retains uid validation
	for range 2 {
		command := exec.Command("/bin/sh", "-ec", script)
		command.Env = []string{"PATH=" + filepath.Join(root, "bin") + ":/usr/bin:/bin", "TRACE=" + trace}
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("prepare already managed Docker: %v %s", err, output)
		}
	}
	after, err := os.ReadFile(config)
	if err != nil || string(after) != string(before) {
		t.Fatalf("managed configuration changed: %v %s", err, after)
	}
	operations, err := os.ReadFile(trace)
	if err != nil {
		t.Fatal(err)
	}
	// Fixture binaries record every attempted invocation. Building the Base may
	// validate configuration, but must never start or enable the Docker runtimes.
	expected := "dockerd --validate --config-file " + config + "\n" +
		"containerd --config " + filepath.Join(root, "etc/docker/containerd.toml") + " config dump\n" +
		"systemctl enable containerd.service buildkit.service\n"
	if string(operations) != expected {
		t.Fatalf("unexpected runtime operations: %q", operations)
	}
}

func TestDefaultBaseDockerServicesRequireAnOCIMount(t *testing.T) {
	root, _ := prepareDefaultBaseDockerFixture(t)
	analyze, err := exec.LookPath("systemd-analyze")
	if err != nil {
		t.Skip("systemd-analyze is required to evaluate the actual unit conditions")
	}
	for _, unit := range []string{"docker.service", "hacocoon-docker-containerd.service"} {
		data, err := os.ReadFile(filepath.Join(root, "etc/systemd/system", unit))
		if err != nil {
			t.Fatal(err)
		}
		var condition string
		for _, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(line, "ConditionPathIsMountPoint=") {
				condition = line
			}
		}
		if condition != "ConditionPathIsMountPoint=/var/lib/hacocoon-oci" {
			t.Fatalf("%s must require the OCI attachment: %q", unit, condition)
		}
		for _, scenario := range []struct {
			name, path string
			mounted    bool
		}{
			{"missing", filepath.Join(root, "absent"), false},
			{"ordinary-directory", root, false},
			{"mounted", "/", true},
		} {
			t.Run(unit+"/"+scenario.name, func(t *testing.T) {
				argument := strings.Replace(condition, "/var/lib/hacocoon-oci", scenario.path, 1)
				output, err := exec.Command(analyze, "condition", argument).CombinedOutput()
				if (err == nil) != scenario.mounted {
					t.Fatalf("evaluate mount condition: %v %s", err, output)
				}
				if exit, ok := err.(*exec.ExitError); ok && exit.ExitCode() != 1 {
					t.Fatalf("condition evaluation failed: %v %s", err, output)
				}
			})
		}
	}
}

// Execute the actual recipe's configuration section in a disposable filesystem.
// Downloads and installation are excluded; runtime invocations only record argv.
func prepareDefaultBaseDockerFixture(t *testing.T) (string, string) {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("Linux Base shell contract")
	}
	const marker = "install -d -m 0755 /etc/docker\n"
	_, tail, ok := strings.Cut(string(trustedHostOpenSSHSetup), marker)
	if !ok {
		t.Fatal("Base recipe has no managed Docker configuration")
	}
	root := t.TempDir()
	for _, directory := range []string{"bin", "runtime", "etc/systemd/system"} {
		if err := os.MkdirAll(filepath.Join(root, directory), 0755); err != nil {
			t.Fatal(err)
		}
	}
	trace := filepath.Join(root, "trace")
	stub := "#!/bin/sh\nprintf '%s %s\\n' \"${0##*/}\" \"$*\" >> \"$TRACE\"\n"
	for _, binary := range []string{"runtime/dockerd", "runtime/containerd", "bin/systemctl"} {
		if err := os.WriteFile(filepath.Join(root, binary), []byte(stub), 0755); err != nil {
			t.Fatal(err)
		}
	}
	script := strings.NewReplacer("/etc/", root+"/etc/", "/usr/local/lib/hacocoon/docker", root+"/runtime", "/var/lib/apt/lists", root+"/var/lib/apt/lists").Replace(marker + tail)
	command := exec.Command("/bin/sh", "-ec", script)
	command.Env = []string{"PATH=" + filepath.Join(root, "bin") + ":/usr/bin:/bin", "TRACE=" + trace}
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("prepare Docker Base configuration: %v %s", err, output)
	}
	return root, trace
}
