//go:build windows && (amd64 || arm64)

package wslreclaim

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

// Task Scheduler starts this test binary with the same fixed argument contract
// as the installed helper. The fixture acknowledges readiness only: it has no
// WSL registration, disk binding or continuation implementation.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "_scheduled-continue" {
		if len(os.Args) != 4 {
			os.Exit(2)
		}
		_, op, err := preparedIDs(os.Args[2], os.Args[3])
		if err != nil {
			os.Exit(2)
		}
		exe, err := os.Executable()
		if err != nil {
			os.Exit(1)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		err = runScheduledWorker(ctx, op, exe, func(ready func() error) error { return ready() })
		cancel()
		if err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestWorkerTaskRejectsForeignAndInheritedAccess(t *testing.T) {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	const cases = `
$ErrorActionPreference='Stop'
Set-StrictMode -Version Latest
$sid=[Security.Principal.WindowsIdentity]::GetCurrent().User.Value
$base='O:'+$sid+'D:(A;;FA;;;SY)(A;;FA;;;'+$sid+')'
Assert-ReclamationTaskSecurity $base $sid
Assert-ReclamationTaskSecurity ($base+'(A;;FR;;;'+$sid+')') $sid
foreach($invalid in @(($base+'(A;;FR;;;BU)'),($base+'(A;;FA;;;BA)'),($base+'(A;ID;FR;;;'+$sid+')'),('O:SYD:(A;;FA;;;SY)(A;;FA;;;'+$sid+')'),('O:'+$sid+'D:(A;;FR;;;'+$sid+')(A;;FA;;;SY)'))) {
    $rejected=$false
    try { Assert-ReclamationTaskSecurity $invalid $sid } catch { $rejected=$true }
    if(-not $rejected) { throw 'Foreign or incomplete ACL accepted' }
}`
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(system, "WindowsPowerShell", "v1.0", "powershell.exe"), "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", workerTaskSecurityScript+cases)
	if err := cmd.Run(); err != nil {
		t.Fatal("task ACL rejection regression", err)
	}
}

func fixtureGUID(t *testing.T) windows.GUID {
	t.Helper()
	id, err := windows.GenerateGUID()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func fixtureExecutable(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return exe
}

func TestEnrolledSchedulerRoundTrip(t *testing.T) {
	reg := fixtureGUID(t)
	op := fixtureGUID(t)
	exe := fixtureExecutable(t)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	if err := invokeWorkerTask(ctx, reg, windows.GUID{}, exe, taskVerify); !errors.Is(err, errWorkerTaskMissing) {
		t.Fatal("fresh fixture task identity was not absent", err)
	}
	t.Cleanup(func() { removeOwnedFixtureTask(t, reg, exe) })
	for _, mode := range []workerTaskMode{taskEnroll, taskEnroll, taskVerify} {
		if err := invokeWorkerTask(ctx, reg, windows.GUID{}, exe, mode); err != nil {
			t.Fatalf("%s owned fixture: %v", mode, err)
		}
	}
	if err := invokeWorkerTask(ctx, reg, windows.GUID{}, exe+".foreign", taskVerify); err == nil {
		t.Fatal("verified a task naming a different executable")
	}
	pid, err := launchScheduledWorker(ctx, reg, op, exe, workerTask)
	if err != nil || pid <= 0 || pid == os.Getpid() {
		t.Fatal("expected a distinct scheduler-owned worker", pid, err)
	}
}

func removeOwnedFixtureTask(t *testing.T, reg windows.GUID, exe string) {
	t.Helper()
	// Only delete the uniquely generated task after proving that its
	// principal, ACL and exact action still belong to this test binary.

	cleanup, done := context.WithTimeout(context.Background(), 20*time.Second)
	defer done()
	err := invokeWorkerTask(cleanup, reg, windows.GUID{}, exe, taskVerify)
	if errors.Is(err, errWorkerTaskMissing) {
		return
	}
	if err != nil {
		t.Error("cannot verify fixture task for cleanup", err)
		return
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Error(err)
		return
	}
	system, err := windows.GetSystemDirectory()
	if err != nil {
		t.Error(err)
		return
	}
	id := strings.NewReplacer("{", "", "}", "", "-", "").Replace(reg.String())
	name := "Hacocoon-Reclamation-" + user.User.Sid.String() + "-" + id
	if err := exec.CommandContext(cleanup, filepath.Join(system, "schtasks.exe"), "/Delete", "/TN", name, "/F").Run(); err != nil {
		t.Error("remove owned scheduler fixture", err)
	}
}

func TestScheduledReadinessRequiresOwnedPipeAndExactFrame(t *testing.T) {
	exe := fixtureExecutable(t)
	if err := checkPipePeer(uint32(os.Getpid()), "unrelated.exe"); err == nil {
		t.Fatal("foreign image accepted")
	}
	for _, frame := range []string{"RDY\n", "RDY", "RDY\nextra", ""} {
		t.Run(frame, func(t *testing.T) {
			id := fixtureGUID(t)
			listener, err := listenWorkerReady(id)
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			if other, err := listenWorkerReady(id); err == nil {
				other.Close()
				t.Fatal("adopted an existing operation pipe")
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			stop := context.AfterFunc(ctx, func() { _ = listener.Close() })
			defer stop()
			done := make(chan error, 1)
			go func() { done <- sendFixtureReady(ctx, id, exe, frame) }()
			pid, readyErr := acceptWorkerReady(ctx, listener, exe)
			if err := fixtureWorkerResult(ctx, done); err != nil {
				t.Fatal(err)
			}
			if (readyErr == nil) != (frame == "RDY\n") || pid != os.Getpid() {
				t.Fatalf("unexpected readiness for %q: pid=%d err=%v", frame, pid, readyErr)
			}
		})
	}
}

func sendFixtureReady(ctx context.Context, id windows.GUID, exe, frame string) error {
	conn, err := winio.DialPipeAccess(ctx, workerPipe(id), windows.GENERIC_READ|windows.GENERIC_WRITE|windows.READ_CONTROL)
	if err != nil {
		return err
	}
	if err := checkWorkerLauncher(ctx, conn, exe); err != nil {
		return errors.Join(err, conn.Close())
	}
	_, err = io.WriteString(conn, frame)
	return errors.Join(err, conn.Close())
}

func fixtureWorkerResult(ctx context.Context, done <-chan error) error {
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestScheduledWorkerAcknowledgesOnlyValidatedHandoff(t *testing.T) {
	exe := fixtureExecutable(t)
	for _, accepted := range []bool{true, false} {
		op := fixtureGUID(t)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		done := make(chan error, 1)
		validationFailure := errors.New("fixture rejected target")
		pid, launchErr := launchScheduledWorker(ctx, op, op, exe, func(_ context.Context, _, operation windows.GUID, executable string) error {
			go func() {
				done <- runScheduledWorker(ctx, operation, executable, func(ready func() error) error {
					if !accepted {
						return validationFailure
					}
					return ready()
				})
			}()
			return nil
		})
		workerErr := fixtureWorkerResult(ctx, done)
		cancel()
		if accepted {
			if launchErr != nil || workerErr != nil || pid != os.Getpid() {
				t.Fatal(pid, launchErr, workerErr)
			}
		} else if launchErr == nil || pid != 0 || !errors.Is(workerErr, validationFailure) {
			t.Fatal("unvalidated worker acknowledged", pid, launchErr, workerErr)
		}
	}
}

// A re-executed test binary needs the test flag as well as the inherited
// GOCOVERDIR to return its measurements to the parent go test invocation.
func workerTestArgs(name string) []string {
	args := []string{"-test.run=^" + name + "$"}
	if dir := os.Getenv("GOCOVERDIR"); dir != "" {
		args = append(args, "-test.gocoverdir="+dir)
	}
	return args
}

func TestRestrictedJobSelectsScheduledWorker(t *testing.T) {
	if os.Getenv("HACO_TEST_RECLAIM_JOB") != "child" {
		child := exec.Command(os.Args[0], workerTestArgs("TestRestrictedJobSelectsScheduledWorker")...)
		child.Env = append(os.Environ(), "HACO_TEST_RECLAIM_JOB=child")
		output, err := child.CombinedOutput()
		if err != nil || !bytes.Contains(output, []byte("PASS")) {
			t.Fatalf("restricted Job child: %v %s", err, output)
		}
		return
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(job)
	if err := windows.AssignProcessToJobObject(job, windows.CurrentProcess()); err != nil {
		t.Fatal(err)
	}
	if !requiresScheduledWorker(0) {
		t.Fatal("selected caller-owned child in restrictive Job")
	}
}

func TestWorkerOwnerRespectsImmediateJobLimits(t *testing.T) {
	for _, flags := range []uint32{windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE,
		windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK, windows.JOB_OBJECT_LIMIT_SILENT_BREAKAWAY_OK} {
		func() {
			job, err := windows.CreateJobObject(nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer windows.CloseHandle(job)
			var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
			info.BasicLimitInformation.LimitFlags = flags
			if _, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
				t.Fatal(err)
			}
			if requiresScheduledWorker(job) != (flags == windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE) {
				t.Fatalf("wrong worker owner for flags %#x", flags)
			}
		}()
	}
	if requiresScheduledWorker(windows.InvalidHandle) {
		t.Fatal("unobserved job treated as a restriction")
	}
}

func TestScheduledWorkerRefusesLostOrWrongLauncherBeforeContinuation(t *testing.T) {
	exe := fixtureExecutable(t)
	if err := checkPipePeer(0, exe); err == nil {
		t.Fatal("missing peer accepted")
	}
	for _, tc := range []struct{ name, image, frame string }{
		{"lost launcher", exe, ""}, {"truncated handshake", exe, "G"}, {"unknown handshake", exe, "BAD"}, {"wrong launcher image", exe + ".foreign", "GO\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			op := fixtureGUID(t)
			listener, err := listenWorkerReady(op)
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			stop := context.AfterFunc(ctx, func() { _ = listener.Close() })
			defer stop()
			done := make(chan error, 1)
			go func() {
				conn, err := listener.Accept()
				if err == nil {
					_, _ = io.WriteString(conn, tc.frame)
					_ = conn.Close()
				}
				done <- err
			}()
			called := false
			err = runScheduledWorker(ctx, op, tc.image, func(func() error) error { called = true; return nil })
			if peerErr := fixtureWorkerResult(ctx, done); peerErr != nil {
				t.Fatal(peerErr)
			}
			if err == nil || called {
				t.Fatal("invalid launcher reached continuation", err, called)
			}
		})
	}
}

func TestExistingReadyPipeRefusesSubmissionAndDiagnosticOutputIsBounded(t *testing.T) {
	id := fixtureGUID(t)
	listener, err := listenWorkerReady(id)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := launchScheduledWorker(context.Background(), id, id, "unused", func(context.Context, windows.GUID, windows.GUID, string) error {
		t.Fatal("foreign pipe allowed dispatch")
		return nil
	})
	if err == nil || pid != 0 {
		t.Fatal(pid, err)
	}
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := acceptWorkerReady(context.Background(), listener, "unused"); err == nil {
		t.Fatal("closed listener returned a worker")
	}
	if err := workerTask(context.Background(), id, windows.GUID{}, "unused"); err == nil {
		t.Fatal("empty operation reached scheduler")
	}
	if got := lastTaskStage([]byte("script-private-diagnostic")); got != "startup" {
		t.Fatal("unexpected diagnostic escaped", got)
	}
}

func TestFailedTaskSubmissionIsNeverRepeated(t *testing.T) {
	id := fixtureGUID(t)
	op := fixtureGUID(t)
	exe := fixtureExecutable(t)
	count := 0
	pid, err := launchScheduledWorker(context.Background(), id, op, exe, func(_ context.Context, r, o windows.GUID, path string) error {
		count++
		if r != id || o != op || path != exe {
			t.Fatal("changed task identity")
		}
		return windows.ERROR_ACCESS_DENIED
	})
	stage, code := WorkerLaunchFailure(err)
	if pid != 0 || count != 1 || stage != "process_start" || code != 5 {
		t.Fatal(pid, count, stage, code)
	}
}

func TestMissingWorkerTaskRefusesDispatch(t *testing.T) {
	reg := fixtureGUID(t)
	op := fixtureGUID(t)
	system, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	// An unregistered random name may be read. Dispatch must never register one.
	if err := workerTask(context.Background(), reg, op, filepath.Join(system, "haco-wsl.exe")); !errors.Is(err, errWorkerTaskMissing) {
		t.Fatal("expected a confirmed missing task", err)
	}
}

func TestEnrollmentKeepsBindingAndOptionalOwnerFailuresDistinct(t *testing.T) {
	failure := errors.New("fixture failure")
	for _, tc := range []struct {
		name                         string
		bindingErr, taskErr, wantErr error
		cancel, wantWarning          bool
		wantCalls                    string
	}{
		{"success", nil, nil, nil, false, false, "bind/task"},
		{"binding", failure, nil, failure, false, false, "bind"},
		{"task", nil, failure, failure, false, true, "bind/task"},
		{"canceled", nil, failure, context.Canceled, true, false, "bind/task"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var calls []string
			err := enrollWorkerComponents(ctx, func(context.Context) error {
				calls = append(calls, "bind")
				return tc.bindingErr
			}, func(context.Context) error {
				calls = append(calls, "task")
				if tc.cancel {
					cancel()
				}
				return tc.taskErr
			})
			if !errors.Is(err, tc.wantErr) || errors.Is(err, ErrWorkerTaskEnrollment) != tc.wantWarning {
				t.Fatalf("unexpected enrollment error %v (want %v, warning %v)", err, tc.wantErr, tc.wantWarning)
			}
			if got := strings.Join(calls, "/"); got != tc.wantCalls {
				t.Fatalf("enrollment calls %q, want %q", got, tc.wantCalls)
			}
		})
	}
}

func TestWorkerPreparationVerifiesRequiredOwnerBeforeIntent(t *testing.T) {
	op := fixtureGUID(t)
	failure := errors.New("fixture failure")
	for _, tc := range []struct {
		name                 string
		restricted           bool
		ownerErr, intentErr  error
		wantCalls, wantStage string
	}{
		{"direct", false, failure, nil, "prepare", ""},
		{"restricted", true, nil, nil, "verify/prepare", ""},
		{"missing owner", true, failure, nil, "verify", "enrollment"},
		{"intent refused", true, nil, targetStage("intent", failure), "verify/prepare", "intent"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			status, err := prepareWorkerIntent(context.Background(), tc.restricted, func(context.Context) error {
				calls = append(calls, "verify")
				return tc.ownerErr
			}, func(_ context.Context, version int) (operationRecord, error) {
				calls = append(calls, "prepare")
				if version != 2 {
					t.Fatalf("unexpected operation version %d", version)
				}
				return operationRecord{Operation: op, State: "pending"}, tc.intentErr
			})
			if got := strings.Join(calls, "/"); got != tc.wantCalls {
				t.Fatalf("preparation calls %q, want %q", got, tc.wantCalls)
			}
			checkFixturePreparation(t, status, err, op, failure, tc.wantStage)
		})
	}
}

func checkFixturePreparation(t *testing.T, status PreparedStatus, err error, op windows.GUID, failure error, wantStage string) {
	t.Helper()
	if wantStage != "" {
		if !errors.Is(err, failure) || PreparationFailure(err).Stage != wantStage {
			t.Fatalf("expected a %s preparation failure, got %v", wantStage, err)
		}
		return
	}
	if err != nil || status.Operation != op.String() || status.State != "pending" {
		t.Fatalf("unexpected prepared operation: %+v, %v", status, err)
	}
}

func TestScheduledWorkerRefusesInvalidAndUninstalledCallers(t *testing.T) {
	id := fixtureGUID(t)
	if err := ExecuteScheduledWorker(context.Background(), "--other", id.String()); err == nil {
		t.Fatal("malformed registration accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := ExecuteScheduledWorker(ctx, id.String(), id.String()); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := ExecuteScheduledWorker(context.Background(), id.String(), id.String()); err == nil {
		t.Fatal("non-installed executable accepted")
	}
	if err := installedWorkerTask(context.Background(), id, taskEnroll); err == nil {
		t.Fatal("enrollment from non-installed executable accepted")
	}
}

func TestUnrequestedWorkerRefusesContinuation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := runScheduledWorker(ctx, fixtureGUID(t), fixtureExecutable(t), func(func() error) error {
		t.Fatal("unrequested worker reached registration")
		return nil
	})
	if err == nil {
		t.Fatal("worker started without an owner")
	}
}

func TestWorkerCannotAcknowledgeAfterLauncherLeaves(t *testing.T) {
	t.Run("launcher closed", func(t *testing.T) { checkLostAcknowledgement(t, false) })
	t.Run("context canceled", func(t *testing.T) { checkLostAcknowledgement(t, true) })
}

func checkLostAcknowledgement(t *testing.T, cancelAtReady bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	op := fixtureGUID(t)
	validated := make(chan struct{})
	closed := closeFixtureAfterGo(t, ctx, op, validated)
	called := false
	err := runScheduledWorker(ctx, op, fixtureExecutable(t), func(ready func() error) error {
		called = true
		close(validated)
		if err := <-closed; err != nil {
			return err
		}
		if cancelAtReady {
			cancel()
		}
		return ready()
	})
	if !called || err == nil {
		t.Fatal("continued after losing launcher", called, err)
	}
	if cancelAtReady && !errors.Is(err, context.Canceled) {
		t.Fatal("wrong cancellation result", err)
	}
}

// Send the launch authorization, close the actual connected server end and
// report closure before the client tries to acknowledge validation.
func closeFixtureAfterGo(t *testing.T, ctx context.Context, op windows.GUID, validated <-chan struct{}) <-chan error {
	t.Helper()
	l, err := listenWorkerReady(op)
	if err != nil {
		t.Fatal(err)
	}
	stop := context.AfterFunc(ctx, func() { _ = l.Close() })
	t.Cleanup(func() { stop(); _ = l.Close() })
	done := make(chan error, 1)
	go func() {
		c, err := l.Accept()
		if err == nil {
			_, err = io.WriteString(c, "GO\n")
			select {
			case <-validated:
			case <-ctx.Done():
			}
			err = errors.Join(err, c.Close())
		}
		done <- err
	}()
	return done
}
