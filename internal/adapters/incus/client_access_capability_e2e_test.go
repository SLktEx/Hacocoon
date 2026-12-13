package incus

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	clientapp "github.com/SLktEx/Hacocoon/internal/client"
	"github.com/SLktEx/Hacocoon/internal/core"
	"github.com/SLktEx/Hacocoon/internal/state"
	workspaceapp "github.com/SLktEx/Hacocoon/internal/workspace"
)

type sshCapabilityNativeState struct {
	Config  map[string]string            `json:"config"`
	Devices map[string]map[string]string `json:"devices"`
}

// Reuse the real raw Ubuntu Base already owned by the Core fixture. The shipped
// SSH-ready Base remains covered by the ordinary Windows setup/access journey.
func verifyRawBaseSSHCapabilityRefusal(t *testing.T, parent context.Context, runtime *Runtime, service *workspaceapp.Service, store *state.EnvironmentJSONStore, environment core.Environment) {
	t.Helper()
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	capability, err := service.Exec(ctx, environment.Name, core.ExecutionRequest{Argv: []string{"sh", "-ceu", managedSSHCapabilityScript}})
	if err != nil || capability.ExitCode != 0 || capability.StdoutTruncated || capability.StderrTruncated || capability.Stdout != "missing-sshd\n" {
		t.Fatal("raw Base fixture no longer establishes a missing OpenSSH server")
	}
	observe := func() sshCapabilityNativeState {
		t.Helper()
		out, err := runtime.runner.Run(ctx, "incus", "query", "/1.0/instances/"+environment.RuntimeRef+"?project="+runtime.project)
		var value sshCapabilityNativeState
		if err != nil || out.ExitCode != 0 || out.StdoutTruncated || out.StderrTruncated || len(out.Stdout) > 64<<10 || json.Unmarshal([]byte(out.Stdout), &value) != nil || len(value.Config) == 0 || len(value.Devices) == 0 {
			t.Fatal("raw Base SSH fixture configuration observation unavailable")
		}
		// Provider-generated boot counters are not SSH or Policy configuration.
		for key := range value.Config {
			if strings.HasPrefix(key, "volatile.") {
				delete(value.Config, key)
			}
		}
		return value
	}
	before := observe()
	clients := clientapp.NewWithLifecycle(runtime, store, service)
	connections, err := clients.Connections(ctx, environment.Name)
	if err != nil || len(connections) != 0 {
		t.Fatal("raw Base fixture already has client grants")
	}
	connection, err := clients.SSH(ctx, environment.Name, core.SSHAccessRequest{PublicKey: testHostPublicKey})
	if !errors.Is(err, core.ErrUnsupported) || !strings.Contains(err.Error(), "haco base build") || connection != (core.ClientConnection{}) {
		t.Fatal("ordinary client service did not explicitly refuse the raw Base capability")
	}
	connections, err = clients.Connections(ctx, environment.Name)
	if err != nil || len(connections) != 0 || !reflect.DeepEqual(before, observe()) {
		t.Fatal("missing OpenSSH changed a grant, provider configuration or device")
	}
	current, err := store.GetEnvironment(ctx, environment.Name)
	if err != nil || !reflect.DeepEqual(current, environment) {
		t.Fatal("missing OpenSSH changed canonical Environment or Workspace metadata")
	}
	t.Log("PASS raw Base missing OpenSSH explicitly refused through lifecycle-checked client service; grants, provider configuration/devices and Environment/Workspace metadata retained; shipped SSH-ready positive acceptance is separate")
}
