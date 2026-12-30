#requires -Version 5.1
# Common to build and offline acceptance. Windows PowerShell needs a UTF-8 BOM.
Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$repo = [IO.Path]::GetFullPath((Join-Path $PSScriptRoot '..\..'))

function Get-ReleaseArea {
    $area = Join-Path $repo 'artifacts'
    if (!(Test-Path -LiteralPath $area)) {
        New-Item -ItemType Directory -Path $area -ErrorAction Stop | Out-Null
    }
    for ($p = [IO.DirectoryInfo]::new($area); $p; $p = $p.Parent) {
        if (!$p.Exists -or ($p.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
            throw 'The release area must exist without junctions or symbolic links.'
        }
    }
    return $area
}

function Assert-ReleaseDestination([string]$Area, [string]$Destination, [string]$Tag) {
    if ($Tag.Length -gt 48 -or $Tag -cnotmatch '\Av[0-9]+\.[0-9]+\.[0-9]+(?:-[A-Za-z0-9]+(?:[.-][A-Za-z0-9]+)*)?\z') {
        throw 'Specify -Version vMAJOR.MINOR.PATCH with optional prerelease.'
    }
    $prefix = $Area + '\'
    if (!$Destination.StartsWith($prefix, [StringComparison]::OrdinalIgnoreCase)) {
        throw 'Specify -OutputDir as a new absolute child of the repository artifacts folder.'
    }
    $leaf = $Destination.Substring($prefix.Length)
    if ($leaf -notmatch '\A[a-z0-9][a-z0-9_.-]{0,62}(?<!\.)\z' -or
        $leaf -match '^(?:con|prn|aux|nul|com[0-9]|lpt[0-9]|go-cache)(?:\.|$)' -or
        (Test-Path -LiteralPath $Destination)) {
        throw 'Output name is invalid, reserved or already exists. Choose a new name.'
    }
}

function New-ReleaseScratch([string]$Area) {
    $path = Join-Path $Area ('work-' + [guid]::NewGuid().ToString('N'))
    return (New-Item -ItemType Directory -Path $path -ErrorAction Stop).FullName
}

function Invoke-OfflineGo([string]$Scratch, [scriptblock]$Action) {
    $cache = Join-Path (Split-Path -Parent $Scratch) 'go-cache'
    if (!(Test-Path -LiteralPath $cache)) {
        New-Item -ItemType Directory -Path $cache | Out-Null
    }
    if ((Get-Item -Force -LiteralPath $cache).Attributes -band [IO.FileAttributes]::ReparsePoint) {
        throw 'Go cache must not be a link.'
    }
    $settings = @{
        GOENV = 'off'; GOWORK = 'off'; GOTOOLCHAIN = 'local'; GOPROXY = 'off'
        GONOPROXY = 'none'; GOVCS = '*:off'; GOSUMDB = 'off'; GOFLAGS = ''
        GOEXPERIMENT = ''; GOAMD64 = 'v1'; GOARM64 = 'v8.0'; CGO_ENABLED = '0'
        GOOS = ''; GOARCH = ''; GOMAXPROCS = '2'; GOCACHE = $cache
        GOTMPDIR = $Scratch; TMP = $Scratch; TEMP = $Scratch
    }
    $tools = Join-Path $env:LOCALAPPDATA 'SuiXingBuild'
    if (Test-Path -LiteralPath "$tools\go\bin\go.exe") {
        $settings.PATH = "$tools\go\bin;$env:PATH"
        $settings.GOPATH = "$tools\gopath"
        $settings.GOMODCACHE = "$tools\gopath\pkg\mod"
    }
    $saved = @{}
    try {
        foreach ($key in $settings.Keys) {
            $saved[$key] = [Environment]::GetEnvironmentVariable($key)
            [Environment]::SetEnvironmentVariable($key, $settings[$key])
        }
        & $Action
    } finally {
        foreach ($key in $saved.Keys) { [Environment]::SetEnvironmentVariable($key, $saved[$key]) }
    }
}

function Get-ReleaseHash([string]$Path) {
    return (Get-FileHash -LiteralPath $Path -Algorithm SHA256).Hash.ToLowerInvariant()
}

function Assert-NoLocalPath([string]$Path) {
    $text = [Text.Encoding]::UTF8.GetString([IO.File]::ReadAllBytes($Path))
    foreach ($root in @($repo, $area, $env:USERPROFILE, $env:GOPATH, $goRoot)) {
        if (!$root) { continue }
        foreach ($prefix in @($root, $root.Replace('\','/'), $root.Replace('\','\\'))) {
            if ($text.IndexOf($prefix, [StringComparison]::OrdinalIgnoreCase) -ge 0) {
                throw 'Local path detected in packaged file.'
            }
        }
    }
}

function Assert-ReleaseBinary([string]$Path, [string]$OS, [string]$Arch, [string]$BuildID) {
    $reader = [IO.BinaryReader]::new([IO.File]::OpenRead($Path))
    try {
        if ($OS -eq 'linux') {
            # ELF magic, class 64, little-endian, ET_EXEC and e_machine.
            if ($reader.ReadUInt32() -ne 0x464c457f -or $reader.ReadUInt16() -ne 0x0102) {
                throw 'Expected a little-endian ELF64 executable.'
            }
            $reader.BaseStream.Position = 16
            $machine = @{ amd64 = 62; arm64 = 183 }[$Arch]
            if ($reader.ReadUInt16() -ne 2 -or $reader.ReadUInt16() -ne $machine) {
                throw 'Unexpected ELF type or machine.'
            }
        } else {
            if ($reader.ReadUInt16() -ne 0x5a4d) { throw 'Missing MZ header.' }
            $reader.BaseStream.Position = 60
            $offset = $reader.ReadUInt32()
            $reader.BaseStream.Position = $offset
            if ($reader.ReadUInt32() -ne 0x4550 -or $reader.ReadUInt16() -ne 0xaa64) {
                throw 'Expected Windows ARM64 PE.'
            }
            $reader.BaseStream.Position = $offset + 24
            if ($reader.ReadUInt16() -ne 0x020b) { throw 'Missing PE32+ header.' }
        }
    } finally { $reader.Dispose() }

    $actual = & go.exe tool buildid $Path
    if ($LASTEXITCODE -ne 0 -or $actual -cne $BuildID) { throw 'Wrong Go build ID.' }
    $raw = & go.exe version -m -json $Path
    if ($LASTEXITCODE -ne 0) { throw 'Failed to read Go metadata.' }
    $info = ($raw -join [Environment]::NewLine) | ConvertFrom-Json
    $flags = @{}
    foreach ($item in $info.Settings) { $flags[$item.Key] = $item.Value }
    if ($info.Path -cne 'personal.assistant/settings' -or $flags.GOOS -cne $OS -or
        $flags.GOARCH -cne $Arch -or $flags.CGO_ENABLED -ne '0' -or
        $flags['-trimpath'] -ne 'true' -or $flags.ContainsKey('vcs.modified')) {
        throw 'Go metadata does not match the release target.'
    }
    return $info.GoVersion
}
