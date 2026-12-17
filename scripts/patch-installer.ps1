param(
    [Parameter(Mandatory = $true)][string]$Source,
    [Parameter(Mandatory = $true)][string]$Destination,
    [Parameter(Mandatory = $true)][string]$Helper
)
$ErrorActionPreference = 'Stop'

if (-not (Test-Path -LiteralPath $Helper -PathType Leaf)) {
    throw "Installer helper not found: $Helper"
}

$text = [IO.File]::ReadAllText($Source)
$escapedHelper = $Helper.Replace('$', '$$').Replace('"', '$\"')
$template = @'
Function __NAME__
  Exch $0
  Push $1
  Push $2
  IfFileExists "$0\WinPaste.exe" 0 done
  InitPluginsDir
  File /oname=$PLUGINSDIR\WinPasteCloseApp.exe "__HELPER__"
  nsExec::ExecToStack '"$PLUGINSDIR\WinPasteCloseApp.exe" close "$0"'
  Pop $1
  Pop $2
  StrCmp $1 "0" done
  MessageBox MB_OK|MB_ICONSTOP "WinPaste is still running. Quit it, then try again." /SD IDOK
  SetErrorLevel 2
  Quit
  done:
  Pop $2
  Pop $1
  Pop $0
FunctionEnd
'@

foreach ($name in @('CloseApp', 'un.CloseApp')) {
    $block = $template.Replace('__NAME__', $name).Replace('__HELPER__', $escapedHelper)
    $pattern = '(?ms)^Function ' + [regex]::Escape($name) + '\r?\n.*?^FunctionEnd[ \t]*(?:\r?\n|$)'
    $rx = [regex]::new($pattern, [Text.RegularExpressions.RegexOptions]::Multiline)
    if (-not $rx.IsMatch($text)) {
        throw "Generated NSIS function not found: $name"
    }
    $replacement = ($block + "`r`n").Replace('$', '$$')
    $text = $rx.Replace($text, $replacement, 1)
}

$utf8 = New-Object System.Text.UTF8Encoding($false)
[IO.File]::WriteAllText($Destination, $text, $utf8)
