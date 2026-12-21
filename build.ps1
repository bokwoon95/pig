#!/bin/sh
Where-Object "\"<#" 2>/dev/null

# sh exits before the PowerShell branch.
set -eu
if [ "$#" -ne 0 ]; then printf '%s\n' 'Usage: sh ./build.ps1' >&2; exit 1; fi
root=$(CDPATH= cd -P "$(dirname "$0")" && pwd)
cd "$root"
version=${PIG_BUILD_VERSION:-dev}
version=${version#v}
export PIG_BUILD_VERSION="$version"
sh ./pig_python/build.ps1
if [ -d dist ]; then chmod -R u+rwX dist; fi
rm -rf dist
target=$(go env GOOS)
extension=
if [ "$target" = windows ]; then extension=.exe; fi
mkdir -p .build dist/bin dist/agent/extensions/bundled/pig_python
printf '%s\n' '[build] Compiling PiG'
go build -tags=pig_strip_self_update -trimpath -ldflags="-s -w -buildid= -X main.version=$version" -o ".build/pig$extension" ./pig
mv -f ".build/pig$extension" "dist/bin/pig$extension"
cp "pig_python/pig_python$extension" dist/agent/extensions/bundled/pig_python/
cp pig_python/*.go pig_python/worker.py pig_python/README.md pig_python/build.ps1 dist/agent/extensions/bundled/pig_python/
cp go.mod go.sum AGENTS.md dist/agent/extensions/bundled/pig_python/
# The installed copy has its own module for standalone rebuilding.
go mod edit -modfile=dist/agent/extensions/bundled/pig_python/go.mod -module=github.com/bokwoon95/pig/pig_python
mkdir -p dist/agent/extensions/bundled/pig_python/docs
cp pig_python/docs/*.md dist/agent/extensions/bundled/pig_python/docs/
printf '%s\n' "$version" > dist/agent/extensions/bundled/pig_python/VERSION
cp install.ps1 install.sh dist/
mkdir -p dist/licenses
go list -m all > dist/licenses/modules.txt
go list -m -f '{{if .Dir}}{{.Path}}|{{.Dir}}{{end}}' all > .build/modules.txt
while IFS='|' read -r module directory; do
    if [ -z "$directory" ] || [ "$module" = github.com/bokwoon95/pig ]; then continue; fi
    for notice in "$directory"/LICENSE* "$directory"/LICENCE* "$directory"/COPYING* "$directory"/NOTICE*; do
        if [ -e "$notice" ]; then
            mkdir -p "dist/licenses/$module"
            cp -R "$notice" "dist/licenses/$module/"
        fi
    done
done < .build/modules.txt
# The Go module cache is read-only; installed notices must remain replaceable.
chmod -R u+rwX dist/licenses
printf '%s\n' 'Built distribution: dist/'
exit 0 #>

$ErrorActionPreference = 'Stop'
if ($args.Count -ne 0) { throw 'Usage: ./build.ps1' }
Push-Location $PSScriptRoot
try {
    $version = $env:PIG_BUILD_VERSION
    if (-not $version) { $version = 'dev' }
    $version = $version -replace '^v', ''
    $env:PIG_BUILD_VERSION = $version
    & ./pig_python/build.ps1
    if ($LASTEXITCODE -ne 0) { throw 'Extension build failed' }
    $target = (& go env GOOS | Out-String).Trim()
    if ($LASTEXITCODE -ne 0) { throw 'Cannot determine Go target OS' }
    $extension = ''
    if ($target -eq 'windows') { $extension = '.exe' }
    $destination = 'dist/agent/extensions/bundled/pig_python'
    if (Test-Path -LiteralPath dist) {
        if ($env:OS -ne 'Windows_NT') {
            & chmod -R u+rwX dist
            if ($LASTEXITCODE -ne 0) { throw 'Cannot make old build output writable' }
        }
        Remove-Item -LiteralPath dist -Recurse -Force
    }
    New-Item -ItemType Directory -Force .build, dist/bin, "$destination/docs" | Out-Null
    Write-Host '[build] Compiling PiG'
    & go build -tags=pig_strip_self_update -trimpath "-ldflags=-s -w -buildid= -X main.version=$version" -o ".build/pig$extension" ./pig
    if ($LASTEXITCODE -ne 0) { throw 'PiG build failed' }
    Move-Item -LiteralPath ".build/pig$extension" -Destination "dist/bin/pig$extension" -Force
    Copy-Item "pig_python/pig_python$extension" $destination
    Copy-Item pig_python/*.go, pig_python/worker.py, pig_python/README.md, pig_python/build.ps1 $destination
    Copy-Item go.mod, go.sum, AGENTS.md $destination
    & go mod edit "-modfile=$destination/go.mod" '-module=github.com/bokwoon95/pig/pig_python'
    if ($LASTEXITCODE -ne 0) { throw 'Cannot prepare installed extension module' }
    Copy-Item pig_python/docs/*.md "$destination/docs"
    [IO.File]::WriteAllText((Join-Path $PSScriptRoot "$destination/VERSION"), "$version`n", (New-Object Text.UTF8Encoding $false))
    Copy-Item install.ps1, install.sh dist/
    New-Item -ItemType Directory -Force dist/licenses | Out-Null
    $modules = & go list -m all
    if ($LASTEXITCODE -ne 0) { throw 'Cannot list dependencies' }
    [IO.File]::WriteAllLines((Join-Path $PSScriptRoot 'dist/licenses/modules.txt'), $modules, (New-Object Text.UTF8Encoding $false))
    $moduleDirectories = & go list -m -f '{{if .Dir}}{{.Path}}|{{.Dir}}{{end}}' all
    if ($LASTEXITCODE -ne 0) { throw 'Cannot locate dependency licenses' }
    foreach ($line in $moduleDirectories) {
        if (-not $line) { continue }
        $parts = $line.Split('|', 2)
        if ($parts[0] -eq 'github.com/bokwoon95/pig') { continue }
        $notices = @(Get-ChildItem -LiteralPath $parts[1] | Where-Object { $_.Name -match '^(LICENSE|LICENCE|COPYING|NOTICE)' })
        if ($notices.Count -ne 0) {
            $licenseDestination = Join-Path 'dist/licenses' $parts[0]
            New-Item -ItemType Directory -Force $licenseDestination | Out-Null
            foreach ($notice in $notices) { Copy-Item -LiteralPath $notice.FullName -Destination $licenseDestination -Recurse }
        }
    }
    if ($env:OS -eq 'Windows_NT') {
        Get-ChildItem -LiteralPath dist/licenses -Recurse -File | ForEach-Object { $_.IsReadOnly = $false }
    } else {
        & chmod -R u+rwX dist/licenses
        if ($LASTEXITCODE -ne 0) { throw 'Cannot make packaged licenses writable' }
    }
    Write-Host 'Built distribution: dist/'
} finally {
    Pop-Location
}
