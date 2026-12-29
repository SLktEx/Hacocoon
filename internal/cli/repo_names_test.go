package cli

import (
	"bytes"
	"github.com/SLktEx/Hacocoon/internal/git"
	"strings"
	"testing"
)

func namedUse(id, remote string) gitrepo.SourceUse {
	return gitrepo.SourceUse{Source: gitrepo.Object{ID: id, Remote: remote, Owner: strings.Repeat("a", 32)}}
}

func TestRepositoryNamesResolveWithoutChangingDeleteAuthority(t *testing.T) {
	a := namedUse("old", "https://github.com/team-a/api.git")
	b := namedUse("new", "https://github.com/team-b/api")
	web := namedUse("ui", "https://github.com/team-a/web")
	c := &sourceClientFake{}
	c.all.Sources = []gitrepo.SourceUse{a, b, web}
	var out, diag bytes.Buffer
	run := func(args ...string) int {
		diag.Reset()
		out.Reset()
		return sourceManageCommand(t.Context(), c, args, strings.NewReader("1\n"), &out, &diag)
	}
	if run("list") != 0 || !strings.Contains(out.String(), "team-a/api") || !strings.Contains(out.String(), "\"web\"") {
		t.Fatal(out.String())
	}
	if run("delete", "api") == 0 || !strings.Contains(diag.String(), "team-b/api") || len(c.calls) != 2 {
		t.Fatal(c.calls, diag.String())
	}
	if run("delete", "team-a/api") != 0 || c.calls[3].ID != "old" || c.calls[3].Owner != a.Source.Owner {
		t.Fatal(c.calls)
	}
	c.all.Sources[0].Source.ID = "api"
	if run("delete", "api") == 0 || len(c.calls) != 5 {
		t.Fatal(c.calls)
	}
	c.all.Sources = []gitrepo.SourceUse{b, web}
	for _, ref := range []string{"new", "api", "team-b/api"} {
		if run("inspect", ref) != 0 || !strings.Contains(out.String(), "team-b/api") {
			t.Fatal(ref, diag.String())
		}
	}
	if ids, err := resolveRepoArgs(t.Context(), c, "api,web", &diag, false); err != nil || ids != "new,ui" {
		t.Fatal(ids, err)
	}
}

func TestRepositoryChoiceNeedsExplicitSelection(t *testing.T) {
	sources := []gitrepo.SourceUse{namedUse("one", "https://github.com/team/api.git"), namedUse("two", "https://gitlab.com/team/api")}
	var out bytes.Buffer
	for _, input := range []string{"", "\n", "0\n", "3\n", "1", "no\n"} {
		if got, err := selectSource(sources, "team/api", strings.NewReader(input), &out, true); err == nil || got != nil {
			t.Fatal(input)
		}
	}
	if got, err := selectSource(sources, "team/api", strings.NewReader("1\n"), &out, false); err == nil || got != nil {
		t.Fatal("noninteractive choice")
	}
	got, err := selectSource(sources, "team/api", strings.NewReader("2\n"), &out, true)
	if err != nil || got.Source.ID != "two" || !strings.Contains(out.String(), "gitlab.com") {
		t.Fatal(got, err, out.String())
	}
}
