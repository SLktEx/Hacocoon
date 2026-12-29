//go:build linux

package sshclient

import (
	"context"
	"os/exec"

	"github.com/SLktEx/Hacocoon/internal/core"
)

// LaunchVSCode pins both preparation and launch to the same selected instance.
// Editor setup may take minutes, during which the Environment can be replaced.
func LaunchVSCode(ctx context.Context, c Controller, d Desktop, alias string, selected core.Environment) error {
	if alias != "haco-"+selected.Name {
		return core.ErrInvalidArgument
	}
	guarded := selectedController{Controller: c, selected: selected}
	status, err := guarded.EnvironmentStatus(ctx, selected.Name)
	if err != nil {
		return err
	}
	verify := func() error {
		_, err := guarded.EnvironmentStatus(ctx, selected.Name)
		return err
	}
	return openVSCode(ctx, d, alias, status.Environment, verify, func(editor, flag, uri string) error {
		// The desktop outlives this CLI without retaining its command streams.
		cmd := exec.Command(editor, flag, uri)
		if err := cmd.Start(); err != nil {
			return err
		}
		return cmd.Process.Release()
	})
}
