package incus

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestManagedDockerDetachedDriverPaths(t *testing.T) {
	root := filepath.Join(t.TempDir(), "a", "b", "repository with spaces")
	packageDirectory := filepath.Join(root, "internal", "adapters", "incus")
	tools := filepath.Join(root, "tools")
	for _, path := range []string{packageDirectory, tools} {
		if err := os.MkdirAll(path, 0755); err != nil {
			t.Fatal(err)
		}
	}
	driver := filepath.Join(tools, "environment_docker_detached.py")
	if err := os.WriteFile(driver, nil, 0644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(tools, "link.py")
	if err := os.Symlink(driver, link); err != nil {
		t.Fatal(err)
	}
	for _, scenario := range []struct {
		name, cwd, input string
		valid            bool
	}{
		{"package fallback", packageDirectory, "", true},
		{"compiled repository explicit", root, driver, true},
		{"compiled repository missing override", root, "", false},
		{"relative override", root, "tools/environment_docker_detached.py", false},
		{"missing file", root, filepath.Join(tools, "missing.py"), false},
		{"directory", root, tools, false},
		{"symlink", root, link, false},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			t.Chdir(scenario.cwd)
			got, err := resolveManagedDockerDetachedDriver(scenario.input)
			if scenario.valid {
				if err != nil || got != driver {
					t.Fatalf("driver=%q err=%v; want exact absolute driver", got, err)
				}
			} else if err == nil || got != "" {
				t.Fatal("unavailable or ambiguous source driver accepted")
			}
		})
	}
}

func TestManagedDockerDetachedDriverFailsBeforeNativeSetup(t *testing.T) {
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, binary, "-test.run=^TestRealIncusPackerBaseBuildE2E$", "-test.v")
	command.Dir = t.TempDir()
	command.Env = append(os.Environ(), "HACO_E2E_PACKER=1", "HACO_E2E_SNAPSHOT_CLI=",
		"HACO_E2E_DOCKER_DETACHED_DRIVER="+filepath.Join(command.Dir, "missing.py"))
	output, err := command.CombinedOutput()
	if err == nil || ctx.Err() != nil || !strings.Contains(string(output), "detached fixture driver must be an existing regular file") ||
		strings.Contains(string(output), "root and candidate CLI/companions required") || strings.Contains(string(output), "exact fixture project/pool=") {
		t.Fatal("missing driver did not fail before native prerequisites and resource preparation")
	}
}
