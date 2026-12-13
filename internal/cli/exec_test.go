package cli

import (
	"bytes"
	"context"
	"github.com/SLktEx/Hacocoon/internal/core"
	"io"
	"reflect"
	"strings"
	"testing"
)

type execCLIStub struct {
	name    string
	request core.ProcessRequest
	input   string
}

func (f *execCLIStub) ExecStream(_ context.Context, name string, r core.ProcessRequest, in io.Reader, out, errout io.Writer) (core.ExecutionResult, error) {
	f.name = name
	f.request = r
	data, _ := io.ReadAll(in)
	f.input = string(data)
	if _, err := io.WriteString(out, "stdout"); err != nil {
		return core.ExecutionResult{}, err
	}
	if _, err := io.WriteString(errout, "stderr"); err != nil {
		return core.ExecutionResult{}, err
	}
	return core.ExecutionResult{ExitCode: 17}, nil
}
func TestExecCLIParsesOnlyItsOwnFlags(t *testing.T) {
	for _, input := range []bool{false, true} {
		f := &execCLIStub{}
		args := []string{"dev", "--", "sh", "-ec", "printf --help"}
		if input {
			args = append([]string{"-i"}, args...)
		}
		var out, errout bytes.Buffer
		code := execCommand(context.Background(), f, args, strings.NewReader("input"), &out, &errout)
		if code != 17 || f.name != "dev" || !reflect.DeepEqual(f.request.Argv, []string{"sh", "-ec", "printf --help"}) || f.request.TTY || out.String() != "stdout" || errout.String() != "stderr" {
			t.Fatal(code, f)
		}
		if (f.input == "input") != input {
			t.Fatal("-i ignored")
		}
	}
}

type execArgumentClient struct {
	execCLIStub
	exit int
	err  error
}

func (c *execArgumentClient) ExecStream(ctx context.Context, name string, req core.ProcessRequest, in io.Reader, out, diagnostic io.Writer) (core.ExecutionResult, error) {
	if _, err := c.execCLIStub.ExecStream(ctx, name, req, in, out, diagnostic); err != nil {
		return core.ExecutionResult{}, err
	}
	return core.ExecutionResult{ExitCode: c.exit}, c.err
}

func TestExecArgumentBoundariesAndExit(t *testing.T) {
	for _, tc := range []struct {
		name  string
		exit  int
		err   error
		stdin string
		want  int
	}{
		{"success", 0, nil, "", 0},
		{"receipt", 7, nil, "abc\x00def\n", 7},
		{"session", 7, execCommandExit(7), "", 7},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &execArgumentClient{exit: tc.exit, err: tc.err}
			args := []string{"dev", "--", "probe", "", "two words", "日本語", "-i", "--", ""}
			if tc.stdin != "" {
				args = append([]string{"-i"}, args...)
			}
			var out, diag bytes.Buffer
			code := execCommand(context.Background(), client, args, strings.NewReader("abc\x00def\n"), &out, &diag)
			want := []string{"probe", "", "two words", "日本語", "-i", "--", ""}
			if client.name != "dev" || client.request.TTY || client.request.WorkingDirectory != "/workspace" || !reflect.DeepEqual(client.request.Argv, want) {
				t.Fatalf("unexpected request: %s %#v", client.name, client.request)
			}
			if code != tc.want || client.input != tc.stdin || out.String() != "stdout" || diag.String() != "stderr" {
				t.Fatalf("exit=%d stdin=%q stdout=%q stderr=%q", code, client.input, out.String(), diag.String())
			}
		})
	}
}
