#Requires -Version 5.1
param(
    [string]$EngineFeatures = 'clipboard,app-search,screen-capture',
    [string]$GoTags = '',
    [switch]$NoCompression
)
$ErrorActionPreference = 'Stop'

$root = Split-Path -Parent $PSScriptRoot
Set-Location $root

$uiDir = Join-Path $root 'ui'
$version = (Get-Content (Join-Path $uiDir 'mygo.json') -Raw | ConvertFrom-Json).version
$distDir = Join-Path $uiDir 'dist'
$buildDir = Join-Path $distDir 'windows-amd64'
$outDir = Join-Path $root 'artifacts\release'

Write-Host '==> 1/3 Building the Rust engine...'
$engineArgs = @{
    Profile = 'release'
    Features = $EngineFeatures
}
if ($NoCompression) {
    $engineArgs.NoUpx = $true
}
& (Join-Path $PSScriptRoot 'build-engine.ps1') @engineArgs
if ($LASTEXITCODE -ne 0) { throw "Engine build failed (exit $LASTEXITCODE)" }

& cargo build --manifest-path (Join-Path $root 'Cargo.toml') --release -p winpaste-installer-helper
if ($LASTEXITCODE -ne 0) { throw "Installer helper build failed (exit $LASTEXITCODE)" }
$helperExe = Join-Path $root 'target\release\winpaste-installer-helper.exe'
if (-not (Test-Path -LiteralPath $helperExe)) { throw "Installer helper not found: $helperExe" }

$goCommand = Get-Command go.exe -CommandType Application -ErrorAction SilentlyContinue |
    Where-Object { $_.Source -notlike '*go-wrapper*' } |
    Select-Object -First 1
if (-not $goCommand) { throw 'The Go toolchain is required to build WinPaste' }
$realGo = $goCommand.Source

Write-Host '==> 2/3 Building WinPaste host, panel and NSIS installer (mygo)...'
$staleEngineExe = Join-Path $buildDir 'winpaste-engine.exe'
if (Test-Path $staleEngineExe) {
    Remove-Item -LiteralPath $staleEngineExe -Force
}
$realMakensis = $null
foreach ($pf in @([Environment]::GetEnvironmentVariable('ProgramFiles(x86)'), $env:ProgramFiles)) {
    if ($pf) {
        $candidate = Join-Path $pf 'NSIS\makensis.exe'
        if (Test-Path -LiteralPath $candidate) {
            $realMakensis = $candidate
            break
        }
    }
}
if (-not $realMakensis) {
    $found = Get-Command makensis.exe -CommandType Application -ErrorAction SilentlyContinue |
        Where-Object { $_.Source -notlike '*nsis-wrapper*' } |
        Select-Object -First 1
    if ($found) { $realMakensis = $found.Source }
}
if (-not $realMakensis) {
    throw 'NSIS (makensis.exe) is required to build the installer'
}

Push-Location $uiDir
try {
    $previousGoflags = $env:GOFLAGS
    $previousPath = $env:PATH
    $previousRealMakensis = $env:WINPASTE_REAL_MAKENSIS
    $previousNsisPatch = $env:WINPASTE_NSIS_PATCH
    $previousCloseHelper = $env:WINPASTE_CLOSE_HELPER
    $previousRealGo = $env:WINPASTE_REAL_GO
    # WinPaste is native UI only. mygo_nowebview drops the unused WebView2
    # loader and its strings from the release host.
    $effectiveGoTags = @('mygo_nowebview', ($GoTags -split ',')) |
        ForEach-Object { $_.Trim() } |
        Where-Object { $_ } |
        Select-Object -Unique
    $env:GOFLAGS = ((@($previousGoflags, "-tags=$($effectiveGoTags -join ',')") | Where-Object { $_ }) -join ' ')
    $env:WINPASTE_REAL_MAKENSIS = $realMakensis
    $env:WINPASTE_NSIS_PATCH = Join-Path $PSScriptRoot 'patch-installer.ps1'
    $env:WINPASTE_CLOSE_HELPER = $helperExe
    $env:WINPASTE_REAL_GO = $realGo
    $wrappers = Join-Path $PSScriptRoot 'nsis-wrapper'
    $env:PATH = $wrappers + ';' + $previousPath
    try {
        & mygo build
        if ($LASTEXITCODE -ne 0) { throw "mygo build failed (exit $LASTEXITCODE)" }
    } finally {
        $env:GOFLAGS = $previousGoflags
        $env:PATH = $previousPath
        $env:WINPASTE_REAL_MAKENSIS = $previousRealMakensis
        $env:WINPASTE_NSIS_PATCH = $previousNsisPatch
        $env:WINPASTE_CLOSE_HELPER = $previousCloseHelper
        $env:WINPASTE_REAL_GO = $previousRealGo
    }
} finally {
    Pop-Location
}

$hostExe = Join-Path $buildDir 'WinPaste.exe'
$engineDll = Join-Path $buildDir 'winpaste-engine.dll'
if (-not (Test-Path $hostExe)) { throw "Host executable not found: $hostExe" }
if (-not (Test-Path $engineDll)) { throw "Engine DLL not found: $engineDll" }
if (Test-Path $staleEngineExe) { Remove-Item -LiteralPath $staleEngineExe -Force }
# Keep the Go host as a normal PE. A UPX-packed Go image is unpacked into a
# huge writable image at startup, adding ~40 MB of idle memory. Only the much
# smaller engine DLL is compressed.

$setup = Get-ChildItem $distDir -Filter '*setup*.exe' -File -Recurse |
    Sort-Object LastWriteTime -Descending |
    Select-Object -First 1
if (-not $setup) { throw "No NSIS installer found under $distDir" }

Write-Host '==> 3/3 Packaging release artifacts...'
New-Item -ItemType Directory -Force -Path $outDir | Out-Null
$installerOut = Join-Path $outDir ("WinPaste_{0}_x64-setup.exe" -f $version)
$portableDir = Join-Path $outDir ("WinPaste_{0}_x64-portable" -f $version)
$portableZip = Join-Path $outDir ("WinPaste_{0}_x64-portable.zip" -f $version)
Copy-Item $setup.FullName $installerOut -Force
if (Test-Path $portableDir) {
    Remove-Item -LiteralPath $portableDir -Recurse -Force
}
New-Item -ItemType Directory -Force -Path $portableDir | Out-Null
# The installer lives in the same folder; it is a release artifact, not part
# of the portable layout.
Copy-Item (Join-Path $buildDir '*') $portableDir -Recurse -Force -Exclude 'winpaste-setup-*.exe'
Compress-Archive -Path (Join-Path $portableDir '*') -DestinationPath $portableZip -Force

Write-Host ''
Write-Host 'Release files:'
Write-Host "  $installerOut"
Write-Host "  $portableZip"
