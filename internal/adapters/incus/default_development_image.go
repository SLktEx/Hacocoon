package incus

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	basebuild "github.com/SLktEx/Hacocoon/internal/base/build"
	"github.com/SLktEx/Hacocoon/internal/core"
	"github.com/SLktEx/Hacocoon/internal/host"
	"github.com/SLktEx/Hacocoon/internal/host/recipes"
	"github.com/SLktEx/Hacocoon/internal/host/setup"
)

// Keep the full operation ID while fitting Incus's 64-byte native alias limit
// after PublishBase adds builtBasePrefix. The shipped recipe name is unchanged.
const developmentImageName = core.BaseName("ubuntu-26.04-ssh")
const initialImageCleanupTimeout = 60 * time.Second

// EnsureDevelopmentImage runs only after normal Host setup. Packer still runs
// in that owned logical Host and imports through the normal controller stream;
// the Physical Host does not interpret a template or publish a native image.
func (p *BaseProvider) EnsureDevelopmentImage(ctx context.Context, privateRoot string) (image core.BaseName, err error) {
	defer hostsetup.Track(ctx, "default_image_build")(&err)
	template := basebuild.PackerTemplate{Files: []basebuild.SourceFile{
		{Path: "base.pkr.hcl", Data: trustedHostOpenSSHPacker},
		{Path: "setup.sh", Data: trustedHostOpenSSHSetup},
	}}
	data, err := json.Marshal(template)
	if err != nil {
		return "", err
	}
	preparation := &recipes.InitialImage{
		Root: privateRoot, Name: developmentImageName, Digest: fmt.Sprintf("%x", sha256.Sum256(data)),
		Identity: p.TrustedHostIdentity, Build: p.buildInitialDevelopmentImage, Inspect: p.InspectBase,
	}
	return preparation.Prepare(ctx)
}

func (p *BaseProvider) buildInitialDevelopmentImage(ctx context.Context, operation, expectedHost string, image core.BaseName) (basebuild.Result, error) {
	if !core.ValidEnvironmentInstanceID("env-"+operation) || image != core.BaseName(string(developmentImageName)+"-"+operation) {
		return basebuild.Result{}, recipes.InitialImageFailure("prepare", "invalid_request", nil, core.ErrInvalidArgument)
	}
	if _, configured := p.sources[image]; configured {
		return basebuild.Result{}, recipes.InitialImageFailure("prepare", "source_conflict", nil, core.ErrAlreadyExists)
	}
	if actual, err := p.TrustedHostIdentity(ctx); err != nil || actual != expectedHost {
		return basebuild.Result{}, recipes.InitialImageFailure("prepare", "host_identity", nil, errors.Join(err, core.ErrCapabilityStale))
	}
	if err := ctx.Err(); err != nil {
		return basebuild.Result{}, recipes.InitialImageFailure("prepare", "unconfirmed", nil, err)
	}
	deadline, ok := ctx.Deadline()
	if !ok {
		return basebuild.Result{}, recipes.InitialImageFailure("prepare", "missing_deadline", nil, core.ErrInvalidArgument)
	}
	// Leave time for the CLI's existing SIGTERM handler to cancel its exact
	// Packer worker, and for the setup owner to collect the final result.
	seconds := int64(time.Until(deadline.Add(-initialImageCleanupTimeout)) / time.Second)
	if seconds < 1 {
		return basebuild.Result{}, recipes.InitialImageFailure("prepare", "insufficient_time", nil, context.DeadlineExceeded)
	}
	unit := "haco-initial-image-" + operation
	args := []string{"exec", trustedHostName, "--project", p.project, "--", "/usr/bin/systemd-run",
		"--unit=" + unit, "--description=Hacocoon initial image " + operation,
		"--collect", "--wait", "--pipe", "--quiet", "--expand-environment=no", "--service-type=exec",
		"--working-directory=/root", "--setenv=HOME=/root", "--setenv=HACO_CONTROL_SOCKET=" + trustedHostControlSocket,
		"--property=KillMode=control-group", "--property=TimeoutStopSec=45s",
		fmt.Sprintf("--property=RuntimeMaxSec=%ds", seconds),
		trustedHostProductClientPath, "base", "build", "--json", "--name", string(image), trustedHostOpenSSHBaseBuildDir}
	// Keep the result pipe while signaling a canceled build. Killing only the
	// local Incus client would lose the Packer receipt and could orphan its unit.
	runCtx, runCancel := context.WithDeadline(context.WithoutCancel(ctx), deadline.Add(initialImageCleanupTimeout))
	defer runCancel()
	type completion struct {
		result host.Result
		err    error
	}
	done := make(chan completion, 1)
	go func() {
		result, err := p.runner.Run(runCtx, "incus", args...)
		done <- completion{result, err}
	}()
	var completed completion
	select {
	case completed = <-done:
	case <-ctx.Done():
		cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), initialImageCleanupTimeout)
		defer stop()
		// An absent unit is not completion while its launch is still in flight.
		// Inspect only this durably recorded operation, never another build.
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case completed = <-done:
				return initialDevelopmentBuildResult(completed.result, errors.Join(completed.err, ctx.Err()))
			case <-cleanup.Done():
				runCancel()
				// The private intent remains uncertain if even the result pipe
				// cannot be collected. Do not exceed the setup cleanup budget.
				return basebuild.Result{}, recipes.InitialImageFailure("cleanup", "unconfirmed", nil, ctx.Err())
			case <-ticker.C:
				if err := p.stopInitialDevelopmentImage(cleanup, unit, operation, expectedHost); err != nil {
					if !errors.Is(err, core.ErrNotFound) {
						runCancel()
						select {
						case completed = <-done:
							return initialDevelopmentBuildResult(completed.result, errors.Join(completed.err, ctx.Err(), err, core.ErrRecoveryRequired))
						case <-cleanup.Done():
							return basebuild.Result{}, recipes.InitialImageFailure("cleanup", "ownership", nil, errors.Join(ctx.Err(), err))
						}
					}
				}
			}
		}
	}
	return initialDevelopmentBuildResult(completed.result, completed.err)
}

func (p *BaseProvider) stopInitialDevelopmentImage(ctx context.Context, unit, operation, expectedHost string) error {
	if !core.ValidEnvironmentInstanceID("env-"+operation) || unit != "haco-initial-image-"+operation {
		return core.ErrInvalidArgument
	}
	if actual, err := p.TrustedHostIdentity(ctx); err != nil || actual != expectedHost {
		return errors.Join(err, core.ErrCapabilityStale)
	}
	result, err := p.runner.Run(ctx, "incus", "exec", trustedHostName, "--project", p.project, "--", "/usr/bin/systemctl", "show", unit+".service", "--all", "--no-pager", "--property=LoadState,ActiveState,Description,Transient")
	if err != nil || result.ExitCode != 0 || result.StdoutTruncated || len(result.Stdout) > 4096 {
		return core.ErrIncompatibleState
	}
	values := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(result.Stdout), "\n") {
		key, value, ok := strings.Cut(line, "=")
		_, duplicate := values[key]
		if !ok || duplicate {
			return core.ErrIncompatibleState
		}
		values[key] = value
	}
	_, descriptionPresent := values["Description"]
	_, transientPresent := values["Transient"]
	if len(values) != 4 || !descriptionPresent || !transientPresent {
		return core.ErrIncompatibleState
	}
	if values["LoadState"] == "not-found" && values["ActiveState"] == "inactive" {
		return core.ErrNotFound
	}
	if values["LoadState"] != "loaded" || values["Description"] != "Hacocoon initial image "+operation || values["Transient"] != "yes" {
		return core.ErrIncompatibleState
	}
	switch values["ActiveState"] {
	case "inactive", "failed":
		return nil
	case "active", "activating", "deactivating", "reloading":
	default:
		return core.ErrIncompatibleState
	}
	stopped, err := p.runner.Run(ctx, "incus", "exec", trustedHostName, "--project", p.project, "--", "/usr/bin/systemctl", "stop", unit+".service")
	if err != nil || stopped.ExitCode != 0 {
		return core.ErrRecoveryRequired
	}
	return nil
}

func initialDevelopmentBuildResult(output host.Result, runErr error) (basebuild.Result, error) {
	var result basebuild.Result
	failure := func(reason string) (basebuild.Result, error) {
		return basebuild.Result{}, recipes.InitialImageFailure("result", reason, &output, runErr)
	}
	if output.StdoutTruncated {
		return failure("truncated")
	}
	if len(output.Stdout) > 64<<10 {
		return failure("oversized")
	}
	if strings.TrimSpace(output.Stdout) == "" {
		return failure("empty")
	}
	decoder := json.NewDecoder(bytes.NewBufferString(output.Stdout))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&result) != nil || decoder.Decode(new(any)) != io.EOF {
		return failure("malformed")
	}
	if result.Base.Name == "" || result.Execution != nil {
		return failure("unexpected")
	}
	if output.ExitCode != 0 {
		return result, recipes.InitialImageFailure("result", "nonzero", &output, runErr)
	}
	if runErr != nil {
		return result, recipes.InitialImageFailure("result", "command_error", &output, runErr)
	}
	return result, nil
}
