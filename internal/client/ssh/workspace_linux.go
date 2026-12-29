//go:build linux

package sshclient

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"

	"github.com/SLktEx/Hacocoon/internal/controller/api"
	"github.com/SLktEx/Hacocoon/internal/core"
)

func workspaceLayout(ctx context.Context, env core.Environment) (string, []string, error) {
	if !strings.HasPrefix(env.Workspace.Path, "managed:") {
		return "", nil, nil
	}
	all, err := controlapi.NewDefaultClient().ListManagedWorkspaces(ctx)
	if err != nil {
		return "", nil, err
	}
	for _, w := range all {
		if w.Workspace == env.Workspace && w.State == "ready" && slices.Contains(w.Environments, env.Name) {
			if len(w.Repositories) > 1 && len(w.Mounts) != len(w.Repositories) {
				return "", nil, fmt.Errorf("missing Workspace mounts; update the controller")
			}
			return w.Name, w.Mounts, nil
		}
	}
	return "", nil, core.ErrCapabilityStale
}

var workspaceRoot = regexp.MustCompile(`^/workspace/[A-Za-z0-9_-][A-Za-z0-9._-]{0,254}$`)

// Use a content-addressed file outside all repositories. Atomic no-clobber
// publication also preserves edits to a previously generated workspace.
func prepareTarget(mounts []string, remote func(string, io.Reader) ([]byte, error)) (string, string, error) {
	if len(mounts) <= 1 {
		return "--folder-uri", "/workspace", nil
	}
	if len(mounts) > core.MaxWorkspaceRepositories {
		return "", "", core.ErrInvalidArgument
	}
	seen := map[string]bool{}
	folders := []map[string]string{}
	for _, root := range mounts {
		if !workspaceRoot.MatchString(root) || seen[root] {
			return "", "", fmt.Errorf("unsafe or duplicate Workspace mount")
		}
		seen[root] = true
		folders = append(folders, map[string]string{"path": root})
	}
	data, err := json.Marshal(map[string]any{"folders": folders})
	if err != nil {
		return "", "", err
	}
	hash := fmt.Sprintf("%x", sha256.Sum256(data))
	// Only a hex digest enters the script. SSH setup pins the guest user to root.
	// Read the paths from stdin to avoid Windows command length limits.
	cmd := `set -eu
export PATH=/usr/bin:/bin
umask 077
test ! -L /workspace
while IFS= read -r root && test -n "$root"; do
  test -d "$root" && test ! -L "$root" && mountpoint -q "$root" || exit 1
done
cd -P "$HOME"
test "$(pwd -P)" = /root
mkdir -m 700 .haco-vscode 2>/dev/null || test -d .haco-vscode
cd -P .haco-vscode
test "$(pwd -P)" = /root/.haco-vscode
file=` + hash + `.code-workspace
tmp=$(mktemp .new.XXXXXXXXXX)
trap 'rm -f -- "$tmp"' EXIT
cat > "$tmp"
test "$(sha256sum < "$tmp")" = "` + hash + `  -"
if ln -T -- "$tmp" "$file" 2>/dev/null; then
  rm -- "$tmp"
fi
test ! -L "$file"
test -f "$file"
test "$(stat -c %h "$file")" = 1
test "$(sha256sum < "$file")" = "` + hash + `  -"
echo haco-workspace-ready`
	result, err := remote(cmd, strings.NewReader(strings.Join(mounts, "\n")+"\n\n"+string(data)))
	if err != nil || string(result) != "haco-workspace-ready\n" {
		return "", "", fmt.Errorf("cannot verify all Workspace mounts or publish managed .code-workspace; check mounts and conflicts in /root/.haco-vscode")
	}
	return "--file-uri", "/root/.haco-vscode/" + hash + ".code-workspace", nil
}
