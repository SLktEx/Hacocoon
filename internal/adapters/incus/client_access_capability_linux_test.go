package incus

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestSSHProvisionDoesNotInvokePackageInstallerWithoutServer(t *testing.T) {
	directory := t.TempDir()
	trace := filepath.Join(directory, "package-called")
	installer := "#!/bin/sh\nprintf '%s\\n' called > \"$HACO_SSH_TEST_TRACE\"\nexit 97\n"
	if err := os.WriteFile(filepath.Join(directory, "apt-get"), []byte(installer), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "/bin/sh", "-ceu", managedSSHProvisionScript)
	command.Env = []string{"PATH=" + directory, "HACO_SSH_TEST_TRACE=" + trace, "LC_ALL=C"}
	if err := command.Run(); err == nil || ctx.Err() != nil {
		t.Fatal("isolated missing-tools fixture did not stop normally")
	}
	if _, err := os.Stat(trace); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("SSH preparation invoked a package manager for a missing server")
	}
}

func TestSSHCapabilityProbeUsesRealShellLookupWithoutExecutingTools(t *testing.T) {
	for _, tc := range []struct {
		name  string
		tools []string
		want  string
	}{
		{name: "no server", want: "missing-sshd\n"},
		{name: "keygen only", tools: []string{"ssh-keygen"}, want: "missing-sshd\n"},
		{name: "server only", tools: []string{"sshd"}, want: "missing-ssh-keygen\n"},
		{name: "both", tools: []string{"sshd", "ssh-keygen"}, want: "ready\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			directory := filepath.Join(t.TempDir(), "日本語 tools")
			if err := os.Mkdir(directory, 0700); err != nil {
				t.Fatal(err)
			}
			trace := filepath.Join(directory, "executed")
			for _, name := range tc.tools {
				if err := os.WriteFile(filepath.Join(directory, name), []byte("#!/bin/sh\nprintf '%s\\n' executed > \"$HACO_SSH_TEST_TRACE\"\nexit 97\n"), 0700); err != nil {
					t.Fatal(err)
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			command := exec.CommandContext(ctx, "/bin/sh", "-ceu", managedSSHCapabilityScript)
			command.Env = []string{"PATH=" + directory, "HACO_SSH_TEST_TRACE=" + trace, "LC_ALL=C"}
			output, err := command.Output()
			if err != nil || string(output) != tc.want || ctx.Err() != nil {
				t.Fatalf("shell lookup: got=%q want=%q err=%v", output, tc.want, err)
			}
			if _, err := os.Stat(trace); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("read-only lookup executed a tool")
			}
		})
	}
}
