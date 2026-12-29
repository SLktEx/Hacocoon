//go:build linux

package incus

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SLktEx/Hacocoon/internal/core"
	gitrepo "github.com/SLktEx/Hacocoon/internal/git"
	"github.com/SLktEx/Hacocoon/internal/host"
	"golang.org/x/sys/unix"
)

func TestWorkspaceMeasurementSizeIsExplicitAndBounded(t *testing.T) {
	for input, want := range map[string]int64{"": storageMeasurementFileBytes, "8388608": storageMeasurementFileBytes, "1073741824": 1 << 30, "10737418240": 10 << 30} {
		if got, err := workspaceMeasurementFileBytes(input); err != nil || got != want {
			t.Fatalf("size %q: got %d, err %v", input, got, err)
		}
	}
	for _, input := range []string{"0", "-1", "1", "10737418241", "107374182400", "1<<30", " 1073741824", "01073741824", "010737418240"} {
		if _, err := workspaceMeasurementFileBytes(input); err == nil {
			t.Fatalf("accepted unsupported payload size %q", input)
		}
	}
}

func TestWorkspaceMeasurementObservationDeadline(t *testing.T) {
	for _, tc := range []struct {
		bytes int64
		areas int
		want  time.Duration
	}{
		{0, 3, 2 * time.Minute},
		{1 << 30, 3, 2 * time.Minute},
		{10 << 30, 1, 2 * time.Minute},
		{10 << 30, 2, 5 * time.Minute},
		{10 << 30, 3, 5 * time.Minute},
	} {
		m := workspaceStorageObserver{ctx: t.Context(), fileBytes: tc.bytes}
		start := time.Now()
		ctx, cancel := m.observationContext(tc.areas)
		got, ok := ctx.Deadline()
		cancel()
		if !ok || got.Before(start.Add(tc.want)) || got.After(time.Now().Add(tc.want)) {
			t.Fatalf("%d bytes, %d areas: want %s, got %v", tc.bytes, tc.areas, tc.want, got)
		}
	}
	parent, stop := context.WithTimeout(t.Context(), 30*time.Second)
	defer stop()
	m := workspaceStorageObserver{ctx: parent, fileBytes: 10 << 30}
	ctx, cancel := m.observationContext(3)
	defer cancel()
	want, _ := parent.Deadline()
	if got, ok := ctx.Deadline(); !ok || !got.Equal(want) {
		t.Fatal("observation escaped the parent deadline")
	}
}

func TestWorkspaceMeasurementPayloadCommandDeadline(t *testing.T) {
	for _, tc := range []struct {
		name    string
		bytes   int64
		write   bool
		timeout time.Duration
	}{
		{"default_write", 0, true, time.Minute},
		{"8MiB_write", 8 << 20, true, time.Minute},
		{"1GiB_write", 1 << 30, true, time.Minute},
		{"10GiB_write", 10 << 30, true, 2 * time.Minute},
		{"10GiB_observation", 10 << 30, false, time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			started := time.Now()
			runner := &fakeRunner{run: func(ctx context.Context, _ int, _ string, _ []string) (host.Result, error) {
				deadline, ok := ctx.Deadline()
				if !ok || deadline.Before(started.Add(tc.timeout)) || deadline.After(time.Now().Add(tc.timeout)) {
					t.Fatalf("command deadline %v, want bounded %v from call", deadline, tc.timeout)
				}
				return host.Result{Stdout: "complete"}, nil
			}}
			m := workspaceStorageObserver{t: t, ctx: context.Background(), runtime: New(runner), fileBytes: tc.bytes}
			var output string
			if tc.write {
				output = m.commandWithTimeout(m.payloadWriteTimeout(), "incus", "exec", "owned")
			} else {
				output = m.command("incus", "query", "owned")
			}
			if output != "complete" || len(runner.calls) != 1 {
				t.Fatal("measurement command result changed")
			}
		})
	}
}

func TestWorkspaceMeasurementPayloadCommandKeepsParentContext(t *testing.T) {
	for _, canceled := range []bool{false, true} {
		name := "remaining_deadline"
		if canceled {
			name = "cancellation"
		}
		t.Run(name, func(t *testing.T) {
			deadline := time.Now().Add(30 * time.Second)
			ctx, cancel := context.WithDeadline(context.Background(), deadline)
			defer cancel()
			if canceled {
				cancel()
			}
			runner := &fakeRunner{run: func(ctx context.Context, _ int, _ string, _ []string) (host.Result, error) {
				if got, ok := ctx.Deadline(); !ok || !got.Equal(deadline) {
					t.Fatal("payload command escaped the remaining parent deadline")
				}
				if canceled && !errors.Is(ctx.Err(), context.Canceled) {
					t.Fatal("payload command lost parent cancellation")
				}
				return host.Result{}, nil
			}}
			m := workspaceStorageObserver{t: t, ctx: ctx, runtime: New(runner), fileBytes: 10 << 30}
			m.commandWithTimeout(m.payloadWriteTimeout(), "incus", "exec", "owned")
			if len(runner.calls) != 1 {
				t.Fatal("expected exactly one command, without replay")
			}
		})
	}
}

func TestWorkspaceMeasurementCapacityFloor(t *testing.T) {
	for size, want := range map[int64]uint64{storageMeasurementFileBytes: 0, 1 << 30: 8 << 30, 10 << 30: 44 << 30} {
		if got, err := workspaceMeasurementRequiredBytes(size); err != nil || got != want {
			t.Fatalf("capacity for %d bytes: got %d, want %d, err %v", size, got, want, err)
		}
	}
	for _, size := range []int64{0, -1, (1 << 30) + 1, (10 << 30) + 1, 100 << 30} {
		if _, err := workspaceMeasurementRequiredBytes(size); err == nil {
			t.Fatalf("unsupported payload admitted: %d", size)
		}
	}
}

func TestWorkspaceMeasurementCapacityUsesAvailableBlocks(t *testing.T) {
	// statfs(2)/statvfs(3): available excludes the privileged reserve, unlike free.
	fs := unix.Statfs_t{Blocks: 4096, Bfree: 3072, Bavail: 2048, Bsize: 4096, Frsize: 4096}
	if got, err := workspaceMeasurementAvailable(fs); err != nil || got != 8<<20 {
		t.Fatalf("available bytes %d, err %v", got, err)
	}
	for _, tc := range []struct {
		name   string
		change func(*unix.Statfs_t)
	}{
		{"unknown_unit", func(fs *unix.Statfs_t) { fs.Frsize = 0 }},
		{"negative_unit", func(fs *unix.Statfs_t) { fs.Frsize = -1 }},
		{"unknown_capacity", func(fs *unix.Statfs_t) { fs.Blocks = 0 }},
		{"free_exceeds_capacity", func(fs *unix.Statfs_t) { fs.Bfree = fs.Blocks + 1 }},
		{"available_exceeds_free", func(fs *unix.Statfs_t) { fs.Bavail = fs.Bfree + 1 }},
		{"overflow", func(fs *unix.Statfs_t) { fs.Blocks = ^uint64(0) }},
		{"read_only", func(fs *unix.Statfs_t) { fs.Flags = unix.ST_RDONLY }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			invalid := fs
			tc.change(&invalid)
			if _, err := workspaceMeasurementAvailable(invalid); err == nil {
				t.Fatal("accepted unavailable capacity observation")
			}
		})
	}
}

func TestStorageMeasurementExplicitSizeAndCancellation(t *testing.T) {
	path, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// Exercise the explicit-size path without allocating or writing GiB files.
	payload := []byte(strings.Repeat("bounded payload", 10000))
	if err := os.WriteFile(filepath.Join(path, "base"), payload, 0600); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(payload)
	hashes, err := storageMeasurementHashesWithSize(context.Background(), path, int64(len(payload)))
	if err != nil || hashes["base"] != hex.EncodeToString(digest[:]) {
		t.Fatal("explicit payload size or digest differs", err)
	}
	for _, size := range []int64{0, -1, int64(len(payload)) - 1, int64(len(payload)) + 1, (10 << 30) + 1} {
		if _, err := storageMeasurementHashesWithSize(context.Background(), path, size); err == nil {
			t.Fatalf("accepted invalid or mismatching size %d", size)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := storageMeasurementHashesWithSize(ctx, path, int64(len(payload))); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled observation did not stop", err)
	}
	// Empty payload directories are valid after the final unlink at every size.
	if err := os.Remove(filepath.Join(path, "base")); err != nil {
		t.Fatal(err)
	}
	if got, err := storageMeasurementHashesWithSize(context.Background(), path, 10<<30); err != nil || len(got) != 0 {
		t.Fatal("10 GiB bound or post-unlink observation refused", err)
	}
}

func workspaceMeasurementConsumerFixture() (snapshotInstanceObservation, string) {
	generation := core.NewEnvironmentInstanceID()
	config := func() map[string]string {
		return map[string]string{environmentInstanceKey: generation, managedEnvironmentMarkerKey: managedEnvironmentMarkerValue}
	}
	return snapshotInstanceObservation{
		Name: "haco-measurement", Type: "container", Config: config(), ExpandedConfig: config(),
		ExpandedDevices: map[string]map[string]string{
			"root": {"type": "disk", "pool": "owned-pool", "path": "/"},
			"work": {"type": "disk", "pool": "owned-pool", "source": "haco-work-one", "path": "/workspace/one"},
		},
	}, generation
}

func TestWorkspaceMeasurementConsumerRequiresExactOwnershipAndState(t *testing.T) {
	for _, state := range []struct{ status, wanted int }{{102, 0}, {103, 0}, {110, 110}, {103, 103}, {102, 102}} {
		instance, generation := workspaceMeasurementConsumerFixture()
		if err := validateWorkspaceMeasurementConsumer(instance, state.status, "owned-pool", "haco-work-one", "haco-measurement", generation, state.wanted); err != nil {
			t.Fatal("rejected exact consumer", err)
		}
	}
	for _, tc := range []struct {
		name   string
		change func(*snapshotInstanceObservation)
	}{
		{"foreign_name", func(i *snapshotInstanceObservation) { i.Name = "haco-other" }},
		{"wrong_type", func(i *snapshotInstanceObservation) { i.Type = "virtual-machine" }},
		{"ephemeral", func(i *snapshotInstanceObservation) { i.Ephemeral = true }},
		{"recreated_generation", func(i *snapshotInstanceObservation) {
			i.Config[environmentInstanceKey] = core.NewEnvironmentInstanceID()
		}},
		{"expanded_generation", func(i *snapshotInstanceObservation) {
			i.ExpandedConfig[environmentInstanceKey] = core.NewEnvironmentInstanceID()
		}},
		{"missing_kind", func(i *snapshotInstanceObservation) { delete(i.Config, managedEnvironmentMarkerKey) }},
		{"missing_expanded_config", func(i *snapshotInstanceObservation) { i.ExpandedConfig = nil }},
		{"foreign_root", func(i *snapshotInstanceObservation) { i.ExpandedDevices["root"]["pool"] = "other" }},
		{"root_source", func(i *snapshotInstanceObservation) { i.ExpandedDevices["root"]["source"] = "/host/path" }},
		{"foreign_workspace", func(i *snapshotInstanceObservation) { i.ExpandedDevices["work"]["source"] = "haco-work-other" }},
		{"workspace_path", func(i *snapshotInstanceObservation) { i.ExpandedDevices["work"]["path"] = "/elsewhere" }},
		{"workspace_pool", func(i *snapshotInstanceObservation) { i.ExpandedDevices["work"]["pool"] = "other" }},
		{"duplicate_workspace", func(i *snapshotInstanceObservation) { i.ExpandedDevices["duplicate"] = i.ExpandedDevices["work"] }},
		{"duplicate_root", func(i *snapshotInstanceObservation) { i.ExpandedDevices["duplicate"] = i.ExpandedDevices["root"] }},
		{"missing_devices", func(i *snapshotInstanceObservation) { i.ExpandedDevices = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			instance, generation := workspaceMeasurementConsumerFixture()
			tc.change(&instance)
			if validateWorkspaceMeasurementConsumer(instance, 103, "owned-pool", "haco-work-one", "haco-measurement", generation, 0) == nil {
				t.Fatal("accepted unsafe consumer")
			}
		})
	}
	for _, state := range []struct{ status, wanted int }{{110, 0}, {0, 0}, {107, 0}, {102, 110}, {103, 110}, {110, 103}} {
		instance, generation := workspaceMeasurementConsumerFixture()
		if validateWorkspaceMeasurementConsumer(instance, state.status, "owned-pool", "haco-work-one", "haco-measurement", generation, state.wanted) == nil {
			t.Fatal("accepted stale or unexpected consumer state", state)
		}
	}
}

func TestWorkspaceMeasurementSelectsOnlyOneReadyMember(t *testing.T) {
	member := gitrepo.Object{Kind: "work", ID: "owned", Repository: "one", State: "ready"}
	for _, work := range []gitrepo.Object{member, {Kind: "work", Members: []gitrepo.Object{member, {Kind: "work", ID: "other", Repository: "two", State: "ready"}}}} {
		if got, err := workspaceMeasurementMember(work); err != nil || got.ID != member.ID {
			t.Fatal("rejected exact member", err)
		}
	}
	for _, work := range []gitrepo.Object{{}, {Kind: "work", Members: []gitrepo.Object{member, member}}, {Kind: "work", ID: "wrong", Repository: "two", State: "ready"}, {Kind: "work", ID: "incomplete", Repository: "one", State: "creating"}} {
		if _, err := workspaceMeasurementMember(work); err == nil {
			t.Fatal("accepted ambiguous or incomplete Workspace")
		}
	}
}

func TestStorageMeasurementPayloadIsBoundedAndRejectsLinks(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if hashes, err := storageMeasurementHashes(root); err != nil || len(hashes) != 0 {
		t.Fatal("empty payload after unlink must remain observable", err)
	}
	file := filepath.Join(root, "base")
	if err := os.WriteFile(file, []byte(strings.Repeat("a", storageMeasurementFileBytes)), 0600); err != nil {
		t.Fatal(err)
	}
	if hashes, err := storageMeasurementHashes(root); err != nil || len(hashes) != 1 || len(hashes["base"]) != 64 {
		t.Fatal("exact bounded payload rejected", err)
	}
	for _, tc := range []struct {
		name  string
		alter func(string) error
	}{
		{"symlink", func(path string) error { return os.Symlink(file, filepath.Join(path, "base")) }},
		{"hardlink", func(path string) error { return os.Link(file, filepath.Join(path, "base")) }},
		{"directory", func(path string) error { return os.Mkdir(filepath.Join(path, "base"), 0700) }},
		{"short", func(path string) error { return os.WriteFile(filepath.Join(path, "base"), []byte("short"), 0600) }},
		{"extra_file", func(path string) error { return os.WriteFile(filepath.Join(path, "other"), nil, 0600) }},
		{"oversized", func(path string) error {
			return os.WriteFile(filepath.Join(path, "base"), make([]byte, storageMeasurementFileBytes+1), 0600)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := t.TempDir()
			if err := tc.alter(path); err != nil {
				t.Fatal(err)
			}
			if _, err := storageMeasurementHashes(path); err == nil {
				t.Fatal("accepted unsafe payload")
			}
		})
	}
}

func TestWorkspaceMeasurementRequiresExtentsNotOnlyMatchingBytes(t *testing.T) {
	hash := strings.Repeat("a", 64)
	sample := workspaceStorageSample{Hashes: map[string]string{"base": hash}, Payload: storageByteSample{LogicalBytes: storageMeasurementFileBytes, AllocatedBytes: storageMeasurementFileBytes, ExtentTotalBytes: storageMeasurementFileBytes, ExtentSetSharedBytes: storageMeasurementFileBytes}}
	if err := (workspaceStorageObserver{}).requireSharedPayload(sample, hash); err != nil {
		t.Fatal("rejected measured sharing", err)
	}
	if (workspaceStorageObserver{fileBytes: 1 << 30}).requireSharedPayload(sample, hash) == nil {
		t.Fatal("8 MiB sample accepted for 1 GiB measurement")
	}
	sample.Payload.ExtentSetSharedBytes = 0
	sample.Payload.ExtentExclusiveBytes = storageMeasurementFileBytes
	if (workspaceStorageObserver{}).requireSharedPayload(sample, hash) == nil {
		t.Fatal("identical bytes incorrectly established extent sharing")
	}
}
