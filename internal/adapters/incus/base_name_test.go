package incus

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/SLktEx/Hacocoon/internal/core"
	"github.com/SLktEx/Hacocoon/internal/host"
)

func TestBasePublicationNameMatchesNativeAliasBoundary(t *testing.T) {
	for _, tc := range []struct {
		name  string
		valid bool
	}{
		{"a", true}, {"1", true}, {"a.b-c", true}, {strings.Repeat("a", 50), true},
		{strings.Repeat("a", 51), false}, {strings.Repeat("a", 63), false},
		{"tools.", false}, {"tools-", false}, {"", false}, {"-tools", false},
		{"tools/other", false}, {"PRIVATE\nvalue", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateBasePublicationName(core.BaseName(tc.name))
			if (err == nil) != tc.valid || err != nil && !errors.Is(err, core.ErrInvalidArgument) {
				t.Fatal("incorrect publication boundary", err)
			}
			if err != nil && (!strings.Contains(err.Error(), "1–50") || strings.Contains(err.Error(), "PRIVATE")) {
				t.Fatal("refusal lost fixed constraints or exposed input", err)
			}
		})
	}
}

func TestInvalidBasePublicationNamesMakeNoProviderCalls(t *testing.T) {
	for _, name := range []string{strings.Repeat("a", 51), strings.Repeat("a", 63), "tools.", "tools-"} {
		t.Run(name, func(t *testing.T) {
			calls := 0
			r := New(&fakeRunner{run: func(context.Context, int, string, []string) (host.Result, error) {
				calls++
				return host.Result{}, core.ErrRuntimeUnavailable
			}})
			p := &BaseProvider{Runtime: r}
			work := core.NewTemporaryWorkspace()
			env := core.Environment{Name: "builder", RuntimeRef: "haco-builder", Workspace: work}
			lease := core.WorkspaceLease{EnvironmentID: env.Name, RuntimeRef: env.RuntimeRef, InstanceID: testEnvironmentInstance, WorkspaceID: work.ID, SourcePath: work.Path, State: core.WorkspaceLeaseActive}
			commitEnv := env
			commitEnv.Workspace = core.Workspace{ID: core.WorkspaceID("workspace:managed:" + strings.Repeat("b", 32)), Path: "managed:source"}
			commitLease := lease
			commitLease.WorkspaceID, commitLease.SourcePath = commitEnv.Workspace.ID, commitEnv.Workspace.Path
			root, _ := rootfsFixture()
			plan := snapshotImagePlan{Name: name, Owner: strings.Repeat("f", 32), Rootfs: root}
			for operation, invoke := range map[string]func() error{
				"publish": func() error {
					_, e := p.PublishBase(context.Background(), env, lease, core.BaseName(name))
					return e
				},
				"tag": func() error { _, e := p.TagImage(context.Background(), "source", core.BaseName(name)); return e },
				"commit": func() error {
					_, e := p.CommitImage(context.Background(), commitEnv, commitLease, core.BaseName(name))
					return e
				},
				"snapshot-plan":   func() error { return r.checkSnapshotImageName(context.Background(), plan) },
				"snapshot-create": func() error { return r.createSnapshotImage(context.Background(), plan) },
			} {
				t.Run(operation, func(t *testing.T) {
					if err := invoke(); !errors.Is(err, core.ErrInvalidArgument) || calls != 0 {
						t.Fatal("invalid name reached native operations", err, calls)
					}
				})
			}
		})
	}
}

func TestHistoricalBaseNamesRemainInspectableAndTagsRemovable(t *testing.T) {
	for _, name := range []string{strings.Repeat("a", 51), strings.Repeat("a", 63), "tools.", "tools-"} {
		for _, description := range []string{builtBaseDescription, imageTagDescription} {
			t.Run(name+"/"+description, func(t *testing.T) {
				checkHistoricalBaseName(t, name, description)
			})
		}
	}
}

func checkHistoricalBaseName(t *testing.T, name, description string) {
	t.Helper()
	alias := baseAlias{Name: builtBasePrefix + name, Target: testFingerprintA, Description: description, Type: "container"}
	image := baseImage{Fingerprint: testFingerprintA, Type: "container", Properties: map[string]string{"user.hacocoon.kind": "base-image", "user.hacocoon.base-name": name, "user.hacocoon.build-instance": testEnvironmentInstance}}
	deletes := 0
	r := New(&fakeRunner{run: func(_ context.Context, _ int, _ string, args []string) (host.Result, error) {
		var value any
		switch {
		case len(args) > 3 && args[2] == "GET" && strings.Contains(args[3], "/aliases?"):
			value = []baseAlias{alias}
		case len(args) > 3 && args[2] == "GET" && strings.Contains(args[3], "/images/"+testFingerprintA):
			value = image
		case len(args) > 3 && args[2] == "DELETE" && strings.Contains(args[3], "/aliases/"+alias.Name+"?") && description == imageTagDescription:
			deletes++
			return host.Result{}, nil
		default:
			t.Fatal("unexpected historical-name operation", args)
		}
		raw, err := json.Marshal(value)
		return host.Result{Stdout: string(raw)}, err
	}})
	p := &BaseProvider{Runtime: r, sources: map[core.BaseName]string{}}
	info, err := p.InspectBase(context.Background(), core.BaseName(name))
	if err != nil || info.Name != core.BaseName(name) || info.Revision != core.BaseRevision("sha256:"+testFingerprintA) {
		t.Fatal("historical identity became unreadable", info, err)
	}
	if description == imageTagDescription {
		if err := p.RemoveImageTag(context.Background(), core.BaseName(name)); err != nil || deletes != 1 {
			t.Fatal("historical owned tag could not be removed", err, deletes)
		}
	}
}
