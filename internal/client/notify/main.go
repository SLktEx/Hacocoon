package notify

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"

	"github.com/SLktEx/Hacocoon/internal/cli/ui"
	"github.com/SLktEx/Hacocoon/internal/client/review"
	"github.com/SLktEx/Hacocoon/internal/platform/wsl/systemdir"
	"github.com/SLktEx/Hacocoon/pkg/interaction"
	"github.com/SLktEx/Hacocoon/pkg/interactionhttp"
)

const maxSeenEventIDs = 512

type notifier interface {
	Notify(context.Context, string, string) error
}

type batchReader interface {
	Batch(context.Context, int64, int) (interaction.Batch, error)
}

type commandNotifier struct {
	command func(context.Context, string, string) *exec.Cmd
}

func (n commandNotifier) Notify(ctx context.Context, title, body string) error {
	cmd := n.command(ctx, title, body)
	diagnostic := &nativeDiagnostic{}
	cmd.Stderr = diagnostic
	err := cmd.Run()
	if err != nil {
		if match := nativeFailurePattern.FindStringSubmatch(string(diagnostic.data)); match != nil {
			return fmt.Errorf("native notification failed at %s (code %s)", match[1], match[2])
		}
		var exited *exec.ExitError
		if errors.As(err, &exited) {
			return fmt.Errorf("native notification command failed (exit %d)", exited.ExitCode())
		}
		var code syscall.Errno
		if errors.As(err, &code) {
			return fmt.Errorf("native notification command could not start (system error %d)", code)
		}
		return errors.New("native notification command could not start")
	}
	return nil
}

// Capture only a bounded private diagnostic. Only closed stage/numeric codes
// may become public; arbitrary native output is always discarded.
var nativeFailurePattern = regexp.MustCompile(`(?m)^HACO_NATIVE_FAILURE:(runtime|template|registration|create|identity|show):(-?[0-9]{1,11})\r?$`)

type nativeDiagnostic struct{ data []byte }

func (b *nativeDiagnostic) Write(data []byte) (int, error) {
	size := len(data)
	if remaining := 2048 - len(b.data); remaining > 0 {
		if len(data) > remaining {
			data = data[:remaining]
		}
		b.data = append(b.data, data...)
	}
	return size, nil
}

type notifyState struct {
	Offset       int64           `json:"offset"`
	SeenEventIDs []string        `json:"seen_event_ids"`
	Failures     []failureNotice `json:"failure_notices,omitempty"`
}

type notifierPrograms struct {
	powershell, notifySend string
}

func Main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	programs := notifierPrograms{filepath.Join(systemdir.Path(), "WindowsPowerShell/v1.0/powershell.exe"), "/usr/bin/notify-send"}
	if err := programs.dispatch(ctx, os.Args[1:]); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(os.Stderr, "haco-notify:", err)
		os.Exit(1)
	}
}

func (p notifierPrograms) dispatch(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: haco-notify <web|native> [options]")
	}
	switch args[0] {
	case "web":
		return webCommand(ctx, args[1:])
	case "native":
		return p.nativeCommand(ctx, args[1:])
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func webCommand(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("web", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	listen := fs.String("listen", "127.0.0.1:18081", "loopback HTTP listen address")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || !interactionhttp.IsLoopbackAddress(*listen) {
		return errors.New("web notifications require an explicit loopback listen address")
	}

	reader, err := interaction.NewDefaultReader()
	if err != nil {
		return err
	}
	handler, err := interactionhttp.NewHandler(reader)
	if err != nil {
		return err
	}

	server := &http.Server{
		Addr:              *listen,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
	}
	listener, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}
	defer func() { _ = listener.Close() }()
	if _, err := fmt.Fprintf(os.Stdout, "Hacocoon browser notifications: http://%s/\n", listener.Addr()); err != nil {
		return err
	}
	stopWatch, watchDone := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(watchDone)
		select {
		case <-ctx.Done():
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = server.Shutdown(shutdownCtx)
		case <-stopWatch:
		}
	}()
	defer func() { close(stopWatch); <-watchDone }()

	err = server.Serve(listener)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func (p notifierPrograms) nativeCommand(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("native", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	statePath := fs.String("state", defaultStatePath(), "cursor/dedup state file")
	poll := fs.Duration("poll", 2*time.Second, "poll interval")
	once := fs.Bool("once", false, "process one available batch and exit")
	fromNow := fs.Bool("from-now", false, "start at the current end only when no saved state exists")
	includeCompleted := fs.Bool("include-completed", false, "show low-priority completed events")
	backend := fs.String("backend", "auto", "notification backend: auto, windows, linux")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || *poll < 250*time.Millisecond {
		return interaction.ErrInvalidArgument
	}

	reader, err := interaction.NewDefaultReader()
	if err != nil {
		return err
	}
	// Consume events even when muted so old notices are not replayed later.
	if os.Getenv("HACO_SECURITY_UI") != "1" {
		switch strings.ToLower(strings.TrimSpace(*backend)) {
		case "auto", "windows", "linux":
			return runNativeWithStart(ctx, reader, silentNotifier{}, *statePath, *poll, *once, *includeCompleted, *fromNow)
		}
	}
	presenter, err := p.chooseNotifier(*backend)
	if err != nil {
		return err
	}
	return runNativeWithStart(ctx, reader, presenter, *statePath, *poll, *once, *includeCompleted, *fromNow)
}

type silentNotifier struct{}

func (silentNotifier) Notify(context.Context, string, string) error { return nil }

func runNative(ctx context.Context, reader batchReader, presenter notifier, statePath string, poll time.Duration, once, includeCompleted bool) error {
	return runNativeWithStart(ctx, reader, presenter, statePath, poll, once, includeCompleted, false)
}

func runNativeWithStart(ctx context.Context, reader batchReader, presenter notifier, statePath string, poll time.Duration, once, includeCompleted, fromNow bool) error {
	if reader == nil || presenter == nil || statePath == "" || poll < 250*time.Millisecond {
		return interaction.ErrInvalidArgument
	}
	store, err := openNotifyStore(statePath)
	if err != nil {
		return err
	}
	defer store.close()
	state, err := store.load()
	if err != nil {
		return err
	}

	if fromNow {
		if _, statErr := store.root.Lstat(store.name); errors.Is(statErr, os.ErrNotExist) {
			stream, ok := reader.(interface {
				Stream(context.Context, int64, func(interaction.Event) error) (int64, error)
			})
			if !ok {
				return interaction.ErrInvalidArgument
			}
			offset, streamErr := stream.Stream(ctx, 0, func(interaction.Event) error { return nil })
			if streamErr != nil {
				return streamErr
			}
			state.Offset = offset
			if err := store.save(state); err != nil {
				return err
			}
		} else if statErr != nil {
			return statErr
		}
	}

	for {
		batch, batchErr := reader.Batch(ctx, state.Offset, interaction.DefaultBatchSize)
		for _, event := range batch.Events {
			if !state.hasSeen(event.EventID) {
				title, body, show := notificationText(event, includeCompleted)
				now := time.Now()
				if state.suppressFailure(event, now) {
					show = false
				}
				if show {
					var deliveryErr error
					if reviewer, ok := presenter.(interface {
						NotifyReview(context.Context, string, string, string) error
					}); ok && event.Kind == interaction.ApprovalRequired {
						deliveryErr = reviewer.NotifyReview(ctx, title, body, event.RequestID)
					} else {
						deliveryErr = presenter.Notify(ctx, title, body)
					}
					if deliveryErr != nil {
						return deliveryErr
					}
					state.rememberFailure(event, now)
				}
				state.remember(event.EventID)
			}
			state.Offset = event.NextOffset
			if err := store.save(state); err != nil {
				return err
			}
		}
		if batch.NextOffset > state.Offset {
			state.Offset = batch.NextOffset
			if err := store.save(state); err != nil {
				return err
			}
		}
		if batchErr != nil {
			return batchErr
		}
		if once {
			return nil
		}
		timer := time.NewTimer(poll)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func (p notifierPrograms) chooseNotifier(backend string) (notifier, error) {
	switch strings.ToLower(strings.TrimSpace(backend)) {
	case "auto":
		if strings.TrimSpace(os.Getenv("WSL_DISTRO_NAME")) != "" {
			if _, err := exec.LookPath(p.powershell); err == nil {
				return windowsNotifier(p.powershell), nil
			}
		}
		if runtime.GOOS == "linux" {
			if _, err := exec.LookPath(p.notifySend); err == nil {
				return linuxNotifier(p.notifySend), nil
			}
		}
		return nil, errors.New("no supported native notification backend found")
	case "windows":
		if _, err := exec.LookPath(p.powershell); err != nil {
			return nil, fmt.Errorf("powershell.exe not found: %w", err)
		}
		return windowsNotifier(p.powershell), nil
	case "linux":
		if _, err := exec.LookPath(p.notifySend); err != nil {
			return nil, fmt.Errorf("notify-send not found: %w", err)
		}
		return linuxNotifier(p.notifySend), nil
	default:
		return nil, interaction.ErrInvalidArgument
	}
}

type windowsReviewNotifier struct {
	commandNotifier
	powershell string
}

func (n windowsReviewNotifier) NotifyReview(ctx context.Context, title, body, request string) error {
	if _, err := desktopreview.URI(os.Getenv("WSL_DISTRO_NAME"), request); err != nil {
		return err
	}
	script := windowsReviewToastScript(title, body, os.Getenv("WSL_DISTRO_NAME"), request)
	command := commandNotifier{command: func(ctx context.Context, _, _ string) *exec.Cmd {
		return exec.CommandContext(ctx, n.powershell, "-NoProfile", "-NonInteractive", "-EncodedCommand", encodePowerShell(script))
	}}
	return command.Notify(ctx, title, body)
}
func windowsNotifier(powershell string) notifier {
	return windowsReviewNotifier{commandNotifier{command: func(ctx context.Context, title, body string) *exec.Cmd {
		return exec.CommandContext(ctx, powershell, "-NoProfile", "-NonInteractive", "-EncodedCommand", encodePowerShell(windowsReviewToastScript(title, body, os.Getenv("WSL_DISTRO_NAME"), "")))
	}}, powershell}
}

func linuxNotifier(notifySend string) notifier {
	return commandNotifier{command: func(ctx context.Context, title, body string) *exec.Cmd {
		return exec.CommandContext(ctx, notifySend, "--app-name=Hacocoon", title, body)
	}}
}

func windowsToastScript(title, body string) string {
	title64 := base64.StdEncoding.EncodeToString([]byte(title))
	body64 := base64.StdEncoding.EncodeToString([]byte(body))
	tag := sha256.Sum256([]byte(title + "\x00" + body))
	return "$ErrorActionPreference='Stop';$nativeStage='runtime';try{$title=[Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('" + title64 + "'));" +
		"$body=[Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('" + body64 + "'));" +
		"[Windows.UI.Notifications.ToastNotificationManager,Windows.UI.Notifications,ContentType=WindowsRuntime] > $null;" +
		"[Windows.UI.Notifications.ToastNotification,Windows.UI.Notifications,ContentType=WindowsRuntime] > $null;" +
		"$nativeStage='template';$template=[Windows.UI.Notifications.ToastTemplateType]::ToastText02;" +
		"$xml=[Windows.UI.Notifications.ToastNotificationManager]::GetTemplateContent($template);" +
		"$nodes=$xml.GetElementsByTagName('text');" +
		"$null=$nodes.Item(0).AppendChild($xml.CreateTextNode($title));" +
		"$null=$nodes.Item(1).AppendChild($xml.CreateTextNode($body));" +
		"$nativeStage='create';$toast=New-Object Windows.UI.Notifications.ToastNotification $xml;" +
		"$nativeStage='identity';$toast.Tag='" + fmt.Sprintf("%x", tag[:8]) + "';$toast.Group='Hacocoon';" +
		"$nativeStage='show';[Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier('Hacocoon').Show($toast);" +
		"}catch{[Console]::Error.WriteLine('HACO_NATIVE_FAILURE:'+$nativeStage+':'+$_.Exception.HResult);exit 1;}"
}

// Registration is owned by the Windows installer for one local distribution.
// The URI carries only correlation. Activation cannot contain an answer.
func windowsReviewToastScript(title, body, distribution, request string) string {
	if uri, err := desktopreview.URI(distribution, request); err == nil {
		scheme, _ := desktopreview.Scheme(distribution)
		return windowsReviewLaunchScript(distribution, scheme, uri)
	}
	script := windowsToastScript(title, body)
	scheme, err := desktopreview.Scheme(distribution)
	if err != nil {
		return script
	}
	registration := "$nativeStage='registration';$appID='Hacocoon';$registration='HKCU:\\Software\\Classes\\" + scheme + "';" +
		"if(Test-Path -LiteralPath $registration){" +
		"$owner=(Get-ItemProperty -LiteralPath $registration -Name HacocoonDistribution -ErrorAction SilentlyContinue).HacocoonDistribution;" +
		"if($owner -ieq '" + distribution + "'){" +
		"$appID='" + scheme + "';" +
		"}};"
	script = strings.Replace(script, "$nativeStage='create';", registration+"$nativeStage='create';", 1)
	return strings.Replace(script, "CreateToastNotifier('Hacocoon')", "CreateToastNotifier($appID)", 1)
}

// A launch is a read-only request. READY is emitted only after the installed
// hidden helper has shown the exact review; process creation alone is not delivery.
func windowsReviewLaunchScript(distribution, scheme, uri string) string {
	return `$ErrorActionPreference='Stop';$nativeStage='registration';$process=$null;try{
$directory=Join-Path ([Environment]::GetFolderPath('LocalApplicationData')) 'Hacocoon\review\` + scheme + `'
$adapter=[IO.Path]::GetFullPath((Join-Path $directory 'haco-review.exe'))
$registration='HKCU:\Software\Classes\` + scheme + `'
if((Get-ItemProperty -LiteralPath $registration).HacocoonDistribution -ine '` + distribution + `'){throw 'owner'}
if((Get-Item -LiteralPath ($registration+'\shell\open\command')).GetValue('') -cne ('"'+$adapter+'" "%1"')){throw 'command'}
if(-not (Test-Path -LiteralPath $adapter -PathType Leaf)){throw 'adapter'}
$nativeStage='create'
$info=[Diagnostics.ProcessStartInfo]::new();$info.FileName=$adapter
$info.Arguments='` + uri + `';$info.UseShellExecute=$false;$info.CreateNoWindow=$true
$info.RedirectStandardOutput=$true;$info.RedirectStandardInput=$true
$process=[Diagnostics.Process]::new();$process.StartInfo=$info
if(-not $process.Start()){throw 'start'}
$process.StandardInput.Close()
$nativeStage='show';$deadline=[DateTime]::UtcNow.AddSeconds(` + strconv.Itoa(int(desktopreview.LaunchTimeout/time.Second)) + `);$receipt='';$buffer=New-Object char[] 64
while(-not $receipt.EndsWith([string][char]10)){
 $remaining=[int]($deadline-[DateTime]::UtcNow).TotalMilliseconds
 if($remaining -le 0 -or $receipt.Length -ge 64){throw 'ready'}
 $read=$process.StandardOutput.ReadAsync($buffer,0,64-$receipt.Length)
 if(-not $read.Wait($remaining)){throw 'ready'}
 $count=$read.Result;if($count -le 0){throw 'ready'}
 $receipt+= [string]::new($buffer,0,$count)
}
if($receipt -cne "HACO_REVIEW_READY` + "`n" + `"){throw 'ready'}
}catch{[Console]::Error.WriteLine('HACO_NATIVE_FAILURE:'+$nativeStage+':'+$_.Exception.HResult);exit 1}
finally{if($null -ne $process){$process.Dispose()}}`
}

func encodePowerShell(script string) string {
	units := utf16.Encode([]rune(script))
	raw := make([]byte, len(units)*2)
	for i, unit := range units {
		binary.LittleEndian.PutUint16(raw[i*2:], unit)
	}
	return base64.StdEncoding.EncodeToString(raw)
}

func notificationText(event interaction.Event, includeCompleted bool) (string, string, bool) {
	language := cliui.Resolve(os.Getenv)
	details := strings.Join(nonEmpty(event.Environment, event.Capability, event.Action), " · ")
	if details == "" {
		details = event.Code
	}
	if failureNoticeKey(event) != "" {
		details += "\n" + language.Text("notification.inspect_failure")
	}
	switch event.Kind {
	case interaction.ApprovalRequired:
		return "Hacocoon approval required", details, true
	case interaction.RecoveryRequired:
		return "Hacocoon needs recovery", details, true
	case interaction.OperationFailed:
		return "Hacocoon operation failed", details, true
	case interaction.PolicyDenied:
		return "Hacocoon policy denied", details, true
	case interaction.ApprovalDenied:
		return "Hacocoon approval denied", details, true
	case interaction.OperationCompleted:
		return "Hacocoon operation completed", details, includeCompleted
	default:
		return "", "", false
	}
}

func nonEmpty(values ...string) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			out = append(out, value)
		}
	}
	return out
}

func defaultStatePath() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ".haco-notify-state.json"
	}
	return filepath.Join(home, ".local", "state", "hacocoon", "native-notify.json")
}

func (s notifyState) hasSeen(eventID string) bool {
	for _, candidate := range s.SeenEventIDs {
		if candidate == eventID {
			return true
		}
	}
	return false
}

func (s *notifyState) remember(eventID string) {
	if eventID == "" || s.hasSeen(eventID) {
		return
	}
	s.SeenEventIDs = append(s.SeenEventIDs, eventID)
	if len(s.SeenEventIDs) > maxSeenEventIDs {
		s.SeenEventIDs = append([]string(nil), s.SeenEventIDs[len(s.SeenEventIDs)-maxSeenEventIDs:]...)
	}
}
