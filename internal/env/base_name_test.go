package environment

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/SLktEx/Hacocoon/internal/core"
)

type baseNameProvider struct {
	baseTestProvider
	checks []string
	err    error
}

func (p *baseNameProvider) ValidateBaseBuildName(_ context.Context, name core.BaseName) error {
	p.checks = append(p.checks, "build:"+string(name))
	return p.err
}
func (p *baseNameProvider) ValidateBaseImportName(_ context.Context, name core.BaseName) error {
	p.checks = append(p.checks, "import:"+string(name))
	return p.err
}

func TestBaseNamePreflightUsesTheActualCreationProvider(t *testing.T) {
	ordinary := &baseNameProvider{err: core.ErrInvalidArgument}
	incus := &baseNameProvider{err: core.ErrCapabilityStale}
	r, err := NewRouter("other", Register("other", ordinary), Register(ProviderIncus, incus))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.ValidateBaseBuildName(context.Background(), "target"); !errors.Is(err, ordinary.err) {
		t.Fatal("build used a different provider or lost refusal", err)
	}
	if err := r.ValidateBaseImportName(context.Background(), "target"); !errors.Is(err, incus.err) {
		t.Fatal("archive used the default provider or lost refusal", err)
	}
	if !reflect.DeepEqual(ordinary.checks, []string{"build:target"}) || !reflect.DeepEqual(incus.checks, []string{"import:target"}) {
		t.Fatal("validation crossed creation routes", ordinary.checks, incus.checks)
	}
}

func TestBaseNamePreflightDoesNotFallbackToAnotherProvider(t *testing.T) {
	other := &baseNameProvider{}
	limited, _ := NewRouter(ProviderIncus, Register(ProviderIncus, &baseTestProvider{}), Register("other", other))
	missing, _ := NewRouter("other", Register("other", other))
	for _, tc := range []struct {
		router *Router
		want   error
	}{{nil, core.ErrRuntimeUnavailable}, {limited, core.ErrUnsupported}} {
		if err := tc.router.ValidateBaseBuildName(context.Background(), "target"); !errors.Is(err, tc.want) {
			t.Fatal("unsupported build validator accepted", err)
		}
		if err := tc.router.ValidateBaseImportName(context.Background(), "target"); !errors.Is(err, tc.want) {
			t.Fatal("unsupported archive validator accepted", err)
		}
	}
	if err := missing.ValidateBaseImportName(context.Background(), "target"); !errors.Is(err, core.ErrUnsupported) || len(other.checks) != 0 {
		t.Fatal("missing Incus fell back to default provider", err, other.checks)
	}
}
