@echo off
chcp 65001 >nul
setlocal
cd /d "%~dp0"
if not exist "%~dp0baiz.exe" (
  echo Baiz executable is missing. Extract the complete release package first.
  pause
  exit /b 1
)
"%~dp0baiz.exe" -open %*
if errorlevel 1 pause
