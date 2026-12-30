#requires -Version 5.1
[CmdletBinding(PositionalBinding = $false)]
param([string]$OutputDir = '', [string]$Version = '')

. "$PSScriptRoot\..\..\scripts\release\common.ps1"
Add-Type -AssemblyName System.IO.Compression.FileSystem
Add-Type -AssemblyName System.IO.Compression
Add-Type -AssemblyName System.Net.Http
$builder = Join-Path $repo 'scripts\release\build.ps1'

function Test-RejectedBuild([string]$Case, [int]$Expected, [string[]]$Parameters) {
    # In Windows PowerShell redirected native stderr becomes non-terminating errors.
    $ErrorActionPreference = 'Continue'
    & powershell.exe -NoProfile -NonInteractive -File $builder @Parameters 2>$null
    if ($LASTEXITCODE -ne $Expected) { throw "$Case returned $LASTEXITCODE, expected $Expected." }
    Write-Host "PASS $Case exit=$LASTEXITCODE"
}

function Test-ReleaseBundle {
    $head = & git.exe -C $repo rev-parse --verify HEAD
    if ($LASTEXITCODE -ne 0) { throw 'Missing HEAD.' }
    $goRoot = & go.exe env GOROOT
    if ($LASTEXITCODE -ne 0) { throw 'Cannot locate GOROOT.' }
    $file = Join-Path $OutputDir 'manifest.json'
    Assert-NoLocalPath $file
    $manifest = Get-Content -LiteralPath $file -Raw -Encoding UTF8 | ConvertFrom-Json
    if ($manifest.version -cne $Version -or $manifest.commit -cne $head -or
        $manifest.artifacts.Count -ne 3 -or @(Get-ChildItem -Force -LiteralPath $OutputDir).Count -ne 5) {
        throw 'Unexpected version, revision or file count.'
    }
    $sums = @()
    foreach ($platform in @('linux-amd64', 'linux-arm64', 'windows-arm64')) {
        $os, $arch = $platform.Split('-')
        $binary = if ($os -eq 'linux') { 'assistant' } else { 'assistant.exe' }
        $format = if ($os -eq 'linux') { 'ELF64' } else { 'PE32+' }
        $id = "suixing/$Version/$head/$os/$arch"
        $name = "suixing-$Version-$platform.zip"
        $path = Join-Path $OutputDir $name
        $dest = Join-Path $scratch $platform
        $hash = Get-ReleaseHash $path
        $sums += "$hash  $name"
        $items = @($manifest.artifacts | Where-Object { $_.archive -ceq $name })
        if ($items.Count -ne 1 -or $items[0].sha256 -cne $hash -or
            $items[0].archiveBytes -ne (Get-Item -LiteralPath $path).Length) {
            throw "ZIP checksum or size mismatch for $platform."
        }
        $zip = [IO.Compression.ZipFile]::OpenRead($path)
        try {
            $names = @($zip.Entries | ForEach-Object { $_.FullName })
            if ($names.Count -ne 3 -or ($names -join '|') -cne "$binary|LICENSE|build.json") {
                throw "Unexpected ZIP member for $platform."
            }
            [IO.Compression.ZipFileExtensions]::ExtractToDirectory($zip, $dest)
        } finally { $zip.Dispose() }
        foreach ($member in $names) { Assert-NoLocalPath "$dest\$member" }
        $goVersion = Assert-ReleaseBinary "$dest\$binary" $os $arch $id
        $binaryHash = Get-ReleaseHash "$dest\$binary"
        $meta = Get-Content -LiteralPath "$dest\build.json" -Raw -Encoding UTF8 | ConvertFrom-Json
        foreach ($record in @($items[0], $meta)) {
            if ($record.os -cne $os -or $record.arch -cne $arch -or $record.format -cne $format -or
                $record.version -cne $Version -or $record.commit -cne $head -or $record.buildID -cne $id -or
                $record.goVersion -cne $goVersion -or $record.binary -cne $binary -or
                $record.binaryBytes -ne (Get-Item -LiteralPath "$dest\$binary").Length -or
                $record.binarySHA256 -cne $binaryHash) { throw "Incorrect metadata for $platform." }
        }
        Write-Host "PASS $platform $format $goVersion buildID=$id"
        Write-Host "  zip=$hash binary=$binaryHash"
    }
    $sums += "$(Get-ReleaseHash $file)  manifest.json"
    $expected = ($sums -join [char]10) + [char]10
    if ([IO.File]::ReadAllText("$OutputDir\SHA256SUMS") -cne $expected) { throw 'Bad SHA256SUMS.' }
    Write-Host 'PASS SHA256SUMS, manifest, ZIP allowlist, extracted metadata and local path checks'
}

function Start-LocalAssistant([int]$Port) {
    $info = [Diagnostics.ProcessStartInfo]::new()
    $info.FileName = "$scratch\windows-arm64\assistant.exe"
    $info.WorkingDirectory = $scratch
    $info.UseShellExecute = $false
    $info.CreateNoWindow = $true
    $info.RedirectStandardError = $true
    $info.RedirectStandardOutput = $true
    $info.EnvironmentVariables['DATA_DIR'] = "$scratch\data"
    $info.EnvironmentVariables['KEY_DIR'] = "$scratch\keys"
    $info.EnvironmentVariables['MODEL_ALLOWLIST'] = ''
    $info.EnvironmentVariables['PORT'] = [string]$Port
    $info.EnvironmentVariables['PUBLIC_ORIGIN'] = "http://127.0.0.1:$Port"
    return [Diagnostics.Process]::Start($info)
}

function Stop-LocalAssistant([Diagnostics.Process]$Process) {
    try {
        if (!$Process.HasExited) { $Process.Kill() }
        if (!$Process.WaitForExit(5000)) { throw 'Assistant did not stop.' }
    } finally { $Process.Dispose() }
}

function Test-LocalAssistant {
    if ([Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString() -ne 'Arm64') {
        throw 'Native smoke test requires Windows ARM64.'
    }
    $invalid = Start-LocalAssistant 0
    try {
        if (!$invalid.WaitForExit(5000) -or $invalid.ExitCode -ne 1) { throw 'Invalid PORT accepted.' }
        Write-Host 'PASS windows-arm64 invalid PORT exit=1'
    } finally { Stop-LocalAssistant $invalid }

    $listener = [Net.Sockets.TcpListener]::new([Net.IPAddress]::Loopback, 0)
    try {
        $listener.Start()
        $port = $listener.LocalEndpoint.Port
    } finally { $listener.Stop() }
    $origin = "http://127.0.0.1:$port"
    $handler = [Net.Http.HttpClientHandler]::new()
    $handler.UseProxy = $false
    $handler.UseCookies = $false
    $handler.AllowAutoRedirect = $false
    $client = [Net.Http.HttpClient]::new($handler)
    $client.Timeout = [TimeSpan]::FromSeconds(2)
    $server = Start-LocalAssistant $port
    try {
        $timer = [Diagnostics.Stopwatch]::StartNew()
        do {
            if ($server.HasExited) { throw 'Assistant exited during startup.' }
            try {
                $page = $client.GetAsync("$origin/").GetAwaiter().GetResult()
                break
            } catch {
                if ($timer.Elapsed.TotalSeconds -ge 20) { throw 'Loopback startup timed out.' }
                Start-Sleep -Milliseconds 150
            }
        } while ($true)
        if ($page.StatusCode -ne 200 -or $page.Content.ReadAsStringAsync().Result -notmatch '<html') {
            throw 'Entry page check failed.'
        }
        $invalidBody = [Net.Http.StringContent]::new('{}', [Text.Encoding]::UTF8, 'application/json')
        $rejected = $client.PostAsync("$origin/api/state", $invalidBody).GetAwaiter().GetResult()
        if ($rejected.StatusCode -ne 403) { throw 'Expected 403 without the required headers.' }
        Write-Host 'PASS POST /api/state without Origin and X-Assistant = 403'
        $client.DefaultRequestHeaders.Add('Origin', $origin)
        $client.DefaultRequestHeaders.Add('X-Assistant', 'settings-v1')
        $body = [Net.Http.StringContent]::new('{}', [Text.Encoding]::UTF8, 'application/json')
        $state = $client.PostAsync("$origin/api/state", $body).GetAwaiter().GetResult()
        $json = $state.Content.ReadAsStringAsync().Result | ConvertFrom-Json
        if ($state.StatusCode -ne 200 -or $json.Setup -ne $true -or $null -ne $json.User -or
            $server.HasExited -or !(Test-Path -LiteralPath "$scratch\data\assistant.sqlite")) {
            throw 'Expected a fresh unauthenticated state.'
        }
        Write-Host 'PASS native windows-arm64 GET / = 200, same-origin POST /api/state = 200, fresh anonymous state'
    } finally {
        $client.Dispose()
        Stop-LocalAssistant $server
        # Only files created in the new test directory. Never read their contents.
        foreach ($leaf in @('keys\initialize.txt', 'keys\master.key', 'data\assistant.sqlite',
                'data\assistant.sqlite-journal', 'data\assistant.sqlite-wal', 'data\assistant.sqlite-shm')) {
            $path = Join-Path $scratch $leaf
            if (Test-Path -LiteralPath $path -PathType Leaf) { Remove-Item -LiteralPath $path }
        }
    }
}

try {
    $area = Get-ReleaseArea
    Assert-ReleaseDestination $area $OutputDir $Version
    $scratch = New-ReleaseScratch $area
    Test-RejectedBuild 'missing output' 2 @('-Version', $Version)
    Test-RejectedBuild 'missing version' 2 @('-OutputDir', $OutputDir)
    Test-RejectedBuild 'relative output' 2 @('-OutputDir', 'relative', '-Version', $Version)
    Test-RejectedBuild 'parent traversal' 2 @('-OutputDir', "$area\..\27\bad", '-Version', $Version)
    Test-RejectedBuild 'invalid version' 2 @('-OutputDir', $OutputDir, '-Version', 'v1.0.0/extra')
    $params = @('-OutputDir', $OutputDir, '-Version', $Version)
    $originalRoot = $env:GOROOT
    try {
        $env:GOROOT = Join-Path $scratch 'missing-toolchain'
        Test-RejectedBuild 'unavailable Go toolchain' 1 $params
    } finally { $env:GOROOT = $originalRoot }
    if (Test-Path -LiteralPath $OutputDir) { throw 'Failed build exposed partial output.' }
    & powershell.exe -NoProfile -NonInteractive -File $builder @params
    if ($LASTEXITCODE -ne 0) { throw "Build exit=$LASTEXITCODE" }
    Test-RejectedBuild 'existing output' 2 $params
    Invoke-OfflineGo $scratch { Test-ReleaseBundle }
    Test-LocalAssistant
    Write-Host 'PASS offline release acceptance'
} catch {
    [Console]::Error.WriteLine("Acceptance failed at line $($_.InvocationInfo.ScriptLineNumber). " + $_.Exception.Message)
    exit 1
}
exit 0
