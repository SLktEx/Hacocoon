//go:build linux

package incus

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SLktEx/Hacocoon/internal/core"
)

func TestProcessAdapterStreamsStdinWithoutTTYOrShellInterpolation(t *testing.T) {
	dir := t.TempDir()
	script := `#!/bin/sh
set -eu
[ "$1" = exec ] && [ "$2" = haco-demo ] && [ "$3" = --project ] && [ "$4" = test ]
[ "$5" = --cwd ] && [ "$6" = /workspace ] && [ "$7" = --force-noninteractive ] && [ "$8" = -- ]
shift 8
exec "$@"
`
	if err := os.WriteFile(filepath.Join(dir, "incus"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	runtime := &Runtime{project: "test"}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	data := bytes.Repeat([]byte{0, 255, '\n'}, 400000)
	literal := "--literal ; $(must-not-execute)"
	var out, diagnostic bytes.Buffer
	result, err := runtime.ExecEnvironmentStream(ctx, "haco-demo", core.ProcessRequest{WorkingDirectory: "/workspace", Argv: []string{"/bin/sh", "-c", `cat; printf '%s' "$1" >&2; exit 17`, "sh", literal}}, bytes.NewReader(data), &out, &diagnostic)
	var exit interface{ ExitCode() int }
	if !errors.As(err, &exit) || exit.ExitCode() != 17 || result.ExitCode != 17 || !bytes.Equal(out.Bytes(), data) || diagnostic.String() != literal {
		t.Fatal("stream/options/argv changed", result, err, diagnostic.String())
	}
}

func TestProcessAdapterRejectsUnownedTargetsAndInvalidRequests(t *testing.T) {
	runtime := &Runtime{project: "test"}
	t.Setenv("PATH", t.TempDir())
	for _, entry := range []struct {
		ref     string
		request core.ProcessRequest
	}{
		{"--project=other", core.ProcessRequest{Argv: []string{"true"}}},
		{"haco-demo", core.ProcessRequest{WorkingDirectory: "relative", Argv: []string{"true"}}},
		{"haco-demo", core.ProcessRequest{Argv: []string{"bad\x00command"}}},
		{"haco-demo", core.ProcessRequest{Argv: []string{"bash"}, TTY: true}},
	} {
		_, err := runtime.ExecEnvironmentStream(context.Background(), entry.ref, entry.request, strings.NewReader(""), io.Discard, io.Discard)
		if !errors.Is(err, core.ErrInvalidArgument) && !errors.Is(err, core.ErrIncompatibleState) {
			t.Fatal("invalid request reached command execution", err)
		}
	}
}

func TestIncusExecutableRequiresAnOwnedNonWritablePath(t *testing.T) {
	dir := t.TempDir()
	tools := filepath.Join(dir, "tools")
	if err := os.Mkdir(tools, 0700); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(tools, "incus.real")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("incus.real", filepath.Join(tools, "incus")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", tools)
	if path, err := incusProcessExecutable(); err != nil || path != binary {
		t.Fatal(path, err)
	}
	for _, target := range []string{tools, binary} {
		if err := os.Chmod(target, 0777); err != nil {
			t.Fatal(err)
		}
		if path, err := incusProcessExecutable(); err == nil || path != "" {
			t.Fatal("accepted writable path", target, path)
		}
		if err := os.Chmod(target, 0700); err != nil {
			t.Fatal(err)
		}
	}
}

func TestProcessAdapterReportsMissingInstalledClient(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	r := &Runtime{project: "test"}
	result, err := r.ExecEnvironmentStream(context.Background(), "haco-demo", core.ProcessRequest{Argv: []string{"true"}}, strings.NewReader(""), io.Discard, io.Discard)
	if !errors.Is(err, exec.ErrNotFound) || result.ExitCode != -1 {
		t.Fatalf("missing client reported exit %d, error %v", result.ExitCode, err)
	}
}

func TestIncusExecutableResolvesInstallationDirectoryLinks(t *testing.T) {
	prefix := t.TempDir()
	for _, name := range []string{"bin", "releases", "releases/current"} {
		if err := os.Mkdir(filepath.Join(prefix, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	// A package manager may link to an absolute installation prefix which
	// dispatches through a relative versioned release directory.
	binary := filepath.Join(prefix, "releases", "current", "incus")
	if err := os.WriteFile(binary, []byte("fixture"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../releases/current", filepath.Join(prefix, "bin", "active")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(prefix, "bin", "active"), filepath.Join(prefix, "tools")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Join(prefix, "tools"))
	got, err := incusProcessExecutable()
	if err != nil || got != binary {
		t.Fatalf("resolved executable %q, want %q: %v", got, binary, err)
	}
}

func TestProcessAdapterPassesSizedTerminalOptionsBeforeGuestArguments(t *testing.T) {
	dir := t.TempDir()
	program := filepath.Join(dir, "incus")
	const recordScript = "#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$ARGUMENT_RECORD\"\n"
	if err := os.WriteFile(program, []byte(recordScript), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	record := filepath.Join(dir, "args")
	t.Setenv("ARGUMENT_RECORD", record)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	metadata := core.TerminalMetadata{Columns: 80, Rows: 24, Term: "xterm-256color", ColorTerm: "truecolor"}
	ctx = core.WithTerminalMetadata(ctx, metadata)
	input, writer := io.Pipe()
	defer func() { _ = writer.Close() }()
	defer func() { _ = input.Close() }()
	r := &Runtime{project: "test"}
	request := core.ProcessRequest{Argv: []string{"example", "--env", "as guest data"}, TTY: true}
	if result, err := r.ExecEnvironmentStream(ctx, "haco-demo", request, input, io.Discard, io.Discard); err != nil || result.ExitCode != 0 {
		t.Fatal(result, err)
	}
	got, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"exec", "haco-demo", "--project", "test", "--force-interactive", "--env", "TERM=xterm-256color", "--env", "COLORTERM=truecolor", "--", "example", "--env", "as guest data"}
	if string(got) != strings.Join(want, "\n")+"\n" {
		t.Fatalf("unexpected argument list %q", got)
	}
}
