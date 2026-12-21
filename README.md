# pig

Upstream [PiG](https://github.com/Pi-in-Go/PiG) and `pig_python`, built and shipped as one distribution. No upstream fork: `pig/main.go` delegates to PiG's public CLI entrypoint, while owning installation and updates.

## Install

Windows PowerShell:

```powershell
irm https://raw.githubusercontent.com/bokwoon95/pig/main/install.ps1 | iex
```

macOS/Linux:

```sh
curl -fsSL https://raw.githubusercontent.com/bokwoon95/pig/main/install.sh | sh
```

Requires a published GitHub Release. No Go compiler, Node.js, or preinstalled Python is needed for normal use. The extension provisions its routine Python prerequisites on first use. Shell actions do not require Python.

The installers download the latest stable release, verify the archive against its HTTPS-hosted `SHA256SUMS`, and install:

```text
~/.pig/
├── bin/
│   └── pig[.exe]
├── install.ps1
├── install.sh
├── licenses/                     # Dependency licenses/notices and module versions
├── backups/
│   └── <timestamp>-<unique-id>/    # Previous files, including local source edits
└── agent/
    ├── settings.json
    └── extensions/
        └── bundled/
            └── pig_python/
                ├── pig_python[.exe]
                ├── worker.py
                ├── README.md
                ├── docs/
                ├── *.go
                ├── go.mod
                ├── go.sum
                ├── VERSION
                ├── manifest.json      # Installer-generated shipped-file inventory
                ├── AGENTS.md
                └── build.ps1
```

Bundled extensions live in `~/.pig/agent/extensions/bundled/`. The extra directory level keeps their source outside PiG's immediate-child auto-discovery. The installer appends the executable path only when it is not already listed, including with a `+` or `-` prefix. An exact `-` executable entry disables the extension and prevents updates from adding it again. Existing entries and their order are preserved; no old paths or registrations are migrated or removed. Other settings are preserved. Settings must be a JSON object; malformed/unsupported settings are rejected before replacing live files. Old files are renamed into backups before publishing; failed publishing attempts roll back the replacements. All previous files remain available for rollback until every replacement succeeds. After success, old host binaries, installer scripts, dependency licenses, and unchanged extension backups are discarded. The previous `settings.json` is also discarded if it is byte-identical to the installed settings; changed or unreadable settings and modified extensions (or extensions without a valid manifest) are retained, not automatically pruned. Empty backup directories are removed. Access-denied errors when deleting disposable backups are silent (for example, an old executable is still running); these files remain in backups without a cleanup-only location notice. Other cleanup failures warn without undoing a successful installation. Close running PiG sessions if Windows prevents a rename.

Windows adds `~/.pig/bin` to the persistent user PATH and current PowerShell PATH. macOS/Linux adds it to the detected sh/bash/zsh profile; open a new terminal afterward. If another `pig` is installed, verify PATH precedence with `Get-Command pig` (PowerShell) or `command -v pig` (shell). System-level Windows PATH entries can precede user PATH entries.

Installer environment variables:

| Variable | Meaning |
| --- | --- |
| `PIG_VERSION` | Pin a release, e.g. `0.1.0` or `v0.1.0`; otherwise latest stable. |
| `PIG_HOME` | Absolute installation/configuration root; defaults to `~/.pig`. |
| `PIG_NO_MODIFY_PATH=1` | Skip persistent PATH changes. |
| `PIG_DOWNLOAD_BASE` | HTTPS release-download root; defaults to this repository's GitHub Releases. |

Checksums detect corrupt/mismatched downloads; they are not independent signatures. Installation trusts this GitHub repository and HTTPS. Windows PowerShell 5.1 or newer is supported; shell installation requires curl/wget, tar, and sha256sum/shasum. Platforms: Windows, macOS, Linux; amd64 and arm64. No Android release is provided. macOS requires the OS version supported by the pinned Go toolchain (currently macOS 13+).

## Updates

```sh
pig update
```

Checks the latest stable release (or `PIG_VERSION` when set) against the installed distribution version. Before the network check, immediately shows `Checking for updates… 0s` with an elapsed-seconds counter on an interactive terminal; redirected output gets one plain status line. If it is not newer, prints `up to date` and exits without downloading archives, changing files, or creating backups. A failed release check exits with an error rather than reinstalling blindly. When newer, runs the bundled installer to replace **both** executables, docs and extension source, pinning it to the release just checked. On Windows, the updater uses PowerShell 7 (`pwsh.exe`) when found on PATH, otherwise Windows PowerShell (`powershell.exe`). It clears `PSModulePath` only in the installer process so the selected PowerShell builds module paths for its own version.

`pig update --force` bypasses the version check and reinstalls using the bundled installer. This also permits an intentional downgrade when `PIG_VERSION` names an older release. Running the original installation command directly continues to reinstall unconditionally. Local extension changes are backed up, not automatically merged. Close/restart existing PiG sessions after an update.

The installer generates `manifest.json` inside each installed bundled extension. It records `schema_version` (currently 1), extension `name`, installed distribution `version`, and a `files` map of slash-separated relative paths to SHA-256 hashes. This is installer bookkeeping, not a PiG loading/configuration manifest.

Before updating, the installer compares the existing extension against its old manifest. Changed, missing, extra, unreadable, or non-regular files retain the old folder as a backup; a missing or invalid manifest also retains it conservatively. `manifest.json` itself and generated `.build/` directory contents are excluded from the inventory. Empty directories are not tracked. A rebuilt executable counts as modified if its bytes differ. A successful update always installs a fresh manifest, restoring normal detection if the previous manifest was deleted. Unchanged extension backups are removed after publishing, with a second check to catch edits during installation. If temporary-backup cleanup is denied (for example a Windows executable is still locked), the installer silently leaves the remaining files rather than undoing the successful update. Backups of changed settings or modified extensions still print their location; other cleanup errors still warn.

The wrapper disables upstream startup version checks. Official builds also compile out upstream self-update (`pig_strip_self_update`) so alternate upstream update paths cannot replace just the host. `pig update` is intercepted by our wrapper, not PiG's updater. Inherited upstream update URLs and self-update commands do not control our installer.

The extension checks this repository's latest stable GitHub Release in the background, with a five-second timeout, once per extension process when an interactive session starts. Newer versions use PiG's public `Context.Notify` UI API, including the annotated release tag's full standalone message unchanged when nonblank. Lightweight tags, blank messages, or lookup failures show only the generic update notice; commit messages are never used. The optional tag-reference and annotation lookups share the same deadline. Network failures/rate limits stay silent; the check never blocks session startup or installs anything. Development builds skip it. It respects offline settings (`PI_OFFLINE`, `PIG_OFFLINE`) and `PI_SKIP_VERSION_CHECK` supplied before launching the wrapper. The notification compares distribution versions, not upstream PiG versions.

`pig --distribution-version` prints this distribution's version. Upstream version commands retain their existing meaning.

## Build / edit

Requires Go 1.27.5 or newer. The root module pins both upstream host and extension SDK to v0.9.5; update and test them together.

macOS/Linux:

```sh
sh ./build.ps1
```

Windows:

```powershell
./build.ps1
```

The polyglot build script tests/vets the extension, builds both executables, and recreates the gitignored `dist/` installation payload. Source, docs, both installers, dependency licenses/notices, and the installed extension's standalone Go module are copied into it. `PIG_BUILD_VERSION` supplies the release version; the default is `dev`. `PIG_SKIP_CHECKS=1` skips native extension checks when cross-compiling after a separate test/vet pass.

Plain builds only compile executables (specify output paths to avoid collisions with source directories):

```sh
go build -o .build/pig ./pig
go build -o .build/pig_python ./pig_python
```

Use `.exe` output filenames on Windows. The packaged host additionally uses `-tags=pig_strip_self_update`. Plain builds still disable upstream startup notices and intercept the normal `pig update` command.

To modify an installed extension, install Go, edit its source, run its local `build.ps1`, then `/reload`. The installed build script reads its packaged `VERSION` so a local rebuild preserves distribution version metadata. It stages the new executable and retains the previous Windows binary under `.build/`. Finish ongoing Python/browser work before reloading.

## Releases

Push a tag such as `v0.1.0`. `.github/workflows/build.yml` runs tests/vet, cross-compiles both executables for the six supported targets with CGO disabled, and creates:

```text
pig-0.1.0-windows-amd64.zip
pig-0.1.0-windows-arm64.zip
pig-0.1.0-darwin-amd64.tar.gz
pig-0.1.0-darwin-arm64.tar.gz
pig-0.1.0-linux-amd64.tar.gz
pig-0.1.0-linux-arm64.tar.gz
SHA256SUMS
```

Archives contain `bin/`, `agent/extensions/bundled/pig_python/`, `licenses/`, `install.ps1`, and `install.sh` directly, with no versioned enclosing folder. `SHA256SUMS` names each archive exactly. Both installers consume this contract. The GitHub Release stays a draft until every asset is uploaded. Prerelease tags produce prereleases, not the latest stable release. Manual workflow dispatch builds development artifacts without publishing a release.
