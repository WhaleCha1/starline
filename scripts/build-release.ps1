#Requires -Version 7.0
<#
.SYNOPSIS
  Build Starline Windows release artifacts (3 binaries + portable zip + optional NSIS installer + SHA256SUMS.txt).

.DESCRIPTION
  Builds:
    - starline.exe      (GUI subsystem: -ldflags "-s -w -H windowsgui")
    - starlinectl.exe   (Console subsystem: reliable stdout/JSON piping)
    - starline-svc.exe  (Windows privileged helper service)
  Packages:
    - starline-v<version>-windows-<arch>-portable.zip (no starline-svc.exe, includes portable.flag)
    - starline-v<version>-windows-<arch>-setup.exe    (when makensis is available and -SkipNSIS is not set)
    - SHA256SUMS.txt                                  (sha256sum-compatible checksums for all artifacts)

  Does NOT bundle mihomo.exe by default (GPL-3.0 external process boundary). Pass -MihomoPath
  explicitly only if you intend to include a separately obtained mihomo binary with notice.
#>
[CmdletBinding()]
param(
  [string]$Version = "",
  [string]$OutDir = "dist/release",
  [ValidateSet("amd64", "arm64")]
  [string]$GoArch = "amd64",
  [switch]$SkipWebBuild,
  [switch]$SkipNSIS,
  [switch]$RequireNSIS,
  [switch]$SkipPortable,
  [string]$MihomoPath = "",
  [string]$MihomoLicensePath = "",
  [string]$SignKeyFile = "",
  [string]$ManifestAssetsJson = "",
  [switch]$KeepStaging
)

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

$RepoRoot = (Resolve-Path (Join-Path $PSScriptRoot "..")).Path

function Write-Step([string]$Message) {
  Write-Host "`n==> $Message" -ForegroundColor Cyan
}

function Get-RepoVersion([string]$Root) {
  $cfgPath = Join-Path $Root "internal\config\config.go"
  if (-not (Test-Path -LiteralPath $cfgPath)) {
    throw "Cannot locate internal/config/config.go to detect version."
  }
  $content = Get-Content -LiteralPath $cfgPath -Raw
  if ($content -match 'const\s+Version\s*=\s*"([^"]+)"') {
    return $Matches[1]
  }
  throw "Could not parse const Version from internal/config/config.go."
}

function ConvertTo-VIVersion([string]$Ver) {
  $clean = ($Ver -replace '^v', '') -replace '[-+].*$', ''
  $parts = @($clean.Split('.') | Where-Object { $_ -match '^\d+$' })
  while ($parts.Count -lt 4) { $parts += '0' }
  return ($parts[0..3] -join '.')
}

function Find-MakeNSIS {
  $cmd = Get-Command makensis -ErrorAction SilentlyContinue
  if ($cmd) { return $cmd.Source }
  $candidates = @(
    "C:\Program Files (x86)\NSIS\makensis.exe",
    "C:\Program Files\NSIS\makensis.exe"
  )
  foreach ($cand in $candidates) {
    if (Test-Path -LiteralPath $cand) { return $cand }
  }
  return $null
}

function Invoke-GoBuild([string]$OutputPath, [string]$Package, [string]$LdFlags) {
  Write-Host "  go build -> $(Split-Path -Leaf $OutputPath)"
  $prevCgo = $env:CGO_ENABLED
  $prevOs = $env:GOOS
  $prevArch = $env:GOARCH
  try {
    $env:CGO_ENABLED = "0"
    $env:GOOS = "windows"
    $env:GOARCH = $GoArch
    & go build -trimpath -ldflags $LdFlags -o $OutputPath $Package
    if ($LASTEXITCODE -ne 0) {
      throw "go build failed for $Package (exit $LASTEXITCODE)"
    }
  } finally {
    $env:CGO_ENABLED = $prevCgo
    $env:GOOS = $prevOs
    $env:GOARCH = $prevArch
  }
}

# ---------------------------------------------------------------------------
# 1. Resolve version & output directories
# ---------------------------------------------------------------------------
$RepoVersion = Get-RepoVersion -Root $RepoRoot
if ([string]::IsNullOrWhiteSpace($Version)) {
  $Version = $RepoVersion
}
$Version = $Version.Trim() -replace '^v', ''
if ($Version -notmatch '^[0-9]+\.[0-9]+\.[0-9]+([\-+.][0-9A-Za-z.\-]+)?$') {
  throw "Invalid version string '$Version'. Expected semver like 0.2.0 or 0.2.0-rc.1."
}
if ($Version -ne $RepoVersion) {
  throw "Version mismatch: requested '$Version', but internal/config/config.go declares '$RepoVersion'. Bump internal/config/config.go, cmd/starline-svc/handler.go, packaging/windows/starline.{rc,manifest}, packaging/nsis/starline.nsi, and regenerate cmd/starline/resource_windows_amd64.syso before releasing."
}
if ($GoArch -eq "arm64") {
  $Arm64Syso = Join-Path $RepoRoot "cmd\starline\resource_windows_arm64.syso"
  if (-not (Test-Path -LiteralPath $Arm64Syso)) {
    Write-Warning "cmd/starline/resource_windows_arm64.syso is missing: windows/arm64 starline.exe will lack embedded icon, PerMonitorV2 DPI manifest, and VERSIONINFO."
  }
}
$VIVersion = ConvertTo-VIVersion -Ver $Version

if ([System.IO.Path]::IsPathRooted($OutDir)) {
  $AbsOutDir = $OutDir
} else {
  $AbsOutDir = Join-Path $RepoRoot $OutDir
}
New-Item -ItemType Directory -Force -Path $AbsOutDir | Out-Null

$BinDir = Join-Path $AbsOutDir "bin-windows-$GoArch"
$StageInstaller = Join-Path $AbsOutDir "_stage_installer"
$StagePortable = Join-Path $AbsOutDir "_stage_portable"

foreach ($d in @($BinDir, $StageInstaller, $StagePortable)) {
  if (Test-Path -LiteralPath $d) {
    Remove-Item -LiteralPath $d -Recurse -Force
  }
  New-Item -ItemType Directory -Force -Path $d | Out-Null
}

Write-Step "Building Starline v$Version (windows/$GoArch) -> $AbsOutDir"

# ---------------------------------------------------------------------------
# 2. Frontend assets (web/dist)
# ---------------------------------------------------------------------------
$WebDir = Join-Path $RepoRoot "web"
$WebDist = Join-Path $WebDir "dist"
if ($SkipWebBuild) {
  Write-Step "Skipping web build (-SkipWebBuild); verifying web/dist exists"
} else {
  Write-Step "Building frontend assets (pnpm run check)"
  if (-not (Get-Command pnpm -ErrorAction SilentlyContinue)) {
    throw "pnpm not found in PATH. Install pnpm or re-run with -SkipWebBuild."
  }
  Push-Location $WebDir
  try {
    & pnpm run check
    if ($LASTEXITCODE -ne 0) {
      throw "pnpm run check failed (exit $LASTEXITCODE)"
    }
  } finally {
    Pop-Location
  }
}
if (-not (Test-Path -LiteralPath (Join-Path $WebDist "index.html"))) {
  throw "Missing web/dist/index.html. Build frontend first or omit -SkipWebBuild."
}

# ---------------------------------------------------------------------------
# 3. Build Go binaries
# ---------------------------------------------------------------------------
Write-Step "Building Go binaries (CGO_ENABLED=0)"
$PkgMain = "./cmd/starline"
$PkgCtl = "./cmd/starlinectl"
$PkgSvc = "./cmd/starline-svc"

if (-not (Test-Path -LiteralPath (Join-Path $RepoRoot "cmd\starline-svc"))) {
  throw "Missing cmd/starline-svc package. Ensure P2-B service package is present before building release."
}

$ExeGui = Join-Path $BinDir "starline.exe"
$ExeCtl = Join-Path $BinDir "starlinectl.exe"
$ExeSvc = Join-Path $BinDir "starline-svc.exe"

Push-Location $RepoRoot
try {
  $SvcLdFlags = "-s -w -X main.ServiceVersion=$Version"
  if (Get-Command git -ErrorAction SilentlyContinue) {
    $gitSha = (& git rev-parse --short HEAD 2>$null | Out-String).Trim()
    if ($LASTEXITCODE -eq 0 -and -not [string]::IsNullOrWhiteSpace($gitSha)) {
      $SvcLdFlags = "$SvcLdFlags -X main.ServiceBuildID=$gitSha"
    }
  }
  Invoke-GoBuild -OutputPath $ExeGui -Package $PkgMain -LdFlags "-s -w -H windowsgui"
  Invoke-GoBuild -OutputPath $ExeCtl -Package $PkgCtl -LdFlags "-s -w"
  Invoke-GoBuild -OutputPath $ExeSvc -Package $PkgSvc -LdFlags $SvcLdFlags
} finally {
  Pop-Location
}

# ---------------------------------------------------------------------------
# 4. Prepare shared metadata / core placeholder notice
# ---------------------------------------------------------------------------
$LicensePath = Join-Path $RepoRoot "LICENSE"
if (-not (Test-Path -LiteralPath $LicensePath)) {
  throw "Missing LICENSE file at repository root."
}

$CoreNotice = @"
Starline 外部内核目录（core\）
==============================

Starline 主仓采用 MIT License，运行时调用的 mihomo 内核遵循 GPL-3.0 协议，
作为独立外部子进程运行。本项目不静态链接、不内嵌 mihomo Go 源码。

首次使用时可在配置向导中下载并校验官方 ZIP，或按提示选择离线原包。
向导将内核保存到数据目录下的 core 文件夹，不会覆盖已有内核。
也可手动核验官方可执行文件后放置于此目录：
  core\mihomo.exe

上游源码参考：
  https://github.com/MetaCubeX/mihomo

建议在放入前核对官方发布的 SHA256 校验值。
"@

$ThirdPartyNotices = @"
Starline Third-Party Notices & External Kernel Attribution
==========================================================

Starline itself is licensed under the MIT License (see LICENSE).

External mihomo kernel (NOT statically linked or embedded):
- Project:  mihomo (MetaCubeX)
- License:  GNU General Public License v3.0 (GPL-3.0)
- Source:   https://github.com/MetaCubeX/mihomo
- Boundary: Starline executes mihomo exclusively as a separate external
            subprocess communicating over local loopback HTTP and YAML
            configuration files. No mihomo Go source code is imported
            or linked into Starline binaries.

Optional runtime-downloaded Geo databases and rule sets (NOT bundled):
- MetaCubeX meta-rules-dat (geoip.metadb, geosite.dat, rule sets):
  https://github.com/MetaCubeX/meta-rules-dat
- GeoLite2-ASN.mmdb (MaxMind GeoLite2 data redistributed via MetaCubeX):
  Subject to the MaxMind GeoLite2 End User License Agreement.
"@

$ThirdPartyNoticesPath = Join-Path $AbsOutDir "THIRD_PARTY_NOTICES.txt"
[System.IO.File]::WriteAllText(
  $ThirdPartyNoticesPath,
  ($ThirdPartyNotices.Trim() + "`n"),
  (New-Object System.Text.UTF8Encoding($false))
)

$Artifacts = New-Object System.Collections.Generic.List[string]
$Artifacts.Add($ExeGui)
$Artifacts.Add($ExeCtl)
$Artifacts.Add($ExeSvc)
$Artifacts.Add($ThirdPartyNoticesPath)

function Populate-CommonStage([string]$StageDir, [bool]$IncludeService) {
  New-Item -ItemType Directory -Force -Path $StageDir | Out-Null
  Copy-Item -LiteralPath $ExeGui -Destination (Join-Path $StageDir "starline.exe")
  Copy-Item -LiteralPath $ExeCtl -Destination (Join-Path $StageDir "starlinectl.exe")
  if ($IncludeService) {
    Copy-Item -LiteralPath $ExeSvc -Destination (Join-Path $StageDir "starline-svc.exe")
  }
  Copy-Item -LiteralPath $LicensePath -Destination (Join-Path $StageDir "LICENSE")
  Copy-Item -LiteralPath $ThirdPartyNoticesPath -Destination (Join-Path $StageDir "THIRD_PARTY_NOTICES.txt")
  $skillDir = Join-Path $StageDir "skills\starline"
  New-Item -ItemType Directory -Force -Path $skillDir | Out-Null
  Copy-Item -LiteralPath (Join-Path $RepoRoot "skills\starline\SKILL.md") -Destination $skillDir

  $stageWeb = Join-Path $StageDir "web\dist"
  New-Item -ItemType Directory -Force -Path $stageWeb | Out-Null
  Copy-Item -Path (Join-Path $WebDist "*") -Destination $stageWeb -Recurse -Force

  $stageCore = Join-Path $StageDir "core"
  New-Item -ItemType Directory -Force -Path $stageCore | Out-Null
  [System.IO.File]::WriteAllText(
    (Join-Path $stageCore "README-core.txt"),
    ($CoreNotice -replace "`r?`n", "`r`n"),
    (New-Object System.Text.UTF8Encoding($false))
  )

  if (-not [string]::IsNullOrWhiteSpace($MihomoPath)) {
    if (-not (Test-Path -LiteralPath $MihomoPath -PathType Leaf)) {
      throw "Specified -MihomoPath does not exist: $MihomoPath"
    }
    if ([string]::IsNullOrWhiteSpace($MihomoLicensePath) -or -not (Test-Path -LiteralPath $MihomoLicensePath -PathType Leaf)) {
      throw "Bundling external GPL-3.0 mihomo.exe (-MihomoPath) requires -MihomoLicensePath pointing to a file containing the GPL-3.0 license text, version, and corresponding source offer."
    }
    Copy-Item -LiteralPath $MihomoPath -Destination (Join-Path $stageCore "mihomo.exe")
    Copy-Item -LiteralPath $MihomoLicensePath -Destination (Join-Path $stageCore "LICENSE-mihomo-GPL-3.0.txt")
  }
}

# ---------------------------------------------------------------------------
# 5. Portable ZIP package (no starline-svc.exe, includes portable.flag)
# ---------------------------------------------------------------------------
if (-not $SkipPortable) {
  Write-Step "Creating portable zip package"
  Populate-CommonStage -StageDir $StagePortable -IncludeService $false
  [System.IO.File]::WriteAllText(
    (Join-Path $StagePortable "portable.flag"),
    "portable=1`r`n",
    (New-Object System.Text.UTF8Encoding($false))
  )
  $PortableReadme = Join-Path $RepoRoot "packaging\portable\README-portable.txt"
  if (Test-Path -LiteralPath $PortableReadme) {
    Copy-Item -LiteralPath $PortableReadme -Destination (Join-Path $StagePortable "README-portable.txt")
  }
  $ZipPath = Join-Path $AbsOutDir "starline-v$Version-windows-$GoArch-portable.zip"
  if (Test-Path -LiteralPath $ZipPath) {
    Remove-Item -LiteralPath $ZipPath -Force
  }
  Compress-Archive -Path (Join-Path $StagePortable "*") -DestinationPath $ZipPath -CompressionLevel Optimal -Force
  Write-Host "  portable zip -> $(Split-Path -Leaf $ZipPath)"
  $Artifacts.Add($ZipPath)
} else {
  Write-Step "Skipping portable zip (-SkipPortable)"
}

# ---------------------------------------------------------------------------
# 6. NSIS installer (optional when -SkipNSIS or makensis unavailable)
# ---------------------------------------------------------------------------
$InstallerPath = Join-Path $AbsOutDir "starline-v$Version-windows-$GoArch-setup.exe"
if ($SkipNSIS) {
  Write-Step "Skipping NSIS installer (-SkipNSIS)"
} else {
  $MakeNSIS = Find-MakeNSIS
  if (-not $MakeNSIS) {
    if ($RequireNSIS) {
      throw "makensis not found in PATH or standard Program Files paths (-RequireNSIS was specified)."
    }
    Write-Warning "makensis not found in PATH or standard Program Files paths. Skipping NSIS installer (portable zip and binaries still built)."
  } else {
    Write-Step "Building NSIS installer using $MakeNSIS"
    Populate-CommonStage -StageDir $StageInstaller -IncludeService $true
    $NsiScript = Join-Path $RepoRoot "packaging\nsis\starline.nsi"
    if (-not (Test-Path -LiteralPath $NsiScript)) {
      throw "Missing NSIS script: $NsiScript"
    }
    & $MakeNSIS `
      /INPUTCHARSET UTF8 `
      "/DVERSION=$Version" `
      "/DVI_VERSION=$VIVersion" `
      "/DDIST_DIR=$StageInstaller" `
      "/DOUT_FILE=$InstallerPath" `
      $NsiScript
    if ($LASTEXITCODE -ne 0) {
      throw "makensis failed (exit $LASTEXITCODE)"
    }
    Write-Host "  installer -> $(Split-Path -Leaf $InstallerPath)"
    $Artifacts.Add($InstallerPath)
  }
}

# ---------------------------------------------------------------------------
# 7. Optional Ed25519 signed manifest.json
# ---------------------------------------------------------------------------
if (-not [string]::IsNullOrWhiteSpace($SignKeyFile) -or -not [string]::IsNullOrWhiteSpace($ManifestAssetsJson)) {
  if ([string]::IsNullOrWhiteSpace($SignKeyFile) -or [string]::IsNullOrWhiteSpace($ManifestAssetsJson)) {
    throw "Both -SignKeyFile and -ManifestAssetsJson are required to generate a signed manifest.json."
  }
  Write-Step "Signing manifest.json"
  $ManifestOut = Join-Path $AbsOutDir "manifest.json"
  Push-Location $RepoRoot
  try {
    & go run ./scripts/sign-manifest.go `
      -version $Version `
      -key-file $SignKeyFile `
      -assets-json $ManifestAssetsJson `
      -out $ManifestOut
    if ($LASTEXITCODE -ne 0) {
      throw "sign-manifest.go failed (exit $LASTEXITCODE)"
    }
  } finally {
    Pop-Location
  }
  $Artifacts.Add($ManifestOut)
}

# ---------------------------------------------------------------------------
# 8. Generate SHA256SUMS.txt
# ---------------------------------------------------------------------------
Write-Step "Generating SHA256SUMS.txt"
$SumsLines = New-Object System.Collections.Generic.List[string]
foreach ($item in $Artifacts) {
  if (Test-Path -LiteralPath $item -PathType Leaf) {
    $hash = (Get-FileHash -LiteralPath $item -Algorithm SHA256).Hash.ToLowerInvariant()
    $relName = Split-Path -Leaf $item
    $SumsLines.Add("$hash  $relName")
  }
}
$SumsPath = Join-Path $AbsOutDir "SHA256SUMS.txt"
[System.IO.File]::WriteAllText(
  $SumsPath,
  (($SumsLines -join "`n") + "`n"),
  (New-Object System.Text.UTF8Encoding($false))
)

# ---------------------------------------------------------------------------
# 9. Cleanup temporary staging dirs
# ---------------------------------------------------------------------------
if (-not $KeepStaging) {
  foreach ($d in @($StageInstaller, $StagePortable)) {
    if (Test-Path -LiteralPath $d) {
      Remove-Item -LiteralPath $d -Recurse -Force
    }
  }
}

Write-Step "Release build complete"
foreach ($line in $SumsLines) {
  Write-Host "  $line"
}
Write-Host "  checksums -> $SumsPath"
