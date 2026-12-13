//go:build linux

package recipes

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	basebuild "github.com/SLktEx/Hacocoon/internal/base/build"
	"github.com/SLktEx/Hacocoon/internal/core"
	"github.com/SLktEx/Hacocoon/internal/host"
)

type initialImageFixture struct {
	service  *InitialImage
	images   map[core.BaseName]core.BaseInfo
	want     core.BaseInfo
	builds   int
	instance string
}

func newInitialImageFixture(t *testing.T) *initialImageFixture {
	t.Helper()
	f := &initialImageFixture{
		instance: "12345678-1234-1234-1234-123456789abc",
		want:     core.BaseInfo{Name: "ssh-base", Revision: core.BaseRevision("sha256:" + strings.Repeat("a", 64))},
		images:   map[core.BaseName]core.BaseInfo{},
	}
	f.service = &InitialImage{
		Root: filepath.Join(t.TempDir(), "initial-image"), Name: f.want.Name, Digest: strings.Repeat("b", 64),
		Identity: func(context.Context) (string, error) { return f.instance, nil },
		Inspect: func(_ context.Context, name core.BaseName) (core.BaseInfo, error) {
			if image, ok := f.images[name]; ok {
				return image, nil
			} else {
				return core.BaseInfo{}, core.ErrNotFound
			}
		},
	}
	f.service.Build = func(_ context.Context, operation, instance string, image core.BaseName) (basebuild.Result, error) {
		f.builds++
		data, err := os.ReadFile(filepath.Join(f.service.Root, "result.json"))
		if err != nil {
			t.Fatal(err)
		}
		var before initialImageRecord
		if json.Unmarshal(data, &before) != nil || !before.valid() || before.State != "running" || before.Operation != operation || before.Instance != instance || before.Base.Name != image || image != f.service.imageName(operation) {
			t.Fatal("build started without its exact durable intent")
		}
		f.want.Name = image
		f.images[image] = f.want
		return basebuild.Result{Base: f.want, State: "ready"}, nil
	}
	return f
}

func TestInitialImagePreservesPublicationUntilPreferenceCanBeWritten(t *testing.T) {
	f := newInitialImageFixture(t)
	for attempt := range 3 {
		if attempt == 2 {
			// Published images outlive their build Host incarnation.
			f.instance = "87654321-4321-4321-4321-abcdef123456"
		}
		if got, err := f.service.Prepare(context.Background()); err != nil || got != f.want.Name || f.builds != 1 {
			t.Fatal("confirmed image was rebuilt or lost", got, err, f.builds)
		}
	}
	info, err := os.Stat(filepath.Join(f.service.Root, "result.json"))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("result is not private", err)
	}
}

func TestInitialImagePreservesOperatorNamesAndRefusesReplacement(t *testing.T) {
	t.Run("operator-recipe-name", func(t *testing.T) {
		f := newInitialImageFixture(t)
		operatorImage := f.want
		f.images[operatorImage.Name] = operatorImage
		name, err := f.service.Prepare(context.Background())
		if err != nil || name == operatorImage.Name || f.images[operatorImage.Name] != operatorImage || f.builds != 1 {
			t.Fatal("operator image was selected or changed", name, err, f.builds)
		}
	})
	t.Run("operation-name-collision", func(t *testing.T) {
		f := newInitialImageFixture(t)
		f.service.Inspect = func(_ context.Context, name core.BaseName) (core.BaseInfo, error) {
			return core.BaseInfo{Name: name, Revision: f.want.Revision}, nil
		}
		if _, err := f.service.Prepare(context.Background()); !errors.Is(err, core.ErrRecoveryRequired) || f.builds != 0 {
			t.Fatal("unknown operation image adopted", err, f.builds)
		}
	})
	t.Run("replacement", func(t *testing.T) {
		f := newInitialImageFixture(t)
		if _, err := f.service.Prepare(context.Background()); err != nil {
			t.Fatal(err)
		}
		f.images[f.want.Name] = core.BaseInfo{Name: f.want.Name, Revision: core.BaseRevision("sha256:" + strings.Repeat("c", 64))}
		if _, err := f.service.Prepare(context.Background()); !errors.Is(err, core.ErrRecoveryRequired) || f.builds != 1 {
			t.Fatal("same-named replacement adopted or rebuilt", err, f.builds)
		}
	})
}

func TestInitialImageRefusesUnknownAndFailedIntentWithoutReplay(t *testing.T) {
	for _, state := range []string{"running", "failed"} {
		t.Run(state, func(t *testing.T) {
			f := newInitialImageFixture(t)
			files, err := openStore(f.service.Root)
			if err != nil {
				t.Fatal(err)
			}
			record := initialImageRecord{
				HostResult: HostResult{Instance: f.instance, Digest: f.service.Digest, State: state, Execution: host.Result{ExitCode: -1}},
				Operation:  strings.Repeat("d", 32), Base: core.BaseInfo{Name: f.service.imageName(strings.Repeat("d", 32))},
			}
			data, _ := json.Marshal(record)
			if err := files.saveFile("result.json", data); err != nil {
				t.Fatal(err)
			}
			files.close()
			f.instance = "87654321-4321-4321-4321-abcdef123456"
			if _, err := f.service.Prepare(context.Background()); !errors.Is(err, core.ErrRecoveryRequired) || f.builds != 0 {
				t.Fatal("unknown build replayed after Host recreation", err, f.builds)
			}
			after, err := os.ReadFile(filepath.Join(f.service.Root, "result.json"))
			if err != nil || string(after) != string(data) {
				t.Fatal("uncertain receipt changed", err)
			}
			// A newer shipped prefix must not replay or rewrite the old intent.
			f.service.Name = "renamed-ssh-base"
			if name, err := f.service.Prepare(context.Background()); name != "" || !errors.Is(err, core.ErrRecoveryRequired) || f.builds != 0 {
				t.Fatal("changed prefix replayed an uncertain build", name, err, f.builds)
			}
			after, err = os.ReadFile(filepath.Join(f.service.Root, "result.json"))
			if err != nil || string(after) != string(data) {
				t.Fatal("changed prefix rewrote the uncertain receipt", err)
			}
		})
	}
}

func TestInitialImageFailedResultsDoNotBecomeDefaultsOrAutomaticRetries(t *testing.T) {
	for _, scenario := range []string{"run-error", "missing-revision", "wrong-name", "malformed-revision", "cleanup-required", "unfinished-stage", "private-output", "host-replaced", "canceled"} {
		t.Run(scenario, func(t *testing.T) {
			f := newInitialImageFixture(t)
			build := f.service.Build
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			f.service.Build = func(ctx context.Context, operation, instance string, image core.BaseName) (basebuild.Result, error) {
				result, err := build(ctx, operation, instance, image)
				switch scenario {
				case "run-error":
					err = errors.New("private child error")
				case "missing-revision":
					result.Base.Revision = ""
				case "wrong-name":
					result.Base.Name = "foreign"
				case "malformed-revision":
					result.Base.Revision = "arbitrary-output"
				case "cleanup-required":
					result.Builder = "haco-packer-" + strings.Repeat("c", 32)
				case "unfinished-stage":
					result.Stage = "cleanup"
				case "private-output":
					result.Execution = &core.ExecutionResult{Stdout: "private-output"}
				case "host-replaced":
					f.instance = "87654321-4321-4321-4321-abcdef123456"
				case "canceled":
					cancel()
				}
				return result, err
			}
			if name, err := f.service.Prepare(ctx); name != "" || !errors.Is(err, core.ErrRecoveryRequired) || strings.Contains(err.Error(), "private child error") {
				t.Fatal("unconfirmed result selected", name, err)
			}
			if _, err := f.service.Prepare(context.Background()); !errors.Is(err, core.ErrRecoveryRequired) || f.builds != 1 {
				t.Fatal("failed build replayed", err, f.builds)
			}
			data, err := os.ReadFile(filepath.Join(f.service.Root, "result.json"))
			if err != nil || strings.Contains(string(data), "private-output") || strings.Contains(string(data), "private child error") {
				t.Fatal("private output entered initialization receipt", err)
			}
		})
	}
}

func TestInitialImageExcludesConcurrentSetupUntilBuildReturns(t *testing.T) {
	f := newInitialImageFixture(t)
	build := f.service.Build
	started, finish := make(chan struct{}), make(chan struct{})
	f.service.Build = func(ctx context.Context, operation, instance string, image core.BaseName) (basebuild.Result, error) {
		close(started)
		<-finish
		return build(ctx, operation, instance, image)
	}
	done := make(chan error, 1)
	go func() { _, err := f.service.Prepare(context.Background()); done <- err }()
	<-started
	if _, err := f.service.Prepare(context.Background()); err == nil {
		t.Error("second preparation passed the private setup lock")
	}
	close(finish)
	if err := <-done; err != nil || f.builds != 1 {
		t.Fatal(err, f.builds)
	}
}

func TestInitialImageRejectsHostileSavedReceipts(t *testing.T) {
	for _, payload := range []string{`{`, `{"state":"succeeded"}`, `{"unknown":true}`, `null`, `[]`} {
		t.Run(payload, func(t *testing.T) {
			f := newInitialImageFixture(t)
			if err := os.MkdirAll(f.service.Root, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(f.service.Root, "result.json"), []byte(payload), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := f.service.Prepare(context.Background()); !errors.Is(err, core.ErrRecoveryRequired) || f.builds != 0 {
				t.Fatal("invalid receipt replayed", err, f.builds)
			}
		})
	}
}

func TestInitialImageRetainsOnlyBoundedBuildDiagnosisWithoutReplay(t *testing.T) {
	f := newInitialImageFixture(t)
	f.service.Build = func(_ context.Context, _, _ string, image core.BaseName) (basebuild.Result, error) {
		f.builds++
		result := basebuild.Result{Base: core.BaseInfo{Name: image}, State: "failed", Stage: "init", Builder: "haco-packer-" + strings.Repeat("c", 32)}
		output := host.Result{ExitCode: 7, Stdout: "PRIVATE stdout", Stderr: "PRIVATE stderr", StdoutBytes: 512, StderrBytes: 8192, StderrTruncated: true}
		return result, InitialImageFailure("result", "nonzero", &output, errors.New("PRIVATE backend error"))
	}
	_, err := f.service.Prepare(context.Background())
	d, ok := InitialImageFailureDetails(err)
	if !ok || d.Phase != "result" || d.Reason != "nonzero" || d.BuildStage != "init" || d.BuildState != "failed" || d.ExitCode != 7 || d.StdoutBytes != 512 || d.StderrBytes != 8192 || !d.StderrTruncated {
		t.Fatal("typed build diagnosis lost", d, err)
	}
	path := filepath.Join(f.service.Root, "result.json")
	before, readErr := os.ReadFile(path)
	var record initialImageRecord
	if readErr != nil || json.Unmarshal(before, &record) != nil || !record.valid() || record.Diagnostic == nil || *record.Diagnostic != d || record.Stage != "init" || record.Execution != (host.Result{ExitCode: -1}) || strings.Contains(string(before), "PRIVATE") || strings.Contains(err.Error(), "PRIVATE") {
		t.Fatal("private output or invalid receipt", readErr)
	}
	_, err = f.service.Prepare(context.Background())
	d, ok = InitialImageFailureDetails(err)
	after, readErr := os.ReadFile(path)
	if !ok || d.Phase != "receipt" || d.Reason != "retained" || f.builds != 1 || readErr != nil || string(after) != string(before) {
		t.Fatal("diagnosis allowed replay or altered retained evidence", d, f.builds, readErr)
	}
}

func TestInitialImageDiagnosticRejectsUnboundedVocabularyAndMetadata(t *testing.T) {
	for _, scenario := range []string{"phase", "reason", "exit", "bytes", "build-stage", "build-state"} {
		t.Run(scenario, func(t *testing.T) {
			d := InitialImageDiagnostic{Phase: "result", Reason: "nonzero", ExitCode: 1}
			switch scenario {
			case "phase":
				d.Phase = "PRIVATE"
			case "reason":
				d.Reason = "PRIVATE"
			case "exit":
				d.ExitCode = 256
			case "bytes":
				d.StdoutBytes = -1
			case "build-stage":
				d.BuildStage = "PRIVATE"
			case "build-state":
				d.BuildState = "PRIVATE"
			}
			if d.Valid() {
				t.Fatal("untrusted diagnostic accepted", scenario)
			}
		})
	}
	err := InitialImageFailure("PRIVATE", "PRIVATE", &host.Result{Stderr: "PRIVATE", ExitCode: 999}, errors.New("PRIVATE"))
	d, ok := InitialImageFailureDetails(err)
	if !ok || d != (InitialImageDiagnostic{Phase: "unknown", Reason: "unknown", ExitCode: -1}) || strings.Contains(err.Error(), "PRIVATE") {
		t.Fatal("invalid diagnostic entered error boundary", d, err)
	}
}
