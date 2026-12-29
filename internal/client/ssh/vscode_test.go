//go:build linux

package sshclient

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SLktEx/Hacocoon/internal/core"
	"github.com/SLktEx/Hacocoon/internal/experimental"
)

func TestClientOutputLimitAlsoAppliesToIOCopy(t *testing.T) {
	var out boundedOutput
	// exec.Cmd copies process pipes with io.Copy; exposing bytes.Buffer's
	// ReaderFrom would bypass the Write limit even if direct writes were bounded.
	if _, err := io.Copy(&out, io.LimitReader(strings.NewReader(strings.Repeat("x", 9000)), 9000)); err == nil {
		t.Fatal("response limit bypassed")
	}
	if len(out.Bytes()) > 8192 {
		t.Fatal("unbounded response retained")
	}
}

func editorFixture(t *testing.T) (string, experimental.Store) {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Setenv("HACO_TEST_PLAN", filepath.Join(dir, "plan.json"))
	code := "#!/bin/sh\ncase \"$1\" in\n--list-extensions) echo ms-vscode-remote.remote-ssh;;\n--version) printf '1.100.0\\n" + strings.Repeat("a", 40) + "\\nx64\\n';;\n*) exit 5;;\nesac\n"
	ssh := "#!/bin/sh\nfor arg; do command=$arg; done\nif test \"$command\" = 'uname -m'; then echo x86_64; else cat > \"$HACO_TEST_PLAN\"; echo haco-vscode-applied; fi\n"
	for name, body := range map[string]string{"code": code, "ssh": ssh} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	s, err := experimental.DefaultStore()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	snap, _ := s.Read(ctx)
	object := map[string]any{"settings": map[string]any{"editor.formatOnSave": true, "test.data": "$(touch /tmp/not-code)"}}
	if err := s.Replace(ctx, snap.Revision, object); err != nil {
		t.Fatal(err)
	}
	return dir, s
}

func TestOpenVSCodeAppliesOnlySubtreeOverSSH(t *testing.T) {
	dir, s := editorFixture(t)
	bin := filepath.Join(dir, "bin")
	ctx := t.Context()
	verify := func() error { return nil }
	launches := 0
	launch := func(editor, flag, uri string) error {
		if flag != "--folder-uri" || uri != "vscode-remote://ssh-remote+haco-test/workspace" {
			t.Fatal(flag, uri)
		}
		if editor != filepath.Join(bin, "code") {
			t.Fatal(editor)
		}
		launches++
		return nil
	}
	if err := openVSCode(ctx, Desktop{}, "haco-test", core.Environment{}, verify, launch); err != nil {
		t.Fatal(err)
	}
	if launches != 1 {
		t.Fatal("launch count")
	}
	b, err := os.ReadFile(filepath.Join(dir, "plan.json"))
	if err != nil {
		t.Fatal(err)
	}
	var plan map[string]any
	if json.Unmarshal(b, &plan) != nil || len(plan) != 2 || plan["settings"].(map[string]any)["test.data"] != "$(touch /tmp/not-code)" {
		t.Fatal("subtree data was not preserved")
	}
	if err := openVSCode(ctx, Desktop{}, "--evil", core.Environment{}, verify, launch); err == nil || launches != 1 {
		t.Fatal("invalid alias reached launch")
	}
	if err := os.Remove(filepath.Join(dir, "plan.json")); err != nil {
		t.Fatal(err)
	}
	// A replacement after launch must not receive the selected settings.
	checkCurrent := func() error {
		if launches > 1 {
			return core.ErrIncompatibleState
		}
		return nil
	}
	if err := openVSCode(ctx, Desktop{}, "haco-test", core.Environment{}, checkCurrent, launch); !errors.Is(err, core.ErrIncompatibleState) || launches != 2 {
		t.Fatal("stale settings reached SSH", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "plan.json")); !os.IsNotExist(err) {
		t.Fatal("applied settings to a replacement")
	}
	if err := os.Remove(s.Path); err != nil {
		t.Fatal(err)
	}
	if err := openVSCode(ctx, Desktop{}, "haco-test", core.Environment{}, verify, launch); err != nil || launches != 3 {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "plan.json")); !os.IsNotExist(err) {
		t.Fatal("absent feature invoked guest preparation")
	}
}

func TestLaunchVSCodePinsAliasAndInstance(t *testing.T) {
	_, store := editorFixture(t)
	if err := os.Remove(store.Path); err != nil {
		t.Fatal(err)
	}
	env := selectedFixtureEnvironment()
	c := &selectionFixture{fakeController: &fakeController{state: core.EnvironmentRunning}, environment: env}
	if err := LaunchVSCode(t.Context(), c, Desktop{}, "haco-other", env); !errors.Is(err, core.ErrInvalidArgument) {
		t.Fatal("wrong alias accepted", err)
	}
	if err := LaunchVSCode(t.Context(), c, Desktop{}, "haco-dev", env); err != nil {
		t.Fatal(err)
	}
	c.environment.RuntimeRef = "replacement"
	if err := LaunchVSCode(t.Context(), c, Desktop{}, "haco-dev", env); !errors.Is(err, core.ErrIncompatibleState) {
		t.Fatal("replacement accepted", err)
	}
}

func TestOpenVSCodeStopsOnFailedPreparation(t *testing.T) {
	dir, _ := editorFixture(t)
	env := core.Environment{Base: &core.BaseRef{Name: "dev"}}
	launch := func(string, string, string) error {
		t.Fatal("unprepared editor launched")
		return nil
	}
	verify := func() error { return nil }
	for _, tc := range []struct{ script, want string }{
		{"exit 1", "preparation failed"},
		{"echo unknown", "unsupported VS Code Env architecture"},
	} {
		if err := os.WriteFile(filepath.Join(dir, "bin", "ssh"), []byte("#!/bin/sh\n"+tc.script+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
		err := openVSCode(t.Context(), Desktop{}, "haco-test", env, verify, launch)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatal(tc.want, err)
		}
	}
}
