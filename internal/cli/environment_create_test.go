package cli

import (
	"context"
	"encoding/json"
	"github.com/SLktEx/Hacocoon/internal/controller/api"
	"github.com/SLktEx/Hacocoon/internal/controller/transport"
	"github.com/SLktEx/Hacocoon/internal/core"
	"path/filepath"
	"strings"
	"testing"
)

func TestCreateOCIOptOutUsesExistingCreateRoute(t *testing.T) {
	server := control.NewServer()
	registerCreateDefault(t, server, "", nil)
	var got controlapi.EnvironmentCreateRequest
	connected := 0
	if err := server.Register(controlapi.MethodEnvironmentCreate, func(_ context.Context, payload json.RawMessage) (any, error) {
		err := json.Unmarshal(payload, &got)
		return got, err
	}); err != nil {
		t.Fatal(err)
	}
	if err := server.Register(controlapi.MethodGitConnect, func(_ context.Context, payload json.RawMessage) (any, error) {
		var request controlapi.EnvironmentNameRequest
		if err := json.Unmarshal(payload, &request); err != nil {
			return nil, err
		}
		if request.Environment != "dev" {
			t.Fatalf("git connect environment = %q, want dev", request.Environment)
		}
		connected++
		return nil, nil
	}); err != nil {
		t.Fatal(err)
	}
	serveEnvironmentCreate(t, server)
	for _, skip := range []bool{false, true} {
		for _, machine := range []bool{false, true} {
			args := []string{"env", "create", "--workspace", "managed:dev"}
			if skip {
				args = append(args, "--no-oci")
			}
			if machine {
				args = append(args, "--json")
			}
			args = append(args, "dev")
			code, stdout, stderr := captureRun(t, args...)
			if code != 0 || !strings.Contains(stderr, "[succeeded] environment_create") || got.SkipDefaultResource != skip || got.WorkspacePath != "managed:dev" {
				t.Fatalf("code=%d req=%+v err=%s", code, got, stderr)
			}
			if machine {
				var decoded map[string]any
				if json.Unmarshal([]byte(stdout), &decoded) != nil {
					t.Fatal("--json result is not valid JSON", stdout)
				}
			} else {
				if json.Valid([]byte(stdout)) || !strings.Contains(stdout, "name: dev") {
					t.Fatal("default result is not human-readable", stdout)
				}
			}
		}
	}
	if connected != 4 {
		t.Fatalf("git connect calls = %d, want 4", connected)
	}
}

func TestCreateManagedWorkspaceIgnoresUnsupportedGitRoute(t *testing.T) {
	server := control.NewServer()
	registerCreateDefault(t, server, "", nil)
	if err := server.Register(controlapi.MethodEnvironmentCreate, func(_ context.Context, payload json.RawMessage) (any, error) {
		var request controlapi.EnvironmentCreateRequest
		err := json.Unmarshal(payload, &request)
		return request, err
	}); err != nil {
		t.Fatal(err)
	}
	if err := server.Register(controlapi.MethodGitConnect, func(context.Context, json.RawMessage) (any, error) {
		return nil, control.NewStatusError("unsupported", "managed workspace has no Git route")
	}); err != nil {
		t.Fatal(err)
	}
	serveEnvironmentCreate(t, server)

	code, _, stderr := captureRun(t, "env", "create", "--workspace", "managed:data-only", "dev")
	if code != 0 || !strings.Contains(stderr, "[succeeded] environment_create") {
		t.Fatalf("code=%d err=%s", code, stderr)
	}
}

func TestCreateExternalWorkspaceSkipsGitConnect(t *testing.T) {
	server := control.NewServer()
	registerCreateDefault(t, server, "", nil)
	connected := 0
	if err := server.Register(controlapi.MethodEnvironmentCreate, func(_ context.Context, payload json.RawMessage) (any, error) {
		var request controlapi.EnvironmentCreateRequest
		err := json.Unmarshal(payload, &request)
		return request, err
	}); err != nil {
		t.Fatal(err)
	}
	if err := server.Register(controlapi.MethodGitConnect, func(context.Context, json.RawMessage) (any, error) {
		connected++
		return nil, nil
	}); err != nil {
		t.Fatal(err)
	}
	serveEnvironmentCreate(t, server)

	code, _, stderr := captureRun(t, "env", "create", "--workspace", "/work", "dev")
	if code != 0 || !strings.Contains(stderr, "[succeeded] environment_create") {
		t.Fatalf("code=%d err=%s", code, stderr)
	}
	if connected != 0 {
		t.Fatalf("git connect calls = %d, want 0", connected)
	}
}

func serveEnvironmentCreate(t *testing.T, server *control.Server) {
	t.Helper()
	socket := filepath.Join(t.TempDir(), "control.sock")
	listener, err := control.ListenUnix(socket, 0600)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.Serve(ctx, listener) }()
	t.Cleanup(func() { cancel(); <-done })
	t.Setenv("HACO_CONTROL_SOCKET", socket)
}

func registerCreateDefault(t *testing.T, server *control.Server, image core.BaseName, err error) {
	t.Helper()
	if e := server.Register(controlapi.MethodImageDefault, func(_ context.Context, raw json.RawMessage) (any, error) {
		if string(raw) != "{}" {
			t.Error("creation tried to update the default", string(raw))
		}
		return image, err
	}); e != nil {
		t.Fatal(e)
	}
}

func TestEnvironmentCreateDefaultImage(t *testing.T) {
	for _, tc := range []struct {
		name, configured, explicit, want string
		readFailure, inspectFailure      bool
	}{
		{"configured", "tools", "", "tools", false, false},
		{"provider fallback", "", "", "", false, false},
		{"explicit avoids broken catalog preference", "missing", "explicit", "explicit", true, false},
		{"missing", "missing", "", "", false, true},
		{"invalid", "../bad", "", "", false, true},
		{"catalog unavailable", "", "", "", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := control.NewServer()
			var readErr error
			if tc.readFailure {
				readErr = control.NewStatusError("unavailable", "private catalog detail")
			}
			registerCreateDefault(t, server, core.BaseName(tc.configured), readErr)
			inspected, created := recordBaseSelection(t, server, tc.inspectFailure)
			serveEnvironmentCreate(t, server)
			args := []string{"env", "create", "--json", "--workspace", "/work", "dev"}
			if tc.explicit != "" {
				args = append(args, "--base", tc.explicit)
			}
			code, out, diag := captureRun(t, args...)
			if tc.configured != "" && tc.explicit == "" {
				if len(inspected) != 1 || string(<-inspected) != tc.configured {
					t.Fatal("wrong Image inspected")
				}
			} else if len(inspected) != 0 {
				t.Fatal("unexpected inspection")
			}
			if tc.explicit == "" && (tc.readFailure || tc.inspectFailure) {
				if code != 1 || out != "" || len(created) != 0 || !strings.Contains(diag, "haco image default") || strings.Contains(diag, "private catalog detail") {
					t.Fatal(code, out, diag)
				}
			} else if code != 0 || len(created) != 1 || string(<-created) != tc.want || !json.Valid([]byte(out)) {
				t.Fatal(code, out, diag)
			}
		})
	}
}

func recordBaseSelection(t *testing.T, server *control.Server, inspectFailure bool) (<-chan core.BaseName, <-chan core.BaseName) {
	t.Helper()
	inspected := make(chan core.BaseName, 1)
	created := make(chan core.BaseName, 1)
	if err := server.Register(controlapi.MethodBaseInspect, func(_ context.Context, raw json.RawMessage) (any, error) {
		var req controlapi.BaseInspectRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
		inspected <- req.Name
		if inspectFailure {
			return nil, control.NewStatusError("not_found", "private catalog detail")
		}
		return core.BaseInfo{Name: req.Name}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := server.Register(controlapi.MethodEnvironmentCreate, func(_ context.Context, raw json.RawMessage) (any, error) {
		var req controlapi.EnvironmentCreateRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
		created <- req.Base
		return core.Environment{Name: req.Name}, nil
	}); err != nil {
		t.Fatal(err)
	}
	return inspected, created
}
