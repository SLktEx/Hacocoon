package sshclient

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestManagedWorkspacePublication(t *testing.T) {
	home := t.TempDir()
	remote := func(script string, stdin io.Reader) ([]byte, error) {
		// Substitute only the privileged guest filesystem and mount probe.
		script = strings.ReplaceAll(script, "/root", home)
		script = strings.ReplaceAll(script, "/workspace", home+"/workspace")
		script = strings.ReplaceAll(script, "mountpoint -q", "test -d")
		input, err := io.ReadAll(stdin)
		if err != nil {
			t.Fatal(err)
		}
		list, body, ok := strings.Cut(string(input), "\n\n")
		if !ok {
			t.Fatal("missing workspace")
		}
		c := exec.Command("sh", "-c", script)
		c.Stdin = strings.NewReader(strings.ReplaceAll(list, "/workspace", home+"/workspace") + "\n\n" + body)
		c.Env = []string{"HOME=" + home}
		return c.Output()
	}
	roots := []string{"/workspace/Repo", "/workspace/repo", "/workspace/legacy-id"}
	for _, root := range roots {
		if err := os.MkdirAll(home+root, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i <= 1; i++ {
		if f, path, err := prepareTarget(roots[:i], nil); f != "--folder-uri" || path != "/workspace" || err != nil {
			t.Fatal(f, path, err)
		}
	}
	for _, bad := range []string{roots[0], "/workspace/../bad", "/workspace/missing", "/workspace/dir/subdir"} {
		if _, _, err := prepareTarget([]string{roots[0], bad}, remote); err == nil {
			t.Fatal(bad)
		}
	}
	var file string
	for i := 0; i < 2; i++ {
		flag, target, err := prepareTarget(roots, remote)
		if err != nil || flag != "--file-uri" {
			t.Fatal(err, flag)
		}
		file = filepath.Join(home, strings.TrimPrefix(target, "/root/"))
		if data, err := os.ReadFile(file); err != nil || string(data) != `{"folders":[{"path":"/workspace/Repo"},{"path":"/workspace/repo"},{"path":"/workspace/legacy-id"}]}` {
			t.Fatal(string(data), err)
		}
	}
	if err := os.WriteFile(file, []byte("edited"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := prepareTarget(roots, remote); err == nil {
		t.Fatal("overwrote user changes")
	}
	if data, _ := os.ReadFile(file); string(data) != "edited" {
		t.Fatal("lost user changes")
	}
	if err := os.Rename(file, file+".bak"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(file+".bak", file); err != nil {
		t.Fatal(err)
	}
	if _, _, err := prepareTarget(roots, remote); err == nil {
		t.Fatal("accepted symlink")
	}
	if _, _, err := prepareTarget(roots[:2], remote); err != nil {
		t.Fatal(err)
	}
}
