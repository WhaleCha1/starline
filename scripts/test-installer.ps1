#Requires -Version 7.0
# Exercises machine-wide installation on a disposable GitHub-hosted Windows VM only.
[CmdletBinding()]
param(
  [Parameter(Mandatory)]
  [ValidatePattern('^[0-9]+\.[0-9]+\.[0-9]+([-+.][0-9A-Za-z.-]+)?$')]
  [string]$Version
)
Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

if (-not $IsWindows -or $env:GITHUB_ACTIONS -ne 'true' -or $env:RUNNER_ENVIRONMENT -ne 'github-hosted') {
  throw 'Installer smoke tests require a disposable GitHub-hosted Windows runner.'
}
$identity = [Security.Principal.WindowsIdentity]::GetCurrent()
if (-not ([Security.Principal.WindowsPrincipal]::new($identity)).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
  throw 'Administrator rights are required to test service installation.'
}

$release = (Resolve-Path -LiteralPath (Join-Path $PSScriptRoot '../dist/release')).Path
$stage = Join-Path $release '_stage_installer'
$installer = Join-Path $release "starline-v$Version-windows-amd64-setup.exe"
$baseline = Join-Path $env:RUNNER_TEMP 'starline-baseline.exe'
$installDir = Join-Path $env:ProgramFiles 'Starline'
$regKey = 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\Starline'
$serviceExe = Join-Path $env:ProgramData 'starline\bin\starline-svc.exe'
$userDir = Join-Path $env:LOCALAPPDATA 'starline'
$marker = Join-Path $userDir 'smoke-test.txt'
$nonce = [guid]::NewGuid().ToString()

function Get-StarlineService {
  Get-CimInstance -ClassName Win32_Service -Filter "Name='StarlineService'"
}

function Invoke-Setup([string]$File, [string[]]$Arguments, [int]$Expected = 0) {
  $process = Start-Process -FilePath $File -ArgumentList $Arguments -WindowStyle Hidden -PassThru -Wait
  if ($process.ExitCode -ne $Expected) {
    throw "$File returned $($process.ExitCode), expected $Expected"
  }
}

function Assert-Installed([string]$ExpectedVersion) {
  $app = Get-ItemProperty -LiteralPath $regKey
  if ($app.DisplayVersion -ne $ExpectedVersion -or $app.InstallLocation -ne $installDir) {
    throw "Unexpected installation: $($app.DisplayVersion) in $($app.InstallLocation)"
  }
  foreach ($file in 'starline.exe','starlinectl.exe','starline-svc.exe','web\dist\index.html') {
    $source = Get-FileHash -LiteralPath (Join-Path $stage $file)
    $installed = Get-FileHash -LiteralPath (Join-Path $installDir $file)
    if ($installed.Hash -ne $source.Hash) { throw "Installed $file differs from staging" }
  }
  $svc = Get-StarlineService
  if (-not $svc -or $svc.State -ne 'Running' -or $svc.ProcessId -eq 0 -or $svc.StartMode -ne 'Auto') {
    throw "Expected a running automatic service. Observed: $($svc | Out-String)"
  }
  $exePattern = '^"?' + [regex]::Escape($serviceExe) + '"?(\s|$)'
  if ($svc.PathName -notmatch $exePattern -or
      (Get-FileHash -LiteralPath $serviceExe).Hash -ne (Get-FileHash -LiteralPath "$stage\starline-svc.exe").Hash) {
    throw 'Service is not running the staged ProgramData executable'
  }
  return $svc.ProcessId
}

foreach ($path in $installDir, $regKey, $userDir, (Join-Path $env:ProgramData 'starline')) {
  if (Test-Path -LiteralPath $path) { throw "Expected a clean runner, found $path" }
}
if ((Get-StarlineService) -or (Get-Process -Name starline -ErrorAction SilentlyContinue)) {
  throw 'Refusing to modify an existing Starline installation'
}

# Same payload, older setup metadata. Never publish this synthetic baseline.
Write-Host 'Building the upgrade fixture'
& makensis /V2 /INPUTCHARSET UTF8 /DVERSION=0.0.0-ci /DVI_VERSION=0.0.0.0 "/DDIST_DIR=$stage" "/DOUT_FILE=$baseline" (Join-Path $PSScriptRoot '../packaging/nsis/starline.nsi')
if ($LASTEXITCODE -ne 0) { throw "Fixture compilation failed ($LASTEXITCODE)" }

Write-Host 'Clean install'
Invoke-Setup $baseline @('/S')
$oldProcess = Assert-Installed '0.0.0-ci'
New-Item -ItemType Directory -Force -Path $userDir | Out-Null
Set-Content -LiteralPath $marker -Value $nonce -NoNewline

Write-Host 'Reject an invalid SID before changing the running installation'
Invoke-Setup $installer @('/S', '/USER_SID=invalid') 87
if ((Assert-Installed '0.0.0-ci') -ne $oldProcess) { throw 'Rejected upgrade disturbed the service' }

Write-Host 'Upgrade in place and repair a modified asset'
Set-Content -LiteralPath "$installDir\web\dist\index.html" -Value 'old fixture'
Invoke-Setup $installer @('/S', "/USER_SID=$($identity.User.Value)")
if ((Assert-Installed $Version) -eq $oldProcess) { throw 'Service was not restarted on upgrade' }
if ((Get-Content -LiteralPath $marker -Raw) -ne $nonce) { throw 'Upgrade altered user data' }

Write-Host 'Silent uninstall'
Invoke-Setup "$installDir\uninstall.exe" @('/S')
if (Get-StarlineService) { throw 'Service still registered after uninstall' }
foreach ($path in $installDir, $regKey, $serviceExe) {
  if (Test-Path -LiteralPath $path) { throw "Unexpected uninstall residue: $path" }
}
if ((Get-Content -LiteralPath $marker -Raw) -ne $nonce) { throw 'Silent uninstall altered user data' }
Write-Host 'Installer smoke test passed'
