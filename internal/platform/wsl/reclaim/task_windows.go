//go:build windows && (amd64 || arm64)

package wslreclaim

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

//go:embed worker_task_security.ps1
var workerTaskSecurityScript string

//go:embed worker_task.ps1
var workerTaskScript string

// Querying the immediate Job is advisory route selection before the one launch.
// With no observable restriction preserve the ordinary breakaway launch. A
// failed launch must never trigger a second dispatch.
func requiresScheduledWorker(job windows.Handle) bool {
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	err := windows.QueryInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits)), nil)
	return err == nil && limits.BasicLimitInformation.LimitFlags&(windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK|windows.JOB_OBJECT_LIMIT_SILENT_BREAKAWAY_OK) == 0
}

func pinInstalledWorker(registration windows.GUID) (*pinnedFile, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	local, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0)
	if err != nil {
		return nil, err
	}
	id := strings.NewReplacer("{", "", "}", "", "-", "").Replace(registration.String())
	expected := filepath.Join(local, "Hacocoon", "reclamation", id, "haco-wsl.exe")
	// Task Scheduler expands environment and runtime substitutions in actions.
	// A literal path containing either syntax cannot identify this executable.
	if !strings.EqualFold(exe, expected) || strings.Contains(exe, "%") || strings.Contains(exe, "$(") {
		return nil, errors.New("expected the permanently installed reclamation helper")
	}
	return pinLocalFile(exe, ".exe", false)
}

type workerTaskMode string

const (
	taskEnroll   workerTaskMode = "enroll"
	taskVerify   workerTaskMode = "verify"
	taskDispatch workerTaskMode = "dispatch"
)

func installedWorkerTask(ctx context.Context, registration windows.GUID, mode workerTaskMode) (err error) {
	pin, err := pinInstalledWorker(registration)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, pin.Close()) }()
	return invokeWorkerTask(ctx, registration, windows.GUID{}, pin.path, mode)
}

// ErrWorkerTaskEnrollment reports only the optional native owner. The exact disk
// binding was successfully enrolled before this error can reach the installer.
var ErrWorkerTaskEnrollment = errors.New("reclamation task enrollment unavailable")

var errWorkerTaskMissing = errors.New("installed reclamation task is unavailable")

func workerTask(ctx context.Context, registration, operation windows.GUID, exe string) error {
	if operation == (windows.GUID{}) {
		return errors.New("worker dispatch requires an exact operation")
	}
	return invokeWorkerTask(ctx, registration, operation, exe, taskDispatch)
}

func invokeWorkerTask(ctx context.Context, registration, operation windows.GUID, exe string, mode workerTaskMode) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	root, err := windows.GetWindowsDirectory()
	if err != nil {
		return err
	}
	shellDir := filepath.Join(system, "WindowsPowerShell", "v1.0")
	powershell := filepath.Join(shellDir, "powershell.exe")
	profile, err := windows.KnownFolderPath(windows.FOLDERID_Profile, 0)
	if err != nil {
		return err
	}
	local, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, powershell, "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", workerTaskSecurityScript+"\n"+workerTaskScript)
	cmd.Dir = system
	cmd.Env = []string{
		"SystemRoot=" + root, "WINDIR=" + root, "USERPROFILE=" + profile, "LOCALAPPDATA=" + local,
		"TEMP=" + filepath.Join(local, "Temp"), "TMP=" + filepath.Join(local, "Temp"),
		"PATH=" + system, "PSModulePath=" + filepath.Join(shellDir, "Modules"),
		"HACO_TASK_HELPER=" + exe, "HACO_TASK_REGISTRATION=" + registration.String(), "HACO_TASK_MODE=" + string(mode),
	}
	if operation != (windows.GUID{}) {
		cmd.Env = append(cmd.Env, "HACO_TASK_OPERATION="+operation.String())
	}
	var output registrationOutput
	cmd.Stdout = &output
	if err := cmd.Run(); err != nil {
		stage := lastTaskStage(output.data)
		var exit *exec.ExitError
		if stage == "missing" && errors.As(err, &exit) && exit.ExitCode() == 11 {
			return errWorkerTaskMissing
		}
		return fmt.Errorf("Windows worker task %s: %w", stage, errors.Join(ctx.Err(), err))
	}
	return nil
}

func lastTaskStage(output []byte) string {
	fields := strings.Fields(string(output))
	if len(fields) > 0 {
		switch last := fields[len(fields)-1]; last {
		case "identity", "connect", "lookup", "missing", "registration", "permissions", "definition", "dispatch":
			return last
		}
	}
	return "startup"
}

func workerPipe(operation windows.GUID) string {
	return `\\.\pipe\Hacocoon.Reclamation.Ready.` + operation.String()
}

func listenWorkerReady(operation windows.GUID) (net.Listener, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	return winio.ListenPipe(workerPipe(operation), &winio.PipeConfig{
		SecurityDescriptor: "O:" + user.User.Sid.String() + "D:P(A;;GA;;;" + user.User.Sid.String() + ")",
		InputBufferSize:    16, OutputBufferSize: 16,
	})
}

func launchScheduledWorker(ctx context.Context, registration, operation windows.GUID, exe string,
	submit func(context.Context, windows.GUID, windows.GUID, string) error,
) (int, error) {
	listener, err := listenWorkerReady(operation)
	if err != nil {
		return 0, &workerLaunchError{stage: "readiness", err: err}
	}
	defer listener.Close()
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = listener.Close() })
	defer stop()
	if err := submit(ctx, registration, operation, exe); err != nil {
		return 0, &workerLaunchError{stage: "process_start", err: err}
	}
	pid, err := acceptWorkerReady(ctx, listener, exe)
	if err != nil {
		return 0, &workerLaunchError{stage: "readiness", err: err}
	}
	return pid, nil
}

func acceptWorkerReady(ctx context.Context, listener net.Listener, exe string) (int, error) {
	conn, err := listener.Accept()
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	pipe, ok := conn.(interface{ Fd() uintptr })
	if !ok {
		return 0, errors.New("cannot identify worker pipe")
	}
	var pid uint32
	if err := windows.GetNamedPipeClientProcessId(windows.Handle(pipe.Fd()), &pid); err != nil {
		return 0, err
	}
	if err := checkPipePeer(pid, exe); err != nil {
		return 0, err
	}
	if _, err := io.WriteString(conn, "GO\n"); err != nil {
		return 0, err
	}
	return int(pid), readWorkerReady(ctx, conn)
}

// The scheduler owns the worker for its lifetime. It runs under an interactive
// user token and all WSL operations still use the canonical enrolled target.
// An absent launcher refuses work even if a task is started by hand.
func ExecuteScheduledWorker(ctx context.Context, registrationID, operationID string) (err error) {
	r, operation, err := preparedIDs(registrationID, operationID)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	pin, err := pinInstalledWorker(r)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, pin.Close()) }()
	return runScheduledWorker(ctx, operation, pin.path, func(ready func() error) error {
		reg, err := readRegistration(r.String())
		if err != nil {
			return err
		}
		_, err = reg.continuePreparedReady(ctx, operation, ready)
		return err
	})
}

func runScheduledWorker(ctx context.Context, operation windows.GUID, exe string, run func(func() error) error) error {
	readyCtx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	conn, err := winio.DialPipeAccess(readyCtx, workerPipe(operation), windows.GENERIC_READ|windows.GENERIC_WRITE|windows.READ_CONTROL)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := checkWorkerLauncher(readyCtx, conn, exe); err != nil {
		return err
	}
	return run(func() error {
		if err := readyCtx.Err(); err != nil {
			return err
		}
		if _, err := io.WriteString(conn, "RDY\n"); err != nil {
			return err
		}
		return conn.Close()
	})
}

// A late task after a lost dispatch must not follow a replacement pipe owned by
// a different Windows user. A Windows-issued owner SID and a live exchange
// precede any registration/WSL observation. Neither grants disk authority.
func checkWorkerLauncher(ctx context.Context, conn net.Conn, exe string) error {
	pipe, ok := conn.(interface{ Fd() uintptr })
	if !ok {
		return errors.New("cannot identify launcher pipe")
	}
	sd, err := windows.GetSecurityInfo(windows.Handle(pipe.Fd()), windows.SE_KERNEL_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return err
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	if !owner.Equals(user.User.Sid) {
		return errors.New("worker launcher owner differs")
	}
	var pid uint32
	if err := windows.GetNamedPipeServerProcessId(windows.Handle(pipe.Fd()), &pid); err != nil {
		return err
	}
	if err := checkPipePeer(pid, exe); err != nil {
		return err
	}
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		return err
	}
	var frame [3]byte
	if _, err := io.ReadFull(conn, frame[:]); err != nil {
		return err
	}
	if string(frame[:]) != "GO\n" {
		return errors.New("invalid worker launcher")
	}
	return nil
}

// Production callers pin this path, including its ancestors, across the
// exchange. Open the kernel-reported peer and compare its actual image path.
func checkPipePeer(pid uint32, exe string) error {
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(process)
	buffer := make([]uint16, windows.MAX_LONG_PATH)
	n := uint32(len(buffer))
	if err := windows.QueryFullProcessImageName(process, 0, &buffer[0], &n); err != nil {
		return err
	}
	if !strings.EqualFold(windows.UTF16ToString(buffer[:n]), exe) {
		return errors.New("readiness peer is not the installed helper")
	}
	return nil
}
