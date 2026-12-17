@echo off
setlocal
if not defined WINPASTE_REAL_MAKENSIS exit /b 1
if not defined WINPASTE_NSIS_PATCH exit /b 1
if not defined WINPASTE_CLOSE_HELPER exit /b 1

set "PATCHED=%TEMP%\winpaste-installer-%RANDOM%-%RANDOM%.nsi"
"%SystemRoot%\System32\WindowsPowerShell\v1.0\powershell.exe" -NoProfile -NonInteractive -ExecutionPolicy Bypass -File "%WINPASTE_NSIS_PATCH%" -Source "%~2" -Destination "%PATCHED%" -Helper "%WINPASTE_CLOSE_HELPER%"
if errorlevel 1 exit /b 1

"%WINPASTE_REAL_MAKENSIS%" -V2 "%PATCHED%"
set "RC=%ERRORLEVEL%"
del /q "%PATCHED%" >nul 2>&1
exit /b %RC%
