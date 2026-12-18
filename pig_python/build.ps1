#!/bin/sh
Where-Object "\"<#" 2>/dev/null

# sh exits before the PowerShell branch.
set -eu
if [ "$#" -ne 0 ]; then printf '%s\n' 'Usage: sh ./build.ps1' >&2; exit 1; fi
root=$(CDPATH= cd -P "$(dirname "$0")" && pwd)
cd "$root"
mkdir -p .build
version=${PIG_BUILD_VERSION:-}
if [ -z "$version" ] && [ -f VERSION ]; then IFS= read -r version < VERSION; fi
version=${version:-dev}
version=${version#v}
if ! printf '%s\n' "$version" | grep -Eq '^(dev|[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?)$'; then printf '%s\n' 'Invalid PIG_BUILD_VERSION' >&2; exit 1; fi
if [ "${PIG_SKIP_CHECKS:-}" != 1 ]; then
    printf '%s\n' '[build] Testing and vetting pig_python'
    go test .
    go vet .
fi
output=pig_python
if [ "$(go env GOOS)" = windows ]; then output=pig_python.exe; fi
staged=".build/$output.next"
printf '%s\n' '[build] Compiling pig_python'
go build -trimpath -ldflags="-s -w -buildid= -X main.version=$version" -o "$staged" .
previous=
if [ "$(go env GOOS)" = windows ] && [ -e "$output" ]; then
    previous=".build/pig_python.previous-$(date +%Y%m%d-%H%M%S)-$$.exe"
    mv "$output" "$previous"
fi
if ! mv -f "$staged" "$output"; then
    if [ -n "$previous" ] && [ ! -e "$output" ]; then mv "$previous" "$output"; fi
    exit 1
fi
printf '%s\n' "Built: $root/$output"
exit 0 #>

$ErrorActionPreference = 'Stop'
if ($args.Count -ne 0) { throw 'Usage: ./build.ps1' }
Push-Location $PSScriptRoot
try {
    New-Item -ItemType Directory -Force .build | Out-Null
    $version = $env:PIG_BUILD_VERSION
    if (-not $version -and (Test-Path -LiteralPath VERSION)) { $version = ([IO.File]::ReadAllText((Join-Path $PSScriptRoot 'VERSION'))).Trim() }
    if (-not $version) { $version = 'dev' }
    $version = $version -replace '^v', ''
    if ($version -notmatch '^(dev|[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?)$') { throw 'Invalid PIG_BUILD_VERSION' }
    if ($env:PIG_SKIP_CHECKS -ne '1') {
        Write-Host '[build] Testing and vetting pig_python'
        & go test .
        if ($LASTEXITCODE -ne 0) { throw 'Tests failed' }
        & go vet .
        if ($LASTEXITCODE -ne 0) { throw 'Vet failed' }
    }
    $target = (& go env GOOS | Out-String).Trim()
    if ($LASTEXITCODE -ne 0) { throw 'Cannot determine Go target OS' }
    $output = 'pig_python'
    if ($target -eq 'windows') { $output += '.exe' }
    $staged = Join-Path '.build' "$output.next"
    Write-Host '[build] Compiling pig_python'
    & go build -trimpath "-ldflags=-s -w -buildid= -X main.version=$version" -o $staged .
    if ($LASTEXITCODE -ne 0) { throw 'Build failed' }
    $previous = $null
    if ($target -eq 'windows' -and (Test-Path -LiteralPath $output)) {
        $previous = ".build/pig_python.previous-$([Guid]::NewGuid()).exe"
        Move-Item -LiteralPath $output -Destination $previous
    }
    try {
        Move-Item -LiteralPath $staged -Destination $output -Force
    } catch {
        if ($previous -and !(Test-Path -LiteralPath $output)) {
            Move-Item -LiteralPath $previous -Destination $output
        }
        throw
    }
    Write-Host "Built: $(Join-Path $PSScriptRoot $output)"
} finally {
    Pop-Location
}
