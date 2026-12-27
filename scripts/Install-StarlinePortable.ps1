#requires -Version 5.1
<#
.SYNOPSIS
  Stage a new Windows x64 portable install without launching either executable.
.DESCRIPTION
  Each ZIP defaults to the latest stable GitHub release with a SHA-256 digest.
  Use -FromSource with PowerShell 7, Go, Node and pnpm in a trusted checkout.
  For local builds, pair each supplied archive with its trusted SHA-256.
  The destination's parent must already exist. Existing installs are never updated.
.EXAMPLE
  .\scripts\Install-StarlinePortable.ps1 -Destination "$env:LOCALAPPDATA\StarlinePortable"
#>
[CmdletBinding()]
param(
    [Parameter(Mandatory)][string]$Destination,
    [switch]$FromSource,
    [string]$StarlineZip, [string]$StarlineSha256,
    [string]$MihomoZip, [string]$MihomoSha256
)

$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'

function Get-VerifiedArchive([string]$Repo, [string]$LocalZip, [string]$Sha256, [string]$Output) {
    if ($LocalZip -or $Sha256) {
        if (!$LocalZip -or $Sha256 -notmatch '^[0-9a-f]{64}$') {
            throw "Supply both the ZIP and a trusted SHA-256 for $Repo."
        }
        if (!(Test-Path -LiteralPath $LocalZip -PathType Leaf)) { throw "Missing local ZIP for $Repo." }
        Copy-Item -LiteralPath $LocalZip -Destination $Output
    } else {
        try {
            $release = Invoke-RestMethod -Uri "https://api.github.com/repos/$Repo/releases/latest" -TimeoutSec 30
        } catch {
            throw "Cannot read the latest stable $Repo release. Check access or supply a verified local ZIP."
        }
        $tag = $release.tag_name
        if ($tag -cnotmatch '^v[0-9]+\.[0-9]+\.[0-9]+$') { throw "Unsupported release tag for $Repo." }
        $name = if ($Repo -eq 'MetaCubeX/mihomo') {
            "mihomo-windows-amd64-compatible-$tag.zip"
        } else {
            "starline-$tag-windows-amd64-portable.zip"
        }
        $assets = @($release.assets | Where-Object { $_.name -ceq $name })
        if ($assets.Count -ne 1 -or $assets[0].digest -notmatch '^sha256:([0-9a-f]{64})$') {
            throw "No unique $name with a published SHA-256 digest."
        }
        $Sha256 = $Matches[1]
        try {
            Invoke-WebRequest -UseBasicParsing -Uri "https://github.com/$Repo/releases/download/$tag/$name" -OutFile $Output -TimeoutSec 180
        } catch {
            throw "Download failed for $name."
        }
    }
    $actual = (Get-FileHash -LiteralPath $Output -Algorithm SHA256).Hash
    if ($actual -ne $Sha256) { throw "SHA-256 mismatch for $Repo." }
    return $actual.ToLowerInvariant()
}

function Expand-StarlinePackage([string]$Archive, [string]$Root) {
    $zip = [IO.Compression.ZipFile]::OpenRead($Archive)
    try {
        foreach ($entry in $zip.Entries) {
            $name = $entry.FullName.Replace('\', '/')
            # Regular files only. Reject aliases, traversal, drive letters and NTFS streams.
            if ($name -notmatch '^(?:[a-z0-9_-][a-z0-9._-]*/)*[a-z0-9_-][a-z0-9._-]*/?$' -or
                $name -match '\.(?:/|$)|(?:^|/)(?:con|nul|aux|prn|com[0-9]|lpt[0-9])(?:\.|/|$)') {
                throw 'Unsafe path in Starline ZIP.'
            }
            if ($name.EndsWith('/')) { continue }
            $file = [IO.Path]::Combine($Root, $name)
            [void][IO.Directory]::CreateDirectory([IO.Path]::GetDirectoryName($file))
            [IO.Compression.ZipFileExtensions]::ExtractToFile($entry, $file, $false)
        }
    } finally { $zip.Dispose() }
    foreach ($name in 'starline.exe','starlinectl.exe','portable.flag','web\dist\index.html','skills\starline\SKILL.md') {
        if (![IO.File]::Exists([IO.Path]::Combine($Root, $name))) { throw "Portable ZIP lacks $name." }
    }
}

function Expand-MihomoCore([string]$Archive, [string]$Root) {
    $zip = [IO.Compression.ZipFile]::OpenRead($Archive)
    try {
        $exe = @($zip.Entries | Where-Object { $_.Name -match '^mihomo(?:-[a-z0-9._-]+)?\.exe$' })
        if ($exe.Count -ne 1 -or $exe[0].Length -eq 0) { throw 'Expected one Mihomo executable.' }
        $core = [IO.Directory]::CreateDirectory([IO.Path]::Combine($Root, 'core'))
        [IO.Compression.ZipFileExtensions]::ExtractToFile($exe[0], [IO.Path]::Combine($core.FullName, 'mihomo.exe'), $false)
    } finally { $zip.Dispose() }
}

$stage = $null
try {
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    $target = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($Destination).TrimEnd('\')
    if ($target -notmatch '^[a-z]:\\' -or $target -match '[. ]$' -or (Test-Path -LiteralPath $target)) {
        throw 'Choose a new local destination. Existing paths are never replaced.'
    }
    $parent = Get-Item -LiteralPath ([IO.Path]::GetDirectoryName($target)) -Force
    for ($dir = $parent; $dir; $dir = $dir.Parent) {
        if ($dir -isnot [IO.DirectoryInfo] -or ($dir.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
            throw 'Choose a parent directory without links.'
        }
    }
    $tmp = Join-Path $parent.FullName ('.starline-' + [guid]::NewGuid().ToString('N'))
    $stage = (New-Item -ItemType Directory -Path $tmp).FullName
    if ($FromSource) {
        if ($StarlineZip -or $StarlineSha256) { throw 'Choose either -FromSource or a Starline ZIP.' }
        if ($PSVersionTable.PSVersion.Major -lt 7) { throw 'Source builds require PowerShell 7.' }
        $repoRoot = Split-Path -Parent $PSScriptRoot
        foreach ($tool in 'go','node','pnpm') {
            if (!(Get-Command $tool -ErrorAction SilentlyContinue)) { throw "Missing build tool: $tool" }
        }
        & pnpm --dir (Join-Path $repoRoot 'web') install --frozen-lockfile | ForEach-Object { [Console]::Error.WriteLine([string]$_) }
        if ($LASTEXITCODE -ne 0) { throw 'Web dependency installation failed.' }
        & "$PSScriptRoot\build-release.ps1" -SkipNSIS -OutDir "$stage\build" *>&1 | ForEach-Object { [Console]::Error.WriteLine([string]$_) }
        $packages = @(Get-ChildItem -LiteralPath "$stage\build" -File -Filter 'starline-v*-windows-amd64-portable.zip')
        if ($packages.Count -ne 1) { throw 'Expected one locally built portable ZIP.' }
        $StarlineZip = $packages[0].FullName
        $StarlineSha256 = (Get-FileHash -LiteralPath $StarlineZip -Algorithm SHA256).Hash
    }
    $app = Get-VerifiedArchive 'WhaleCha1/starline' $StarlineZip $StarlineSha256 "$stage\app.zip"
    $coreHash = Get-VerifiedArchive 'MetaCubeX/mihomo' $MihomoZip $MihomoSha256 "$stage\core.zip"
    Expand-StarlinePackage "$stage\app.zip" "$stage\portable"
    Expand-MihomoCore "$stage\core.zip" "$stage\portable"
    # Directory.Move fails if another process has created the destination.
    [IO.Directory]::Move("$stage\portable", $target)
    $result = @{ok=$true; destination=$target; starline_sha256=$app; mihomo_sha256=$coreHash}
} catch {
    $result = @{ok=$false; error=$_.Exception.Message}
} finally {
    if ($stage -and $stage -ceq $tmp -and (Get-Item -LiteralPath $stage -Force).Parent.FullName -ceq $parent.FullName -and
        !((Get-Item -LiteralPath $stage -Force).Attributes -band [IO.FileAttributes]::ReparsePoint) -and
        !(Get-ChildItem -LiteralPath $stage -Force -Recurse -Attributes ReparsePoint)) {
        Remove-Item -LiteralPath $stage -Recurse -Force
    }
}
$result | ConvertTo-Json -Compress
if (!$result.ok) { exit 1 }
exit 0
