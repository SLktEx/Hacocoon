//go:build windows && (amd64 || arm64)

package wslreclaim

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"testing"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func isolatedStatusStore(t *testing.T) (*operationStore, registration) {
	t.Helper()
	id, err := windows.GenerateGUID()
	if err != nil {
		t.Fatal(err)
	}
	r := registration{ID: id, Name: "Hacocoon-Test", BasePath: t.TempDir(), VHDFileName: "test.vhdx"}
	// Reserve only this fresh operation-record location. There is no Lxss
	// registration, enrollment, disk or worker for this GUID.
	before, err := ReadLatestPreparedStatus(context.Background(), id.String())
	if err != nil || before.State != "none" {
		t.Fatal("expected unused registration", before, err)
	}
	path := `Software\Hacocoon\Reclamation\` + id.String()
	key, existed, err := registry.CreateKey(registry.CURRENT_USER, path, registry.ALL_ACCESS)
	if err != nil {
		t.Fatal(err)
	}
	if existed {
		key.Close()
		t.Fatal("fixture key already exists")
	}
	t.Cleanup(func() {
		key.Close()
		if err := registry.DeleteKey(registry.CURRENT_USER, path); err != nil {
			t.Error(err)
		}
	})
	return &operationStore{key}, r
}

func TestPublicStatusRetainsFailedAndInterruptedOperationsAfterReplacement(t *testing.T) {
	store, r := isolatedStatusStore(t)
	ctx := context.Background()
	disk := diskIdentity{Volume: 1, Low: 2}
	begin := func() operationRecord {
		t.Helper()
		intent, err := store.beginVersion(r, disk, 2)
		if err != nil {
			t.Fatal(err)
		}
		return intent
	}
	first := begin()
	assertPublicStatus(t, first, "pending", false, true)
	target := installationObservation{Registration: r, Disk: disk}
	if _, err := r.executeRecorded(ctx, store, nil, target, first); !errors.Is(err, registry.ErrNotExist) {
		t.Fatal("missing installation binding accepted", err)
	}
	assertPublicStatus(t, first, "failed", true, true)
	if err := store.reviewFailed(first.Operation, r, disk); err != nil {
		t.Fatal(err)
	}
	second := begin()
	assertPublicStatus(t, first, "failed", true, false)
	if err := store.reviewInterrupted(second.Operation, r, disk); err != nil {
		t.Fatal(err)
	}
	assertPublicStatus(t, second, "interrupted", false, true)
	third := begin()
	assertPublicStatus(t, second, "interrupted", false, false)
	assertPublicStatus(t, third, "pending", false, true)
}

func assertPublicStatus(t *testing.T, intent operationRecord, state string, started, latest bool) {
	t.Helper()
	ctx := context.Background()
	registrationID := intent.Registration.ID.String()
	status, err := ReadPreparedStatus(ctx, registrationID, intent.Operation.String())
	if err != nil || status.Operation != intent.Operation.String() || status.State != state || status.LinuxStarted != started || status.Linux != nil {
		t.Fatal("incorrect persisted operation status", status, err)
	}
	if (status.Observation != nil) != (state == "failed") || status.Observation != nil && *status.Observation != (continuationObservation{}) {
		t.Fatal("unexpected Windows observations", status.Observation)
	}
	if latest {
		current, err := ReadLatestPreparedStatus(ctx, registrationID)
		if err != nil || !reflect.DeepEqual(current, status) {
			t.Fatal("different latest/exact status", current, status, err)
		}
	}
}

func TestMissingRegistrationCannotAcknowledgeOrResumeRetainedIntent(t *testing.T) {
	store, r := isolatedStatusStore(t)
	ctx := context.Background()
	intent, err := store.beginVersion(r, diskIdentity{Volume: 1, Low: 2}, 2)
	if err != nil {
		t.Fatal(err)
	}
	original, _, err := store.key.GetBinaryValue("Operation")
	if err != nil {
		t.Fatal(err)
	}
	id, op := r.ID.String(), intent.Operation.String()
	_, prepareErr := PrepareWorker(ctx, id)
	if !errors.Is(prepareErr, registry.ErrNotExist) || PreparationFailure(prepareErr).Stage != "registration" {
		t.Fatal("missing registration accepted", prepareErr)
	}
	_, preparedErr := r.prepareContinuation(ctx)
	_, continueErr := r.continuePrepared(ctx, intent.Operation)
	_, reclaimErr := r.reclaimWithResume(ctx)
	for _, err := range []error{preparedErr, continueErr, reclaimErr, EnrollInstallation(ctx, id), ReviewFailedOperation(ctx, id, op), ReviewInterruptedOperation(ctx, id, op)} {
		if !errors.Is(err, registry.ErrNotExist) {
			t.Fatal("expected missing registration", err)
		}
	}
	after, _, err := store.key.GetBinaryValue("Operation")
	if err != nil || !bytes.Equal(original, after) {
		t.Fatal("registration refusal changed the pending record", err)
	}
}
