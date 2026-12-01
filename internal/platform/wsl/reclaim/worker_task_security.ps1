function Assert-ReclamationTaskSecurity([string]$Descriptor, [string]$OwnerSid) {
    $security = [Security.AccessControl.RawSecurityDescriptor]::new($Descriptor)
    if ($null -eq $security.Owner -or $security.Owner.Value -ne $OwnerSid -or $null -eq $security.DiscretionaryAcl) {
        throw 'Reclamation task owner or DACL differs.'
    }
    # Task Scheduler returns the effective explicit ACL without preserving P.
    # It may add a File Read ACE for the task principal under MS-TSCH.
    $userFull = $false
    $systemFull = $false
    foreach ($ace in $security.DiscretionaryAcl) {
        if ($ace.AceType -ne [Security.AccessControl.AceType]::AccessAllowed -or $ace.AceFlags -ne 0) {
            throw 'Reclamation task has an unexpected or inherited access rule.'
        }
        $sid = $ace.SecurityIdentifier.Value
        if ($sid -eq $OwnerSid -and $ace.AccessMask -eq 0x001F01FF) { $userFull = $true }
        elseif ($sid -eq 'S-1-5-18' -and $ace.AccessMask -eq 0x001F01FF) { $systemFull = $true }
        elseif ($sid -ne $OwnerSid -or $ace.AccessMask -ne 0x00120089) {
            throw 'Reclamation task has a foreign or changed access grant.'
        }
    }
    if (-not $userFull -or -not $systemFull) { throw 'Reclamation task is missing its required access grants.' }
}
