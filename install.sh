#!/bin/sh
# stepci installer for Linux and macOS.
#
#   curl -fsSL https://raw.githubusercontent.com/vmskonakanchi/stepci/main/install.sh | sh
#
# Environment variables:
#   STEPCI_VERSION      Release tag to install, e.g. v0.2.0 (default: latest stable release).
#   STEPCI_INSTALL_DIR  Directory to install into (default: $HOME/.local/bin).
#
# The download is verified against the release's checksums.txt before anything is installed.

set -eu

REPO="vmskonakanchi/stepci"

say() { printf '%s\n' "$*"; }
err() { printf 'stepci install: error: %s\n' "$*" >&2; exit 1; }
warn() { printf 'stepci install: warning: %s\n' "$*" >&2; }
have() { command -v "$1" >/dev/null 2>&1; }

download() {
	# download <url> <output-file>
	if have curl; then
		curl -fsSL "$1" -o "$2" || err "download failed: $1"
	elif have wget; then
		wget -q "$1" -O "$2" || err "download failed: $1"
	else
		err "curl or wget is required"
	fi
}

detect_os() {
	case "$(uname -s)" in
		Linux) echo linux ;;
		Darwin) echo darwin ;;
		MINGW* | MSYS* | CYGWIN*)
			err "native Windows is not supported by this script. Download stepci_windows_amd64.zip from https://github.com/$REPO/releases/latest, or run this script inside WSL."
			;;
		*) err "unsupported operating system: $(uname -s)" ;;
	esac
}

detect_arch() {
	case "$(uname -m)" in
		x86_64 | amd64) echo amd64 ;;
		arm64 | aarch64) echo arm64 ;;
		*) err "unsupported CPU architecture: $(uname -m)" ;;
	esac
}

sha256_of() {
	if have sha256sum; then
		sha256sum "$1" | cut -d ' ' -f 1
	elif have shasum; then
		shasum -a 256 "$1" | cut -d ' ' -f 1
	else
		err "sha256sum or shasum is required to verify the download"
	fi
}

main() {
	os="$(detect_os)"
	arch="$(detect_arch)"
	version="${STEPCI_VERSION:-latest}"
	install_dir="${STEPCI_INSTALL_DIR:-$HOME/.local/bin}"

	if [ "$version" = "latest" ]; then
		base="https://github.com/$REPO/releases/latest/download"
	else
		base="https://github.com/$REPO/releases/download/$version"
	fi
	archive="stepci_${os}_${arch}.tar.gz"

	tmp="$(mktemp -d)"
	trap 'rm -rf "$tmp"' EXIT INT TERM

	say "Downloading stepci ($version, $os/$arch)..."
	download "$base/$archive" "$tmp/$archive"
	download "$base/checksums.txt" "$tmp/checksums.txt"

	expected="$(grep " $archive\$" "$tmp/checksums.txt" | cut -d ' ' -f 1)"
	[ -n "$expected" ] || err "$archive not found in checksums.txt"
	actual="$(sha256_of "$tmp/$archive")"
	[ "$expected" = "$actual" ] || err "checksum mismatch for $archive (expected $expected, got $actual); nothing was installed"

	tar -xzf "$tmp/$archive" -C "$tmp" stepci || err "could not extract $archive"
	mkdir -p "$install_dir" || err "could not create $install_dir"
	# Install via a temp name then rename, so a running stepci is never overwritten in place.
	cp "$tmp/stepci" "$install_dir/.stepci.new" || err "could not write to $install_dir"
	chmod 755 "$install_dir/.stepci.new"
	mv -f "$install_dir/.stepci.new" "$install_dir/stepci"

	say "Installed: $install_dir/stepci ($("$install_dir/stepci" --version))"

	case ":$PATH:" in
		*":$install_dir:"*) ;;
		*)
			say ""
			say "$install_dir is not on your PATH. Add it with:"
			say "  export PATH=\"$install_dir:\$PATH\""
			;;
	esac

	# stepci talks to the Docker API, so Docker, OrbStack, or Podman with DOCKER_HOST all work.
	if ! have docker && ! have podman && [ -z "${DOCKER_HOST:-}" ]; then
		warn "no Docker-compatible engine found. Install Docker, OrbStack, or Podman before running stepci."
	fi
}

# Everything runs from this last line, so a truncated download cannot execute a partial script.
main "$@"
