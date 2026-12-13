package workspace

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/SLktEx/Hacocoon/internal/core"
)

type baseNameRuntime struct {
	fakeEnvironmentRuntime
	checks []string
}

func (r *baseNameRuntime) ValidateBaseBuildName(_ context.Context, name core.BaseName) error {
	r.checks = append(r.checks, "build:"+string(name))
	return core.ErrInvalidArgument
}
func (r *baseNameRuntime) ValidateBaseImportName(_ context.Context, name core.BaseName) error {
	r.checks = append(r.checks, "import:"+string(name))
	return core.ErrInvalidArgument
}

func TestBaseNamePreflightPreservesRuntimeRefusalWithoutCatalogAccess(t *testing.T) {
	runtime := &baseNameRuntime{}
	s := New(runtime, nil)
	if err := s.ValidateBaseBuildName(context.Background(), "target"); !errors.Is(err, core.ErrInvalidArgument) {
		t.Fatal(err)
	}
	if err := s.ValidateBaseImportName(context.Background(), "target"); !errors.Is(err, core.ErrInvalidArgument) {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(runtime.checks, []string{"build:target", "import:target"}) {
		t.Fatal(runtime.checks)
	}
	for _, runtime := range []environmentRuntime{nil, &fakeEnvironmentRuntime{}} {
		s := New(runtime, nil)
		if err := s.ValidateBaseBuildName(context.Background(), "target"); !errors.Is(err, core.ErrUnsupported) {
			t.Fatal("missing build validator accepted", err)
		}
		if err := s.ValidateBaseImportName(context.Background(), "target"); !errors.Is(err, core.ErrUnsupported) {
			t.Fatal("missing archive validator accepted", err)
		}
	}
}
