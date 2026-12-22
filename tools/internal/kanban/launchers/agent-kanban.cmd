@echo off
rem Project launcher for agent-kanban, written by "agent-kanban init". Works from cmd.exe and
rem PowerShell. Finds the skill's binary for this platform and runs it. Arguments pass through.
rem
rem Lookup, first hit wins:
rem   1. %AGENT_KANBAN_BIN%                                 an explicit binary
rem   2. <project>\.claude\skills\agent-kanban\bin          skill installed into this project
rem      <project>\.agents\skills\agent-kanban\bin
rem   3. %CLAUDE_CONFIG_DIR% or %USERPROFILE%\.claude, %USERPROFILE%\.agents, %CODEX_HOME% or
rem      %USERPROFILE%\.codex                                personal installs
rem On ARM64 the amd64 binary is a fallback.
setlocal
set "HERE=%~dp0"
for %%I in ("%HERE%..") do set "PROJECT=%%~fI"

if defined AGENT_KANBAN_BIN goto :explicit

set "NAMES=agent-kanban-windows-amd64.exe"
if /i "%PROCESSOR_ARCHITECTURE%"=="ARM64" set "NAMES=agent-kanban-windows-arm64.exe agent-kanban-windows-amd64.exe"
set "CLAUDE_HOME=%CLAUDE_CONFIG_DIR%"
if not defined CLAUDE_HOME set "CLAUDE_HOME=%USERPROFILE%\.claude"
set "CODEX_DIR=%CODEX_HOME%"
if not defined CODEX_DIR set "CODEX_DIR=%USERPROFILE%\.codex"

set "BIN="
call :try "%PROJECT%\.claude\skills\agent-kanban"
call :try "%PROJECT%\.agents\skills\agent-kanban"
call :try "%CLAUDE_HOME%\skills\agent-kanban"
call :try "%USERPROFILE%\.agents\skills\agent-kanban"
call :try "%CODEX_DIR%\skills\agent-kanban"
if defined BIN goto :run

echo agent-kanban: no binary for windows-%PROCESSOR_ARCHITECTURE%. Looked for %NAMES% in the bin\ folder of: 1>&2
echo   %PROJECT%\.claude\skills\agent-kanban 1>&2
echo   %PROJECT%\.agents\skills\agent-kanban 1>&2
echo   %CLAUDE_HOME%\skills\agent-kanban 1>&2
echo   %USERPROFILE%\.agents\skills\agent-kanban 1>&2
echo   %CODEX_DIR%\skills\agent-kanban 1>&2
echo Install the agent-kanban skill (agent-skills install --agent claude or codex --user --skill agent-kanban), 1>&2
echo or set AGENT_KANBAN_BIN to a binary. 1>&2
exit /b 2

:explicit
if not exist "%AGENT_KANBAN_BIN%" goto :badbin
"%AGENT_KANBAN_BIN%" %*
exit /b %ERRORLEVEL%

:badbin
echo agent-kanban: AGENT_KANBAN_BIN is set but is not a file: %AGENT_KANBAN_BIN% 1>&2
exit /b 2

:run
"%BIN%" %*
exit /b %ERRORLEVEL%

:try
if defined BIN exit /b 0
for %%N in (%NAMES%) do if not defined BIN if exist "%~1\bin\%%N" set "BIN=%~1\bin\%%N"
exit /b 0
