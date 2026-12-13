package incus

import (
	"context"
	"fmt"

	basebuild "github.com/SLktEx/Hacocoon/internal/base/build"
	"github.com/SLktEx/Hacocoon/internal/core"
)

// ValidateBasePublicationName applies only to new native alias publication.
// Saved names keep their existing parser so inspection and cleanup stay usable.
// Incus imageAliasesPost uses IsAPIName: at most 64 bytes, ending alphanumeric.
// https://github.com/lxc/incus/blob/v7.0.2/shared/validate/validate.go
func ValidateBasePublicationName(name core.BaseName) error {
	value := string(name)
	if !basebuild.NamePattern.MatchString(value) || len(builtBasePrefix)+len(value) > 64 || value[len(value)-1] == '.' || value[len(value)-1] == '-' {
		return fmt.Errorf("new Incus Image names must contain 1–50 lowercase letters, digits, dots or hyphens and start and end with a letter or digit: %w", core.ErrInvalidArgument)
	}
	return nil
}

func (p *BaseProvider) ValidateBaseBuildName(_ context.Context, name core.BaseName) error {
	return ValidateBasePublicationName(name)
}

func (p *BaseProvider) ValidateBaseImportName(_ context.Context, name core.BaseName) error {
	return ValidateBasePublicationName(name)
}
