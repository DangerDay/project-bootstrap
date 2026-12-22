@echo off
rem Launcher for the repository's installer on Windows. Git holds the checksums
rem (bin\SHA256SUMS), not the binaries: the first run downloads this machine's installer from the
rem GitHub release in bin\RELEASE, or builds it when that fails and Go is installed. Either way
rem it runs only when its hash is the one listed. The installer then fetches the skills' binaries
rem under the same rule.
rem
rem   agent-skills install --agent claude --user
rem   agent-skills install --agent codex --project path\to\project --dry-run
setlocal
set "HERE=%~dp0"
set "NAME=agent-skills-windows-amd64.exe"
if /i "%PROCESSOR_ARCHITECTURE%"=="ARM64" set "NAME=agent-skills-windows-arm64.exe"
set "BIN=%HERE%bin\%NAME%"
set "NEW=%HERE%bin\.new-%RANDOM%%RANDOM%.exe"
set "WANT="
for /f "usebackq tokens=1,2" %%A in ("%HERE%bin\SHA256SUMS") do if "%%B"=="%NAME%" set "WANT=%%A"
if not defined WANT goto :nobuild
call :matches "%BIN%"
if not errorlevel 1 goto :run

set "URL="
set /p URL=<"%HERE%bin\RELEASE"
for %%T in ("%URL%") do set "TAG=%%~nxT"
for /f "tokens=3,4 delims=/" %%A in ("%URL%") do set "SLUG=%%A/%%B"
echo agent-skills: downloading %NAME% (%TAG%) 1>&2
curl.exe -fsSL -o "%NEW%" "%URL%/%NAME%" 2>nul
if errorlevel 1 gh release download "%TAG%" -R "%SLUG%" -p "%NAME%" -O "%NEW%" --clobber 2>nul
if not exist "%NEW%" goto :build
call :matches "%NEW%"
if not errorlevel 1 goto :place
del "%NEW%"
echo agent-skills: the download's checksum is not the one in bin\SHA256SUMS; not running it. 1>&2
exit /b 2

:build
where go >nul 2>nul
if errorlevel 1 goto :failed
echo agent-skills: could not download it; building it with Go 1>&2
set /p GOVER=<"%HERE%tools\.go-version"
set "CGO_ENABLED=0"
set "GOFLAGS=-mod=vendor"
set "GOTOOLCHAIN=go%GOVER%"
pushd "%HERE%tools\cmd\agent-skills"
go build -trimpath -buildvcs=false "-ldflags=-s -w -buildid=" -o "%NEW%" . 1>&2
popd
if not exist "%NEW%" goto :failed
call :matches "%NEW%"
if not errorlevel 1 goto :place
del "%NEW%"
echo agent-skills: the build does not match bin\SHA256SUMS. If you changed tools\, run tools\build.ps1. 1>&2
exit /b 2

:place
move /y "%NEW%" "%BIN%" >nul
if errorlevel 1 exit /b 2
:run
endlocal & "%BIN%" %*
exit /b %ERRORLEVEL%

:failed
echo agent-skills: could not get %URL%/%NAME%. Check the network, or install Go and run this again. 1>&2
exit /b 2
:nobuild
echo agent-skills: there is no build for windows-%PROCESSOR_ARCHITECTURE% in %HERE%bin\SHA256SUMS. 1>&2
exit /b 2

:matches
if not exist "%~1" exit /b 1
certutil -hashfile "%~1" SHA256 2>nul | findstr /i /c:"%WANT%" >nul
exit /b %ERRORLEVEL%
