$ErrorActionPreference = 'Stop'
Set-StrictMode -Version Latest
. (Join-Path $PSScriptRoot 'windows_preview_diagnostic.ps1')

$pending = [Threading.Tasks.TaskCompletionSource[string]]::new()
$failed = [Threading.Tasks.TaskCompletionSource[string]]::new()
$failed.SetException([Exception]::new('PRIVATE-FAILURE'))
$canceled = [Threading.Tasks.TaskCompletionSource[string]]::new()
$canceled.SetCanceled()
$complete = [Threading.Tasks.Task]::FromResult([string]'PRIVATE windows-workspace-ok 日本語')
$empty = [Threading.Tasks.Task]::FromResult([string]'')
foreach ($case in @(
    @{Task=$null; State='missing'}, @{Task=$pending.Task; State='partial'},
    @{Task=$failed.Task; State='faulted'}, @{Task=$canceled.Task; State='faulted'},
    @{Task='PRIVATE'; State='unavailable'}
)) {
    $observed = Get-PreviewStreamEvidence $case.Task -CheckMarker
    if ($observed.state -cne $case.State -or $null -ne $observed.utf8_bytes -or $null -ne $observed.marker_present) {
        throw 'Unavailable or incomplete capture was reported as completed data'
    }
}
$observed = Get-PreviewStreamEvidence $empty -CheckMarker
if ($observed.state -cne 'completed' -or $observed.utf8_bytes -ne 0 -or $observed.marker_present -ne $false) { throw 'Empty completed capture was not distinguished' }
$observed = Get-PreviewStreamEvidence $complete -CheckMarker
if ($observed.state -cne 'completed' -or $observed.utf8_bytes -ne 38 -or $observed.marker_present -ne $true) { throw 'Completed UTF-8 size or marker observation changed' }
$observed = Get-PreviewStreamEvidence $complete
if ($null -ne $observed.marker_present) { throw 'Stderr marker was treated as stdout evidence' }

foreach ($parts in @(@(158,0,4370,61), @(0,0,0,0))) {
    $info = [pscustomobject]@{FileMajorPart=$parts[0];FileMinorPart=$parts[1];FileBuildPart=$parts[2];FilePrivatePart=$parts[3];FileVersion='PRIVATE'}
    if (((Get-PreviewNumericVersion $info) -join '.') -cne ($parts -join '.')) { throw 'Numeric version components changed' }
}
foreach ($value in @('PRIVATE', -1, 65536, $null, [long]1)) {
    $info = [pscustomobject]@{FileMajorPart=$value;FileMinorPart=0;FileBuildPart=0;FilePrivatePart=0}
    if ($null -ne (Get-PreviewNumericVersion $info)) { throw 'Invalid version metadata entered the receipt' }
}
if ($null -ne (Get-PreviewNumericVersion $null)) { throw 'Missing version became observed' }

Add-Type -TypeDefinition @'
using System;
using System.IO;
public sealed class BrokenPreviewDiagnosticWriter : StringWriter {
    public bool FailOnFlush;
    public override void WriteLine(string value) {
        if (!FailOnFlush) throw new IOException("PRIVATE-SINK");
        base.WriteLine(value);
    }
    public override void Flush() { throw new IOException("PRIVATE-FLUSH"); }
}
'@

$process = [Diagnostics.Process]::new()
$clock = [Diagnostics.Stopwatch]::StartNew()
$savedOutput = [Console]::Out
$output = [IO.StringWriter]::new()
try {
    [Console]::SetOut($output)
    Write-PreviewBrowserEvidence 'PRIVATE-NONEXISTENT-PATH' $process $false $true $pending.Task $failed.Task $clock
    Write-PreviewBrowserEvidence 'PRIVATE-NONEXISTENT-PATH' $process $false $false $complete $empty $clock
} finally { [Console]::SetOut($savedOutput); $process.Dispose() }
$serialized = $output.ToString()
if ($serialized -match 'PRIVATE|日本語|windows-workspace-ok') { throw 'Browser evidence disclosed raw data' }
$records = @($serialized.Trim() -split '\r?\n' | ForEach-Object { $_ | ConvertFrom-Json })
if ($records.Count -ne 2 -or $records[0].operation -cne 'windows_preview_browser' -or
    $records[0].phase -cne 'before_cleanup' -or -not $records[0].timed_out -or
    $records[0].stdout.state -cne 'partial' -or $records[0].stderr.state -cne 'faulted' -or
    $null -ne $records[0].exited -or $null -ne $records[0].exit_code -or $null -ne $records[0].browser_version -or
    $records[1].stdout.marker_present -ne $true -or $records[1].stderr.utf8_bytes -ne 0) { throw 'Browser receipt lost fixed observations' }

# Observe a real local child, without running Edge, WSL or the installed journey.
$process = [Diagnostics.Process]::new()
$process.StartInfo.FileName = [Diagnostics.Process]::GetCurrentProcess().MainModule.FileName
$process.StartInfo.UseShellExecute = $false
$process.StartInfo.RedirectStandardOutput = $true
$process.StartInfo.RedirectStandardError = $true
foreach ($argument in @('-NoProfile','-NonInteractive','-Command','[Console]::Out.Write("PRIVATE windows-workspace-ok"); [Console]::Error.Write("PRIVATE"); exit 17')) {
    [void]$process.StartInfo.ArgumentList.Add($argument)
}
$childOutput = [IO.StringWriter]::new()
$childStarted = $false
try {
    if (-not $process.Start()) { throw 'Local child did not start' }
    $childStarted = $true
    $outTask = $process.StandardOutput.ReadToEndAsync()
    $errTask = $process.StandardError.ReadToEndAsync()
    if (-not $process.WaitForExit(10000)) { throw 'Local child did not exit' }
    [void]$outTask.GetAwaiter().GetResult(); [void]$errTask.GetAwaiter().GetResult()
    [Console]::SetOut($childOutput)
    Write-PreviewBrowserEvidence $process.StartInfo.FileName $process $true $false $outTask $errTask $clock
} finally {
    [Console]::SetOut($savedOutput)
    if ($childStarted -and -not $process.HasExited) { $process.Kill($true); [void]$process.WaitForExit(10000) }
    $process.Dispose()
}
$record = $childOutput.ToString() | ConvertFrom-Json
if (-not $record.started -or -not $record.exited -or $record.exit_code -ne 17 -or $record.timed_out -or
    $record.stdout.state -cne 'completed' -or $record.stdout.utf8_bytes -ne 28 -or
    $record.stdout.marker_present -ne $true -or $record.stderr.utf8_bytes -ne 7 -or
    $childOutput.ToString().Contains('PRIVATE')) { throw 'Actual child exit or private stream metadata differs' }

# Execute the actual preview finally with a fake owned process and real owned
# profile. A broken diagnostic sink must not mask the primary or skip cleanup.
$tokens = $null; $errors = $null
$ast = [Management.Automation.Language.Parser]::ParseFile((Join-Path $PSScriptRoot 'test_windows_environment_ssh.ps1'), [ref]$tokens, [ref]$errors)
if ($errors.Count) { throw 'Preview fixture has syntax errors' }
$previewTry = @($ast.FindAll({param($node)
    $node -is [Management.Automation.Language.TryStatementAst] -and
    $null -ne $node.Finally -and $node.Finally.Extent.Text.Contains('Write-PreviewBrowserEvidence') -and
    $node.Body.Extent.Text.Contains('$browserProcess.Start()')
}, $true))
if ($previewTry.Count -ne 1) { throw 'Preview diagnostic cleanup boundary missing or ambiguous' }
$driver = [scriptblock]::Create('try { throw "PRIMARY-UNCHANGED" } finally ' + $previewTry[0].Finally.Extent.Text)
foreach ($failOnFlush in @($false, $true)) {
    $Work = Join-Path ([IO.Path]::GetTempPath()) ('preview-diagnostic-' + [guid]::NewGuid().ToString('N'))
    $browserProfile = Join-Path $Work 'preview-edge'
    [void][IO.Directory]::CreateDirectory($browserProfile)
    $sibling = Join-Path $Work 'must-remain'
    [IO.File]::WriteAllText($sibling, 'owned sibling')
    $browserProcess = [pscustomobject]@{HasExited=$false; Calls=[Collections.Generic.List[string]]::new()}
    $browserProcess | Add-Member ScriptMethod Kill {param($tree)
        if (-not $tree) { throw 'Expected owned process-tree cleanup' }
        $this.Calls.Add('kill'); $this.HasExited=$true
    }
    $browserProcess | Add-Member ScriptMethod WaitForExit { $this.Calls.Add('wait') }
    $browserProcess | Add-Member ScriptMethod Dispose { $this.Calls.Add('dispose') }
    $edge = 'PRIVATE'; $browserStarted = $true; $browserTimedOut = $true
    $browserOutput = $pending.Task; $browserError = $failed.Task; $browserClock = $clock
    $broken = [BrokenPreviewDiagnosticWriter]::new(); $broken.FailOnFlush = $failOnFlush
    $failure = $null
    try {
        [Console]::SetOut($broken)
        try { . $driver } catch { $failure = $_.Exception.Message }
    } finally {
        [Console]::SetOut($savedOutput)
        $profileGone = -not (Test-Path -LiteralPath $browserProfile)
        $siblingRetained = Test-Path -LiteralPath $sibling
        Remove-Item -LiteralPath $Work -Recurse -Force
    }
    if ($failure -cne 'PRIMARY-UNCHANGED' -or ($browserProcess.Calls -join ',') -cne 'kill,wait,dispose' -or
        -not $profileGone -or -not $siblingRetained) { throw 'Diagnostic failure masked primary or exact cleanup' }
}
Write-Host 'Preview capture states / numeric version / private receipts / actual child / primary and owned cleanup: PASS'
