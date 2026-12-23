@echo off
rem scaffold-audit launcher for Windows. Runs the matching prebuilt binary; nothing is
rem interpreted and nothing needs installing.
rem
rem One launcher and one binary serve Claude Code and Codex. The client is the project folder this
rem launcher is in (.claude or .codex), else the "client" file beside it (an installed skill),
rem else SCAFFOLD_AUDIT_CLIENT, else claude. The binary is told through that variable.
rem
rem Binary lookup, in order (first hit wins):
rem   1. bin\ next to this launcher     a project that committed the binary, e.g. for CI
rem   2. the skill installed into this project: ..\skills (Claude), ..\..\.agents\skills (Codex)
rem   3. the skill installed for the user: CLAUDE_CONFIG_DIR or .claude, then .agents (Claude);
rem      .agents, then CODEX_HOME or .codex (Codex), under the user profile
rem Codex projects may hold the binary under its older name, codex-audit-*.
rem On ARM64 the amd64 binary is a fallback (Windows on ARM runs it).
rem
rem When this launcher lives at <project>\.claude or .codex\scaffold-audit\, it audits that project,
rem whatever the working directory, unless you pass --root yourself or ask for selftest.
rem All arguments pass through: the audit ([--root DIR] [--quiet]) or a subcommand: selftest,
rem secrets [--stdin], worktrees, worktrees new, knowledge, knowledge learn, land, sweep,
rem knowledge diff, knowledge reviewed, scaffold-commit, migrate, init, render, hooks install,
rem probe, fresh-clone, or check. Each prints its own usage.
setlocal
set "HERE=%~dp0"
for %%I in ("%HERE%..") do set "PARENT=%%~nxI"
for %%I in ("%HERE%..\..") do set "PROJECT=%%~fI"
set "ROOTARGS="
set "CLIENT="
if /i "%PARENT%"==".claude" set "CLIENT=claude"
if /i "%PARENT%"==".codex" set "CLIENT=codex"
if defined CLIENT set "ROOTARGS=--root "%PROJECT%""
if not defined CLIENT if exist "%HERE%client" set /p CLIENT=<"%HERE%client"
if not defined CLIENT set "CLIENT=%SCAFFOLD_AUDIT_CLIENT%"
if /i not "%CLIENT%"=="codex" set "CLIENT=claude"
set "SCAFFOLD_AUDIT_CLIENT=%CLIENT%"

set "SKILL=skills\project-bootstrap\audit\bin"
if /i "%CLIENT%"=="codex" goto :codex
set "NAMES=scaffold-audit-windows-amd64.exe"
if /i "%PROCESSOR_ARCHITECTURE%"=="ARM64" set "NAMES=scaffold-audit-windows-arm64.exe scaffold-audit-windows-amd64.exe"
set "DIR2=%HERE%..\%SKILL%"
set "DIR3=%CLAUDE_CONFIG_DIR%\%SKILL%"
if "%CLAUDE_CONFIG_DIR%"=="" set "DIR3=%USERPROFILE%\.claude\%SKILL%"
set "DIR4=%USERPROFILE%\.agents\%SKILL%"
goto :located
:codex
set "NAMES=scaffold-audit-windows-amd64.exe codex-audit-windows-amd64.exe"
if /i "%PROCESSOR_ARCHITECTURE%"=="ARM64" set "NAMES=scaffold-audit-windows-arm64.exe codex-audit-windows-arm64.exe %NAMES%"
set "DIR2=%HERE%..\..\.agents\%SKILL%"
set "DIR3=%USERPROFILE%\.agents\%SKILL%"
set "DIR4=%CODEX_HOME%\%SKILL%"
if "%CODEX_HOME%"=="" set "DIR4=%USERPROFILE%\.codex\%SKILL%"
:located
echo %*| findstr /i /c:"--root" /c:"-root" /c:"selftest" >nul && set "ROOTARGS="

rem NEED: the landing command about to run, which a committed binary may predate. Each
rem candidate binary is asked for it (capabilities); one that lacks it is skipped.
set "NEED="
set "FIRST="
set "SECOND="
call :words %*
for %%C in (land sweep scaffold-commit migrate init render probe fresh-clone check) do if /i "%FIRST%"=="%%C" set "NEED=%%C"
if /i "%FIRST%"=="worktrees" if /i "%SECOND%"=="new" set "NEED=worktrees-new"
if /i "%FIRST%"=="hooks" if /i "%SECOND%"=="install" set "NEED=hooks-install"
if /i "%FIRST%"=="knowledge" for %%S in (learn diff reviewed) do if /i "%SECOND%"=="%%S" set "NEED=knowledge-%%S"

set "BIN="
set "STALE="
for %%D in ("%HERE%bin" "%DIR2%" "%DIR3%" "%DIR4%") do (
  for %%N in (%NAMES%) do (
    if not defined BIN if exist "%%~D\%%~N" call :try "%%~D" "%%~N"
  )
)
if defined BIN goto :run
rem Exit 2 from a hook tells the client to keep the agent running, so the check hook fails with 1.
set "CANNOT=2"
if "%NEED%"=="check" echo %*| findstr /c:"--hook" >nul && set "CANNOT=1"
if defined STALE (
  echo scaffold-audit: the binary in %STALE% predates "%NEED%"; run the project-bootstrap skill's migrate to refresh %HERE%bin, or remove that bin\ ^(REPAIR^) 1>&2
  exit /b %CANNOT%
)

echo scaffold-audit: no binary for windows-%PROCESSOR_ARCHITECTURE%. Looked for %NAMES% in: 1>&2
echo   %HERE%bin\ 1>&2
echo   %DIR2%\ 1>&2
echo   %DIR3%\ 1>&2
echo   %DIR4%\ 1>&2
echo Install the project-bootstrap skill, which downloads the binaries from its release. A project 1>&2
echo whose CI runs this audit can commit that binary to bin\ beside its own copy of this launcher. 1>&2
echo In a checkout of the skill's repository, build them with tools\build.ps1. 1>&2
exit /b %CANNOT%

:run
"%BIN%" %ROOTARGS% %*
exit /b %ERRORLEVEL%

:try
if not defined NEED (
  set "BIN=%~1\%~2"
  goto :eof
)
"%~1\%~2" capabilities 2>nul | findstr /b /c:"%NEED%" >nul
if errorlevel 1 (
  if not defined STALE set "STALE=%~1"
  goto :eof
)
set "BIN=%~1\%~2"
goto :eof

:words
if "%~1"=="" goto :eof
if /i "%~1"=="--root" (
  shift
  shift
  goto :words
)
set "ARG=%~1"
if "%ARG:~0,1%"=="-" (
  shift
  goto :words
)
if not defined FIRST (
  set "FIRST=%~1"
  shift
  goto :words
)
if not defined SECOND set "SECOND=%~1"
goto :eof
