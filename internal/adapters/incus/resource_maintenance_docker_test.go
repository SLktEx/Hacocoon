package incus

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestResourceMaintenanceMasksPrivateDockerRuntimeBeforeAttachment(t *testing.T) {
	for _, mode := range []string{"stopped", "still-active", "shim-left"} {
		t.Run(mode, func(t *testing.T) {
			root, trace := prepareDefaultBaseDockerFixture(t)
			if err := os.MkdirAll(filepath.Join(root, "proc/self"), 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, "proc/self/mountinfo"), nil, 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(filepath.Join(root, "proc/1"), 0755); err != nil {
				t.Fatal(err)
			}
			process := "init\n"
			if mode == "shim-left" {
				process = "containerd-shim-runc-v2\n"
			}
			if err := os.WriteFile(filepath.Join(root, "proc/1/comm"), []byte(process), 0600); err != nil {
				t.Fatal(err)
			}
			manager := `#!/bin/sh
set -eu
case "$1" in
  show)
    case "$2" in
      --property=Version) printf '257\n' ;;
      --property=LoadState)
        if test -L "$UNIT_DIR/$4"; then
          test "$(readlink "$UNIT_DIR/$4")" = /dev/null
          printf 'masked\n'
        elif test -f "$UNIT_DIR/$4"; then printf 'loaded\n'
        else printf 'not-found\n'; fi ;;
      --property=ActiveState)
        if test "$MODE" = still-active && test "$4" = hacocoon-docker-containerd.service; then printf 'active\n'
        else printf 'inactive\n'; fi ;;
      *) exit 91 ;;
    esac ;;
  stop) printf 'stop %s\n' "$2" >> "$TRACE" ;;
  daemon-reload) ;;
  *) exit 92 ;;
esac
`
			if err := os.WriteFile(filepath.Join(root, "bin/systemctl"), []byte(manager), 0755); err != nil {
				t.Fatal(err)
			}
			script := strings.NewReplacer("/etc/systemd/system", root+"/etc/systemd/system", "/proc/", root+"/proc/").Replace(resourceMaintenancePreparation)
			command := exec.Command("/bin/sh", "-ec", script)
			command.Env = []string{"PATH=" + filepath.Join(root, "bin") + ":/usr/bin:/bin", "UNIT_DIR=" + filepath.Join(root, "etc/systemd/system"), "TRACE=" + trace, "MODE=" + mode}
			output, err := command.CombinedOutput()
			if mode != "stopped" {
				want := 42
				if mode == "shim-left" {
					want = 43
				}
				if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != want {
					t.Fatalf("remaining runtime must block attachment: %v %s", err, output)
				}
			} else if err != nil {
				t.Fatalf("prepare maintenance: %v %s", err, output)
			}
			link, err := os.Readlink(filepath.Join(root, "etc/systemd/system/hacocoon-docker-containerd.service"))
			if err != nil || link != "/dev/null" {
				t.Fatal("private Docker runtime was not masked", err)
			}
			operations, err := os.ReadFile(trace)
			if err != nil || !strings.Contains(string(operations), "stop hacocoon-docker-containerd.service\n") {
				t.Fatal("private Docker runtime was not stopped", err)
			}
		})
	}
}

func TestContainerdMaintenanceRefusesUnsafePrivateDockerRuntime(t *testing.T) {
	// Exercise the production pre-start unit guard only; a sentinel proves that
	// a masked, inactive runtime passes this guard without starting any daemon.
	guard, _, ok := strings.Cut(containerdMaintenanceStart, "for path in /proc/")
	if !ok {
		t.Fatal("maintenance unit guard missing")
	}
	for _, scenario := range []struct {
		load, active string
		exit         int
	}{{"loaded", "inactive", 1}, {"masked", "active", 40}, {"masked", "inactive", 99}} {
		t.Run(scenario.load+"-"+scenario.active, func(t *testing.T) {
			root, _ := prepareDefaultBaseDockerFixture(t)
			manager := `#!/bin/sh
set -eu
test "$1" = show
case "$2" in
  --property=LoadState)
    if test "$4" = hacocoon-docker-containerd.service; then printf '%s\n' "$LOAD"; else printf 'masked\n'; fi ;;
  --property=ActiveState)
    if test "$4" = hacocoon-docker-containerd.service; then printf '%s\n' "$ACTIVE"; else printf 'inactive\n'; fi ;;
  *) exit 91 ;;
esac
`
			if err := os.WriteFile(filepath.Join(root, "bin/systemctl"), []byte(manager), 0755); err != nil {
				t.Fatal(err)
			}
			command := exec.Command("/bin/sh", "-ec", guard+"exit 99\n")
			command.Env = []string{"PATH=" + filepath.Join(root, "bin") + ":/usr/bin:/bin", "LOAD=" + scenario.load, "ACTIVE=" + scenario.active}
			output, err := command.CombinedOutput()
			if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != scenario.exit {
				t.Fatalf("unsafe runtime guard: %v %s", err, output)
			}
		})
	}
}
