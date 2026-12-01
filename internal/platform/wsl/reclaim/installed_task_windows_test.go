//go:build windows && (amd64 || arm64)

package wslreclaim

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// Exercise the fixed installed-image check and registry refusal in a real
// process. A fresh UUID identifies both the isolated image directory and the
// nonexistent registration. The test doesn't create an Lxss key or run WSL.
func TestInstalledWorkerRejectsUnknownRegistration(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	const childID = "HACO_TEST_UNKNOWN_REGISTRATION"
	if id := os.Getenv(childID); id != "" {
		reg, err := windows.GUIDFromString(id)
		if err != nil {
			t.Fatal(err)
		}
		verifyUnknownWorkerRegistration(t, ctx, reg)
		return
	}
	reg := fixtureGUID(t)
	requireAbsentRegistration(t, reg)
	exe := copyInstalledFixture(t, reg)
	cmd := exec.CommandContext(ctx, exe, workerTestArgs("TestInstalledWorkerRejectsUnknownRegistration")...)
	cmd.Env = append(os.Environ(), childID+"="+reg.String())
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("installed fixture: %v %s", err, out)
	}
}

func requireAbsentRegistration(t *testing.T, reg windows.GUID) {
	t.Helper()
	if _, err := readRegistration(reg.String()); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("fixture registration isn't confirmed absent", err)
	}
}

func verifyUnknownWorkerRegistration(t *testing.T, ctx context.Context, reg windows.GUID) {
	t.Helper()
	requireAbsentRegistration(t, reg)
	if err := installedWorkerTask(ctx, reg, taskVerify); !errors.Is(err, errWorkerTaskMissing) {
		t.Fatal("installed helper did not reach exact task lookup", err)
	}
	op := fixtureGUID(t)
	done := make(chan error, 1)
	pid, launchErr := launchScheduledWorker(ctx, reg, op, fixtureExecutable(t), func(context.Context, windows.GUID, windows.GUID, string) error {
		go func() { done <- ExecuteScheduledWorker(ctx, reg.String(), op.String()) }()
		return nil
	})
	if err := fixtureWorkerResult(ctx, done); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("installed worker did not refuse the missing registration", err, launchErr)
	}
	if stage, _ := WorkerLaunchFailure(launchErr); pid != 0 || stage != "readiness" {
		t.Fatal("published readiness for an unknown registration", pid, launchErr)
	}
	// The normal launcher must report this installation's missing scheduler
	// owner when its caller cannot use a breakaway process.
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(job)
	if err := windows.AssignProcessToJobObject(job, windows.CurrentProcess()); err != nil {
		t.Fatal(err)
	}
	pid, err = LaunchPreparedWorker(ctx, reg.String(), op.String())
	stage, _ := WorkerLaunchFailure(err)
	if pid != 0 || stage != "process_start" || !errors.Is(err, errWorkerTaskMissing) {
		t.Fatal("restricted launch did not report its missing task", pid, err)
	}
}

func copyInstalledFixture(t *testing.T, reg windows.GUID) string {
	t.Helper()
	local, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0)
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(local)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	id := strings.NewReplacer("{", "", "}", "", "-", "").Replace(reg.String())
	dir := ""
	for _, name := range []string{"Hacocoon", "reclamation", id} {
		dir = filepath.Join(dir, name)
		newFixtureDirectory(t, root, dir, name == id)
	}
	image := filepath.Join(dir, "haco-wsl.exe")
	// The leaf directory was just created exclusively. Copy the test binary so
	// the worker and its pipe peer can independently establish their image path.
	data, err := os.ReadFile(fixtureExecutable(t))
	if err != nil {
		t.Fatal(err)
	}
	file, err := root.OpenFile(image, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := root.Remove(image); err != nil {
			t.Error(err)
		}
	})
	_, writeErr := file.Write(data)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(local, image)
}

func newFixtureDirectory(t *testing.T, root *os.Root, dir string, requireNew bool) {
	t.Helper()
	err := root.Mkdir(dir, 0700)
	if err == nil {
		t.Cleanup(func() {
			if err := root.Remove(dir); err != nil && (requireNew || !errors.Is(err, windows.ERROR_DIR_NOT_EMPTY)) {
				t.Error(err)
			}
		})
	} else if requireNew || !errors.Is(err, os.ErrExist) {
		t.Fatal(err)
	}
	info, err := root.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
		t.Fatal("invalid fixture directory", err)
	}
}
