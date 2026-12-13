# Fixture-only observations. Never emit browser output, paths, URLs or arguments.
function Get-PreviewStreamEvidence($Task, [switch]$CheckMarker) {
    $evidence = [ordered]@{ state='missing'; utf8_bytes=$null; marker_present=$null }
    if ($null -eq $Task) { return $evidence }
    try {
        if ($Task -isnot [Threading.Tasks.Task[string]]) {
            $evidence.state = 'unavailable'
        } elseif ($Task.IsFaulted -or $Task.IsCanceled) {
            $evidence.state = 'faulted'
        } elseif (-not $Task.IsCompleted) {
            # No wait or Result access: incomplete capture may contain any amount
            # of data. It is neither an empty stream nor an absent marker.
            $evidence.state = 'partial'
        } else {
            $text = $Task.GetAwaiter().GetResult()
            $evidence.state = 'completed'
            $evidence.utf8_bytes = [long][Text.Encoding]::UTF8.GetByteCount($text)
            if ($CheckMarker) { $evidence.marker_present = $text.Contains('windows-workspace-ok') }
        }
    } catch {
        $evidence.state = 'faulted'
        $evidence.utf8_bytes = $null
        $evidence.marker_present = $null
    }
    return $evidence
}

function Get-PreviewNumericVersion($Info) {
    try {
        $parts = @($Info.FileMajorPart, $Info.FileMinorPart, $Info.FileBuildPart, $Info.FilePrivatePart)
        if (@($parts | Where-Object { $_ -isnot [int] -or $_ -lt 0 -or $_ -gt 65535 }).Count) { return $null }
        return ,$parts
    } catch { return $null }
}

function Write-PreviewBrowserEvidence([string]$BrowserPath, $Process, [bool]$Started, [bool]$TimedOut, $StdoutTask, $StderrTask, $Clock) {
    try {
        $version = $null
        try { $version = Get-PreviewNumericVersion ([Diagnostics.FileVersionInfo]::GetVersionInfo($BrowserPath)) } catch { }
        $exited = $null; $exitCode = $null; $duration = $null
        if ($Started -and $Process -is [Diagnostics.Process]) {
            try { $exited = $Process.HasExited } catch { }
            if ($exited -eq $true) { try { $exitCode = $Process.ExitCode } catch { } }
        }
        if ($Clock -is [Diagnostics.Stopwatch]) { $duration = $Clock.ElapsedMilliseconds }
        $record = [ordered]@{
            component = 'ci'; operation = 'windows_preview_browser'; phase = 'before_cleanup'
            browser_version = $version; started = $Started; timed_out = $TimedOut
            exited = $exited; exit_code = $exitCode; duration_ms = $duration
            stdout = Get-PreviewStreamEvidence $StdoutTask -CheckMarker
            stderr = Get-PreviewStreamEvidence $StderrTask
        }
        [Console]::Out.WriteLine(($record | ConvertTo-Json -Depth 3 -Compress))
        [Console]::Out.Flush()
    } catch {
        # Observation/serialization/sink failures never replace the acceptance
        # exception or prevent the existing exact-process/profile cleanup.
        return
    }
}
