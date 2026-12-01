//go:build windows && (amd64 || arm64)

package wslreclaim

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc/mgr"
)

// Temporary read-only diagnostic for #778. No task is registered or started.
// Only fixed stage labels, HRESULTs, status codes and timing leave the probes.
func TestReadOnlyTaskServiceProbe(t *testing.T) {
	manager, err := mgr.Connect()
	if err == nil {
		defer manager.Disconnect()
		service, openErr := manager.OpenService("Schedule")
		if openErr == nil {
			defer service.Close()
			status, queryErr := service.Query()
			t.Logf("Schedule status=%d queried=%t", status.State, queryErr == nil)
		} else {
			t.Log("Schedule status unavailable")
		}
	}
	var session uint32
	if err := windows.ProcessIdToSessionId(uint32(os.Getpid()), &session); err == nil {
		t.Logf("session_zero=%t elevated=%t", session == 0, windows.GetCurrentProcessToken().IsElevated())
	}
	system, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	root, err := windows.GetWindowsDirectory()
	if err != nil {
		t.Fatal(err)
	}
	shellDir := filepath.Join(system, "WindowsPowerShell", "v1.0")
	profile, err := windows.KnownFolderPath(windows.FOLDERID_Profile, 0)
	if err != nil {
		t.Fatal(err)
	}
	local, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0)
	if err != nil {
		t.Fatal(err)
	}
	clean := []string{
		"SystemRoot=" + root, "WINDIR=" + root, "USERPROFILE=" + profile, "LOCALAPPDATA=" + local,
		"TEMP=" + filepath.Join(local, "Temp"), "TMP=" + filepath.Join(local, "Temp"),
		"PATH=" + system, "PSModulePath=" + filepath.Join(shellDir, "Modules"),
	}

	// Emit a marker on both sides of each distinct Windows API operation.
	const prefix = `$ErrorActionPreference='Stop';trap { [Console]::WriteLine(('hresult:{0}' -f $_.Exception.GetBaseException().HResult)); exit 1 };[Console]::WriteLine('script');`
	const create = `$s=New-Object -ComObject 'Schedule.Service';`
	const activate = `$type=[Type]::GetTypeFromProgID('Schedule.Service',$true);[Console]::WriteLine('type');$s=[Activator]::CreateInstance($type);`
	const suffix = `[Console]::WriteLine('activated');$s.Connect();[Console]::WriteLine('connected');$f=$s.GetFolder('\');[Console]::WriteLine('root');$null=$f.GetTask('Hacocoon-ReadOnlyProbe-'+[guid]::NewGuid().ToString('N'));`
	type probe struct {
		name, shell, script string
		env                 []string
	}
	for _, p := range []probe{
		{"normal-cmdlet", "-STA", create, nil}, {"clean-cmdlet", "-STA", create, clean},
		{"normal-activator", "-STA", activate, nil}, {"clean-activator", "-STA", activate, clean},
		{"normal-mta", "-MTA", activate, nil}, {"clean-mta", "-MTA", activate, clean},
		{"normal-schtasks", "", "", nil}, {"clean-schtasks", "", "", clean},
	} {
		t.Run(p.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), 42*time.Second)
			defer cancel()
			var cmd *exec.Cmd
			if p.script == "" {
				cmd = exec.CommandContext(ctx, filepath.Join(system, "schtasks.exe"), "/Query", "/FO", "CSV", "/NH")
			} else {
				cmd = exec.CommandContext(ctx, filepath.Join(shellDir, "powershell.exe"), p.shell, "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", prefix+p.script+suffix)
			}
			cmd.Env = p.env
			cmd.Dir = system
			var output bytes.Buffer
			if p.script != "" {
				cmd.Stdout = &output
			}
			begin := time.Now()
			err := cmd.Run()
			code := -1
			if cmd.ProcessState != nil {
				code = cmd.ProcessState.ExitCode()
			}
			var stages []string
			for _, s := range strings.Fields(output.String()) {
				switch s {
				case "script", "type", "activated", "connected", "root":
					stages = append(stages, s)
				default:
					var hr int32
					if n, _ := fmt.Sscanf(s, "hresult:%d", &hr); n == 1 {
						stages = append(stages, fmt.Sprintf("hresult:%d", hr))
					}
				}
			}
			t.Logf("success=%t exit=%d deadline=%t elapsed_ms=%d stages=%v", err == nil, code, ctx.Err() != nil, time.Since(begin).Milliseconds(), stages)
		})
	}
}
