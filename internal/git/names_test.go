package gitrepo

import (
	"errors"
	"strings"
	"testing"
)

func TestRepositoryNamesAndSavedPlacements(t *testing.T) {
	ctx := t.Context()
	backend := &registrationBackend{}
	s := NewRepositoryService(t.TempDir(), backend)
	add := func(remote string) Object {
		t.Helper()
		repo, err := s.Add(ctx, "", remote)
		if err != nil {
			t.Fatal(err)
		}
		return repo
	}
	first := add("git@github.com:team-a/Backend.git")
	again := add("https://github.com/team-a/backend")
	if first.ID != again.ID || !strings.HasPrefix(first.ID, "repo-") || len(first.ID) != 17 || first.Directory != "Backend" {
		t.Fatal(first, again)
	}
	second := add("https://github.com/team-b/Backend.git")
	if second.Directory != "team-b-Backend" {
		t.Fatal(second)
	}
	work, err := s.CopyWorkspaceSet(ctx, "both", []string{second.ID, first.ID})
	if err != nil {
		t.Fatal(err)
	}
	got, err := NewRepositoryService(s.Root, backend).Get("work", work.ID)
	if err != nil || got.MountTarget(got.Members[0]) != "/workspace/team-b-Backend" || got.MountTarget(got.Members[1]) != "/workspace/Backend" {
		t.Fatal(got, err)
	}
	if err := s.UnregisterSource(ctx, first.ID, first.Owner); err != nil {
		t.Fatal(err)
	}
	single, err := s.CopyWorkspace(ctx, "single", second.ID)
	if err != nil || single.MountTarget(single) != "/workspace/team-b-Backend" {
		t.Fatal(single, err)
	}
	got.Members[0].Directory = got.Members[1].Directory
	if validObject(got) {
		t.Fatal("duplicate placement accepted")
	}
	for i := range got.Members {
		got.Members[i].Directory = ""
	}
	if !validObject(got) || got.MountTarget(got.Members[0]) != "/workspace/"+second.ID {
		t.Fatal("legacy placement changed")
	}
}

func TestRepositoryDirectoryConflictBeforeCreation(t *testing.T) {
	s := NewRepositoryService(t.TempDir(), &registrationBackend{})
	ctx := t.Context()
	for _, remote := range []string{"https://github.com/a/api", "https://github.com/a/b-api"} {
		if _, err := s.Add(ctx, "", remote); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"", "api", "b-api", "../bad", "a/b", ".git", "x\n", "-", strings.Repeat("a", 256)} {
		if _, err := s.AddWithDirectory(ctx, "", "https://github.com/b/api", name); !errors.Is(err, ErrDirectoryConflict) {
			t.Fatal(name, err)
		}
	}
	if sources, err := s.ListSources(ctx); err != nil || len(sources) != 2 {
		t.Fatal(sources, err)
	}
	repo, err := s.AddWithDirectory(ctx, "custom", "https://github.com/b/api", "api-next")
	if err != nil || repo.ID != "custom" || repo.Directory != "api-next" {
		t.Fatal(repo, err)
	}
}
