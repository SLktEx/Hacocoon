package reviewcli

import (
	"context"
	"errors"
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
