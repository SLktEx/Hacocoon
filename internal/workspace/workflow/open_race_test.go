package workflow

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/SLktEx/Hacocoon/internal/core"
)

// Model another client completing creation between the initial list and create.
type concurrentlyCreatedEnv struct {
	*envFixture
	winner  core.Environment
	listErr error
	spec    core.EnvironmentSpec
}

func (e *concurrentlyCreatedEnv) Create(_ context.Context, s core.EnvironmentSpec) (core.Environment, error) {
	e.spec = s
	e.envs = append(e.envs, e.winner)
	return core.Environment{}, core.ErrAlreadyExists
}
func (e *concurrentlyCreatedEnv) List(ctx context.Context) ([]core.Environment, error) {
	if len(e.envs) > 0 && e.listErr != nil {
		return nil, e.listErr
	}
	return e.envFixture.List(ctx)
}

func TestConcurrentOpenAdoptsOnlyExactWorkspaceAndStore(t *testing.T) {
	ctx := context.Background()
	interrupted := errors.New("catalog unavailable")
	for _, tc := range []struct {
		name string
		want error
	}{
		{"same", nil}, {"other-name", core.ErrAlreadyExists}, {"other-workspace", core.ErrAlreadyExists},
		{"recycled-store", core.ErrCapabilityStale}, {"list-interrupted", interrupted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _, envs := fixture()
			ref, err := s.Reference(ctx, "task")
			if err != nil {
				t.Fatal(err)
			}
			resource := core.PersistentResourceRef{ID: "oci:retained", Owner: strings.Repeat("a", 32)}
			winner := core.Environment{Name: "work-task", Workspace: core.Workspace{ID: ref.Workspace}, PersistentResource: resource, AccessMode: core.WorkspaceReadWrite}
			e := &concurrentlyCreatedEnv{envFixture: envs, winner: winner}
			switch tc.name {
			case "other-name":
				e.winner.Name = "other"
			case "other-workspace":
				e.winner.Workspace.ID = "workspace:managed:other"
			case "recycled-store":
				e.winner.PersistentResource.Owner = strings.Repeat("b", 32)
			case "list-interrupted":
				e.listErr = interrupted
			}
			s.Environments = e
			got, err := s.Open(ctx, OpenSpec{Reference: ref, OCI: resource.ID, ExpectedResource: resource})
			if !errors.Is(err, tc.want) || got.Created || got.Reference != ref {
				t.Fatalf("open=%+v err=%v, want %v", got, err, tc.want)
			}
			if e.spec.ExpectedWorkspace != ref.Workspace || e.spec.PersistentResource != resource.ID || e.spec.ExpectedResource != resource {
				t.Fatalf("create lost the requested identities: %+v", e.spec)
			}
			if tc.want == nil {
				if envs.startCalls != 1 || got.Environment.Name != winner.Name {
					t.Fatalf("matching environment not started: %+v", got)
				}
			} else if envs.startCalls != 0 || got.Environment.Name != "" {
				t.Fatalf("unverified environment was started: %+v", got)
			}
		})
	}
}

func TestOpenRefusesMultipleEnvironmentOwnersWithoutStartingOne(t *testing.T) {
	s, _, e := fixture()
	ctx := context.Background()
	ref, err := s.Reference(ctx, "task")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"first", "second"} {
		e.envs = append(e.envs, core.Environment{Name: name, Workspace: core.Workspace{ID: ref.Workspace}, AccessMode: core.WorkspaceReadWrite})
	}
	if r, err := s.Open(ctx, OpenSpec{Reference: ref}); !errors.Is(err, core.ErrStorageBusy) || r.Reference != ref || e.startCalls != 0 || e.createCalls != 0 {
		t.Fatalf("ambiguous ownership: result=%+v error=%v", r, err)
	}
}
