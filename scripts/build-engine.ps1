#Requires -Version 5.1
param(
    [ValidateSet('debug', 'release')]
    [string]$Profile = 'release',
    [string]$Features = 'clipboard,app-search,screen-capture',
    [switch]$NoUpx
)

$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
$manifest = Join-Path $root 'crates\winpaste-app\Cargo.toml'
$outDir = Join-Path $root ('target\' + $Profile)
$resourceDir = Join-Path $root 'ui\resources'
$engine = Join-Path $resourceDir 'winpaste-engine.dll'

# 产品构建默认带上三块能力；裁减版本传 -Features 子集，
# 例如 -Features clipboard,app-search。
$args = @('build', '--manifest-path', $manifest, '--no-default-features')
if ($Features) {
    $args += @('--features', $Features)
}
if ($Profile -eq 'release') {
    $args += '--release'
}

Push-Location $root
try {
    & cargo @args
    if ($LASTEXITCODE -ne 0) { throw "engine build failed (exit $LASTEXITCODE)" }
} finally {
    Pop-Location
}

New-Item -ItemType Directory -Force -Path $resourceDir | Out-Null
$staleExe = Join-Path $resourceDir 'winpaste-engine.exe'
if (Test-Path $staleExe) {
    Remove-Item -LiteralPath $staleExe -Force
}
Copy-Item (Join-Path $outDir 'winpaste_engine.dll') $engine -Force
if ($Profile -eq 'release' -and -not $NoUpx) {
    $upx = Get-Command upx -ErrorAction SilentlyContinue
    if ($upx) {
        & $upx.Source -9 -q $engine
        if ($LASTEXITCODE -ne 0) { throw "engine UPX compression failed (exit $LASTEXITCODE)" }
    } else {
        Write-Host 'UPX not found; engine DLL stays uncompressed'
    }
}
Write-Host "Engine ready: $engine"
