@echo off
cd /d "%~dp0"
taskkill /im Regal.exe /f >nul 2>&1
go build -trimpath -ldflags="-s -w -H=windowsgui" -o Regal.exe .
if errorlevel 1 (pause & exit /b 1)
start "" Regal.exe
