@echo off
rem agent-kanban launcher for Windows (cmd.exe and PowerShell). Runs the prebuilt binary in the
rem bin\ folder next to this launcher. On ARM64 the amd64 binary is a fallback.
rem All arguments pass through. Start with: agent-kanban init
setlocal
set "HERE=%~dp0"
set "BIN="
if exist "%HERE%bin\agent-kanban-windows-amd64.exe" set "BIN=%HERE%bin\agent-kanban-windows-amd64.exe"
if /i "%PROCESSOR_ARCHITECTURE%"=="ARM64" if exist "%HERE%bin\agent-kanban-windows-arm64.exe" set "BIN=%HERE%bin\agent-kanban-windows-arm64.exe"
if defined BIN goto :run

echo agent-kanban: no binary for windows-%PROCESSOR_ARCHITECTURE%. Looked in %HERE%bin\ 1>&2
echo Reinstall the agent-kanban skill, or build it with tools\build.ps1. 1>&2
exit /b 2

:run
"%BIN%" %*
exit /b %ERRORLEVEL%
