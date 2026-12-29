@echo off
rem Double-click to open the dashboard. Hyper-V needs administrator rights, hence the prompt.
cd /d "%~dp0"
net session >nul 2>&1
if errorlevel 1 (
  powershell -NoProfile -Command "Start-Process -Verb RunAs -FilePath '%~f0'"
  exit /b
)
chcp 65001 >nul
title VPS Control
if not exist node_modules call npm install || goto :failed
if not exist web\dist\index.html call npm run build || goto :failed
if not exist data\config.json node scripts\setup.ts || goto :failed
curl -s -o nul http://localhost:8787 && (explorer "http://localhost:8787" & exit /b)
start "" /b cmd /c "ping -n 3 127.0.0.1 >nul & explorer http://localhost:8787"
node server\main.ts
:failed
echo.
pause
