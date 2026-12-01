package gitrepo

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	gitadapter "github.com/SLktEx/Hacocoon/internal/adapters/git"
	"github.com/SLktEx/Hacocoon/internal/core"
)

// Fail at the named step for the second repository, after the first has progressed.
type interruptedCollectionBackend struct {
	localBackend
	step    string
	created []string
}

var errCollectionInterrupted = errors.New("provider interrupted")

func (b *interruptedCollectionBackend) InspectVolume(ctx context.Context, o Object) error {
	if o.Repository == "two" && (b.step == "inspect-source" && o.Kind == "repo" || b.step == "inspect-copy" && o.Kind == "work") {
		return errCollectionInterrupted
	}
	return b.localBackend.InspectVolume(ctx, o)
}

func (b *interruptedCollectionBackend) RunGit(ctx context.Context, req gitadapter.AgentRequest) (gitadapter.Response, error) {
	if req.Repository == "two" {
		switch b.step {
		case "resolve":
			return gitadapter.Response{}, errCollectionInterrupted
		case "invalid-ref":
			return gitadapter.Response{Ref: "refs/tags/v1", OID: strings.Repeat("f", 40)}, nil
		case "invalid-oid":
			return gitadapter.Response{Ref: "refs/heads/main", OID: ""}, nil
		}
	}
	return b.localBackend.RunGit(ctx, req)
}

func (b *interruptedCollectionBackend) CreateVolume(_ context.Context, o Object, _ *Object) error {
	b.created = append(b.created, o.Repository)
	if o.Repository == "two" && b.step == "create" {
		return errCollectionInterrupted
	}
	return nil
}

func (b *interruptedCollectionBackend) Populate(_ context.Context, o Object) error {
	if o.Repository == "two" && b.step == "populate" {
		return errCollectionInterrupted
	}
	return nil
}

type interruptedCopyCase struct {
	step, secondState string
	want              error
}

func TestInterruptedWorkspaceSetKeepsOneDurableIdentityPerMember(t *testing.T) {
	for _, tc := range []interruptedCopyCase{
		{"missing-source", "", core.ErrNotFound},
		{"inspect-source", "", errCollectionInterrupted},
		{"resolve", "", errCollectionInterrupted},
		{"invalid-ref", "", core.ErrIncompatibleState},
		{"invalid-oid", "", core.ErrIncompatibleState},
		{"create", "creating", errCollectionInterrupted},
		{"inspect-copy", "created", errCollectionInterrupted},
		{"populate", "created", errCollectionInterrupted},
	} {
		t.Run(tc.step, tc.run)
	}
}

func (tc interruptedCopyCase) run(t *testing.T) {
	backend := &interruptedCollectionBackend{step: tc.step}
	s := NewRepositoryService(t.TempDir(), backend)
	names := []string{"one", "two"}
	sources := names
	if tc.step == "missing-source" {
		sources = names[:1]
	}
	for _, id := range sources {
		repo := Object{
			Kind: "repo", ID: id, Repository: id, Remote: "https://github.com/example/" + id + ".git",
			Branch: "main", NativeRef: "test-volume", Owner: strings.Repeat("a", 32), State: "ready",
		}
		if err := s.save(repo); err != nil {
			t.Fatal(err)
		}
	}
	created, err := s.CopyWorkspaceSet(t.Context(), "collection", names)
	if !errors.Is(err, tc.want) {
		t.Fatalf("create error = %v, want %v", err, tc.want)
	}
	reopened := NewRepositoryService(s.Root, backend)
	persisted, getErr := reopened.Get("work", "collection")
	if tc.secondState == "" {
		if len(backend.created) != 0 || !errors.Is(getErr, core.ErrNotFound) {
			t.Fatalf("failed preflight reserved volumes %v or a record %+v, %v", backend.created, persisted, getErr)
		}
		return
	}
	if !errors.Is(err, core.ErrRecoveryRequired) || !errors.Is(getErr, core.ErrRecoveryRequired) || !reflect.DeepEqual(created, persisted) {
		t.Fatalf("incomplete collection changed on reopen: created=%+v stored=%+v, get error=%v", created, persisted, getErr)
	}
	tc.checkRetry(t, reopened, backend, persisted, names)
}

func (tc interruptedCopyCase) checkRetry(t *testing.T, reopened *RepositoryService, backend *interruptedCollectionBackend, persisted Object, names []string) {
	t.Helper()
	if len(persisted.Members) != 2 || persisted.State != "creating" || persisted.Members[0].State != "ready" || persisted.Members[1].State != tc.secondState {
		t.Fatalf("unexpected recovery positions %+v", persisted)
	}
	if _, err := reopened.CopyWorkspaceSet(t.Context(), "collection", names); !errors.Is(err, core.ErrAlreadyExists) {
		t.Fatalf("retry replaced collection: %v", err)
	}
	again, err := reopened.Get("work", "collection")
	if !errors.Is(err, core.ErrRecoveryRequired) || !reflect.DeepEqual(again, persisted) || !reflect.DeepEqual(backend.created, names) {
		t.Fatalf("retry changed ownership %+v or created extra volumes %v, err=%v", again, backend.created, err)
	}
}
