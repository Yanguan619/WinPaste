$ErrorActionPreference = 'Stop'

if ($args.Count -eq 0 -or $args[0] -ne 'build') {
    exit 0
}
if ($env:GOOS -and $env:GOOS -ne 'windows') {
    exit 0
}

$output = $null
for ($i = 1; $i -lt $args.Count; $i++) {
    $arg = [string]$args[$i]
    if ($arg -eq '-o' -and $i + 1 -lt $args.Count) {
        $output = [string]$args[$i + 1]
        break
    }
    if ($arg.StartsWith('-o=')) {
        $output = $arg.Substring(3)
        break
    }
}
if (-not $output -or -not $output.EndsWith('.exe', [StringComparison]::OrdinalIgnoreCase)) {
    exit 0
}
if (-not (Test-Path -LiteralPath $output -PathType Leaf)) {
    throw "go build output not found: $output"
}
if (-not $env:WINPASTE_UPX) {
    throw 'WINPASTE_UPX is not set'
}

& $env:WINPASTE_UPX -9 -q $output
if ($LASTEXITCODE -ne 0) {
    throw "UPX compression failed for $output (exit $LASTEXITCODE)"
}
