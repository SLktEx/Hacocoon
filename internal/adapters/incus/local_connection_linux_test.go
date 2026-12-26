//go:build linux

package incus

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/SLktEx/Hacocoon/internal/core"
	"github.com/lxc/incus/v7/shared/cliconfig"
)

func TestLocalDaemonConnectHonorsSelectedRemote(t *testing.T) {
	t.Setenv("INCUS_GLOBAL_CONF", t.TempDir())
	for _, scenario := range []struct {
		name     string
		selected string
		remote   cliconfig.Remote
		accepted bool
	}{
		{name: "explicit local selection", selected: "local", accepted: true},
		{name: "private Unix remote", selected: "fixture", remote: cliconfig.Remote{Addrs: []string{"unix:/fixture/incus.sock"}, Protocol: "incus"}, accepted: true},
		{name: "TLS does not fall back to local", selected: "fixture", remote: cliconfig.Remote{Addrs: []string{"https://127.0.0.1:8443"}, Protocol: "incus"}},
		{name: "public Unix remote", selected: "fixture", remote: cliconfig.Remote{Addrs: []string{"unix:/fixture/incus.sock"}, Protocol: "incus", Public: true}},
		{name: "image server", selected: "fixture", remote: cliconfig.Remote{Addrs: []string{"unix:/fixture/incus.sock"}, Protocol: "simplestreams"}},
		{name: "ambiguous daemon selection", selected: "fixture", remote: cliconfig.Remote{Addrs: []string{"unix:/fixture/incus.sock", "https://127.0.0.1:8443"}, Protocol: "incus"}},
		{name: "missing selected remote", selected: "missing"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			config := cliconfig.NewConfig(t.TempDir(), true)
			config.DefaultRemote = scenario.selected
			if scenario.selected == "fixture" {
				config.Remotes["fixture"] = scenario.remote
			}
			if err := config.SaveConfig(filepath.Join(config.ConfigDir, "config.yml")); err != nil {
				t.Fatal(err)
			}
			t.Setenv("INCUS_CONF", config.ConfigDir)
			connect, err := localDaemonConnect("hacocoon")
			if scenario.accepted {
				if err != nil || connect == nil {
					t.Fatalf("configured local daemon was refused: connect present=%v, err=%v", connect != nil, err)
				}
				return
			}
			if !errors.Is(err, core.ErrUnsupported) || connect != nil {
				t.Fatalf("unsupported configured remote yielded connect present=%v, err=%v", connect != nil, err)
			}
		})
	}
}
