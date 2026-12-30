#requires -Version 5.1
[CmdletBinding(PositionalBinding = $false)]
param([string]$OutputDir = '', [string]$Version = '')

. "$PSScriptRoot\common.ps1"
Add-Type -AssemblyName System.IO.Compression.FileSystem
Add-Type -AssemblyName System.IO.Compression

function Export-ReleaseSource([string]$Revision, [string]$Work) {
    # main.go embeds web/*. Never compile from a working directory containing
    # ignored files, test fixtures or uncommitted changes.
    $assets = @(
        'web/index.html', 'web/mark.svg', 'web/style.css', 'web/app.js',
        'web/profiles.js', 'web/text.js', 'web/chat.css', 'web/chat.js',
        'web/jobs.css', 'web/jobs.js', 'web/library.js', 'web/library.css',
        'web/tasks.css', 'web/tasks.js', 'web/manifest.webmanifest',
        'web/icons/icon-192.png', 'web/icons/icon-512.png', 'web/icons/icon-maskable-512.png',
        'web/icons/apple-touch-icon.png'
    )
    $tree = & git.exe --no-replace-objects -C $repo ls-tree -r $Revision
    if ($LASTEXITCODE -ne 0) { throw 'Cannot list the selected commit.' }
    $required = @('main.go', 'go.mod', 'go.sum', 'LICENSE', 'web/index.html')
    $sources = foreach ($row in $tree) {
        $meta, $path = $row -split [char]9, 2
        if ($path -cmatch '^"?web/' -and $path -cnotin $assets) {
            throw 'Unreviewed web asset. Check the web allowlist before packaging.'
        }
        $goFile = $path -cmatch '^(internal/([a-zA-Z0-9_-]+/)*)?[a-zA-Z0-9_-]+\.go$' -and
            $path -cnotmatch '(_test\.go$|/testdata/)'
        if ($goFile -or $path -cin $assets -or $path -cin $required) {
            if ($meta -notmatch '^100(644|755) blob ') { throw 'Expected an ordinary source file.' }
            $path
        }
    }
    foreach ($file in $required) {
        if ($file -cnotin $sources) { throw "Missing required source $file." }
    }
    $snapshot = Join-Path $Work 'source.zip'
    & git.exe --no-replace-objects -C $repo archive --format=zip "--output=$snapshot" $Revision -- @sources
    if ($LASTEXITCODE -ne 0) { throw 'Cannot export the selected commit.' }
    $src = Join-Path $Work 'src'
    [IO.Compression.ZipFile]::ExtractToDirectory($snapshot, $src)
    if (Select-String -LiteralPath "$src\go.mod" -Pattern '^\s*replace\s+' -Quiet) {
        throw 'Review go.mod replacements before packaging.'
    }
    if (!(Test-Path -LiteralPath "$src\web\index.html" -PathType Leaf)) {
        throw 'Missing embedded entry page.'
    }
}

function Write-ReleaseText([string]$Path, [string[]]$Lines) {
    [IO.File]::WriteAllText($Path, ($Lines -join [char]10) + [char]10, [Text.UTF8Encoding]::new($false))
}

function New-ReleaseArchive([string]$Path, [string[]]$Files) {
    $zip = [IO.Compression.ZipFile]::Open($Path, [IO.Compression.ZipArchiveMode]::Create)
    try {
        foreach ($file in $Files) {
            Assert-NoLocalPath $file
            $name = [IO.Path]::GetFileName($file)
            $entry = $zip.CreateEntry($name)
            $entry.LastWriteTime = [DateTimeOffset]::new(2000, 1, 1, 0, 0, 0, [TimeSpan]::Zero)
            $entry.ExternalAttributes = if ($name -eq 'assistant') { 493 -shl 16 } else { 420 -shl 16 }
            $stream = $entry.Open()
            try {
                $inputFile = [IO.File]::OpenRead($file)
                try { $inputFile.CopyTo($stream) } finally { $inputFile.Dispose() }
            } finally { $stream.Dispose() }
        }
    } finally { $zip.Dispose() }
}

function New-ReleaseTarget([string]$OS, [string]$Arch) {
    $env:GOOS = $OS
    $env:GOARCH = $Arch
    $id = "suixing/$Version/$commit/$OS/$Arch"
    $platform = "$OS-$Arch"
    $binDir = (New-Item -ItemType Directory -Path "$work\$platform").FullName
    $name = if ($OS -eq 'windows') { 'assistant.exe' } else { 'assistant' }
    $binary = Join-Path $binDir $name
    & go.exe build -p 2 -mod=readonly -pgo=off -trimpath -buildvcs=false -ldflags "-s -w -buildid=$id" -o $binary .
    if ($LASTEXITCODE -ne 0) { throw "go build failed for $platform (exit $LASTEXITCODE)." }
    $goVersion = Assert-ReleaseBinary $binary $OS $Arch $id
    $artifact = [ordered]@{
        version = $Version
        commit = $commit
        goVersion = $goVersion
        os = $OS
        arch = $Arch
        format = if ($OS -eq 'linux') { 'ELF64' } else { 'PE32+' }
        buildID = $id
        binary = $name
        binaryBytes = (Get-Item -LiteralPath $binary).Length
        binarySHA256 = Get-ReleaseHash $binary
    }
    Write-ReleaseText "$binDir\build.json" ($artifact | ConvertTo-Json)
    $archive = "suixing-$Version-$platform.zip"
    New-ReleaseArchive "$stage\$archive" @($binary, "$work\src\LICENSE", "$binDir\build.json")
    $artifact.archive = $archive
    $artifact.archiveBytes = (Get-Item -LiteralPath "$stage\$archive").Length
    $artifact.sha256 = Get-ReleaseHash "$stage\$archive"
    Write-Host "Built $platform $($artifact.format) $goVersion $($artifact.binarySHA256)"
    return $artifact
}

try {
    $area = Get-ReleaseArea
    Assert-ReleaseDestination $area $OutputDir $Version
} catch {
    [Console]::Error.WriteLine($_.Exception.Message)
    exit 2
}

try {
    $commit = & git.exe --no-replace-objects -C $repo rev-parse --verify 'HEAD^{commit}'
    if ($LASTEXITCODE -ne 0 -or $commit -cnotmatch '^[0-9a-f]{40}$') { throw 'Expected a committed Git HEAD.' }
    $work = New-ReleaseScratch $area
    $stage = (New-Item -ItemType Directory -Path "$work\out").FullName
    Export-ReleaseSource $commit $work
    Invoke-OfflineGo $work {
        Push-Location -LiteralPath "$work\src"
        try {
            $goRoot = & go.exe env GOROOT
            if ($LASTEXITCODE -ne 0) { throw 'Cannot locate GOROOT.' }
            $artifacts = @(
                New-ReleaseTarget linux amd64
                New-ReleaseTarget linux arm64
                New-ReleaseTarget windows arm64
            )
            $manifest = [ordered]@{ version = $Version; commit = $commit; artifacts = $artifacts }
            Write-ReleaseText "$stage\manifest.json" ($manifest | ConvertTo-Json -Depth 4)
            Assert-NoLocalPath "$stage\manifest.json"
            $sums = @($artifacts | ForEach-Object { "$($_.sha256)  $($_.archive)" })
            $sums += "$(Get-ReleaseHash "$stage\manifest.json")  manifest.json"
            Write-ReleaseText "$stage\SHA256SUMS" $sums
        } finally { Pop-Location }
    }
    # Same-volume rename fails if a concurrent run has claimed the destination.
    [IO.Directory]::Move($stage, $OutputDir)
    Write-Host "Packaged $Version $commit"
} catch {
    [Console]::Error.WriteLine("Packaging failed. " + $_.Exception.Message)
    exit 1
}
exit 0
