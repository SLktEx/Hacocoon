package incus

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/SLktEx/Hacocoon/internal/core"
	"github.com/SLktEx/Hacocoon/internal/host"
)

func TestRestoreStagingOwnershipAndIndependentCleanup(t *testing.T) {
	for _, mode := range []string{"ok", "foreign-owner", "host-device", "running", "duplicate", "delete-retained", "binding-drift"} {
		t.Run(mode, func(t *testing.T) {
			p := baseSnapshotFixture()
			sourceConfig := p.config()
			sourceConfig["volatile.last_state.ready"] = "true"
			sourceConfig["volatile.base_image"] = strings.Repeat("b", 64)
			root := map[string]map[string]string{"root": {"type": "disk", "path": "/", "pool": "pool"}}
			source := snapshotInstanceObservation{Name: p.target(), Type: "container", Status: "Stopped", Config: sourceConfig, ExpandedConfig: sourceConfig, Devices: root, ExpandedDevices: root}
			instances := []snapshotInstanceObservation{source}
			deleted := false
			var r *Runtime
			binding := restoreBinding{Version: 1, Project: "hacocoon", Owner: strings.Repeat("e", 32)}
			r = New(&fakeRunner{run: func(_ context.Context, _ int, _ string, args []string) (host.Result, error) {
				if mode == "binding-drift" {
					t.Fatal("provider called with invalid binding")
				}
				if args[0] == "delete" {
					deleted = true
					if mode != "delete-retained" {
						instances = []snapshotInstanceObservation{}
					}
					return host.Result{}, nil
				}
				if args[0] != "query" || len(args) != 2 {
					t.Fatal("migration cleanup attempted creation", args)
				}
				raw, _ := json.Marshal(instances)
				return host.Result{Stdout: string(raw)}, nil
			}})
			src, err := r.snapshotComponent(snapshotBinding{Version: 1, Project: "hacocoon", Base: &p})
			if err != nil {
				t.Fatal(err)
			}
			src.State = "verified"
			c, err := r.restoreComponent(restoreBinding{Version: 1, Project: "hacocoon", Owner: strings.Repeat("e", 32), Source: src})
			if err != nil {
				t.Fatal(err)
			}
			if mode == "binding-drift" {
				c.Binding = strings.Replace(c.Binding, `"version":1`, `"version":1,"extra":true`, 1)
			}
			binding.Source = src
			cfg := binding.config(true)
			target := snapshotInstanceObservation{Name: binding.target(), Type: "container", Status: "Stopped", Config: cfg, ExpandedConfig: cfg, Devices: root, ExpandedDevices: root}
			switch mode {
			case "foreign-owner":
				target.Config["user.hacocoon.owner"] = "foreign"
			case "host-device":
				target.Devices["host"] = map[string]string{"type": "disk", "source": "/", "path": "/host"}
			case "running":
				target.Status = "Running"
			}
			instances = []snapshotInstanceObservation{target}
			if mode == "duplicate" {
				instances = append(instances, target)
			}
			c.State = "created"
			err = r.VerifyRestoreComponent(context.Background(), c)
			if mode != "ok" && mode != "delete-retained" {
				if err == nil {
					t.Fatal("unsafe target accepted")
				}
				if r.DeleteRestoreComponent(context.Background(), c) == nil || deleted {
					t.Fatal("unsafe target deleted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			err = r.DeleteRestoreComponent(context.Background(), c)
			if mode == "delete-retained" {
				if !errors.Is(err, core.ErrRecoveryRequired) {
					t.Fatal("absence assumed", err)
				}
			} else if err != nil || !deleted {
				t.Fatal(err, deleted)
			}
		})
	}
}

type restoreCleanupCase struct {
	name    string
	first   error
	deletes int
}

func TestRestoreVolumeCleanupRetriesUsingTheOwnedReceipt(t *testing.T) {
	for _, tc := range []restoreCleanupCase{
		{"confirmed", nil, 1}, {"already-absent", nil, 0},
		{"delete-reply-lost", core.ErrRecoveryRequired, 1}, {"confirmation-unavailable", core.ErrRuntimeUnavailable, 1},
		{"busy", core.ErrIncompatibleState, 0}, {"config-drift", core.ErrIncompatibleState, 0}, {"listing-unavailable", core.ErrRuntimeUnavailable, 0},
	} {
		t.Run(tc.name, tc.check)
	}
}

func (tc restoreCleanupCase) check(t *testing.T) {
	v := snapshotVolumeFixture("work")
	runner := &fakeRunner{}
	r := New(runner)
	src, err := r.snapshotComponent(snapshotBinding{Version: 1, Project: r.project, Volume: &v})
	if err != nil {
		t.Fatal(err)
	}
	src.State = "verified"
	b := restoreBinding{Version: 1, Project: r.project, Owner: strings.Repeat("c", 32), Source: src}
	c, err := r.restoreComponent(b)
	if err != nil {
		t.Fatal(err)
	}
	c.State = "created"
	target := persistentVolumeObservation{Name: b.target(), Type: "custom", ContentType: "filesystem", Config: b.config(false)}
	if tc.name == "busy" {
		target.UsedBy = []string{"/1.0/instances/haco-reader?project=hacocoon"}
	}
	if tc.name == "config-drift" {
		target.Config["size"] = "1GiB"
	}
	fixture := restoreVolumeFixture{t: t, scenario: tc.name, source: v.target(), project: r.project, target: target, present: tc.name != "already-absent", failConfirm: tc.name == "confirmation-unavailable"}
	runner.run = fixture.run
	err = r.DeleteRestoreComponent(context.Background(), c)
	if !errors.Is(err, tc.first) || fixture.deletes != tc.deletes {
		t.Fatalf("delete error=%v, requests=%d; want %v, %d", err, fixture.deletes, tc.first, tc.deletes)
	}
	if fixture.present {
		return
	}
	if err := r.VerifyRestoreComponent(context.Background(), c); !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("absent staging verified: %v", err)
	}
	if err := r.DeleteRestoreComponent(context.Background(), c); err != nil || fixture.deletes != tc.deletes {
		t.Fatalf("retry repeated deletion: %v, deletes=%d", err, fixture.deletes)
	}
}

type restoreVolumeFixture struct {
	t                         *testing.T
	scenario, source, project string
	target                    persistentVolumeObservation
	present, failConfirm      bool
	deletes                   int
}

func (f *restoreVolumeFixture) run(_ context.Context, _ int, cmd string, args []string) (host.Result, error) {
	const list = "/1.0/storage-pools/pool/volumes/custom?project=hacocoon&recursion=1"
	if cmd != "incus" {
		f.t.Fatal(cmd)
	}
	if slices.Equal(args, []string{"query", list}) {
		return f.list()
	}
	if !slices.Equal(args, []string{"storage", "volume", "delete", "pool", f.target.Name, "--project", f.project}) {
		f.t.Fatalf("unexpected mutation %v", args)
	}
	f.deletes++
	f.present = false
	if f.scenario == "delete-reply-lost" {
		return host.Result{}, errors.New("reply lost after delete")
	}
	return host.Result{}, nil
}

func (f *restoreVolumeFixture) list() (host.Result, error) {
	if f.scenario == "listing-unavailable" || (!f.present && f.failConfirm) {
		f.failConfirm = false
		return host.Result{StdoutTruncated: true}, nil
	}
	items := []persistentVolumeObservation{{Name: f.source}}
	if f.present {
		items = append(items, f.target)
	}
	raw, err := json.Marshal(items)
	return host.Result{Stdout: string(raw)}, err
}
