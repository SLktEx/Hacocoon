//go:build windows && (amd64 || arm64)

package wslreclaim

import (
	"bytes"
	"context"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// Isolated registration observation. No action is ever invoked. Release the
// exact create-only fixture in finally. Output contains only numeric flags,
// well-known categories, a phase label and numeric HRESULT.
func TestWindowsTaskDescriptorProbe(t *testing.T) {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	const script = `
$ErrorActionPreference='Stop'
Set-StrictMode -Version Latest
$phase='connect'
trap { [Console]::WriteLine(('error phase={0} hresult={1}' -f $phase,$_.Exception.GetBaseException().HResult)); exit 1 }
$s=[Activator]::CreateInstance([Type]::GetTypeFromProgID('Schedule.Service',$true))
$s.Connect()
$f=$s.GetFolder('\')
$sid=[Security.Principal.WindowsIdentity]::GetCurrent().User.Value
$name='Hacocoon-Descriptor-Test-'+[guid]::NewGuid().ToString('N')
$exe=[IO.Path]::Combine([Environment]::SystemDirectory,'whoami.exe')
$created=$false
function Classify([string]$value) {
    if($value -eq $sid) {return 'current'}
    if($value -eq 'S-1-5-18') {return 'system'}
    if($value -eq 'S-1-5-32-544') {return 'admins'}
    if($value -eq 'S-1-5-32-545') {return 'users'}
    if(!$value) {return 'absent'}
    return 'other'
}
try {
    $phase='create'
    $d=$s.NewTask(0)
    $d.Principal.UserId=$sid
    $d.Principal.LogonType=3
    $d.Principal.RunLevel=0
    $d.Settings.ExecutionTimeLimit='PT15M'
    $d.Settings.MultipleInstances=2
    $d.Settings.DisallowStartIfOnBatteries=$false
    $d.Settings.StopIfGoingOnBatteries=$false
    $a=$d.Actions.Create(0);$a.Path=$exe;$a.Arguments='/?';$a.WorkingDirectory=[Environment]::SystemDirectory
    $t=$f.RegisterTaskDefinition($name,$d,2,$sid,$null,3,('O:'+$sid+'D:P(A;;FA;;;SY)(A;;FA;;;'+$sid+')'))
    $created=$true
    $phase='getsddl'
    $desc=$t.GetSecurityDescriptor(5)
    $phase='rawsecurity'
    $sec=[Security.AccessControl.RawSecurityDescriptor]::new($desc)
    $phase='owner'
    $owner=if($null -eq $sec.Owner){'absent'}else{Classify $sec.Owner.Value}
    [Console]::WriteLine(('owner={0} control={1} dacl_null={2} protected={3}' -f $owner,[int]$sec.ControlFlags,($null -eq $sec.DiscretionaryAcl),[bool]($sec.ControlFlags -band [Security.AccessControl.ControlFlags]::DiscretionaryAclProtected)))
    $phase='ace'
    foreach($ace in $sec.DiscretionaryAcl) {
        [Console]::WriteLine(('ace sid={0} type={1} flags={2} mask={3}' -f (Classify $ace.SecurityIdentifier.Value),[int]$ace.AceType,[int]$ace.AceFlags,$ace.AccessMask))
    }
    $phase='settings'
    $actual=$t.Definition
    [Console]::WriteLine(('settings logon={0} runlevel={1} triggers={2} actions={3} multiple={4} restart={5} length_exact={6} user_sid_exact={7}' -f $actual.Principal.LogonType,$actual.Principal.RunLevel,$actual.Triggers.Count,$actual.Actions.Count,$actual.Settings.MultipleInstances,$actual.Settings.RestartCount,($actual.Settings.ExecutionTimeLimit -ceq 'PT15M'),($actual.Principal.UserId -ieq $sid)))
} finally {
    if($created) {
        $current=$f.GetTask($name)
        $actual=$current.Definition.Actions.Item(1)
        if($actual.Path -ine $exe -or $actual.Arguments -cne '/?') { throw 'Fixture identity changed' }
        $f.DeleteTask($name,0)
        [Console]::WriteLine('fixture_deleted')
    }
}`
	cmd := exec.CommandContext(ctx, filepath.Join(system, "WindowsPowerShell", "v1.0", "powershell.exe"), "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", script)
	var output bytes.Buffer
	cmd.Stdout = &output
	err = cmd.Run()
	t.Logf("fixed task observations: %s", output.String())
	if err != nil {
		t.Fatal(err)
	}
}
