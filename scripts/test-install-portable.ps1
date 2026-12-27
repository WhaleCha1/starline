#requires -Version 5.1
# All downloads are replaced with local fixture ZIPs. No executable is launched.
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.IO.Compression.FileSystem
$installer = Join-Path $PSScriptRoot 'Install-StarlinePortable.ps1'
$temp = [IO.Path]::GetTempPath()
$root = Join-Path $temp ('starline-install-test-' + [guid]::NewGuid().ToString('N'))

function New-ArchiveFixture([string]$File, [string[]]$Names) {
    $zip = [IO.Compression.ZipFile]::Open($File, 'Create')
    try {
        foreach ($name in $Names) {
            $stream = $zip.CreateEntry($name).Open()
            try { $stream.WriteByte(42) } finally { $stream.Dispose() }
        }
    } finally { $zip.Dispose() }
    return (Get-FileHash -LiteralPath $File -Algorithm SHA256).Hash
}

function Assert-InstallResult([hashtable]$Params, [string]$ExpectedError) {
    $raw = & $installer @Params
    $code = $LASTEXITCODE
    $result = $raw | ConvertFrom-Json
    if ($ExpectedError) {
        if ($code -ne 1 -or $result.ok -or $result.error -notlike "*$ExpectedError*") { throw "Unexpected failure: $raw" }
    } elseif (!$result.ok -or $result.destination -ne $Params.Destination -or
        $result.starline_sha256 -ne $Params.StarlineSha256 -or $result.mihomo_sha256 -ne $Params.MihomoSha256) {
        throw "Unexpected success result: $raw"
    }
}

# Exercise release asset selection without reaching GitHub, even on test failure.
function Invoke-RestMethod([string]$Uri, [int]$TimeoutSec) {
    $asset = switch ($Uri) {
        'https://api.github.com/repos/WhaleCha1/starline/releases/latest' { 'starline-v0.2.0-windows-amd64-portable.zip' }
        'https://api.github.com/repos/MetaCubeX/mihomo/releases/latest' { 'mihomo-windows-amd64-compatible-v0.2.0.zip' }
        default { throw 'Unexpected release endpoint' }
    }
    return @{tag_name='v0.2.0'; assets=@(@{name=$asset; digest=$digests[$asset]})}
}
function Invoke-WebRequest([switch]$UseBasicParsing, [string]$Uri, [string]$OutFile, [int]$TimeoutSec) {
    $fixture = switch ($Uri) {
        'https://github.com/WhaleCha1/starline/releases/download/v0.2.0/starline-v0.2.0-windows-amd64-portable.zip' { 'app.zip' }
        'https://github.com/MetaCubeX/mihomo/releases/download/v0.2.0/mihomo-windows-amd64-compatible-v0.2.0.zip' { 'core.zip' }
        default { throw 'Unexpected asset endpoint' }
    }
    Copy-Item -LiteralPath (Join-Path $root $fixture) -Destination $OutFile
}

$created = (New-Item -ItemType Directory -Path $root).FullName
try {
    $app = @('starline.exe','starlinectl.exe','web/dist/index.html','portable.flag','skills/starline/SKILL.md')
    $params = @{
        Destination = "$root\portable copy"
        StarlineZip = "$root\app.zip"
        MihomoZip = "$root\core.zip"
        StarlineSha256 = New-ArchiveFixture "$root\app.zip" $app
        MihomoSha256 = New-ArchiveFixture "$root\core.zip" @('mihomo-windows-amd64-compatible.exe')
    }
    Assert-InstallResult $params
    if ([IO.File]::ReadAllBytes("$root\portable copy\core\mihomo.exe")[0] -ne 42) { throw 'Missing core' }
    Assert-InstallResult $params 'Existing paths'
    $digests = @{
        'starline-v0.2.0-windows-amd64-portable.zip' = "sha256:$($params.StarlineSha256)"
        'mihomo-windows-amd64-compatible-v0.2.0.zip' = "sha256:$($params.MihomoSha256)"
    }
    $online = & $installer -Destination "$root\from-release" | ConvertFrom-Json
    if (!$online.ok -or $online.mihomo_sha256 -ne $params.MihomoSha256 -or $online.starline_sha256 -ne $params.StarlineSha256) {
        throw "Release fixture failed: $($online.error)"
    }
    $digests.Clear()
    Assert-InstallResult @{Destination="$root\failed"} 'published SHA-256'
    $params.Destination = "$root\failed"
    $valid = $params.MihomoSha256
    $params.MihomoSha256 = '0' * 64
    Assert-InstallResult $params 'SHA-256 mismatch for MetaCubeX'
    $params.MihomoSha256 = $valid
    $params.StarlineSha256 = '0' * 64
    Assert-InstallResult $params 'SHA-256 mismatch for WhaleCha1'
    $params.StarlineSha256 = ''
    Assert-InstallResult $params 'Supply both'
    $params.StarlineZip = "$root\unsafe.zip"
    $params.StarlineSha256 = New-ArchiveFixture $params.StarlineZip ($app + '../escape')
    Assert-InstallResult $params 'Unsafe path'
    $params.StarlineZip = "$root\incomplete.zip"
    $params.StarlineSha256 = New-ArchiveFixture $params.StarlineZip @('starline.exe')
    Assert-InstallResult $params 'lacks starlinectl.exe'
    if ((Test-Path -LiteralPath $params.Destination) -or (Get-ChildItem -LiteralPath $root -Filter '.starline-*' -Force)) {
        throw 'Failed install left staging or destination behind.'
    }
    Write-Output 'Portable bootstrap offline checks passed.'
} finally {
    if ($created -ceq $root -and [IO.Path]::GetDirectoryName($created) -eq $temp.TrimEnd('\') -and
        !((Get-Item -LiteralPath $created -Force).Attributes -band [IO.FileAttributes]::ReparsePoint) -and
        !(Get-ChildItem -LiteralPath $created -Recurse -Force -Attributes ReparsePoint)) {
        Remove-Item -LiteralPath $created -Recurse -Force
    }
}
