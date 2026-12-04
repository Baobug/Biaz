@echo off
chcp 65001 >nul
setlocal
cd /d "%~dp0"
powershell -NoProfile -ExecutionPolicy Bypass -File "%~dp0scripts\start.ps1" %*
set "BAIZ_EXIT=%ERRORLEVEL%"
if not "%BAIZ_EXIT%"=="0" pause
exit /b %BAIZ_EXIT%
