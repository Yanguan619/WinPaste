!macro customInstall
  ; Versions before the in-process DLL engine also shipped these files. NSIS
  ; upgrades do not remove files that disappeared from the new manifest.
  DetailPrint "WinPaste: 清理旧版本残留文件..."
  Delete /REBOOTOK "$INSTDIR\winpaste-engine.exe"
  Delete /REBOOTOK "$INSTDIR\winpaste-ui.exe"
  Delete /REBOOTOK "$INSTDIR\winpaste-app.exe"
  Delete /REBOOTOK "$INSTDIR\winpaste-setup-*.exe"

  DetailPrint "WinPaste: 更新用户 PATH..."
  nsExec::ExecToStack /TIMEOUT=5000 '"$INSTDIR\WinPaste.exe" _install-path "$INSTDIR\bin"'
  Pop $0
  Pop $1
  StrCmp $0 "timeout" 0 +2
    DetailPrint "WinPaste: PATH update timed out"
  StrCmp $0 "0" +2
    DetailPrint "WinPaste: failed to add winpaste to PATH (exit $0)"
!macroend

!macro customUnInstall
  Delete /REBOOTOK "$INSTDIR\winpaste-engine.exe"
  Delete /REBOOTOK "$INSTDIR\winpaste-ui.exe"
  Delete /REBOOTOK "$INSTDIR\winpaste-app.exe"
  Delete /REBOOTOK "$INSTDIR\winpaste-setup-*.exe"

  DetailPrint "WinPaste: removing capture broker..."
  nsExec::ExecToStack /TIMEOUT=10000 '"$INSTDIR\WinPaste.exe" _capture-broker-uninstall'
  Pop $0
  Pop $1
  DetailPrint "WinPaste: removing PATH entry..."
  nsExec::ExecToStack /TIMEOUT=5000 '"$INSTDIR\WinPaste.exe" _uninstall-path "$INSTDIR\bin"'
  Pop $0
  Pop $1
!macroend
