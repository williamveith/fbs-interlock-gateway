# Exercise only the installer transaction and real verified copies. No Task
# Scheduler, production paths, platform ACLs or firewall settings are used.
Set-StrictMode -Version 2.0
$ErrorActionPreference = 'Stop'
$template = Get-Content -Raw -LiteralPath (Join-Path $PSScriptRoot '../../services/windows/install.ps1.in')
$shared = Get-Content -Raw -LiteralPath (Join-Path $PSScriptRoot '../../services/windows/maintenance.ps1.in')
. ([scriptblock]::Create($shared))
$backup = $template.IndexOf('function Backup-Installation')
$end = $template.IndexOf('function Install-ApplicationFiles')
$restore = $template.IndexOf('function Restore-PreviousInstallation')
$entry = $template.IndexOf('Assert-Administrator', $restore)
$transaction = $template.IndexOf('$expectedHash = Get-Sha256')
if ($backup -lt 0 -or $end -lt $backup -or $entry -lt $restore -or $transaction -lt $entry) {
    throw 'Could not locate installer functions'
}
$install = [scriptblock]::Create($template.Substring($backup, $end - $backup) +
    $template.Substring($restore, $entry - $restore) + $template.Substring($transaction))

function Start-Sleep {}
function Invoke-WebRequest { return @{ StatusCode = 200; Content = $reply } }
$AdminStatusUrl = 'http://127.0.0.1:18090/api/ready'
$expectedVersion = 'v2'
foreach ($reply in '{}', '{"ready":false,"version":"v2"}', '{"ready":true,"version":"v1"}') {
    if (Wait-ForAdminApi -ExpectedVersion $expectedVersion -Attempts 1) { throw 'Accepted wrong readiness' }
}
$reply = '{"ready":true,"version":"v2"}'
if (-not (Wait-ForAdminApi -ExpectedVersion $expectedVersion -Attempts 1)) { throw 'Rejected correct version' }

function Set-RestrictedDirectoryAcl {}
function Get-Acl { return 'fixture' }
function Set-Acl {}
function Stop-GatewayProcesses {
    $state.running = $false
    if ($case -eq 'stop') { throw 'stop failure' }
}
function Remove-TaskIfPresent {}
function Register-ScheduledTask {}
function Start-ScheduledTask { $state.running = $true }
function Test-TaskRunning { return $state.running }
function Get-FileHash {
    param($LiteralPath, $Algorithm)
    if ($case -eq 'backup' -and $LiteralPath -eq $ExecutableDestination) { throw 'backup failure' }
    if ($case -eq 'corrupt' -and $LiteralPath -eq (Join-Path $backupDirectory 'gateway.sqlite3-journal')) {
        Set-Content $LiteralPath 'damaged'
    }
    Microsoft.PowerShell.Utility\Get-FileHash -LiteralPath $LiteralPath -Algorithm $Algorithm
}
function Install-ApplicationFiles {
    $state.replaced = $true
    Copy-VerifiedFile $ExecutableSource $ExecutableDestination $expectedHash
    Set-Content $DatabasePath 'changed'
    Set-Content "$DatabasePath-wal" 'changed'
    Remove-Item "$DatabasePath-journal"
    if ($case -eq 'replace') { throw 'replacement failure' }
}
function Set-InstalledPermissions {}
function Install-FirewallRule {}
function Install-GatewayTask {
    if ($case -eq 'register') { throw 'registration failure' }
}
function Install-UpdateTask {}
function Wait-ForAdminApi {
    param([switch]$Recovery, [string]$ExpectedVersion)
    if ($Recovery) { return ($case -ne 'recovery') }
    return $false
}

$TaskName = $mainTaskXml = 'main'
$UpdateTaskName = $updaterTaskXml = 'timer'
foreach ($case in 'stop','backup','corrupt','replace','register','startup','inactive','recovery') {
    $root = Join-Path ([IO.Path]::GetTempPath()) ([guid]::NewGuid().ToString())
    New-Item -ItemType Directory -Path $root | Out-Null
    try {
        $backupDirectory = Join-Path $root 'backup'
        $ExecutableSource = Join-Path $root 'candidate'
        $ExecutableDestination = Join-Path $root 'gateway'
        $DatabasePath = Join-Path $root 'data'
        $StartScriptDestination = Join-Path $root 'start'
        $UpdateScriptDestination = Join-Path $root 'update'
        $UpdateBatchDestination = Join-Path $root 'batch'
        $ConfigPath = Join-Path $root 'config'
        $ServerCaDestination = Join-Path $root 'ca'
        $ClientCertificateDestination = Join-Path $root 'cert'
        $ClientKeyDestination = Join-Path $root 'key'
        Set-Content $ExecutableDestination 'old'
        Set-Content $ExecutableSource 'new'
        Set-Content $DatabasePath 'data'
        Set-Content "$DatabasePath-journal" 'journal'
        $mainTaskWasRunning = $case -ne 'inactive'
        $state = @{ running = $mainTaskWasRunning; replaced = $false }
        $failed = $false
        try { & $install } catch { $failed = $true }
        if (-not $failed -or $state.running -ne $mainTaskWasRunning -or
            $state.replaced -ne ($case -notin 'stop','backup','corrupt') -or
            (Get-Content $ExecutableDestination) -ne 'old' -or (Get-Content $DatabasePath) -ne 'data' -or
            (Get-Content "$DatabasePath-journal") -ne 'journal' -or (Test-Path "$DatabasePath-wal") -or
            (Test-Path $backupDirectory) -ne ($case -eq 'recovery')) {
            throw "Unexpected recovery result for $case"
        }
        if ($case -eq 'recovery' -and (Get-Content (Join-Path $backupDirectory 'app.exe')) -ne 'old') {
            throw 'Lost recovery executable'
        }
        Write-Host "PASS Windows install $case"
    }
    finally {
        Remove-Item -LiteralPath $root -Force -Recurse
    }
}
