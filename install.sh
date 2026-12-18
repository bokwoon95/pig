#!/bin/sh
# SPDX-License-Identifier: MIT
# Adapted from PiG's installer design: https://pi-in-go.dev/install.sh
# curl -fsSL https://raw.githubusercontent.com/bokwoon95/pig/main/install.sh | sh
# PIG_VERSION pins a release; PIG_HOME defaults to ~/.pig.
# PIG_NO_MODIFY_PATH=1 leaves shell profiles unchanged.
# PIG_DOWNLOAD_BASE overrides the HTTPS release-download root.
# The final invocation runs only after the complete script has been parsed.

set -eu

fetch() {
    case "$1" in https://*) ;; *) printf '%s\n' 'pig-install: refusing a non-HTTPS URL' >&2; return 1 ;; esac
    if command -v curl >/dev/null 2>&1; then
        curl --proto '=https' --proto-redir '=https' --tlsv1.2 -fL --progress-bar --retry 3 -o "$2" "$1"
    else
        wget --https-only --progress=bar -O "$2" "$1"
    fi
}

main() {
    for command in uname tar mktemp awk grep; do
        command -v "$command" >/dev/null 2>&1 || { printf 'pig-install: %s is required\n' "$command" >&2; exit 1; }
    done
    if ! command -v curl >/dev/null 2>&1 && ! command -v wget >/dev/null 2>&1; then
        printf '%s\n' 'pig-install: curl or wget is required' >&2
        exit 1
    fi
    case "$(uname -s)" in Darwin) os=darwin ;; Linux) os=linux ;; *) printf '%s\n' 'pig-install: supported platforms are macOS and Linux' >&2; exit 1 ;; esac
    if [ "$(uname -o 2>/dev/null || true)" = Android ]; then
        printf '%s\n' 'pig-install: Android requires a separate build; Linux archives are not compatible' >&2
        exit 1
    fi
    case "$(uname -m)" in x86_64|amd64) arch=amd64 ;; arm64|aarch64) arch=arm64 ;; *) printf '%s\n' 'pig-install: unsupported CPU architecture' >&2; exit 1 ;; esac
    if [ "$os" = darwin ] && [ "$arch" = amd64 ] && [ "$(sysctl -n sysctl.proc_translated 2>/dev/null || true)" = 1 ]; then arch=arm64; fi
    root=${PIG_HOME:-"${HOME:?HOME is not set}/.pig"}
    case "$root" in /*) ;; *) printf '%s\n' 'pig-install: PIG_HOME must be an absolute path' >&2; exit 1 ;; esac
    mkdir -p "$root"
    work=$(mktemp -d "$root/.download-XXXXXXXX")
    trap 'rm -rf "$work"' EXIT
    trap 'exit 130' INT
    trap 'exit 143' TERM
    version=${PIG_VERSION:-}
    if [ -z "$version" ]; then
        if command -v curl >/dev/null 2>&1; then
            location=$(curl --proto '=https' --tlsv1.2 -fsS --retry 3 -o /dev/null -w '%{redirect_url}' https://github.com/bokwoon95/pig/releases/latest)
        else
            location=$(wget --https-only --max-redirect=0 -S -O /dev/null https://github.com/bokwoon95/pig/releases/latest 2>&1 || true)
            location=$(printf '%s\n' "$location" | sed -n 's/^  *[Ll]ocation: *//p' | tr -d '\r' | tail -n 1)
        fi
        version=$(printf '%s\n' "${location##*/}" | sed 's/%2[Bb]/+/g')
    fi
    version=${version#v}
    if ! printf '%s\n' "$version" | grep -Eq '^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$'; then
        printf '%s\n' 'pig-install: no valid release found; publish a vX.Y.Z release or set PIG_VERSION' >&2
        exit 1
    fi
    archive="pig-$version-$os-$arch.tar.gz"
    base=${PIG_DOWNLOAD_BASE:-https://github.com/bokwoon95/pig/releases/download}
    printf 'pig-install: downloading %s\n' "$archive"
    fetch "${base%/}/v$version/SHA256SUMS" "$work/SHA256SUMS"
    fetch "${base%/}/v$version/$archive" "$work/$archive"
    expected=$(awk -v name="$archive" '$2 == name && NF == 2 {count++; digest=tolower($1)} END {if (count == 1 && digest ~ /^[0-9a-f]+$/ && length(digest) == 64) print digest}' "$work/SHA256SUMS")
    [ -n "$expected" ] || { printf '%s\n' 'pig-install: missing or ambiguous checksum' >&2; exit 1; }
    if command -v sha256sum >/dev/null 2>&1; then
        actual=$(sha256sum "$work/$archive" | awk '{print tolower($1)}')
    elif command -v shasum >/dev/null 2>&1; then
        actual=$(shasum -a 256 "$work/$archive" | awk '{print tolower($1)}')
    else
        printf '%s\n' 'pig-install: sha256sum or shasum is required' >&2
        exit 1
    fi
    [ "$actual" = "$expected" ] || { printf '%s\n' 'pig-install: checksum mismatch; nothing installed' >&2; exit 1; }
    # Reject traversal before extraction. The release publisher is trusted, but
    # malformed archive paths must never write outside this staging directory.
    tar -tzf "$work/$archive" > "$work/members"
    if ! awk '/^\// {exit 1} /(^|\/)\.\.(\/|$)/ {exit 1}' "$work/members"; then
        printf '%s\n' 'pig-install: unsafe archive paths' >&2
        exit 1
    fi
    mkdir "$work/payload"
    tar -xzf "$work/$archive" -C "$work/payload"
    binary="$work/payload/bin/pig"
    [ -f "$binary" ] && [ ! -L "$binary" ] || { printf '%s\n' 'pig-install: missing host executable' >&2; exit 1; }
    chmod 0755 "$binary"
    # The downloaded executable validates/publishes the whole bundle, merges
    # settings, and backs up the old installation with rollback on failure.
    "$binary" --distribution-install "$work/payload" "$root" "$version"
    if [ "${PIG_NO_MODIFY_PATH:-}" != 1 ]; then
        escaped=$(printf '%s' "$root/bin" | sed "s/'/'\\\\''/g")
        path_line="export PATH='$escaped':\"\$PATH\" # bokwoon95/pig"
        shell_name=${SHELL:-/bin/sh}
        case "$shell_name" in
            */zsh) profiles="$HOME/.zshrc" ;;
            */bash) profiles="$HOME/.bashrc" ;;
            */sh|*/dash) profiles="$HOME/.profile" ;;
            *) profiles=; printf 'pig-install: add %s/bin to your shell PATH\n' "$root" ;;
        esac
        if [ -n "$profiles" ]; then
            if ! grep -Fqx "$path_line" "$profiles" 2>/dev/null; then printf '\n%s\n' "$path_line" >> "$profiles"; fi
            if [ "$os" = darwin ] && [ "${shell_name##*/}" = bash ]; then
                if ! grep -Fqx "$path_line" "$HOME/.bash_profile" 2>/dev/null; then printf '\n%s\n' "$path_line" >> "$HOME/.bash_profile"; fi
            fi
        fi
    fi
    printf 'pig-install: installed v%s. Open a new terminal and run pig.\n' "$version"
    printf '%s\n' 'pig-install: close/restart running PiG sessions after an update. Run pig update for future releases.'
}

main "$@"
