#Requires -Version 5.1
#
# Single local gate entry for WinPaste. Mirrors what CI runs and can be run
# fully on this machine (no cloud runner required):
#
#   fast  - static checks + unit suites (Rust 0 warnings/test, Go vet/test
#           including the proto sync guard). Used by the pre-commit hook.
#   full  - fast + Rust feature matrix + noscreencapture Go + release build +
#           scripts/e2e.ps1 end-to-end regression. Used before push/merge/release.
#
# Each step prints its duration and result, and the run is recorded under
# artifacts/verify/ with the current commit SHA and dirty state.
#
# Usage:
#   powershell -NoProfile -ExecutionPolicy Bypass -File scripts/local-ci.ps1 -Mode fast
#   powershell -NoProfile -ExecutionPolicy Bypass -File scripts/local-ci.ps1 -Mode full
param(
    [ValidateSet('fast', 'full')]
    [string]$Mode = 'fast'
)
$ErrorActionPreference = 'Continue'
$root = Split-Path -Parent $PSScriptRoot
Set-Location $root

$results = New-Object System.Collections.Generic.List[object]
$skipped = New-Object System.Collections.Generic.List[object]
$startedAt = Get-Date

$sha = (& git rev-parse HEAD 2>$null)
if ($LASTEXITCODE -ne 0) { $sha = 'unknown' }
$dirty = [bool](& git status --porcelain 2>$null)

function New-Step([string]$Name, [string]$Command, [scriptblock]$Body) {
    return @{ Name = $Name; Command = $Command; Body = $Body }
}

$steps = New-Object System.Collections.Generic.List[object]

$steps.Add((New-Step 'rust-check' 'cargo check --workspace --all-targets (RUSTFLAGS=-D warnings)' {
    $env:RUSTFLAGS = '-D warnings'
    try {
        & cargo check --workspace --all-targets
        $global:LASTEXITCODE = $LASTEXITCODE
    } finally {
        Remove-Item Env:RUSTFLAGS -ErrorAction SilentlyContinue
    }
}))

$steps.Add((New-Step 'rust-test' 'cargo test --workspace --all-features' {
    & cargo test --workspace --all-features
    $global:LASTEXITCODE = $LASTEXITCODE
}))

$steps.Add((New-Step 'go-vet' 'cd ui && go vet ./...' {
    Push-Location (Join-Path $root 'ui')
    try {
        & go vet ./...
        $code = $LASTEXITCODE
    } finally { Pop-Location }
    $global:LASTEXITCODE = $code
}))

$steps.Add((New-Step 'go-test' 'cd ui && go test -count=1 ./...' {
    Push-Location (Join-Path $root 'ui')
    try {
        & go test -count=1 ./...
        $code = $LASTEXITCODE
    } finally { Pop-Location }
    $global:LASTEXITCODE = $code
}))

if ($Mode -eq 'full') {
    $steps.Add((New-Step 'rust-features' 'cargo check -p winpaste-app --no-default-features --features <each combo> --all-targets' {
        $env:RUSTFLAGS = '-D warnings'
        $fail = 0
        try {
            $combos = @('clipboard', 'app-search', 'screen-capture',
                'clipboard,app-search', 'clipboard,screen-capture', 'app-search,screen-capture', '')
            foreach ($c in $combos) {
                $label = if ($c) { $c } else { '<none>' }
                Write-Host ("    feature combo: {0}" -f $label)
                $cargoArgs = @('check', '-p', 'winpaste-app', '--no-default-features')
                if ($c) { $cargoArgs += @('--features', $c) }
                $cargoArgs += '--all-targets'
                & cargo @cargoArgs
                if ($LASTEXITCODE -ne 0) { $fail = 1 }
            }
        } finally {
            Remove-Item Env:RUSTFLAGS -ErrorAction SilentlyContinue
        }
        $global:LASTEXITCODE = $fail
    }))

    $steps.Add((New-Step 'go-noscreencapture' 'cd ui && go build -tags noscreencapture ./... && go test -tags noscreencapture -count=1 ./...' {
        Push-Location (Join-Path $root 'ui')
        try {
            & go build -tags noscreencapture ./...
            $code = $LASTEXITCODE
            if ($code -eq 0) {
                & go test -tags noscreencapture -count=1 ./...
                $code = $LASTEXITCODE
            }
        } finally { Pop-Location }
        $global:LASTEXITCODE = $code
    }))

    if (Get-Command gcc -ErrorAction SilentlyContinue) {
        $steps.Add((New-Step 'go-race' 'cd ui && go test -race -count=1 ./...' {
            Push-Location (Join-Path $root 'ui')
            try {
                & go test -race -count=1 ./...
                $code = $LASTEXITCODE
            } finally { Pop-Location }
            $global:LASTEXITCODE = $code
        }))
    } else {
        $skipped.Add([pscustomobject]@{
            Name   = 'go-race'
            Reason = 'gcc not found (CGO unavailable on this machine)'
        })
    }

    $steps.Add((New-Step 'release-build' 'scripts/build-release.ps1' {
        & powershell -NoProfile -ExecutionPolicy Bypass -File (Join-Path $root 'scripts\build-release.ps1')
        $global:LASTEXITCODE = $LASTEXITCODE
    }))

    $steps.Add((New-Step 'e2e' 'scripts/e2e.ps1' {
        & powershell -NoProfile -ExecutionPolicy Bypass -File (Join-Path $root 'scripts\e2e.ps1')
        $global:LASTEXITCODE = $LASTEXITCODE
    }))
}

$total = $steps.Count
$index = 0
foreach ($step in $steps) {
    $index++
    Write-Host ''
    Write-Host ("[{0}/{1}] {2}: {3}" -f $index, $total, $step.Name, $step.Command)
    $sw = [System.Diagnostics.Stopwatch]::StartNew()
    $global:LASTEXITCODE = 0
    $code = 0
    try {
        & $step.Body
        if ($null -ne $LASTEXITCODE) { $code = [int]$LASTEXITCODE }
    } catch {
        Write-Host ("    error: " + $_.Exception.Message) -ForegroundColor Red
        $code = 1
    }
    $sw.Stop()
    $status = if ($code -eq 0) { 'PASS' } else { 'FAIL' }
    $color = if ($code -eq 0) { 'Green' } else { 'Red' }
    Write-Host ("    {0} ({1:N1}s)" -f $status, $sw.Elapsed.TotalSeconds) -ForegroundColor $color
    $results.Add([pscustomobject]@{
        Name    = $step.Name
        Command = $step.Command
        Exit    = $code
        Seconds = [math]::Round($sw.Elapsed.TotalSeconds, 1)
        Status  = $status
    })
}

$failed = @($results | Where-Object { $_.Status -ne 'PASS' })
$overall = if ($failed.Count -eq 0) { 'PASS' } else { 'FAIL' }
$finishedAt = Get-Date
$totalSeconds = [math]::Round(($finishedAt - $startedAt).TotalSeconds, 1)

Write-Host ''
Write-Host '================ local-ci summary ================'
foreach ($r in $results) {
    Write-Host ("{0,-20} {1,-5} {2,7:N1}s  exit={3}" -f $r.Name, $r.Status, $r.Seconds, $r.Exit)
}
foreach ($s in $skipped) {
    Write-Host ("{0,-20} SKIP  {1}" -f $s.Name, $s.Reason)
}
Write-Host ("mode={0} commit={1} dirty={2} result={3} in {4:N1}s" -f $Mode, "$sha".Trim(), $dirty, $overall, $totalSeconds)

$verifyDir = Join-Path $root 'artifacts\verify'
New-Item -ItemType Directory -Force -Path $verifyDir | Out-Null
$stamp = $finishedAt.ToString('yyyyMMdd-HHmmss')
$recordPath = Join-Path $verifyDir ("local-ci-{0}-{1}.md" -f $Mode, $stamp)
$lines = New-Object System.Collections.Generic.List[string]
$lines.Add("# Local gate record")
$lines.Add('')
$lines.Add("- mode: $Mode")
$lines.Add("- commit: $("$sha".Trim())")
$lines.Add("- dirty: $dirty")
$lines.Add("- started: $($startedAt.ToString('yyyy-MM-dd HH:mm:ss'))")
$lines.Add("- finished: $($finishedAt.ToString('yyyy-MM-dd HH:mm:ss'))")
$lines.Add("- duration: ${totalSeconds}s")
$lines.Add("- result: $overall")
$lines.Add('')
$lines.Add('| Step | Command | Result | Exit | Seconds |')
$lines.Add('| --- | --- | --- | --- | --- |')
foreach ($r in $results) {
    $lines.Add(("| {0} | ``{1}`` | {2} | {3} | {4} |" -f $r.Name, $r.Command, $r.Status, $r.Exit, $r.Seconds))
}
if ($skipped.Count -gt 0) {
    $lines.Add('')
    $lines.Add('## Skipped')
    foreach ($s in $skipped) {
        $lines.Add(("- {0}: {1}" -f $s.Name, $s.Reason))
    }
}
Set-Content -LiteralPath $recordPath -Value ($lines -join "`n") -Encoding UTF8
Write-Host ("record: " + $recordPath)

if ($overall -ne 'PASS') { exit 1 }
exit 0
