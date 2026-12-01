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
    if(!$rejected) { throw 'Foreign or incomplete ACL accepted' }
}`
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(system, "WindowsPowerShell", "v1.0", "powershell.exe"), "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", workerTaskSecurityScript+cases)
	if err := cmd.Run(); err != nil {
		t.Fatal("task ACL rejection regression", err)
	}
}

func TestEnrolledSchedulerRoundTrip(t *testing.T) {
	reg, err := windows.GenerateGUID()
	if err != nil {
		t.Fatal(err)
	}
	op, err := windows.GenerateGUID()
	if err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	if err := invokeWorkerTask(ctx, reg, windows.GUID{}, exe, taskVerify); !errors.Is(err, errWorkerTaskMissing) {
		t.Fatal("fresh fixture task identity was not absent", err)
	}
	// Only delete the uniquely generated task after proving that its
	// principal, ACL and exact action still belong to this test binary.
	t.Cleanup(func() {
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
	})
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

func TestScheduledReadinessRequiresOwnedPipeAndExactFrame(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := checkPipePeer(uint32(os.Getpid()), "unrelated.exe"); err == nil {
		t.Fatal("foreign image accepted")
	}
	for _, frame := range []string{"RDY\n", "RDY", "RDY\nextra", ""} {
		t.Run(frame, func(t *testing.T) {
			id, err := windows.GenerateGUID()
			if err != nil {
				t.Fatal(err)
			}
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
			go func() {
				conn, err := winio.DialPipeAccess(ctx, workerPipe(id), windows.GENERIC_READ|windows.GENERIC_WRITE|windows.READ_CONTROL)
				if err == nil {
					err = checkWorkerLauncher(ctx, conn, exe)
					if err == nil {
						_, err = io.WriteString(conn, frame)
					}
					err = errors.Join(err, conn.Close())
				}
				done <- err
			}()
			pid, readyErr := acceptWorkerReady(ctx, listener, exe)
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if (readyErr == nil) != (frame == "RDY\n") || pid != os.Getpid() {
				t.Fatalf("unexpected readiness for %q: pid=%d err=%v", frame, pid, readyErr)
			}
		})
	}
}

func TestScheduledWorkerAcknowledgesOnlyValidatedHandoff(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, accepted := range []bool{true, false} {
		op, err := windows.GenerateGUID()
		if err != nil {
			t.Fatal(err)
		}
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
		workerErr := <-done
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

func TestRestrictedJobSelectsScheduledWorker(t *testing.T) {
	if os.Getenv("HACO_TEST_RECLAIM_JOB") != "child" {
		child := exec.Command(os.Args[0], "-test.run=^TestRestrictedJobSelectsScheduledWorker$")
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
	if !requiresScheduledWorker() {
		t.Fatal("selected caller-owned child in restrictive Job")
	}
}

func TestFailedTaskSubmissionIsNeverRepeated(t *testing.T) {
	id, err := windows.GenerateGUID()
	if err != nil {
		t.Fatal(err)
	}
	op, err := windows.GenerateGUID()
	if err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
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
	reg, err := windows.GenerateGUID()
	if err != nil {
		t.Fatal(err)
	}
	op, err := windows.GenerateGUID()
	if err != nil {
		t.Fatal(err)
	}
	system, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	// An unregistered random name may be read. Dispatch must never register one.
	if err := workerTask(context.Background(), reg, op, filepath.Join(system, "haco-wsl.exe")); !errors.Is(err, errWorkerTaskMissing) {
		t.Fatal("expected a confirmed missing task", err)
	}
}

func TestScheduledWorkerRefusesInvalidAndUninstalledCallers(t *testing.T) {
	id, err := windows.GenerateGUID()
	if err != nil {
		t.Fatal(err)
	}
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
