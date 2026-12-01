package reviewcli

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/SLktEx/Hacocoon/internal/client/review"
)

type nativeActivation struct {
	argument string
	inputs   map[string]string
	done     chan error
}

// Each explicit answer runs on its own private peer; event handling and receipts
// stay serialized on the session owner. Reap outstanding submissions on exit.
func serveNativeEvents(ctx context.Context, manager *desktopreview.ToastManager, events <-chan nativeActivation,
	refresh <-chan time.Time, submit func(context.Context, *desktopreview.ToastSubmission) (desktopreview.Reply, error),
) error {
	ctx, cancel := context.WithCancel(ctx)
	type completion struct {
		job   *desktopreview.ToastSubmission
		reply desktopreview.Reply
		err   error
	}
	completed := make(chan completion, 16)
	var workers sync.WaitGroup
	defer func() { cancel(); workers.Wait() }()
	active := 0
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case event := <-events:
			job, err := event.activate(ctx, manager)
			if err != nil {
				return err
			}
			if job == nil {
				continue
			}
			if active >= 16 {
				return errors.New("native answer capacity reached")
			}
			active++
			workers.Add(1)
			go func(job *desktopreview.ToastSubmission) {
				defer workers.Done()
				decisionCtx, done := context.WithTimeout(ctx, 5*time.Minute)
				defer done()
				reply, err := submit(decisionCtx, job)
				completed <- completion{job, reply, err}
			}(job)
		case result := <-completed:
			active--
			if err := manager.Complete(ctx, result.job, result.reply, result.err); err != nil {
				return err
			}
		case <-refresh:
			reading, done := context.WithTimeout(ctx, 8*time.Second)
			err := manager.Refresh(reading)
			done()
			if err != nil {
				return err
			}
		}
	}
}

// Read-only opens acknowledge actual display before returning to COM.
// Missing or expired requests and stale button activations leave the session live.
func (event nativeActivation) activate(ctx context.Context, manager *desktopreview.ToastManager) (*desktopreview.ToastSubmission, error) {
	if event.done != nil {
		opening, done := context.WithTimeout(ctx, 8*time.Second)
		err := manager.Review(opening, strings.TrimPrefix(event.argument, "open:"))
		done()
		event.done <- err
		return nil, nil
	}
	if event.argument == "refresh" {
		return nil, nil
	}
	job, err := manager.Activate(ctx, event.argument, event.inputs)
	if errors.Is(err, desktopreview.ErrInvalid) {
		return nil, nil
	}
	return job, err
}
