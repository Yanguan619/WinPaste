#Requires -Version 5.1
#
# Automated end-to-end regression for WinPaste. No human interaction and no
# input injection: every phase drives the real engine/host through its
# existing self-test hooks and asserts observable output.
#
# Phases:
#   1. engine   - standalone debug engine: IPC ready/caps, clipboard capture,
#                 hosted_show snapshot, search, settings get/set, graceful quit
#   2. panel    - real host + panel: WINPASTE_UI_SELFTEST=1 -> panel PNG
#   3. settings - real host + panel: WINPASTE_UI_SELFTEST=settings -> settings PNG
#   4. capture  - `WinPaste capture <process>` on a real window -> non-blank PNG
#   5. record   - WINPASTE_REC_SELFTEST -> MP4 + clipboard file; cancel -> no file
#
# All data (TEMP, APPDATA, LOCALAPPDATA, USERPROFILE) is redirected into a
# throw-away directory so real user state, single-instance locks and the
# recording folder are never touched. The clipboard is restored to its
# previous text at the end.
#
# Usage:
#   powershell -NoProfile -ExecutionPolicy Bypass -File scripts/e2e.ps1
#   powershell -NoProfile -ExecutionPolicy Bypass -File scripts/e2e.ps1 -SkipBuild
param(
    [string]$Exe,
    [string]$EngineExe,
    [switch]$SkipBuild,
    [switch]$KeepArtifacts,
    [int]$TimeoutSec = 60
)
$ErrorActionPreference = 'Stop'

$root = Split-Path -Parent $PSScriptRoot
if (-not $Exe) { $Exe = Join-Path $root 'ui\dist\windows-amd64\WinPaste.exe' }
if (-not $EngineExe) { $EngineExe = Join-Path $root 'target\debug\winpaste-app.exe' }
$script:CreatedRoots = New-Object System.Collections.Generic.List[string]

function Fail([string]$Message) {
    Write-Host ("FAIL: " + $Message) -ForegroundColor Red
    throw $Message
}

function Pass([string]$Message) {
    Write-Host ("PASS: " + $Message) -ForegroundColor Green
}

function Get-Sha256([string]$Path) {
    $sha = [System.Security.Cryptography.SHA256]::Create()
    $fs = [System.IO.File]::OpenRead($Path)
    try {
        return ([BitConverter]::ToString($sha.ComputeHash($fs))).Replace('-', '')
    } finally {
        $fs.Dispose()
        $sha.Dispose()
    }
}

function New-RunRoot([string]$Name) {
    $base = Join-Path ([IO.Path]::GetTempPath()) ("winpaste-e2e-" + [guid]::NewGuid().ToString('N'))
    $script:CreatedRoots.Add($base)
    $dir = Join-Path $base $Name
    foreach ($sub in 'temp', 'appdata', 'localappdata', 'userprofile', 'dumps') {
        New-Item -ItemType Directory -Force -Path (Join-Path $dir $sub) | Out-Null
    }
    return $dir
}

function Get-RunEnv([string]$RunRoot, [hashtable]$Extra = @{}) {
    $envMap = @{
        TEMP           = Join-Path $RunRoot 'temp'
        TMP            = Join-Path $RunRoot 'temp'
        APPDATA        = Join-Path $RunRoot 'appdata'
        LOCALAPPDATA   = Join-Path $RunRoot 'localappdata'
        USERPROFILE    = Join-Path $RunRoot 'userprofile'
        MYGO_ENV       = 'production'
        WINPASTE_DISABLE_CAPTURE_BROKER = '1'
    }
    foreach ($k in $Extra.Keys) { $envMap[$k] = $Extra[$k] }
    return $envMap
}

function Start-Isolated([string]$FilePath, [hashtable]$Env, [string]$RunRoot, [string]$Tag) {
    $outLog = Join-Path $RunRoot ("$Tag.out.log")
    $errLog = Join-Path $RunRoot ("$Tag.err.log")
    $saved = @{}
    foreach ($k in $Env.Keys) {
        $saved[$k] = [Environment]::GetEnvironmentVariable($k, 'Process')
        [Environment]::SetEnvironmentVariable($k, [string]$Env[$k], 'Process')
    }
    try {
        return Start-Process -FilePath $FilePath -PassThru -WorkingDirectory $root `
            -RedirectStandardOutput $outLog -RedirectStandardError $errLog
    } finally {
        foreach ($k in $saved.Keys) {
            [Environment]::SetEnvironmentVariable($k, $saved[$k], 'Process')
        }
    }
}

function Stop-Proc($Proc) {
    if ($null -eq $Proc) { return }
    try {
        if (-not $Proc.HasExited) {
            $Proc.Kill()
            [void]$Proc.WaitForExit(10000)
        }
    } catch {}
}

function Show-Logs([string]$RunRoot, [string]$Tag) {
    foreach ($name in "$Tag.err.log", "$Tag.out.log") {
        $p = Join-Path $RunRoot $name
        if (Test-Path -LiteralPath $p) {
            $text = Get-Content -LiteralPath $p -Raw -ErrorAction SilentlyContinue
            if ($text) { Write-Host ("--- " + $name + "`n" + $text.Trim()) }
        }
    }
    $engineLog = Join-Path $RunRoot 'appdata\com.winpaste.app\winpaste.log'
    if (Test-Path -LiteralPath $engineLog) {
        Write-Host ("--- winpaste.log`n" + (Get-Content -LiteralPath $engineLog -Tail 40 | Out-String))
    }
}

function Wait-File([string]$Path, $Proc, [int]$Seconds, [string]$Label) {
    $deadline = (Get-Date).AddSeconds($Seconds)
    while ((Get-Date) -lt $deadline) {
        if (Test-Path -LiteralPath $Path) { return }
        if ($null -ne $Proc -and $Proc.HasExited) {
            Fail "${Label}: process exited early (code $($Proc.ExitCode)) before $Path appeared"
        }
        Start-Sleep -Milliseconds 200
    }
    Fail "${Label}: timed out after ${Seconds}s waiting for $Path"
}

function Get-DumpCount([string]$ErrLog, [string]$ModePattern) {
    if (-not (Test-Path -LiteralPath $ErrLog)) { return 0 }
    $lines = Get-Content -LiteralPath $ErrLog -ErrorAction SilentlyContinue
    return @($lines | Where-Object { $_ -match 'panel: dumped' -and $_ -match [regex]::Escape($ModePattern) }).Count
}

function Wait-DumpLogged([string]$ErrLog, [string]$ModePattern, [int]$MinCount, $Proc, [int]$Seconds, [string]$Label) {
    $deadline = (Get-Date).AddSeconds($Seconds)
    while ((Get-Date) -lt $deadline) {
        if ((Get-DumpCount $ErrLog $ModePattern) -ge $MinCount) { return }
        if ($null -ne $Proc -and $Proc.HasExited) {
            Fail "${Label}: process exited early (code $($Proc.ExitCode)) before dumping $ModePattern"
        }
        Start-Sleep -Milliseconds 150
    }
    Fail "${Label}: timed out after ${Seconds}s waiting for panel dump $ModePattern"
}

function Assert-Png([string]$Path, [string]$Label, [int]$MinW = 200, [int]$MinH = 200, [int]$MinColors = 4) {
    if (-not (Test-Path -LiteralPath $Path)) { Fail "${Label}: missing $Path" }
    $bytes = [IO.File]::ReadAllBytes($Path)
    if ($bytes.Length -lt 1000) { Fail "${Label}: PNG is only $($bytes.Length) bytes" }
    $sig = 0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A
    for ($i = 0; $i -lt 8; $i++) {
        if ($bytes[$i] -ne $sig[$i]) { Fail "${Label}: $Path is not a PNG" }
    }
    Add-Type -AssemblyName System.Drawing
    $ms = New-Object System.IO.MemoryStream(, $bytes)
    $bmp = New-Object System.Drawing.Bitmap($ms)
    try {
        if ($bmp.Width -lt $MinW -or $bmp.Height -lt $MinH) {
            Fail "${Label}: unexpected size $($bmp.Width)x$($bmp.Height) (min ${MinW}x${MinH})"
        }
        $colors = New-Object 'System.Collections.Generic.HashSet[int]'
        $stepX = [Math]::Max(1, [int]($bmp.Width / 20))
        $stepY = [Math]::Max(1, [int]($bmp.Height / 20))
        for ($y = 0; $y -lt $bmp.Height; $y += $stepY) {
            for ($x = 0; $x -lt $bmp.Width; $x += $stepX) {
                [void]$colors.Add($bmp.GetPixel($x, $y).ToArgb())
            }
        }
        if ($colors.Count -lt $MinColors) {
            Fail "${Label}: image looks blank ($($colors.Count) distinct sampled colors)"
        }
        Pass "${Label}: $($bmp.Width)x$($bmp.Height), $($bytes.Length) bytes, $($colors.Count) sampled colors"
    } finally {
        $bmp.Dispose()
        $ms.Dispose()
    }
}

function Connect-Engine([string]$AddrFile, $Proc, [int]$Seconds) {
    Wait-File $AddrFile $Proc $Seconds 'engine ipc'
    $addr = (Get-Content -LiteralPath $AddrFile -Raw).Trim()
    if ($addr -notmatch '^127\.0\.0\.1:(\d+)$') { Fail "unexpected address file content: '$addr'" }
    $port = [int]$Matches[1]
    $tcp = New-Object System.Net.Sockets.TcpClient
    $tcp.Connect('127.0.0.1', $port)
    $tcp.ReceiveTimeout = 15000
    $stream = $tcp.GetStream()
    $reader = New-Object System.IO.StreamReader($stream, (New-Object System.Text.UTF8Encoding($false)), $false)
    $writer = New-Object System.IO.StreamWriter($stream, (New-Object System.Text.UTF8Encoding($false)))
    $writer.AutoFlush = $true
    return @{ Tcp = $tcp; Reader = $reader; Writer = $writer }
}

function Send-Msg($Conn, [hashtable]$Msg) {
    $Conn.Writer.WriteLine(($Msg | ConvertTo-Json -Compress))
}

function Read-Until($Conn, [string]$Type, [scriptblock]$Pred, [string]$Label) {
    for ($i = 0; $i -lt 400; $i++) {
        $line = $Conn.Reader.ReadLine()
        if ($null -eq $line) { Fail "${Label}: engine closed the connection while waiting for '$Type'" }
        $m = $line | ConvertFrom-Json
        if ($m.t -eq $Type) {
            if ($null -eq $Pred -or (& $Pred $m)) { return $m }
        }
    }
    Fail "${Label}: did not receive '$Type' within 400 messages"
}

function Test-Contains($Items, [string]$Needle) {
    foreach ($it in $Items) {
        if ($it.preview -and $it.preview.Contains($Needle)) { return $true }
        if ($it.content -and $it.content.Contains($Needle)) { return $true }
    }
    return $false
}

function Invoke-EnginePhase {
    Write-Host '==> Phase 1/5: engine IPC + clipboard + search + settings'
    $run = New-RunRoot 'engine'
    $marker = 'winpaste-e2e-' + [guid]::NewGuid().ToString('N')
    $addrFile = Join-Path $run 'temp\winpaste-ui.addr'
    $envMap = Get-RunEnv $run @{ WINPASTE_UI_NO_SPAWN = '1' }
    $proc = $null
    $conn = $null
    try {
        $proc = Start-Isolated $EngineExe $envMap $run 'engine'
        $conn = Connect-Engine $addrFile $proc $TimeoutSec
        Send-Msg $conn @{ t = 'ready' }
        $caps = Read-Until $conn 'caps' $null 'engine'
        if (-not $caps.clipboard) { Fail 'engine: caps.clipboard is false in the default build' }
        if (-not $caps.screen_capture) { Fail 'engine: caps.screen_capture is false in the default build' }
        Pass 'engine: ready -> caps (clipboard + screen_capture)'

        Set-Clipboard -Value $marker
        $found = $null
        for ($try = 0; $try -lt 15 -and $null -eq $found; $try++) {
            Start-Sleep -Milliseconds 800
            Send-Msg $conn @{ t = 'hosted_show' }
            $show = Read-Until $conn 'show' $null 'engine'
            if (Test-Contains $show.items $marker) { $found = $show }
        }
        if ($null -eq $found) { Fail "engine: clipboard marker '$marker' never appeared in the history snapshot" }
        Pass "engine: clipboard capture -> show snapshot (total=$($found.total))"

        Send-Msg $conn @{ t = 'search'; q = $marker; seq = 4242 }
        $upd = Read-Until $conn 'update' { param($m) $m.seq -eq 4242 } 'engine'
        if (-not (Test-Contains $upd.items $marker)) { Fail 'engine: search did not return the captured clipboard item' }
        Pass "engine: search returns the captured item ($($upd.items.Count) hit(s))"

        Send-Msg $conn @{ t = 'get_settings' }
        $settings = Read-Until $conn 'settings' $null 'engine'
        if (-not $settings.settings.'app.version') { Fail 'engine: settings snapshot has no app.version' }
        $wantPath = (Join-Path $run 'appdata\com.winpaste.app').TrimEnd('\')
        if ($settings.settings.'app.data_path' -ne $wantPath) {
            Fail "engine: app.data_path is '$($settings.settings.'app.data_path')', expected '$wantPath'"
        }
        Pass "engine: settings snapshot (version=$($settings.settings.'app.version'), isolated data dir)"

        Send-Msg $conn @{ t = 'set'; key = 'app.compact_mode'; value = 'true' }
        $changed = Read-Until $conn 'settings_changed' $null 'engine'
        if ($changed.settings.'app.compact_mode' -ne 'true') { Fail 'engine: set app.compact_mode=true was not persisted' }
        Pass 'engine: set app.compact_mode=true -> settings_changed'

        Send-Msg $conn @{ t = 'quit' }
        if (-not $proc.WaitForExit(15000)) { Fail 'engine: did not exit within 15s after quit' }
        Pass 'engine: quit exits cleanly'
    } catch {
        Show-Logs $run 'engine'
        throw
    } finally {
        if ($conn) { try { $conn.Reader.Dispose(); $conn.Writer.Dispose(); $conn.Tcp.Close() } catch {} }
        Stop-Proc $proc
    }
}

function Invoke-PanelPhase([string]$Mode, [string]$Name, [string]$OtherPng) {
    Write-Host ("==> Phase {0}: panel render ({1})" -f $Name, $Mode)
    $run = New-RunRoot $Name
    $png = Join-Path $run "dumps\$Name.png"
    $extra = @{
        WINPASTE_UI_SELFTEST = $Mode
        WINPASTE_UI_DUMP     = $png
        WINPASTE_UI_EXE      = $Exe
    }
    $proc = $null
    try {
        $proc = Start-Isolated $Exe (Get-RunEnv $run $extra) $run $Name
        $errLog = Join-Path $run "$Name.err.log"
        $expectMode = if ($Mode -eq 'settings') { 'mode="settings"' } else { 'mode=""' }
        Wait-File $png $proc $TimeoutSec "$Name selftest"
        Wait-DumpLogged $errLog $expectMode 1 $proc $TimeoutSec $Name
        Start-Sleep -Milliseconds 250
        Assert-Png $png "$Name panel"
        if ($Mode -eq '1') {
            # The panel started on an empty database. Copy a marker now: the
            # engine captures it and pushes an update while the panel is
            # visible, and the panel re-dumps on update.
            $emptyPng = Join-Path $run 'dumps\panel-empty.png'
            Copy-Item -LiteralPath $png -Destination $emptyPng
            $before = Get-DumpCount $errLog 'mode=""'
            $marker = 'winpaste-e2e-panel-' + [guid]::NewGuid().ToString('N')
            Set-Clipboard -Value $marker
            Wait-DumpLogged $errLog 'mode=""' ($before + 1) $proc $TimeoutSec "$Name clipboard item"
            Start-Sleep -Milliseconds 250
            Assert-Png $png "$Name panel with clipboard item"
            $hEmpty = Get-Sha256 $emptyPng
            $hItem = Get-Sha256 $png
            if ($hEmpty -eq $hItem) { Fail "$Name item render is identical to the empty render" }
            Pass "$Name re-rendered after a real clipboard copy"
        }
        if ($OtherPng) {
            $h1 = Get-Sha256 $png
            $h2 = Get-Sha256 $OtherPng
            if ($h1 -eq $h2) { Fail "$Name render is byte-identical to the other view" }
            Pass "$Name differs from the other view"
        }
    } catch {
        Show-Logs $run $Name
        throw
    } finally {
        Stop-Proc $proc
    }
    return $png
}

function Invoke-CapturePhase {
    Write-Host '==> Phase 4/5: CLI capture of a real window'
    $run = New-RunRoot 'capture'
    $png = Join-Path $run 'dumps\capture.png'
    $outFile = Join-Path $run 'dumps\capture.out.txt'
    $errFile = Join-Path $run 'dumps\capture.err.txt'
    $before = @{}
    Get-Process -Name notepad -ErrorAction SilentlyContinue | ForEach-Object { $before[$_.Id] = $true }
    $started = @()
    try {
        Start-Process -FilePath 'notepad.exe' | Out-Null
        $deadline = (Get-Date).AddSeconds(15)
        $note = $null
        while ((Get-Date) -lt $deadline -and $null -eq $note) {
            $note = Get-Process -Name notepad -ErrorAction SilentlyContinue |
                Where-Object { -not $before.ContainsKey($_.Id) -and $_.MainWindowHandle -ne 0 } |
                Select-Object -First 1
            if ($null -eq $note) { Start-Sleep -Milliseconds 300 }
        }
        if ($null -eq $note) { Fail 'capture: notepad window did not appear within 15s' }
        $started = Get-Process -Name notepad -ErrorAction SilentlyContinue |
            Where-Object { -not $before.ContainsKey($_.Id) }
        $cli = Start-Process -FilePath $Exe -ArgumentList @('capture', 'notepad', '--output', $png) `
            -Wait -PassThru -RedirectStandardOutput $outFile -RedirectStandardError $errFile
        if ($cli.ExitCode -ne 0) {
            $errText = if (Test-Path -LiteralPath $errFile) { Get-Content -LiteralPath $errFile -Raw } else { '' }
            Fail ("capture: exit code {0}: {1}" -f $cli.ExitCode, $errText)
        }
        if (-not (Test-Path -LiteralPath $png)) { Fail "capture: missing output $png" }
        $errText = if (Test-Path -LiteralPath $errFile) { Get-Content -LiteralPath $errFile -Raw } else { '' }
        if ($errText -and $errText -match 'entirely black') { Fail "capture: window captured as entirely black ($errText)" }
        Assert-Png $png 'capture' 200 120 2
    } finally {
        foreach ($p in $started) { Stop-Proc $p }
    }
}

function Wait-Mp4([string]$Dir, [int]$Seconds) {
    $deadline = (Get-Date).AddSeconds($Seconds)
    while ((Get-Date) -lt $deadline) {
        if (Test-Path -LiteralPath $Dir) {
            $f = Get-ChildItem -LiteralPath $Dir -Filter '*.mp4' -File -ErrorAction SilentlyContinue | Select-Object -First 1
            if ($f) {
                $size1 = $f.Length
                Start-Sleep -Milliseconds 300
                $f.Refresh()
                if ($f.Length -eq $size1) { return $f.FullName }
            }
        }
        Start-Sleep -Milliseconds 250
    }
    return $null
}

function Invoke-RecordPhase([string]$Action, [switch]$ExpectFile, [int]$Seconds = 3) {
    $label = if ($Action) { "record-$Action" } else { 'record' }
    Write-Host ("==> Phase 5/5: recording ({0})" -f $label)
    $run = New-RunRoot $label
    $spec = "0,0,320,240,$Seconds"
    if ($Action) { $spec = "$spec,$Action" }
    $extra = @{
        WINPASTE_UI_EXE      = $Exe
        WINPASTE_REC_SELFTEST = $spec
    }
    $proc = $null
    try {
        $proc = Start-Isolated $Exe (Get-RunEnv $run $extra) $run $label
        $outDir = Join-Path $run 'userprofile\Pictures\WinPaste'
        if ($ExpectFile) {
            $mp4 = Wait-Mp4 $outDir (15 + $Seconds)
            if ($null -eq $mp4) { Fail "${label}: no MP4 saved under $outDir" }
            $bytes = [IO.File]::ReadAllBytes($mp4)
            if ($bytes.Length -lt 10000) { Fail "${label}: MP4 is only $($bytes.Length) bytes" }
            if ([Text.Encoding]::ASCII.GetString($bytes, 4, 4) -ne 'ftyp') {
                Fail "${label}: $mp4 has no MP4 ftyp box"
            }
            Pass "${label}: saved MP4 ($($bytes.Length) bytes, ftyp ok)"
            $clipFiles = @(Get-Clipboard -Format FileDropList -ErrorAction SilentlyContinue)
            $match = $clipFiles | Where-Object { $_ -and (([IO.Path]::GetFullPath($_)).TrimEnd('\') -eq ([IO.Path]::GetFullPath($mp4)).TrimEnd('\')) }
            if (-not $match) { Fail "${label}: clipboard does not contain the saved recording ($($clipFiles -join '; '))" }
            Pass "${label}: saved recording copied to clipboard"
        } else {
            Start-Sleep -Seconds (4 + $Seconds)
            $files = @()
            if (Test-Path -LiteralPath $outDir) {
                $files = @(Get-ChildItem -LiteralPath $outDir -Filter '*.mp4' -File -ErrorAction SilentlyContinue)
            }
            if ($files.Count -ne 0) { Fail "${label}: cancelled recording still saved $($files[0].FullName)" }
            Pass "${label}: cancelled recording saved no file"
        }
    } catch {
        Show-Logs $run $label
        throw
    } finally {
        Stop-Proc $proc
    }
}

if (-not (Test-Path -LiteralPath $Exe)) {
    if ($SkipBuild) { Fail "missing $Exe (run scripts/build-release.ps1 -NoCompression first)" }
    Write-Host '==> Building release artifacts (NoCompression)...'
    & powershell -NoProfile -ExecutionPolicy Bypass -File (Join-Path $PSScriptRoot 'build-release.ps1') -NoCompression
    if ($LASTEXITCODE -ne 0) { Fail 'scripts/build-release.ps1 failed' }
}
if (-not (Test-Path -LiteralPath $Exe)) { Fail "missing $Exe after build" }
if (-not (Test-Path -LiteralPath $EngineExe)) {
    if ($SkipBuild) { Fail "missing $EngineExe (cargo build -p winpaste-app)" }
    Write-Host '==> Building debug engine binary...'
    & cargo build --manifest-path (Join-Path $root 'Cargo.toml') -p winpaste-app
    if ($LASTEXITCODE -ne 0) { Fail 'cargo build -p winpaste-app failed' }
}
if (-not (Test-Path -LiteralPath $EngineExe)) { Fail "missing $EngineExe after build" }

$savedClip = $null
$hasSavedClip = $false
try {
    $savedClip = Get-Clipboard -Raw -ErrorAction SilentlyContinue
    $hasSavedClip = ($null -ne $savedClip)
} catch {}

$base = $null
$startedAt = Get-Date
try {
    Invoke-EnginePhase
    $panelPng = Invoke-PanelPhase '1' 'panel' $null
    $settingsPng = Invoke-PanelPhase 'settings' 'settings' $panelPng
    Invoke-CapturePhase
    Invoke-RecordPhase '' -ExpectFile -Seconds 3
    Invoke-RecordPhase 'cancel' -Seconds 2
    $elapsed = [int]((Get-Date) - $startedAt).TotalSeconds
    Write-Host ("E2E PASS in {0}s" -f $elapsed) -ForegroundColor Green
    $exitCode = 0
} catch {
    Write-Host ("E2E FAILED: " + $_.Exception.Message) -ForegroundColor Red
    $exitCode = 1
} finally {
    if ($hasSavedClip) {
        try { Set-Clipboard -Value $savedClip } catch {}
    } else {
        try { Set-Clipboard -Value $null } catch {}
    }
    # Clean only the throw-away directories created by this run.
    if ($KeepArtifacts) {
        Write-Host ("artifacts kept: " + ($script:CreatedRoots -join ', '))
    } else {
        foreach ($dir in $script:CreatedRoots) {
            try { Remove-Item -LiteralPath $dir -Recurse -Force -ErrorAction SilentlyContinue } catch {}
        }
    }
}
exit $exitCode
