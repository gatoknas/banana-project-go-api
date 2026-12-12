<#
.SYNOPSIS
    Builds ayurami-scanner.exe and creates the Windows Desktop shortcut with the custom Ayurami icon.
.EXAMPLE
    .\cmd\receipt-scanner\install-desktop-shortcut.ps1
#>

param(
    [string]$ShortcutName = "Ayurami Receipt Scanner"
)

$ErrorActionPreference = "Stop"

$ScriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$RepoRoot  = (Resolve-Path (Join-Path $ScriptDir "..\..")).Path
$BinPath   = Join-Path $RepoRoot "bin\ayurami-scanner.exe"
$IconPath  = Join-Path $ScriptDir "assets\ayurami-scanner.ico"
$Launcher  = Join-Path $ScriptDir "launch-scanner.ps1"

if (-not (Test-Path $IconPath)) {
    throw "Icon file not found at $IconPath"
}

Write-Host "[1/2] Building $BinPath ..." -ForegroundColor Yellow
New-Item -ItemType Directory -Force -Path (Split-Path -Parent $BinPath) | Out-Null
Push-Location $RepoRoot
try {
    & go build -o $BinPath ./cmd/receipt-scanner
    if ($LASTEXITCODE -ne 0) { throw "go build failed with exit code $LASTEXITCODE" }
} finally {
    Pop-Location
}
Write-Host "  [OK] Binary built." -ForegroundColor Green

Write-Host "[2/2] Creating Desktop shortcut '$ShortcutName.lnk' ..." -ForegroundColor Yellow
$desktopDir   = [Environment]::GetFolderPath("Desktop")
$shortcutPath = Join-Path $desktopDir "$ShortcutName.lnk"

$wsh = New-Object -ComObject WScript.Shell
$sc  = $wsh.CreateShortcut($shortcutPath)
$sc.TargetPath       = (Get-Command powershell.exe).Source
$sc.Arguments        = "-NoProfile -WindowStyle Hidden -ExecutionPolicy Bypass -File `"$Launcher`""
$sc.WorkingDirectory = $RepoRoot
$sc.IconLocation     = "$IconPath,0"
$sc.Description      = "Ayurami Local AI Receipt Scanner (Ollama qwen3-vl:4b-instruct)"
$sc.Save()

Write-Host "  [OK] Shortcut created: $shortcutPath" -ForegroundColor Green
Write-Host "  [OK] Icon applied    : $IconPath" -ForegroundColor Cyan
