@echo off
setlocal
if not defined WINPASTE_REAL_GO exit /b 1

"%WINPASTE_REAL_GO%" %*
set "RC=%ERRORLEVEL%"
if not "%RC%"=="0" exit /b %RC%
if not defined WINPASTE_GO_COMPRESS exit /b 0

"%SystemRoot%\System32\WindowsPowerShell\v1.0\powershell.exe" -NoProfile -NonInteractive -ExecutionPolicy Bypass -File "%WINPASTE_GO_COMPRESS%" %*
exit /b %ERRORLEVEL%
