package reviewcli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/SLktEx/Hacocoon/internal/client/review"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func createReviewTestKey(t *testing.T, path string, values map[string]string) {
	t.Helper()
	k, exists, err := registry.CreateKey(registry.CURRENT_USER, path, registry.SET_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	if exists {
		t.Fatal("fixture registration already exists")
	}
	t.Cleanup(func() {
		if err := registry.DeleteKey(registry.CURRENT_USER, path); err != nil {
			t.Error(err)
		}
	})
	for key, value := range values {
		if err := k.SetStringValue(key, value); err != nil {
			t.Fatal(err)
		}
	}
}

func assertReviewStage(t *testing.T, err error, stage string) {
	t.Helper()
	var failure *nativeReviewFailure
	if !errors.As(err, &failure) || failure.stage != stage {
		t.Fatalf("expected %s refusal, got %v", stage, err)
	}
}

func TestNativeReviewMatchesItsRegisteredOwnerBeforeReadOnlyActivation(t *testing.T) {
	instance, err := windows.GenerateGUID()
	if err != nil {
		t.Fatal(err)
	}
	c := configuration{Distribution: "review-test-" + strings.Trim(instance.String(), "{}")}
	app, err := desktopreview.Scheme(c.Distribution)
	if err != nil {
		t.Fatal(err)
	}
	class, err := desktopreview.ClassID(c.Distribution)
	if err != nil {
		t.Fatal(err)
	}
	// The read-only activation is handled by the already running COM class.
	// No executable is installed, no WSL distribution is created.
	image := filepath.Join(t.TempDir(), "absent-review.exe")
	assertReviewStage(t, nativeReview(c, image, ""), "registration")
	createReviewTestKey(t, `Software\Classes\AppUserModelId\`+app, map[string]string{"HacocoonDistribution": c.Distribution, "CustomActivator": class})
	base := `Software\Classes\CLSID\` + class
	createReviewTestKey(t, base, map[string]string{"HacocoonDistribution": c.Distribution})
	createReviewTestKey(t, base+`\LocalServer32`, map[string]string{"": `"` + image + `" --toast-server`})
	assertReviewStage(t, nativeReview(c, image+".other", ""), "registration")

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	owner, err := openReviewSession(`Local\`+app+"-"+user.User.Sid.String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.close()
	clsid, err := windows.GUIDFromString(class)
	if err != nil {
		t.Fatal(err)
	}
	events := make(chan nativeActivation, 1)
	stop, err := startToastCOM(clsid, app, events)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	if err := owner.publish(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	called := make(chan error, 1)
	go func() { called <- nativeReview(c, image, "") }()
	assertReviewStage(t, receiveReviewResult(t, ctx, called), "activation")

	id := strings.Repeat("a", 32)
	go func() { called <- nativeReview(c, image, id) }()
	select {
	case opened := <-events:
		if opened.argument != "open:"+id || len(opened.inputs) != 0 || opened.done == nil {
			t.Fatal("expected a read-only display request")
		}
		opened.done <- desktopreview.ErrNoLongerPending
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := receiveReviewResult(t, ctx, called); !errors.Is(err, desktopreview.ErrNoLongerPending) {
		t.Fatal("lost stale display result", err)
	}
}

func TestCanceledNativeSurfaceNeverReportsDisplayOrRemoval(t *testing.T) {
	plan, err := desktopreview.SessionPlan("Hacocoon-Review-Fixture", os.Getenv("SystemRoot"))
	if err != nil {
		t.Fatal(err)
	}
	surface := nativeToastSurface{plan: plan, appID: "Hacocoon.CanceledFixture"}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	id := strings.Repeat("a", 32)
	page := desktopreview.ToastPage{Title: "Fixture", Body: "Never displayed", Nonce: strings.Repeat("a", 64)}
	for _, err := range []error{surface.Show(ctx, id, page), surface.Remove(ctx, id), surface.Clear(ctx)} {
		var failure *nativeToastProcessFailure
		if !errors.Is(err, context.Canceled) || !errors.As(err, &failure) || failure.exitCode != -1 || failure.progress != "unobserved" {
			t.Fatal("expected cancellation before native launch", err)
		}
	}
	for _, err := range []error{surface.Show(ctx, "bad-id", page), surface.Remove(ctx, "bad-id"), surface.Show(ctx, id, desktopreview.ToastPage{})} {
		if !errors.Is(err, desktopreview.ErrInvalid) {
			t.Fatal("invalid display input reached the native command", err)
		}
	}
}

func TestReviewCLIRefusesMissingConfigForeignLinkAndUnregisteredDistribution(t *testing.T) {
	const child = "HACO_REVIEW_TEST_CLI_IMAGE"
	image, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if expected := os.Getenv(child); expected != "" {
		if !strings.EqualFold(expected, image) {
			t.Fatal("unexpected child executable", image)
		}
		assertReviewCLIRefusals(t, filepath.Join(filepath.Dir(image), "review.json"))
		return
	}
	dir := t.TempDir()
	copyPath := filepath.Join(dir, "review-fixture.exe")
	data, err := os.ReadFile(image)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(copyPath, data, 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	args := []string{"-test.run=^TestReviewCLIRefusesMissingConfigForeignLinkAndUnregisteredDistribution$"}
	if cover := os.Getenv("GOCOVERDIR"); cover != "" {
		args = append(args, "-test.gocoverdir="+cover)
	}
	cmd := exec.CommandContext(ctx, copyPath, args...)
	cmd.Env = append(os.Environ(), child+"="+copyPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("review CLI: %s %v", out, err)
	}
	for _, want := range []string{"invalid local review configuration", "Invalid Hacocoon review link.", "Windows notification review is unavailable."} {
		if !strings.Contains(string(out), want) {
			t.Fatal("missing CLI diagnostic", want)
		}
	}
}

func assertReviewCLIRefusals(t *testing.T, configPath string) {
	t.Helper()
	if run(nil) != 2 || run([]string{"--toast-server"}) != 1 {
		t.Fatal("wrong missing-argument/config exit")
	}
	id, err := windows.GenerateGUID()
	if err != nil {
		t.Fatal(err)
	}
	distribution := "review-test-" + strings.Trim(id.String(), "{}")
	configuration, err := json.Marshal(configuration{Distribution: distribution})
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(configPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, writeErr := f.Write(configuration)
	if err := errors.Join(writeErr, f.Close()); err != nil {
		t.Fatal(err)
	}
	request := strings.Repeat("a", 32)
	foreign, err := desktopreview.URI(distribution+"-other", request)
	if err != nil {
		t.Fatal(err)
	}
	own, err := desktopreview.URI(distribution, request)
	if err != nil {
		t.Fatal(err)
	}
	if run([]string{foreign}) != 2 || run([]string{own}) != 1 || run([]string{"--toast-server"}) != 1 {
		t.Fatal("cross-distribution or absent registration accepted")
	}
}
