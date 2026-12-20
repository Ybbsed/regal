@echo off
cd /d "%~dp0"
go build -trimpath -ldflags="-s -w -H=windowsgui" -o Regal.exe .
if errorlevel 1 (
    echo.
    echo Build fehlgeschlagen. Falls die lokale Regal.exe noch laeuft, bitte kurz ueber das Tray-Icon beenden.
    pause
    exit /b 1
)
start "" Regal.exe
