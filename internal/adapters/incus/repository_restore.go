package incus

import (
	"context"
	"github.com/SLktEx/Hacocoon/internal/adapters/git"
	"strings"

	"github.com/SLktEx/Hacocoon/internal/core"
	"github.com/SLktEx/Hacocoon/internal/git"
)

func (b *RepositoryBackend) SavedWorkspaces(ctx context.Context, saved core.Snapshot) ([]gitrepo.SavedWorkspace, error) {
	if saved.State != "ready" {
		return nil, core.ErrIncompatibleState
	}
	var out []gitrepo.SavedWorkspace
	seen := map[string]bool{}
	paths := map[string]bool{}
	for _, c := range saved.Components {
		if !strings.HasPrefix(c.Role, "workspace:") {
			continue
		}
		plan, err := b.Runtime.decodeSavedComponent(c)
		if err != nil {
			return nil, err
		}
		p := plan.Volume
		if p == nil || p.SourceKind != "work" || c.State != "verified" {
			return nil, core.ErrIncompatibleState
		}
		// Absent routing restores offline data, never a same-name Host source.
		// decodeSavedComponent already rejects partially specified routing.
		if !gitadapter.ValidWorkspaceRouting(p.Remote, p.Branch) {
			return nil, core.ErrIncompatibleState
		}
		if seen[p.SourceID] || paths[p.Path] || p.Path == "" {
			return nil, core.ErrIncompatibleState
		}
		seen[p.SourceID] = true
		paths[p.Path] = true
		if err := b.Runtime.verifySnapshotVolume(ctx, *p); err != nil {
			return nil, err
		}
		leaf, _ := strings.CutPrefix(p.Path, "/workspace/")
		if p.Path == "/workspace" {
			leaf = ""
		}
		out = append(out, gitrepo.SavedWorkspace{Directory: leaf, Component: c, Repository: p.SourceID, Remote: p.Remote, Branch: p.Branch})
	}
	if len(out) < 1 || len(out) > core.MaxWorkspaceRepositories {
		return nil, core.ErrIncompatibleState
	}
	for _, source := range out {
		plan, _ := b.Runtime.decodeSavedComponent(source.Component)
		p := plan.Volume
		if (p.Path == "/workspace" && (len(out) != 1 || p.Device != "workspace")) ||
			(p.Path != "/workspace" && (p.Device != "workspace-"+p.SourceID || !gitrepo.ValidDirectory(source.Directory))) {
			return nil, core.ErrIncompatibleState
		}
	}
	return out, nil
}

func (b *RepositoryBackend) CreateSavedWorkspace(ctx context.Context, target gitrepo.Object, source gitrepo.SavedWorkspace) error {
	plan, err := b.Runtime.decodeSavedComponent(source.Component)
	if err != nil {
		return err
	}
	p := plan.Volume
	if p == nil || p.SourceKind != "work" || source.Component.State != "verified" || target.Kind != "work" ||
		target.Directory != source.Directory || (p.Path != "/workspace" && p.Path != "/workspace/"+source.Directory) || target.Repository != p.SourceID || target.Remote != p.Remote || target.Branch != p.Branch ||
		source.Repository != p.SourceID || source.Remote != p.Remote || source.Branch != p.Branch ||
		!gitadapter.ValidWorkspaceRouting(p.Remote, p.Branch) || target.Owner == p.Owner || target.Owner == p.SourceOwner {
		return core.ErrCapabilityStale
	}
	pool, name, err := volumeRef(target)
	if err != nil {
		return err
	}
	if pool != p.Pool || name == p.target() || name == p.Source {
		return core.ErrIncompatibleState
	}
	return b.Runtime.copySavedVolume(ctx, p, pool, name, volumeConfig(target))
}

// Restore stays in the saved pool; the current default profile/pool is unrelated
// to the owned saved volume and must not become a new restore dependency.
func (b *RepositoryBackend) PlanSavedWorkspace(_ context.Context, id string, source gitrepo.SavedWorkspace) (string, error) {
	if !gitadapter.ValidID(id) {
		return "", core.ErrInvalidArgument
	}
	binding, err := b.Runtime.decodeSavedComponent(source.Component)
	if err != nil {
		return "", err
	}
	p := binding.Volume
	if p == nil || p.SourceKind != "work" || source.Component.State != "verified" {
		return "", core.ErrIncompatibleState
	}
	return p.Pool + "/haco-work-" + id, nil
}
