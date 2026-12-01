//go:build linux

package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/SLktEx/Hacocoon/internal/logging"
)

// Valid commands that cannot contact the controller must exit differently from
// malformed requests. Neither case may announce a change or emit partial JSON.
func TestResourceCommandsDistinguishUsageFromUnavailableController(t *testing.T) {
	previousLogger := logging.Root()
	t.Cleanup(func() { logging.SetRoot(previousLogger) })
	t.Setenv("HACO_UI_LANGUAGE", "en")
	dir := t.TempDir()
	t.Setenv("HACO_CONTROL_SOCKET", filepath.Join(dir, "unavailable.sock"))
	missingScript := filepath.Join(dir, "missing-setup-script")
	for _, tc := range []struct {
		args string
		code int
	}{
		{"--version extra", 2}, {"version --json extra", 2},
		{"aws s3 cp --env dev", 2}, {"aws s3 ls --env dev s3://example-bucket", 1},
		{"config --edit --file sample", 2}, {"config --json", 1},
		{"setup --script= dev", 2}, {"setup --script MISSING_SCRIPT dev", 1}, {"setup dev", 1},
		{"approve --list extra", 2}, {"approve --list --json", 1},
		{"open --close dev", 2}, {"open --port 8080 --no-browser dev", 1},
		{"network list --json --json", 2}, {"network list --json", 1},
		{"network host add --address 127.0.0.1 --port 8080 build", 1}, {"network host remove build", 1},
		{"git pending --json", 1}, {"git approve --save unknown request-1", 2},
		{"git approve --save env request-1", 1}, {"git deny --save all request-1", 1},
		{"git approve --save ask-env request-1", 1}, {"git deny --save ask-all request-1", 1},
		{"workspace create --repo first,second --branch main dev", 2}, {"workspace create --repo first,second dev", 1},
		{"repo add working https://example.invalid/working", 1},

		{"cache", 2}, {"cache unknown", 2}, {"cache collect", 2}, {"cache status --unknown", 2},
		{"cache settings --json", 1}, {"cache status --json dev", 1}, {"cache collect dev compiler", 1},
		{"cache clear --yes dev compiler", 1}, {"cache recover --all", 1}, {"cache empty --all --preview", 1},
		{"env status --bad", 2}, {"env forward dev extra", 2}, {"env ssh-config dev extra", 2},
		{"ps --json", 1}, {"images --json", 1}, {"inspect dev", 1}, {"restart dev", 1},
		{"start dev", 1}, {"env disconnect dev conn", 1}, {"env forward --port 8000 --target-port 80 dev", 1},
		{"env ssh-config dev", 1}, {"base inspect tools", 1}, {"base list --all --json", 1},
		{"base delete --yes", 2}, {"base list --all --bad", 2},
		{"repo list --json extra", 2}, {"repo inspect", 2}, {"repo delete --yes missing", 1},
		{"workspace list --json extra", 2}, {"workspace delete --bad", 2}, {"workspace delete --yes missing", 1},
		{"plugin oci", 2}, {"plugin oci store prune", 2}, {"plugin oci store inspect --json --json tools", 2},
		{"plugin oci store create tools --from saved", 1}, {"plugin oci store list --bad", 2},
		{"plugin oci store delete --yes not/valid", 2}, {"plugin oci store delete --yes", 2},
		{"plugin oci store list --json", 1}, {"plugin oci image", 2},
		{"plugin oci image list --bad", 2}, {"plugin oci image list dev", 1},
	} {
		t.Run(tc.args, func(t *testing.T) {
			args := strings.Fields(tc.args)
			for i, arg := range args {
				if arg == "MISSING_SCRIPT" {
					args[i] = missingScript
				}
			}
			code, out, diagnostic := captureRun(t, args...)
			if code != tc.code || out != "" || diagnostic == "" {
				t.Fatalf("exit=%d stdout=%q stderr=%q", code, out, diagnostic)
			}
		})
	}
}
