[CmdletBinding()]
param(
    [ValidateSet('Full', 'Baseline', 'Check')]
    [string]$Suite = 'Full',
    [string]$Scratch = '.\tmp\r01-09'
)

$ErrorActionPreference = 'Stop'
Set-Location -LiteralPath (Join-Path $PSScriptRoot '..\..')
$work = [System.IO.Path]::GetFullPath($Scratch, (Get-Location).Path)
[System.IO.Directory]::CreateDirectory($work) | Out-Null
$build = Join-Path $env:LOCALAPPDATA 'SuiXingBuild'
if (Test-Path -LiteralPath "$build\go\bin\go.exe") {
    $env:PATH = "$build\go\bin;$env:PATH"
    $env:GOPATH = "$build\gopath"
}
$env:GOTOOLCHAIN = 'local'
$env:GOMAXPROCS = '2'
$env:CGO_ENABLED = '0'
$env:GOPROXY = 'off'
$env:GOWORK = 'off'
$env:GOFLAGS = '-mod=readonly'
$env:GOCACHE = Join-Path $work 'gocache'
$env:GOTMPDIR = $env:TEMP = $env:TMP = $env:TMPDIR = $work
if (!$env:NODE_PATH) {
    $env:NODE_PATH = Join-Path $env:USERPROFILE '.cache\codex-runtimes\codex-primary-runtime\dependencies\node\node_modules'
}
if (!$env:CHROME_PATH) {
    $env:CHROME_PATH = Join-Path $env:ProgramFiles 'Google\Chrome\Application\chrome.exe'
}

if ($Suite -eq 'Check') {
    node --check qa/e2e/browser.cjs
    if ($LASTEXITCODE) { exit $LASTEXITCODE }
    node --check qa/e2e/probe.js
    if ($LASTEXITCODE) { exit $LASTEXITCODE }
    go test -p 2 ./...
    if ($LASTEXITCODE) { exit $LASTEXITCODE }
    go vet -p 2 ./...
    if ($LASTEXITCODE) { exit $LASTEXITCODE }
    go vet -p 2 -tags=e2e ./...
    if ($LASTEXITCODE) { exit $LASTEXITCODE }
    go test -p 2 -tags=e2e -run '^$' ./...
    exit $LASTEXITCODE
}

$env:E2E_SCREEN_DIR = Join-Path $work "$Suite-$([guid]::NewGuid().ToString('N'))"
[System.IO.Directory]::CreateDirectory($env:E2E_SCREEN_DIR) | Out-Null
Write-Output "Screen directory in scratch: $(Split-Path -Leaf $env:E2E_SCREEN_DIR)"
if ($Suite -eq 'Baseline') {
    Write-Output 'BASELINE ONLY. Browser probe uses a test replacement for app.js.'
    $filter = '^TestE2E(Service|Transport|Probe)$'
} else {
    Write-Output 'FULL. Real application scripts, chat routes and adapters required.'
    $filter = '^TestE2E(Service|Transport|Protocols|Chat|Web)$'
}
go test -p 2 -tags=e2e -count=1 -v -timeout 6m -run $filter .
exit $LASTEXITCODE
