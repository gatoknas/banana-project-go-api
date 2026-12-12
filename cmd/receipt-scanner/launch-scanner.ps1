<#
.SYNOPSIS
    Launches the Ayurami Local AI Receipt Scanner in desktop app mode.
.DESCRIPTION
    1. Starts local Ollama (127.0.0.1:11434) silently if not already running.
    2. Builds bin/ayurami-scanner.exe if missing and starts it on 127.0.0.1:8095.
    3. Opens http://127.0.0.1:8095 in Edge/Chrome standalone --app window mode.
#>

param(
    [string]$Addr = "127.0.0.1:8095",
    [string]$Model = "qwen3-vl:4b-instruct",
    [string]$TargetAPI = "https://api.ayurami.com"
)

$ErrorActionPreference = "Stop"

$ScriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$RepoRoot  = (Resolve-Path (Join-Path $ScriptDir "..\..")).Path
$BinPath   = Join-Path $RepoRoot "bin\ayurami-scanner.exe"
$AppUrl    = "http://$Addr"

function Test-HttpReady {
    param([string]$Url)
    try {
        $resp = Invoke-WebRequest -Uri $Url -UseBasicParsing -TimeoutSec 2 -ErrorAction Stop
        return ($resp.StatusCode -eq 200)
    } catch {
        return $false
    }
}

# 1. Ensure local Ollama daemon is running
if (-not (Test-HttpReady "http://127.0.0.1:11434/api/version")) {
    $ollamaExe = Join-Path $env:LOCALAPPDATA "Programs\Ollama\ollama.exe"
    if (-not (Test-Path $ollamaExe)) {
        $cmd = Get-Command ollama -ErrorAction SilentlyContinue
        if ($cmd) { $ollamaExe = $cmd.Source }
    }
    if ($ollamaExe -and (Test-Path $ollamaExe)) {
        Start-Process -FilePath $ollamaExe -ArgumentList "serve" -WindowStyle Hidden
        for ($i = 0; $i -lt 15; $i++) {
            if (Test-HttpReady "http://127.0.0.1:11434/api/version") { break }
            Start-Sleep -Milliseconds 400
        }
    }
}

# 2. Ensure ayurami-scanner.exe is built and listening
if (-not (Test-HttpReady "$AppUrl/api/health")) {
    if (-not (Test-Path $BinPath)) {
        New-Item -ItemType Directory -Force -Path (Split-Path -Parent $BinPath) | Out-Null
        Push-Location $RepoRoot
        try {
            & go build -o $BinPath ./cmd/receipt-scanner
        } finally {
            Pop-Location
        }
    }
    Start-Process -FilePath $BinPath `
        -ArgumentList @("-addr", $Addr, "-model", $Model, "-target", $TargetAPI) `
        -WorkingDirectory $RepoRoot `
        -WindowStyle Hidden

    for ($i = 0; $i -lt 25; $i++) {
        if (Test-HttpReady "$AppUrl/api/health") { break }
        Start-Sleep -Milliseconds 250
    }
}

# 3. Open in Edge or Chrome --app desktop window mode (fallback to default browser)
$browserCandidates = @(
    (Join-Path ${env:ProgramFiles(x86)} "Microsoft\Edge\Application\msedge.exe"),
    (Join-Path $env:ProgramFiles "Microsoft\Edge\Application\msedge.exe"),
    (Join-Path $env:ProgramFiles "Google\Chrome\Application\chrome.exe"),
    (Join-Path ${env:ProgramFiles(x86)} "Google\Chrome\Application\chrome.exe"),
    (Join-Path $env:LOCALAPPDATA "Google\Chrome\Application\chrome.exe")
)

$browser = $browserCandidates | Where-Object { $_ -and (Test-Path $_) } | Select-Object -First 1
if ($browser) {
    Start-Process -FilePath $browser -ArgumentList "--app=$AppUrl"
} else {
    Start-Process $AppUrl
}
