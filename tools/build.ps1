# Cross-compile the repository's tooling for every platform. Windows PowerShell 5.1 or 7.
#
#   powershell -ExecutionPolicy Bypass -File tools\build.ps1
#
# Same outputs and the same reproducibility rules as tools/build.sh; see that file. Set $env:GO
# to a specific go.exe to build with a toolchain that is not on PATH.
$ErrorActionPreference = 'Stop'
$tools = $PSScriptRoot
$repo = Split-Path -Parent $tools
$go = if ($env:GO) { $env:GO } else { 'go' }
$want = (Get-Content -LiteralPath (Join-Path $tools '.go-version') -Raw).Trim()
if (-not (Get-Command $go -ErrorAction SilentlyContinue)) {
    [Console]::Error.WriteLine("build: no Go toolchain found (looked for '$go'). Install Go $want or set `$env:GO to go.exe.")
    exit 2
}
if (-not (Test-Path (Join-Path $tools 'vendor'))) {
    [Console]::Error.WriteLine('build: tools/vendor is missing; run "go mod vendor" in tools/ (the audits use vendored TOML and YAML parsers).')
    exit 2
}
$have = ((& $go version) -replace '^go version go([0-9.]+).*$', '$1')
if ($have -ne $want) {
    [Console]::Error.WriteLine(("build: Go {0} is the pinned version (tools/.go-version); this is {1}. The bytes would differ from the released binaries." -f $want, $have))
    exit 2
}

$targets = @('windows/amd64', 'windows/arm64', 'darwin/amd64', 'darwin/arm64', 'linux/amd64', 'linux/arm64')
function Build-Tool([string]$Name, [string]$Source, [string]$Out) {
    New-Item -ItemType Directory -Force -Path $Out | Out-Null
    foreach ($target in $targets) {
        $os, $arch = $target.Split('/')
        $ext = if ($os -eq 'windows') { '.exe' } else { '' }
        Write-Host "building $Name $os/$arch"
        $env:CGO_ENABLED = '0'; $env:GOOS = $os; $env:GOARCH = $arch; $env:GOTOOLCHAIN = 'local'; $env:GOFLAGS = '-mod=vendor'
        Push-Location $Source
        # -buildvcs=false: without it Go stamps the git revision and dirty flag into every binary.
        try { & $go build -trimpath -buildvcs=false '-ldflags=-s -w -buildid=' -o (Join-Path $Out "$Name-$os-$arch$ext") . ; if ($LASTEXITCODE -ne 0) { throw "go build failed for $target" } }
        finally { Pop-Location }
    }
    $sums = Get-ChildItem -LiteralPath $Out -Filter "$Name-*" | Sort-Object Name | ForEach-Object {
        '{0}  {1}' -f (Get-FileHash -Algorithm SHA256 -LiteralPath $_.FullName).Hash.ToLower(), $_.Name
    }
    [System.IO.File]::WriteAllText((Join-Path $Out 'SHA256SUMS'), (($sums -join "`n") + "`n"), (New-Object System.Text.UTF8Encoding($false)))
}
$saved = @{}
foreach ($name in 'GOOS', 'GOARCH', 'CGO_ENABLED', 'GOFLAGS', 'GOTOOLCHAIN') { $saved[$name] = [Environment]::GetEnvironmentVariable($name) }
try {
    Build-Tool 'scaffold-audit' (Join-Path $tools 'cmd\scaffold-audit') (Join-Path $repo 'project-bootstrap\audit\bin')
    Build-Tool 'agent-skills' (Join-Path $tools 'cmd\agent-skills') (Join-Path $repo 'bin')
    Build-Tool 'agent-kanban' (Join-Path $tools 'cmd\agent-kanban') (Join-Path $repo 'agent-kanban\bin')
} finally {
    # Leave the caller's session exactly as found, whether dot-sourced or run with -File.
    foreach ($name in $saved.Keys) { [Environment]::SetEnvironmentVariable($name, $saved[$name]) }
}
Write-Host 'done'
