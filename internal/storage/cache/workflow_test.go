package cache

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/SLktEx/Hacocoon/internal/core"
)

type areaCollectorFunc func(context.Context, string, string) (core.ResourceGenerationPublication, error)

func (f areaCollectorFunc) CollectEnvironmentResource(ctx context.Context, env, key string) (core.ResourceGenerationPublication, error) {
	return f(ctx, env, key)
}

func TestCacheStatusChecksGenerationIdentityAndIgnoresOtherAttachments(t *testing.T) {
	w, catalog := maintenanceTestWorkflow()
	enrolled := catalog.env.Attachments[0]
	enrolled.Origin = catalog.generation
	other := enrolled
	other.Key = "persistent-volume"
	other.Origin.Kind = "volume"
	catalog.env.Attachments = []core.EnvironmentAttachment{other, enrolled}
	want := AreaStatus{Name: enrolled.Key, Path: enrolled.Target, Origin: enrolled.Origin.Number, Current: enrolled.Origin.Number, State: "enrolled"}
	for _, changed := range []bool{false, true} {
		if changed {
			// Epoch changes invalidate an attachment even if the new source
			// reused the same numeric generation.
			catalog.generation.Epoch = "replacement"
			want.Stale = true
		}
		got, err := w.Status(context.Background(), catalog.env.Name)
		if err != nil || !reflect.DeepEqual(got, []AreaStatus{want}) {
			t.Fatal(got, err)
		}
	}
}

func TestCacheCollectKeepsPartialResultsAndStopsOnUncertainty(t *testing.T) {
	w, catalog := maintenanceTestWorkflow()
	var calls []string
	base := catalog.env.Attachments[0]
	catalog.env.Attachments = nil
	for _, name := range []string{"one", "two", "three"} {
		area := base
		area.Key = name
		catalog.env.Attachments = append(catalog.env.Attachments, area)
	}
	next := catalog.generation
	next.Number++
	w.Collector = areaCollectorFunc(func(_ context.Context, env, key string) (core.ResourceGenerationPublication, error) {
		if env != catalog.env.Name {
			t.Fatalf("wrong environment %q", env)
		}
		calls = append(calls, key)
		switch key {
		case "one":
			return core.ResourceGenerationPublication{State: "published", Generation: next}, nil
		case "two":
			return core.ResourceGenerationPublication{}, core.ErrRecoveryRequired
		default:
			t.Fatalf("started collection after uncertainty: %q", key)
			return core.ResourceGenerationPublication{}, nil
		}
	})
	results, err := w.Collect(context.Background(), catalog.env.Name, "")
	if !errors.Is(err, core.ErrRecoveryRequired) || !reflect.DeepEqual(calls, []string{"one", "two"}) || len(results) != 2 {
		t.Fatal(results, calls, err)
	}
	if results[0].Name != "one" || results[0].Current != next.Number || results[0].State != "published" || results[0].Stale {
		t.Fatal(results[0])
	}
	if results[1].Name != "two" || results[1].Current != catalog.generation.Number || results[1].State != "failed" {
		t.Fatal(results[1])
	}
}

func TestCacheCollectOnlyCallsRequestedEnrolledArea(t *testing.T) {
	w, catalog := maintenanceTestWorkflow()
	first := catalog.env.Attachments[0]
	second := first
	second.Key = "other"
	catalog.env.Attachments = append(catalog.env.Attachments, second)
	calls := 0
	w.Collector = areaCollectorFunc(func(_ context.Context, env, key string) (core.ResourceGenerationPublication, error) {
		calls++
		if env != catalog.env.Name || key != second.Key {
			t.Fatal(env, key)
		}
		return core.ResourceGenerationPublication{State: "skipped"}, nil
	})
	if results, err := w.Collect(context.Background(), catalog.env.Name, "absent"); !errors.Is(err, core.ErrNotFound) || len(results) != 0 || calls != 0 {
		t.Fatal(results, calls, err)
	}
	results, err := w.Collect(context.Background(), catalog.env.Name, second.Key)
	if err != nil || calls != 1 || len(results) != 1 || !results[0].Stale || results[0].Current != catalog.generation.Number || results[0].State != "skipped" {
		t.Fatal(results, calls, err)
	}
}

func TestCacheWorkflowErrorsRetainPublicFailureCodes(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code string
	}{
		{nil, ""},
		{core.ErrNotFound, "not_found"},
		{core.ErrRecoveryRequired, "recovery_required"},
		{core.ErrStorageBusy, "busy"},
		{core.ErrIncompatibleState, "incompatible_state"},
		{core.ErrCapabilityStale, "stale"},
		{core.ErrInvalidArgument, "invalid_argument"},
		{errors.New("provider detail"), "failed"},
	} {
		err := tc.err
		if err != nil {
			err = errors.Join(errors.New("context"), err)
		}
		if got := WorkflowError(err); got != tc.code {
			t.Fatal(tc.code, got)
		}
	}
}
