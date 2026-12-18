# SPDX-License-Identifier: MIT
# Adapted from PiG's installer design: https://pi-in-go.dev/install.ps1
# irm https://raw.githubusercontent.com/bokwoon95/pig/main/install.ps1 | iex
# PIG_VERSION pins a release; PIG_HOME defaults to ~/.pig.
# PIG_NO_MODIFY_PATH=1 leaves the persistent user PATH unchanged.
# PIG_DOWNLOAD_BASE overrides the HTTPS release-download root.

function Install-Pig {
    $ErrorActionPreference = 'Stop'
    $ProgressPreference = 'SilentlyContinue'
    Set-StrictMode -Version 2.0
    $onWindows = $env:OS -eq 'Windows_NT'
    if (-not $onWindows) { throw 'On macOS/Linux use install.sh instead.' }
    if ($PSVersionTable.PSEdition -eq 'Desktop') {
        [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
    }
    try {
        $architecture = [Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString()
    } catch {
        $architecture = $env:PROCESSOR_ARCHITEW6432
        if (-not $architecture) { $architecture = $env:PROCESSOR_ARCHITECTURE }
    }
    switch -Regex ($architecture) {
        '^(?i)(x64|amd64|x86_64)$' { $architecture = 'amd64' }
        '^(?i)(arm64|aarch64)$' { $architecture = 'arm64' }
        default { throw "Unsupported CPU architecture: $architecture" }
    }
    $root = Join-Path $HOME '.pig'
    if ($env:PIG_HOME) { $root = $env:PIG_HOME }
    if (-not [IO.Path]::IsPathRooted($root)) { throw 'PIG_HOME must be an absolute path.' }
    $root = [IO.Path]::GetFullPath($root)
    $version = $env:PIG_VERSION
    if (-not $version) {
        # GitHub's latest-release redirect avoids the unauthenticated API rate limit.
        $response = $null
        try {
            $request = [Net.HttpWebRequest]::Create('https://github.com/bokwoon95/pig/releases/latest')
            $request.AllowAutoRedirect = $false
            $request.UserAgent = 'bokwoon95-pig-installer'
            $request.Timeout = 30000
            $response = $request.GetResponse()
            $location = [string]$response.Headers['Location']
            if ($location -match '/releases/tag/([^/?#]+)$') { $version = [Uri]::UnescapeDataString($Matches[1]) }
        } finally {
            if ($response) { $response.Close() }
        }
    }
    $version = $version -replace '^v', ''
    if ($version -notmatch '^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$') {
        throw 'No valid release found; publish a vX.Y.Z release or set PIG_VERSION.'
    }
    $archive = "pig-$version-windows-$architecture.zip"
    $base = 'https://github.com/bokwoon95/pig/releases/download'
    if ($env:PIG_DOWNLOAD_BASE) { $base = $env:PIG_DOWNLOAD_BASE }
    if (([Uri]$base).Scheme -ne 'https') { throw 'Refusing a non-HTTPS download URL.' }
    $releaseUrl = "$($base.TrimEnd('/'))/v$version"
    New-Item -ItemType Directory -Force -Path $root | Out-Null
    $work = Join-Path $root ('.download-' + [Guid]::NewGuid().ToString('N'))
    New-Item -ItemType Directory -Path $work | Out-Null
    try {
        Write-Host "pig-install: downloading $archive"
        $sums = Join-Path $work 'SHA256SUMS'
        $zip = Join-Path $work $archive
        Invoke-WebRequest -UseBasicParsing -Uri "$releaseUrl/SHA256SUMS" -OutFile $sums
        Invoke-WebRequest -UseBasicParsing -Uri "$releaseUrl/$archive" -OutFile $zip
        $digests = @()
        foreach ($line in [IO.File]::ReadAllLines($sums)) {
            $fields = @($line.Trim() -split '\s+')
            if ($fields.Count -eq 2 -and $fields[1] -ceq $archive) { $digests += $fields[0].ToLowerInvariant() }
        }
        if ($digests.Count -ne 1 -or $digests[0] -notmatch '^[0-9a-f]{64}$') { throw "Missing or ambiguous checksum for $archive" }
        $actual = (Get-FileHash -Algorithm SHA256 -LiteralPath $zip).Hash.ToLowerInvariant()
        if ($actual -ne $digests[0]) { throw 'Checksum mismatch; nothing installed.' }
        # Check paths before extraction, including Windows drive/UNC forms.
        Add-Type -AssemblyName System.IO.Compression.FileSystem
        $zipFile = [IO.Compression.ZipFile]::OpenRead($zip)
        try {
            foreach ($entry in $zipFile.Entries) {
                $name = $entry.FullName.Replace('\', '/')
                if ($name.StartsWith('/') -or $name.Contains(':') -or $name -match '(^|/)\.\.(/|$)') {
                    throw "Unsafe archive path: $name"
                }
            }
        } finally { $zipFile.Dispose() }
        $payload = Join-Path $work 'payload'
        Expand-Archive -LiteralPath $zip -DestinationPath $payload
        $binary = Join-Path $payload 'bin/pig.exe'
        if (-not (Test-Path -LiteralPath $binary -PathType Leaf)) { throw 'Missing host executable.' }
        & $binary --distribution-install $payload $root $version
        if ($LASTEXITCODE -ne 0) { throw 'Distribution installation failed.' }
        $bin = Join-Path $root 'bin'
        if ($env:PIG_NO_MODIFY_PATH -ne '1') {
            # Keep %VAR% references expandable, as the upstream installer does.
            $key = [Microsoft.Win32.Registry]::CurrentUser.CreateSubKey('Environment')
            try {
                $current = [string]$key.GetValue('Path', '', [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
                $entries = @($current.Split(';') | Where-Object { $_ -and [Environment]::ExpandEnvironmentVariables($_).TrimEnd('\') -ine $bin.TrimEnd('\') })
                $next = (@($bin) + $entries) -join ';'
                $key.SetValue('Path', $next, [Microsoft.Win32.RegistryValueKind]::ExpandString)
            } finally { $key.Close() }
            [Environment]::SetEnvironmentVariable('PIG_INSTALL_PATH_NOTIFY', $null, 'User')
        }
        $env:PATH = "$bin;$env:PATH"
        Write-Host "pig-install: installed v$version. Run pig."
        Write-Host 'pig-install: close/restart running PiG sessions after an update. Run pig update for future releases.'
        Write-Host 'pig-install: if another pig is installed system-wide, check Get-Command pig in a new terminal for PATH precedence.'
    } finally {
        Remove-Item -LiteralPath $work -Recurse -Force -ErrorAction SilentlyContinue
    }
}

try {
    Install-Pig
} catch {
    [Console]::Error.WriteLine("pig-install: error: $($_.Exception.Message)")
    $global:LASTEXITCODE = 1
    if ($PSCommandPath) { exit 1 }
}
