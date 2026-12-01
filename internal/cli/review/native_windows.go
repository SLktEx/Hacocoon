package reviewcli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/SLktEx/Hacocoon/internal/client/review"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func registeredToastServer(c configuration, own, appID, class string) error {
	for _, entry := range []struct{ path, name, want string }{
		{`Software\Classes\AppUserModelId\` + appID, "HacocoonDistribution", c.Distribution},
		{`Software\Classes\AppUserModelId\` + appID, "CustomActivator", class},
		{`Software\Classes\CLSID\` + class, "HacocoonDistribution", c.Distribution},
		{`Software\Classes\CLSID\` + class + `\LocalServer32`, "", `"` + own + `" --toast-server`},
	} {
		key, err := registry.OpenKey(registry.CURRENT_USER, entry.path, registry.QUERY_VALUE)
		if err != nil {
			return errors.New("missing native review registration")
		}
		value, _, err := key.GetStringValue(entry.name)
		key.Close()
		if err != nil || !strings.EqualFold(value, entry.want) {
			return errors.New("native review registration differs")
		}
	}
	return nil
}
func nativeReview(c configuration, own, id string) (resultErr error) {
	stage := "registration"
	defer func() {
		if resultErr != nil {
			resultErr = &nativeReviewFailure{stage: stage, cause: resultErr}
		}
	}()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	appID, err := desktopreview.Scheme(c.Distribution)
	if err != nil {
		return err
	}
	classText, err := desktopreview.ClassID(c.Distribution)
	if err != nil {
		return err
	}
	class, err := windows.GUIDFromString(classText)
	if err != nil {
		return err
	}
	if err = registeredToastServer(c, own, appID, classText); err != nil {
		return err
	}
	stage = "session_plan"
	plan, err := desktopreview.SessionPlan(c.Distribution, os.Getenv("SystemRoot"))
	if err != nil {
		return err
	}
	stage = "ownership"
	tokenUser, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	session, err := openReviewSession(`Local\`+appID+"-"+tokenUser.User.Sid.String(), desktopreview.SessionWaitTimeout)
	if err != nil {
		return err
	}
	defer session.close()
	if !session.owned {
		stage = "activation"
		if id == "" {
			return errors.New("native review is already running")
		}
		if err := wakeToastCOM(class, appID, id); err != nil {
			return err
		}
		_, err = fmt.Fprintln(os.Stdout, "HACO_REVIEW_READY")
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	startup, finishStartup := context.WithTimeout(ctx, desktopreview.StartupTimeout)
	defer finishStartup()
	surface := &nativeToastSurface{plan: plan, appID: appID}
	// Expired in-memory nonces are never recovered after a crash or restart.
	stage = "clear"
	if err := surface.Clear(startup); err != nil {
		return err
	}
	defer func() {
		cleanup, done := context.WithTimeout(context.Background(), 8*time.Second)
		defer done()
		resultErr = errors.Join(resultErr, surface.Clear(cleanup))
	}()
	stage = "peer_start"
	peer, err := startReadyReviewPeer(ctx, startup, plan, own, c.Distribution)
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, peer.Close()) }()
	stage = "activation"
	events := make(chan nativeActivation, 32)
	stop, err := startToastCOM(class, appID, events)
	if err != nil {
		return err
	}
	defer func() {
		// Withdraw before revoking COM; keep ownership through peer/history cleanup.
		// A duplicate then waits for that cleanup instead of launching another server.
		resultErr = errors.Join(resultErr, session.withdraw())
		stop()
	}()
	language, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetUserDefaultUILanguage").Call()
	manager := &desktopreview.ToastManager{Exchange: peer, Surface: surface, Japanese: language&0x3ff == 0x11}
	if id != "" {
		stage = "review"
		opening, done := context.WithTimeout(startup, 10*time.Second)
		err := manager.Review(opening, id)
		done()
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintln(os.Stdout, "HACO_REVIEW_READY"); err != nil {
			return err
		}
	}
	finishStartup()
	if err := session.publish(); err != nil {
		return err
	}
	stage = "events"
	refresh := time.NewTicker(3 * time.Second)
	defer refresh.Stop()
	return serveNativeEvents(ctx, manager, events, refresh.C, func(ctx context.Context, job *desktopreview.ToastSubmission) (desktopreview.Reply, error) {
		peer, err := startReadyReviewPeer(ctx, ctx, plan, own, c.Distribution)
		if err != nil {
			return desktopreview.Reply{}, err
		}
		reply, err := job.Run(ctx, peer)
		return reply, errors.Join(err, peer.Close())
	})
}
