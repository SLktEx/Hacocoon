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
	Operation  string                  `json:"operation"`
	Base       core.BaseInfo           `json:"base"`
	Builder    string                  `json:"builder,omitempty"`
	Stage      string                  `json:"stage,omitempty"`
	Diagnostic *InitialImageDiagnostic `json:"diagnostic,omitempty"`
}

func (s *InitialImage) Prepare(ctx context.Context) (core.BaseName, error) {
	if s == nil || s.Identity == nil || s.Build == nil || s.Inspect == nil || !basebuild.NamePattern.MatchString(string(s.Name)+"-"+strings.Repeat("0", 32)) || !initialImageHex(s.Digest, 32) {
		return "", InitialImageFailure("prepare", "invalid_request", nil, core.ErrInvalidArgument)
	}
	if err := ctx.Err(); err != nil {
		return "", InitialImageFailure("prepare", "unconfirmed", nil, err)
	}
	files, err := openStore(s.Root)
	if err != nil {
		return "", InitialImageFailure("receipt", "open_failed", nil, err)
	}
	defer files.close()
	data, err := files.readFile("result.json")
	if err != nil {
		return "", InitialImageFailure("receipt", "read_failed", nil, err)
	}
	if data != nil {
		var record initialImageRecord
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&record) != nil || decoder.Decode(new(any)) != io.EOF || !record.valid() || record.Digest != s.Digest || record.Base.Name != s.imageName(record.Operation) {
			return "", InitialImageFailure("receipt", "invalid", nil, nil)
		}
		if record.State != "succeeded" {
			return "", InitialImageFailure("receipt", "retained", nil, nil)
		}
		// Publication may have succeeded before preference persistence failed.
		// Reuse only the recorded immutable result, never a same-named replacement.
		current, err := s.Inspect(ctx, record.Base.Name)
		if err != nil {
			return "", InitialImageFailure("publication", "image_inspection", nil, err)
		}
		if current != record.Base {
			return "", InitialImageFailure("publication", "image_changed", nil, nil)
		}
		return record.Base.Name, nil
	}
	instance, err := s.Identity(ctx)
	if err != nil {
		return "", InitialImageFailure("prepare", "host_identity", nil, err)
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", InitialImageFailure("prepare", "unconfirmed", nil, err)
	}
	record := initialImageRecord{
		HostResult: HostResult{Instance: instance, Digest: s.Digest, State: "running", Execution: host.Result{ExitCode: -1}},
		Operation:  hex.EncodeToString(nonce[:]),
		Diagnostic: &InitialImageDiagnostic{Phase: "build", Reason: "pending", ExitCode: -1},
	}
	record.Base.Name = s.imageName(record.Operation)
	if !record.valid() {
		return "", InitialImageFailure("prepare", "host_identity", nil, core.ErrIncompatibleState)
	}
	save := func() error {
		data, err := json.Marshal(record)
		if err != nil {
			return err
		}
		return files.saveFile("result.json", data)
	}
	if err := ctx.Err(); err != nil {
		return "", InitialImageFailure("prepare", "unconfirmed", nil, err)
	}
	// Keep the exact Host incarnation and execution identity before a build can
	// start. A later setup sees this intent even after controller/process loss.
	if err := save(); err != nil {
		return "", InitialImageFailure("receipt", "save_failed", nil, err)
	}
	// The published name belongs to this random operation, not to the shared
	// recipe name that an operator may already be building concurrently.
	if _, err := s.Inspect(ctx, record.Base.Name); !errors.Is(err, core.ErrNotFound) {
		reason := "image_inspection"
		if err == nil {
			err = core.ErrAlreadyExists
			reason = "name_conflict"
		}
		record.State = "failed"
		failure := InitialImageFailure("prepare", reason, nil, err)
		diagnostic, _ := InitialImageFailureDetails(failure)
		record.Diagnostic = &diagnostic
		return "", s.recoveryError(errors.Join(failure, save()))
	}
	built, buildErr := s.Build(ctx, record.Operation, instance, record.Base.Name)
	record.State = "failed"
	if initialImageBuildResult(built, record.Base.Name) {
		record.Base, record.Builder, record.Stage = built.Base, built.Builder, built.Stage
	} else if buildErr == nil {
		buildErr = InitialImageFailure("result", "unexpected", nil, nil)
	}
	if buildErr == nil && !initialImageReady(built, record.Base.Name) {
		buildErr = InitialImageFailure("result", "not_ready", nil, nil)
	}
	if ctx.Err() != nil {
		if _, ok := InitialImageFailureDetails(buildErr); !ok {
			buildErr = InitialImageFailure("build", "unconfirmed", nil, errors.Join(buildErr, ctx.Err()))
		}
	}
	if buildErr == nil && ctx.Err() == nil && initialImageReady(built, record.Base.Name) {
		currentHost, identityErr := s.Identity(ctx)
		current, inspectErr := s.Inspect(ctx, record.Base.Name)
		if identityErr == nil && currentHost == instance && inspectErr == nil && current == built.Base {
			record.State, record.Execution.ExitCode = "succeeded", 0
			record.Diagnostic = nil
		} else {
			reason := "image_changed"
			if identityErr != nil || currentHost != instance {
				reason = "host_identity"
			} else if inspectErr != nil {
				reason = "image_inspection"
			}
			buildErr = InitialImageFailure("publication", reason, nil, errors.Join(identityErr, inspectErr, core.ErrIncompatibleState))
		}
	}
	if record.State != "succeeded" {
		if _, ok := InitialImageFailureDetails(buildErr); !ok {
			buildErr = InitialImageFailure("build", "unconfirmed", nil, buildErr)
		}
		diagnostic, _ := InitialImageFailureDetails(buildErr)
		if initialImageBuildResult(built, record.Base.Name) {
			diagnostic.BuildStage = built.Stage
			switch built.State {
			case "ready", "failed", "recovery-required", "cleanup-required", "publication-unconfirmed":
				diagnostic.BuildState = built.State
			}
		}
		buildErr = &initialImageFailure{cause: buildErr, diagnostic: diagnostic}
		record.Diagnostic = &diagnostic
	}
	if err := save(); err != nil {
		return "", InitialImageFailure("receipt", "save_failed", nil, err)
	}
	if record.State != "succeeded" {
		return "", s.recoveryError(errors.Join(buildErr, ctx.Err()))
	}
	return record.Base.Name, nil
}

func (s *InitialImage) recoveryError(cause error) error {
	if diagnostic, ok := InitialImageFailureDetails(cause); ok {
		return &initialImageFailure{cause: cause, diagnostic: diagnostic}
	}
	return InitialImageFailure("build", "unconfirmed", nil, cause)
}

func (s *InitialImage) imageName(operation string) core.BaseName {
	return core.BaseName(string(s.Name) + "-" + operation)
}

type initialImageFailure struct {
	cause      error
	diagnostic InitialImageDiagnostic
}

func (*initialImageFailure) Error() string {
	return "initial Image preparation requires recovery; inspect haco image list --all --json and the retained Packer receipt before explicitly selecting a confirmed Image or building again"
}

func (e *initialImageFailure) Unwrap() error {
	return errors.Join(core.ErrRecoveryRequired, e.cause)
}

func (r initialImageRecord) valid() bool {
	if !r.Valid() || !initialImageHex(r.Operation, 16) || !basebuild.NamePattern.MatchString(string(r.Base.Name)) {
		return false
	}
	if r.Diagnostic != nil && !r.Diagnostic.Valid() {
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
