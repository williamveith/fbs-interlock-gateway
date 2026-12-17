# Run in an isolated PowerShell process. Only the update script's service,
# platform ACL, release-download and health dependencies are simulated.
Set-StrictMode -Version 2.0
$ErrorActionPreference = 'Stop'
$template = Get-Content -Raw -LiteralPath (Join-Path $PSScriptRoot '../../services/windows/update.ps1.in')
$shared = Get-Content -Raw -LiteralPath (Join-Path $PSScriptRoot '../../services/windows/maintenance.ps1.in')
. ([scriptblock]::Create($shared))
$helpers = $template.IndexOf("function Assert-GatewayReady")
$entry = $template.IndexOf("Assert-Administrator", $helpers)
$transaction = $template.IndexOf('$recoveryArmed = $false')
if ($helpers -lt 0 -or $entry -lt $helpers -or $transaction -lt $entry) {
    throw 'Could not locate updater functions'
}
$code = $template.Substring($helpers, $entry - $helpers)
$code += $template.Substring($transaction)
$update = [scriptblock]::Create($code)

function Get-FileHash {
    param($LiteralPath, $Algorithm)
    if ($case -eq 'hash' -and $LiteralPath -eq $CurrentBinary -and (IsCandidate)) {
        throw 'cannot hash installed candidate'
    }
    Microsoft.PowerShell.Utility\Get-FileHash -LiteralPath $LiteralPath -Algorithm $Algorithm
}
function Invoke-Download {
    param($Uri, $OutFile)
    if ($Uri -eq 'binary') { Copy-Item $candidate $OutFile }
}
function Get-AuthenticatedReleaseSha {
    if ($case -eq 'logs') { return Get-Sha256 $CurrentBinary }
    return Get-Sha256 $candidate
}
function Get-GatewayVersion { return 'v1.0.0' }
function Assert-Amd64Binary {}
function Assert-NotDowngrade {}
function Test-LogNeedsRotation { return ($case -eq 'logs') }
function Rotate-Log { throw 'rotation failure' }
function Get-Acl { return 'test ACL' }
function Set-Acl {
    param($LiteralPath, $AclObject)
    if ($case -eq 'acl' -and $LiteralPath -eq $CurrentBinary -and (IsCandidate)) { throw 'ACL error' }
}
function IsCandidate { return ((Get-Content $CurrentBinary) -eq 'new') }
function Get-GatewayProcess {}
function Test-GatewayRunning { return $service.Running }
function Stop-Gateway {
    $service.Running = $false
    $service.Stops++
    if ($case -eq 'stop') { throw 'stop failure' }
}
function Start-Gateway {
    $service.Running = $true
    $service.Starts++
    if (IsCandidate) {
        Set-Content $DatabasePath 'migrated'
        Set-Content "$DatabasePath-journal" 'changed'
        Set-Content "$DatabasePath-wal" 'new'
        if ($case -eq 'start') { throw 'start failure' }
    }
}
function Wait-ForAdminApi {
    param([string]$ExpectedVersion, [switch]$Recovery)
    if ((IsCandidate) -and ($Recovery -or $ExpectedVersion -cne 'v1.0.0')) { return $false }
    return ($case -ne 'recovery' -and ($case -ne 'health' -or !(IsCandidate)))
}
function Test-DatabaseReady { return ($case -ne 'database' -or !(IsCandidate)) }

$previousTemp = $env:TEMP
$AppName = 'fixture'
$AssetName = 'candidate.exe'
$ChecksumUrl = 'digest'
$SignatureUrl = 'signature'
$BinaryUrl = 'binary'
foreach ($case in 'success','inactive','stop','backup','logs','acl','hash','start','health','database','recovery') {
    $service = @{ Running = $case -ne 'inactive'; Starts = 0; Stops = 0 }
    $root = Join-Path ([IO.Path]::GetTempPath()) ([guid]::NewGuid().ToString())
    $env:TEMP = $InstallDirectory = $LogDirectory = $root
    $LockDirectory = Join-Path $root 'lock'
    $CurrentBinary = Join-Path $root 'gateway.exe'
    $candidate = Join-Path $root 'new.exe'
    $DatabasePath = Join-Path $root 'gateway.sqlite3'
    New-Item -Type Directory $LockDirectory | Out-Null
    try {
        Set-Content $CurrentBinary 'old'
        Set-Content $candidate 'new'
        Set-Content $DatabasePath 'original'
        Set-Content "$DatabasePath-journal" 'journal'
        if ($case -eq 'backup') { New-Item -Type Directory "$DatabasePath-wal" | Out-Null }
        $failed = $false
        try { & $update 6>$null 3>$null }
        catch { $failed = $true; $failure = $_ }
        $success = $case -in 'success','inactive'
        if ($failed -and $success) { throw $failure }
        if ($failed -eq $success -or $success -ne (IsCandidate)) { throw "Unexpected result for $case" }
        if ($case -eq 'inactive') {
            if ($service.Starts -or $service.Stops -or $service.Running) { throw 'Inactive state changed' }
        }
        elseif (!$service.Running -or !$service.Starts) { throw "Gateway left stopped: $case" }
        if ($case -ne 'success' -and ((Get-Content $DatabasePath) -ne 'original' -or
            (Get-Content "$DatabasePath-journal") -ne 'journal' -or
            (Test-Path "$DatabasePath-wal" -PathType Leaf))) { throw "SQLite state lost: $case" }
        if (Test-Path $LockDirectory) { throw "Stale lock: $case" }
        $retained = @(Get-ChildItem -Force $root -Filter '.update-*').Count
        if (($retained -gt 0) -ne ($case -eq 'recovery')) { throw "Unexpected recovery files: $case" }
        Write-Host "PASS Windows $case"
    }
    finally {
        $env:TEMP = $previousTemp
        Remove-Item -LiteralPath $root -Recurse -Force
    }
}
