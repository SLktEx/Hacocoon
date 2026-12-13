//go:build linux

package incus

import (
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestWorkspaceMeasurementObservationBudget(t *testing.T) {
	for _, tc := range []struct {
		name  string
		bytes int64
		areas int
		want  time.Duration
	}{
		{"default_three_areas", 0, 3, 2 * time.Minute},
		{"8MiB_three_areas", 8 << 20, 3, 2 * time.Minute},
		{"1GiB_three_areas", 1 << 30, 3, 2 * time.Minute},
		{"10GiB_pool_only", 10 << 30, 0, 2 * time.Minute},
		{"10GiB_one_area", 10 << 30, 1, 2 * time.Minute},
		{"10GiB_two_areas", 10 << 30, 2, 4 * time.Minute},
		{"10GiB_three_areas", 10 << 30, 3, 6 * time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := workspaceStorageObserver{ctx: context.Background(), fileBytes: tc.bytes}
			start := time.Now()
			ctx, cancel, err := m.observationContext(tc.areas)
			if err != nil {
				t.Fatal(err)
			}
			defer cancel()
			deadline, ok := ctx.Deadline()
			if !ok || deadline.Before(start.Add(tc.want)) || deadline.After(time.Now().Add(tc.want)) {
				t.Fatalf("observation deadline %v; want %v from call for %d areas", deadline, tc.want, tc.areas)
			}
		})
	}
}

func TestWorkspaceMeasurementObservationKeepsParent(t *testing.T) {
	deadline := time.Now().Add(30 * time.Second)
	parent, stop := context.WithDeadline(context.Background(), deadline)
	defer stop()
	m := workspaceStorageObserver{ctx: parent, fileBytes: 10 << 30}
	ctx, cancel, err := m.observationContext(3)
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()
	if got, ok := ctx.Deadline(); !ok || !got.Equal(deadline) {
		t.Fatal("observation escaped remaining fixture deadline")
	}
	stop()
	if !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatal("observation lost fixture cancellation")
	}
	expired, end := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer end()
	m.ctx = expired
	ctx, cancel, err = m.observationContext(3)
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()
	if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		t.Fatal("observation renewed an expired fixture")
	}
}

func TestWorkspaceMeasurementObservationRejectsUnboundedAreas(t *testing.T) {
	m := workspaceStorageObserver{ctx: context.Background(), fileBytes: 10 << 30}
	for _, count := range []int{-1, 4, 100, int(^uint(0) >> 1)} {
		ctx, cancel, err := m.observationContext(count)
		if err == nil || ctx != nil || cancel != nil {
			t.Fatalf("accepted unsupported observation area count %d", count)
		}
	}
}

type storageMeasurementCancelDuringRead struct {
	context.Context
	cancel context.CancelFunc
	checks atomic.Int32
}

func (c *storageMeasurementCancelDuringRead) Err() error {
	// The first check validates the request and the second permits one real
	// streaming read. Cancel before the next read, after validation has passed.
	if c.checks.Add(1) == 3 {
		c.cancel()
	}
	return c.Context.Err()
}

func TestWorkspaceMeasurementInterruptedHashIsNotContentMismatch(t *testing.T) {
	root := t.TempDir()
	payload := []byte(strings.Repeat("bounded read\n", 100000))
	path := filepath.Join(root, "base")
	if err := os.WriteFile(path, payload, 0600); err != nil {
		t.Fatal(err)
	}
	parent, stop := context.WithCancel(context.Background())
	defer stop()
	ctx := &storageMeasurementCancelDuringRead{Context: parent, cancel: stop}
	hashes, err := storageMeasurementHashesWithSize(ctx, root, int64(len(payload)))
	if hashes != nil || !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "measurement payload read failed") || strings.Contains(err.Error(), "measurement payload changed") {
		t.Fatalf("interrupted hash was not reported as an incomplete read: %v", err)
	}
	if ctx.checks.Load() != 3 {
		t.Fatal("cancellation did not happen inside the streaming read")
	}
	after, err := os.ReadFile(path)
	if err != nil || sha256.Sum256(after) != sha256.Sum256(payload) {
		t.Fatal("hash observation changed its input")
	}
}
