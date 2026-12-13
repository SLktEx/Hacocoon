package recipes

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"strings"

	basebuild "github.com/SLktEx/Hacocoon/internal/base/build"
	"github.com/SLktEx/Hacocoon/internal/core"
	"github.com/SLktEx/Hacocoon/internal/host"
)

// InitialImage prepares one setup-owned image. It shares the Host recipe's
// confined, private atomic store and exclusion, but never replays an uncertain
// operation or changes the operator's user customization recipe.
type InitialImage struct {
	Root, Digest string
	Name         core.BaseName // Prefix for a new operation-specific name, not a shared alias.
	Identity     func(context.Context) (string, error)
	Build        func(context.Context, string, string, core.BaseName) (basebuild.Result, error)
	Inspect      func(context.Context, core.BaseName) (core.BaseInfo, error)
}

type initialImageRecord struct {
	HostResult
	Operation string        `json:"operation"`
	Base      core.BaseInfo `json:"base"`
	Builder   string        `json:"builder,omitempty"`
	Stage     string        `json:"stage,omitempty"`
}

func (s *InitialImage) Prepare(ctx context.Context) (core.BaseName, error) {
	if s == nil || s.Identity == nil || s.Build == nil || s.Inspect == nil || !basebuild.NamePattern.MatchString(string(s.Name)+"-"+strings.Repeat("0", 32)) || !initialImageHex(s.Digest, 32) {
		return "", core.ErrInvalidArgument
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	files, err := openStore(s.Root)
	if err != nil {
		return "", errors.Join(core.ErrRecoveryRequired, err)
	}
	defer files.close()
	data, err := files.readFile("result.json")
	if err != nil {
		return "", errors.Join(core.ErrRecoveryRequired, err)
	}
	if data != nil {
		var record initialImageRecord
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&record) != nil || decoder.Decode(new(any)) != io.EOF || !record.valid() || record.Digest != s.Digest || record.Base.Name != s.imageName(record.Operation) || record.State != "succeeded" {
			return "", s.recoveryError(nil)
		}
		// Publication may have succeeded before preference persistence failed.
		// Reuse only the recorded immutable result, never a same-named replacement.
		current, err := s.Inspect(ctx, record.Base.Name)
		if err != nil || current != record.Base {
			return "", s.recoveryError(err)
		}
		return record.Base.Name, nil
	}
	instance, err := s.Identity(ctx)
	if err != nil {
		return "", err
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", err
	}
	record := initialImageRecord{
		HostResult: HostResult{Instance: instance, Digest: s.Digest, State: "running", Execution: host.Result{ExitCode: -1}},
		Operation:  hex.EncodeToString(nonce[:]),
	}
	record.Base.Name = s.imageName(record.Operation)
	if !record.valid() {
		return "", core.ErrIncompatibleState
	}
	save := func() error {
		data, err := json.Marshal(record)
		if err != nil {
			return err
		}
		return files.saveFile("result.json", data)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	// Keep the exact Host incarnation and execution identity before a build can
	// start. A later setup sees this intent even after controller/process loss.
	if err := save(); err != nil {
		return "", err
	}
	// The published name belongs to this random operation, not to the shared
	// recipe name that an operator may already be building concurrently.
	if _, err := s.Inspect(ctx, record.Base.Name); !errors.Is(err, core.ErrNotFound) {
		if err == nil {
			err = core.ErrAlreadyExists
		}
		record.State = "failed"
		return "", s.recoveryError(errors.Join(err, save()))
	}
	built, buildErr := s.Build(ctx, record.Operation, instance, record.Base.Name)
	record.State = "failed"
	if initialImageBuildResult(built, record.Base.Name) {
		record.Base, record.Builder, record.Stage = built.Base, built.Builder, built.Stage
	}
	if buildErr == nil && ctx.Err() == nil && initialImageReady(built, record.Base.Name) {
		currentHost, identityErr := s.Identity(ctx)
		current, inspectErr := s.Inspect(ctx, record.Base.Name)
		if identityErr == nil && currentHost == instance && inspectErr == nil && current == built.Base {
			record.State, record.Execution.ExitCode = "succeeded", 0
		} else {
			buildErr = errors.Join(identityErr, inspectErr, core.ErrIncompatibleState)
		}
	}
	if err := save(); err != nil {
		return "", s.recoveryError(err)
	}
	if record.State != "succeeded" {
		return "", s.recoveryError(errors.Join(buildErr, ctx.Err()))
	}
	return record.Base.Name, nil
}

func (s *InitialImage) recoveryError(cause error) error {
	return &initialImageFailure{cause: cause}
}

func (s *InitialImage) imageName(operation string) core.BaseName {
	return core.BaseName(string(s.Name) + "-" + operation)
}

type initialImageFailure struct{ cause error }

func (*initialImageFailure) Error() string {
	return "initial Image preparation requires recovery; inspect haco image list --all --json and the retained Packer receipt before explicitly selecting a confirmed Image or building again"
}

func (e *initialImageFailure) Unwrap() error {
	return errors.Join(core.ErrRecoveryRequired, e.cause)
}

func (r initialImageRecord) valid() bool {
	if !r.HostResult.Valid() || !initialImageHex(r.Operation, 16) || !basebuild.NamePattern.MatchString(string(r.Base.Name)) {
		return false
	}
	exit := -1
	if r.State == "succeeded" {
		exit = 0
	}
	if r.Execution != (host.Result{ExitCode: exit}) {
		return false
	}
	result := basebuild.Result{Base: r.Base, Builder: r.Builder, Stage: r.Stage}
	if !initialImageBuildResult(result, r.Base.Name) {
		return false
	}
	return r.State != "succeeded" || (r.Base.Revision != "" && r.Builder == "" && r.Stage == "")
}

func initialImageReady(result basebuild.Result, name core.BaseName) bool {
	return initialImageBuildResult(result, name) && result.State == "ready" && result.Base.Revision != "" && result.Builder == "" && result.Stage == ""
}

func initialImageBuildResult(result basebuild.Result, name core.BaseName) bool {
	if result.Base.Name != name || result.Execution != nil || (result.Base.Revision != "" && (!strings.HasPrefix(string(result.Base.Revision), "sha256:") || !initialImageHex(strings.TrimPrefix(string(result.Base.Revision), "sha256:"), 32))) {
		return false
	}
	if result.Builder != "" {
		id := strings.TrimPrefix(result.Builder, "haco-packer-")
		if id == result.Builder {
			id = strings.TrimPrefix(result.Builder, "build-")
		}
		if id == result.Builder || !initialImageHex(id, 16) {
			return false
		}
	}
	switch result.Stage {
	case "", "prepare", "fmt", "init", "validate", "project", "build", "export", "import", "cleanup":
		return true
	default:
		return false
	}
}

func initialImageHex(value string, bytes int) bool {
	if len(value) != 2*bytes || strings.ToLower(value) != value {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}
