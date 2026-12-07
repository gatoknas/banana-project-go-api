#Requires -Version 7.0
<#
.SYNOPSIS
    One-command Podman launcher for the Banana Project FossFLOW Isometric Studio.

.DESCRIPTION
    Ensures the Podman machine is running, starts `fossflow-banana` on
    http://localhost:8090 (avoiding Web :8081, Go API :8082, Grafana :3000,
    Loki :3100, and pgAdmin :5050), mounts `./diagrams` to `/data/diagrams`,
    and validates server-side storage readiness.

.EXAMPLE
    .\fossflow-studio.ps1           # Start studio on http://localhost:8090
    .\fossflow-studio.ps1 -Open     # Start studio and open default browser
    .\fossflow-studio.ps1 -Status   # Show container & server-storage status
    .\fossflow-studio.ps1 -Restart  # Recreate container cleanly
    .\fossflow-studio.ps1 -Stop     # Stop and remove container
#>
[CmdletBinding()]
param(
    [switch]$Open,
    [switch]$Stop,
    [switch]$Status,
    [switch]$Restart,
    [int]$Port = 8090
)

$ErrorActionPreference = 'Stop'

$StudioDir     = $PSScriptRoot
$DiagramsDir   = Join-Path $StudioDir 'diagrams'
$ContainerName = 'fossflow-banana'
$ImageName     = 'docker.io/stnsmith/fossflow:latest'
$StudioUrl     = "http://localhost:$Port"

function Write-Step($Message) { Write-Host "==> $Message" -ForegroundColor Cyan }
function Write-Ok($Message)   { Write-Host "  ok  $Message" -ForegroundColor Green }
function Write-Warn($Message) { Write-Host "  !!  $Message" -ForegroundColor Yellow }

function Test-MachineRunning {
    $states = & podman machine list --format '{{.Running}}' 2>$null
    return (($states | Where-Object { $_ -eq 'true' }).Count -gt 0)
}

function Ensure-Machine {
    if (Test-MachineRunning) {
        Write-Ok 'Podman machine already running'
        return
    }
    Write-Step 'Starting Podman machine...'
    & podman machine start
    for ($i = 0; $i -lt 30; $i++) {
        & podman info *> $null
        if ($LASTEXITCODE -eq 0) {
            Write-Ok 'Podman machine ready'
            return
        }
        Start-Sleep -Seconds 2
    }
    throw 'Podman machine did not become ready within 60s'
}

function Test-ContainerExists {
    param([string]$Name)
    & podman container exists $Name *> $null
    return ($LASTEXITCODE -eq 0)
}

function Test-ContainerRunning {
    param([string]$Name)
    if (-not (Test-ContainerExists $Name)) { return $false }
    $running = & podman inspect -f '{{.State.Running}}' $Name 2>$null
    return ($running -eq 'true')
}

Ensure-Machine

if ($Stop) {
    Write-Step "Stopping $ContainerName"
    if (Test-ContainerExists $ContainerName) {
        & podman rm -f $ContainerName *> $null
        Write-Ok "Removed $ContainerName"
    } else {
        Write-Warn "$ContainerName is not running"
    }
    return
}

if ($Status) {
    Write-Step 'FossFLOW Studio status'
    if (Test-ContainerRunning $ContainerName) {
        Write-Ok "$ContainerName is running at $StudioUrl"
        try {
            $st = Invoke-RestMethod -Uri "$StudioUrl/api/storage/status" -TimeoutSec 5
            $list = Invoke-RestMethod -Uri "$StudioUrl/api/diagrams" -TimeoutSec 5
            Write-Ok "Server storage enabled: $($st.enabled) ($($list.Count) diagram(s) mounted)"
            foreach ($d in $list) {
                Write-Host "      - [$($d.id)] $($d.name)" -ForegroundColor Gray
            }
        } catch {
            Write-Warn "Container running, waiting on HTTP endpoint: $($_.Exception.Message)"
        }
    } else {
        Write-Warn "$ContainerName is stopped"
    }
    return
}

if (-not (Test-Path -LiteralPath $DiagramsDir)) {
    New-Item -ItemType Directory -Path $DiagramsDir -Force | Out-Null
}

if ($Restart -and (Test-ContainerExists $ContainerName)) {
    Write-Step "Removing existing $ContainerName container"
    & podman rm -f $ContainerName *> $null
}

if (-not (Test-ContainerRunning $ContainerName)) {
    if (Test-ContainerExists $ContainerName) {
        Write-Step "Starting existing $ContainerName container"
        & podman start $ContainerName | Out-Null
    } else {
        Write-Step "Launching $ContainerName on $StudioUrl"
        & podman run -d `
            --name $ContainerName `
            -p "${Port}:80" `
            -e NODE_ENV=production `
            -e ENABLE_SERVER_STORAGE=true `
            -e STORAGE_PATH=/data/diagrams `
            -e ENABLE_GIT_BACKUP=false `
            -v "${DiagramsDir}:/data/diagrams" `
            $ImageName | Out-Null
    }
}

Write-Step "Waiting for FossFLOW Server Storage API ($StudioUrl/api/storage/status)..."
$ready = $false
for ($i = 0; $i -lt 20; $i++) {
    try {
        $resp = Invoke-RestMethod -Uri "$StudioUrl/api/storage/status" -TimeoutSec 3
        if ($resp.enabled -eq $true) {
            $ready = $true
            break
        }
    } catch {
        # retry
    }
    Start-Sleep -Seconds 1
}

if (-not $ready) {
    throw "FossFLOW did not pass health check at $StudioUrl/api/storage/status"
}

$diagrams = Invoke-RestMethod -Uri "$StudioUrl/api/diagrams" -TimeoutSec 5
Write-Ok "FossFLOW Studio ready at $StudioUrl"
Write-Ok "Mounted diagrams in Server Storage ($($diagrams.Count)):"
foreach ($d in $diagrams) {
    Write-Host "      - [$($d.id)] $($d.name)" -ForegroundColor Yellow
}
Write-Host ""
Write-Host "  Tip: Click 'Server Storage' in the top toolbar at $StudioUrl to load or save directly to docs/architecture/diagrams/." -ForegroundColor Gray

if ($Open) {
    Start-Process $StudioUrl
}
