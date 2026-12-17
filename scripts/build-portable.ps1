$ErrorActionPreference = 'Stop'
$root = Split-Path -Parent $PSScriptRoot
$src = Join-Path $root 'ui\dist\windows-amd64'
$out = Join-Path $root 'artifacts\portable'
$zip = Join-Path $root 'artifacts\portable.zip'

if (-not (Test-Path (Join-Path $src 'WinPaste.exe'))) {
    throw "Run 'mygo build' in ui/ first: $src is empty"
}
if (Test-Path $out) {
    Remove-Item -LiteralPath $out -Recurse -Force
}
New-Item -ItemType Directory -Force -Path $out | Out-Null
Copy-Item (Join-Path $src '*') $out -Recurse -Force -Exclude 'winpaste-setup-*.exe'

Compress-Archive -Path (Join-Path $out '*') -DestinationPath $zip -Force
Write-Host "Portable build complete. Output: $out"
Write-Host "Portable archive: $zip"
