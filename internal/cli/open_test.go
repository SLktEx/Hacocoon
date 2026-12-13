//go:build linux

package cli

import (
	"strings"
	"testing"
)

func TestOpenClientChoiceIsExplicitAndValidatedBeforeSetup(t *testing.T) {
	code, _, err := captureRun(t, "open", "--client", "unknown", "dev")
	if code != 2 || !strings.Contains(err, "--client vscode|ssh") {
		t.Fatalf("%d %s", code, err)
	}
	code, out, err := captureRun(t, "open", "--help")
	if code != 0 || err != "" || !strings.Contains(out, "--client vscode|ssh|none") {
		t.Fatalf("%d %s %s", code, out, err)
	}
	if !strings.Contains(out, "--new") || !strings.Contains(out, "--snapshot") || strings.Contains(out, "path discovery is not implemented") {
		t.Fatalf("help does not describe the integrated Workspace entry: %s", out)
	}
}

func TestOpenLanguageExplainsInvalidOptionsBeforeConnecting(t *testing.T) {
	for _, language := range []string{"en", "ja"} {
		t.Run(language, func(t *testing.T) {
			t.Setenv("HACO_UI_LANGUAGE", language)
			t.Setenv("HACO_CONTROL_SOCKET", "/no-controller-for-invalid-options.sock")
			for _, tc := range []struct {
				args   []string
				en, ja string
			}{
				{[]string{"--json", "dev"}, "requires a directory", "ディレクトリ"},

				{[]string{"--close", "dev"}, "require --port", "--portを指定"},
				{[]string{"--no-browser", "./project"}, "require --port", "--portを指定"},
				{[]string{"--port", "0", "dev"}, "1..65535", "1〜65535"},
				{[]string{"--port", "65536", "./project"}, "1..65535", "1〜65535"},
				{[]string{"--port", "8080", "--client", "ssh", "dev"}, "--client vscode", "--client vscode"},
				{[]string{"--port", "8080", "--client", "none", "./project"}, "--client vscode", "--client vscode"},
			} {
				code, out, diagnostic := captureRun(t, append([]string{"open"}, tc.args...)...)
				if code != 2 || out != "" || diagnostic == "" || strings.Contains(diagnostic, "no-controller-for-invalid-options") {
					t.Fatalf("%v: code=%d out=%q diagnostic=%q", tc.args, code, out, diagnostic)
				}
			}
		})
	}
}

func TestOpenWorkspaceRoutingUsesParsedArgs(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want bool
	}{
		{"directory", []string{"./project"}, true},
		{"explicit false", []string{"--new=false", "./project"}, true},
		{"interspersed false", []string{"./project", "--new=false"}, true},
		{"last new value wins", []string{"--new", "--new=false", "./project"}, true},
		{"bare new", []string{"--new", "./project"}, false},
		{"explicit true", []string{"--new=true", "./project"}, false},
		{"select", []string{"--select"}, true},
		{"explicit true select", []string{"--select=true"}, true},
		{"explicit false select with directory", []string{"--select=false", "./project"}, true},
		{"explicit false select with name", []string{"--select=false", "dev"}, false},
		{"select after sentinel", []string{"--", "--select"}, false},
		{"new after sentinel", []string{"--", "./--new"}, true},
		{"new as option value", []string{"--repo", "--new", "./project"}, true},
		{"path as option value", []string{"--name", "./other", "dev"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := openUsesWorkspace(tc.args); err != nil || got != tc.want {
				t.Fatalf("openUsesWorkspace(%q) = %t, %v; want %t, nil", tc.args, got, err, tc.want)
			}
		})
	}
}

func TestOpenRoutingReportsInvalidFlagsBeforeConnecting(t *testing.T) {
	t.Setenv("HACO_CONTROL_SOCKET", "/no-controller-for-invalid-options.sock")
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"empty select", []string{"--select=", "./project"}, "for -select"},
		{"invalid select", []string{"--select=bogus", "./project"}, "for -select"},
		{"invalid new", []string{"--new=invalid", "./project"}, "for -new"},
		{"invalid port", []string{"--port=bogus", "dev"}, "for flag -port"},
		{"unknown flag", []string{"--unknown", "dev"}, "flag provided but not defined"},
		{"invalid select after path", []string{"./project", "--select=bogus"}, "for -select"},
		{"invalid port after path", []string{"./project", "--port=bogus"}, "for flag -port"},
		{"unknown flag after path", []string{"./project", "--unknown"}, "flag provided but not defined"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, out, diagnostic := captureRun(t, append([]string{"open"}, tc.args...)...)
			if code != 2 || out != "" || !strings.Contains(diagnostic, tc.want) || strings.Contains(diagnostic, "no-controller-for-invalid-options") {
				t.Fatalf("%q: code=%d out=%q diagnostic=%q, want %q", tc.args, code, out, diagnostic, tc.want)
			}
		})
	}
}
