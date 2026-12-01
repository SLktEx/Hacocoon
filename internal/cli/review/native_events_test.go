package reviewcli

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SLktEx/Hacocoon/internal/client/review"
	"github.com/SLktEx/Hacocoon/internal/core"
	"github.com/SLktEx/Hacocoon/internal/policy"
)

func receiveReviewResult(t *testing.T, ctx context.Context, results <-chan error) error {
	t.Helper()
	select {
	case err := <-results:
		return err
	case <-ctx.Done():
		t.Fatal("review fixture timed out", ctx.Err())
		return nil
	}
}

type eventReviewFixture struct{ request core.ApprovalRequest }

func (f eventReviewFixture) PendingApprovals(context.Context) ([]core.ApprovalRequest, error) {
	return []core.ApprovalRequest{f.request}, nil
}
func (f eventReviewFixture) DecideApproval(context.Context, string, capability.ApprovalDecision) (core.CapabilityResult, error) {
	return core.CapabilityResult{}, errors.New("fixture cannot execute")
}

type pageObserver chan desktopreview.ToastPage

func (p pageObserver) Show(ctx context.Context, _ string, page desktopreview.ToastPage) error {
	select {
	case p <- page:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (p pageObserver) Remove(context.Context, string) error { return nil }
func (p pageObserver) next(t *testing.T, ctx context.Context) desktopreview.ToastPage {
	t.Helper()
	select {
	case page := <-p:
		return page
	case <-ctx.Done():
		t.Fatal(ctx.Err())
		return desktopreview.ToastPage{}
	}
}

type eventReviewPeer struct {
	session  *desktopreview.Session
	sequence uint64
}

func (p *eventReviewPeer) Exchange(ctx context.Context, msg desktopreview.Message) (desktopreview.Reply, error) {
	p.sequence++
	msg.Version, msg.Sequence = 1, p.sequence
	return p.session.Handle(ctx, msg), nil
}

func notificationRequest(id string) eventReviewFixture {
	return eventReviewFixture{request: core.ApprovalRequest{RequestID: id, CapabilityRequest: core.CapabilityRequest{
		Environment: "dev", EnvironmentInstance: "env-" + strings.Repeat("b", 32), Capability: "network.egress",
		Action: "connect", Resource: "example.invalid:443"}}}
}

func confirmOneTimeAnswer(t *testing.T, ctx context.Context, events chan<- nativeActivation, pages pageObserver, page desktopreview.ToastPage) desktopreview.ToastPage {
	t.Helper()
	for len(page.Inputs) == 0 {
		events <- nativeActivation{argument: page.Nonce + ":next"}
		page = pages.next(t, ctx)
	}
	events <- nativeActivation{argument: page.Nonce + ":choose", inputs: map[string]string{"scope": "once", "policy": "ask"}}
	return pages.next(t, ctx)
}

func TestNativeEventLoopKeepsReadOnlyOpenSeparateFromExplicitDecision(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	id := strings.Repeat("a", 32)
	fixture := notificationRequest(id)
	peer := &eventReviewPeer{session: &desktopreview.Session{Client: fixture}}
	pages := make(pageObserver, 4)
	manager := &desktopreview.ToastManager{Exchange: peer, Surface: pages}
	events := make(chan nativeActivation, 4)
	tick := make(chan time.Time, 1)
	end := make(chan error, 1)
	submissions := make(chan desktopreview.ToastIntent, 2)
	go func() {
		end <- serveNativeEvents(ctx, manager, events, tick, func(ctx context.Context, job *desktopreview.ToastSubmission) (desktopreview.Reply, error) {
			submissions <- job.Intent
			// This fixture has no controller execution authority. Exercise the
			// same fresh selection and lost-result receipt as a disconnected client.
			return job.Run(ctx, &eventReviewPeer{session: &desktopreview.Session{Client: fixture}})
		})
	}()
	events <- nativeActivation{argument: "refresh"}
	events <- nativeActivation{argument: "invalid"}
	opened := make(chan error, 1)
	events <- nativeActivation{argument: "open:" + strings.Repeat("c", 32), done: opened}
	if err := receiveReviewResult(t, ctx, opened); !errors.Is(err, desktopreview.ErrNoLongerPending) {
		t.Fatal(err)
	}
	tick <- time.Now()
	page := pages.next(t, ctx)
	page = confirmOneTimeAnswer(t, ctx, events, pages, page)
	if len(submissions) != 0 {
		t.Fatal("opening a page submitted a decision")
	}
	deny := nativeActivation{argument: page.Nonce + ":deny"}
	events <- deny
	events <- deny
	sending, receipt := pages.next(t, ctx), pages.next(t, ctx)
	if !strings.Contains(sending.Body, "Sending") || !strings.Contains(receipt.Body, "unconfirmed") {
		t.Fatal("missing independent sending and unconfirmed receipts")
	}
	if len(submissions) != 1 || (<-submissions).Approved {
		t.Fatal("expected a single explicit denial")
	}
	cancel()
	select {
	case err := <-end:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("session did not reap its decision worker")
	}
}

type unavailableEventSurface struct {
	pageObserver
	refuse atomic.Bool
	err    error
}

func (s *unavailableEventSurface) Show(ctx context.Context, id string, page desktopreview.ToastPage) error {
	if s.refuse.Load() {
		return s.err
	}
	return s.pageObserver.Show(ctx, id, page)
}

func TestNativeEventLoopReturnsDisplayFailuresWithoutResending(t *testing.T) {
	for _, tc := range []struct {
		stage string
		want  int32
	}{{"refresh", 0}, {"page", 0}, {"receipt", 1}} {
		t.Run(tc.stage, func(t *testing.T) {
			assertNativeDisplayFailure(t, tc.stage, tc.want)
		})
	}
}

func assertNativeDisplayFailure(t *testing.T, stage string, want int32) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	pages := make(pageObserver, 2)
	surface := &unavailableEventSurface{pageObserver: pages, err: errors.New("display unavailable")}
	peer := &eventReviewPeer{session: &desktopreview.Session{Client: notificationRequest(strings.Repeat("a", 32))}}
	manager := &desktopreview.ToastManager{Exchange: peer, Surface: surface}
	events := make(chan nativeActivation)
	tick := make(chan time.Time, 1)
	end := make(chan error, 1)
	var submissions atomic.Int32
	go func() {
		end <- serveNativeEvents(ctx, manager, events, tick, func(context.Context, *desktopreview.ToastSubmission) (desktopreview.Reply, error) {
			submissions.Add(1)
			// The sending page has succeeded. Losing the receipt must terminate
			// this session without dispatching the explicit answer again.
			surface.refuse.Store(true)
			return desktopreview.Reply{}, errors.New("receipt unavailable")
		})
	}()
	surface.refuse.Store(stage == "refresh")
	tick <- time.Now()
	if stage == "page" {
		page := pages.next(t, ctx)
		surface.refuse.Store(true)
		events <- nativeActivation{argument: page.Nonce + ":next"}
	}
	if stage == "receipt" {
		page := confirmOneTimeAnswer(t, ctx, events, pages, pages.next(t, ctx))
		events <- nativeActivation{argument: page.Nonce + ":deny"}
	}
	if err := receiveReviewResult(t, ctx, end); !errors.Is(err, surface.err) {
		t.Fatal("lost notification display error", err)
	}
	if got := submissions.Load(); got != want {
		t.Fatalf("submitted %d decisions, want %d", got, want)
	}
}
