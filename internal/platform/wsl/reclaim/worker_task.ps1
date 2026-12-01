$ErrorActionPreference = 'Stop'
[Console]::WriteLine('identity')
Set-StrictMode -Version Latest
$reg = [guid]::ParseExact($env:HACO_TASK_REGISTRATION, 'B')
$sid = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value
$name = 'Hacocoon-Reclamation-' + $sid + '-' + $reg.ToString('N')
$arguments = '_scheduled-continue ' + $reg.ToString('B') + ' $(Arg0)'
$system = [Environment]::SystemDirectory
[Console]::WriteLine('connect')
# CLR activation uses the registered local COM class directly. Loading the
# PowerShell utility module for New-Object can exceed the dispatch deadline.
$service = [Activator]::CreateInstance([Type]::GetTypeFromProgID('Schedule.Service', $true))
$service.Connect()
$folder = $service.GetFolder('\')
[Console]::WriteLine('lookup')
$task = $null
try {
    $task = $folder.GetTask($name)
} catch {
    if ($_.Exception.GetBaseException().HResult -ne -2147024894) { throw }
}
$mode = $env:HACO_TASK_MODE
if ($mode -cnotin @('enroll', 'verify', 'dispatch')) { throw 'Unknown worker task operation.' }
if ($null -eq $task) {
    if ($mode -cne 'enroll') { [Console]::WriteLine('missing'); exit 11 }
    [Console]::WriteLine('registration')
    $definition = $service.NewTask(0)
    $definition.Principal.UserId = $sid
    $definition.Principal.LogonType = 3 # Interactive token, no password
    $definition.Principal.RunLevel = 0 # Least privilege
    $definition.Settings.AllowDemandStart = $true
    $definition.Settings.DisallowStartIfOnBatteries = $false
    $definition.Settings.StopIfGoingOnBatteries = $false
    $definition.Settings.ExecutionTimeLimit = 'PT15M'
    $definition.Settings.MultipleInstances = 2 # Ignore new, never queue or restart
    $action = $definition.Actions.Create(0)
    $action.Path = $env:HACO_TASK_HELPER
    $action.Arguments = $arguments
    $action.WorkingDirectory = $system
    $acl = 'O:' + $sid + 'D:P(A;;FA;;;SY)(A;;FA;;;' + $sid + ')'
    $task = $folder.RegisterTaskDefinition($name, $definition, 2, $sid, $null, 3, $acl) # Create only
}
[Console]::WriteLine('permissions')
Assert-ReclamationTaskSecurity ($task.GetSecurityDescriptor(5)) $sid
[Console]::WriteLine('definition')
$definition = $task.Definition
$principal = $definition.Principal
$userId = $principal.UserId
if ($userId -ine $sid) {
    $userId = ([Security.Principal.NTAccount]$userId).Translate([Security.Principal.SecurityIdentifier]).Value
}
if ($userId -ine $sid -or $principal.LogonType -ne 3 -or $principal.RunLevel -ne 0 -or
    $definition.Triggers.Count -ne 0 -or $definition.Actions.Count -ne 1 -or
    -not $definition.Settings.AllowDemandStart -or -not $definition.Settings.Enabled -or
    $definition.Settings.MultipleInstances -ne 2 -or $definition.Settings.RestartCount -ne 0 -or
    $definition.Settings.ExecutionTimeLimit -cne 'PT15M') { throw 'Reclamation task ownership or settings differ.' }
$action = $definition.Actions.Item(1)
if ($action.Type -ne 0 -or $action.Path -ine $env:HACO_TASK_HELPER -or
    $action.Arguments -cne $arguments -or $action.WorkingDirectory -ine $system) { throw 'Reclamation task action differs.' }
if ($mode -ceq 'dispatch') {
    [Console]::WriteLine('dispatch')
    $operation = [guid]::ParseExact($env:HACO_TASK_OPERATION, 'B')
    if ($operation -eq [guid]::Empty) { throw 'Missing prepared operation.' }
    $null = $task.Run($operation.ToString('B'))
}
