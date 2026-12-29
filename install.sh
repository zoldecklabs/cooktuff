#!/bin/sh
# Installs the latest published cooktuff release.
#
# Usage: curl -fsSL https://raw.githubusercontent.com/zoldecklabs/cooktuff/main/install.sh | sh
#
# COOKTUFF_INSTALL_DIR sets the target directory (default: $HOME/.local/bin).

set -eu

base_url="https://github.com/zoldecklabs/cooktuff/releases/latest/download"
install_dir="${COOKTUFF_INSTALL_DIR:-$HOME/.local/bin}"

fail() {
	echo "cooktuff: $1" >&2
	exit 1
}

download() {
	if command -v curl >/dev/null 2>&1; then
		curl -fsSL -o "$2" "$1"
	elif command -v wget >/dev/null 2>&1; then
		wget -q -O "$2" "$1"
	else
		fail "curl or wget is required"
	fi
}

sha256() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$1" | awk '{print $1}'
	elif command -v shasum >/dev/null 2>&1; then
		shasum -a 256 "$1" | awk '{print $1}'
	else
		fail "sha256sum or shasum is required"
	fi
}

case "$(uname -s)" in
Linux) os=linux ;;
Darwin) os=darwin ;;
*) fail "unsupported operating system: $(uname -s). Supported: Linux, macOS. On Windows, download the zip from https://github.com/zoldecklabs/cooktuff/releases/latest" ;;
esac

case "$(uname -m)" in
x86_64 | amd64) arch=amd64 ;;
arm64 | aarch64) arch=arm64 ;;
*) fail "unsupported architecture: $(uname -m). Supported: x86_64, arm64" ;;
esac

archive="cooktuff_${os}_${arch}.tar.gz"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

download "$base_url/$archive" "$tmp/$archive" || fail "could not download $base_url/$archive"
download "$base_url/checksums.txt" "$tmp/checksums.txt" || fail "could not download $base_url/checksums.txt"

expected=$(awk -v name="$archive" '$2 == name {print $1}' "$tmp/checksums.txt")
[ -n "$expected" ] || fail "checksums.txt has no entry for $archive"
actual=$(sha256 "$tmp/$archive")
if [ "$actual" != "$expected" ]; then
	fail "checksum mismatch for $archive: expected $expected, got $actual. Nothing was installed"
fi

tar -xzf "$tmp/$archive" -C "$tmp" cooktuff
mkdir -p "$install_dir"
cp "$tmp/cooktuff" "$install_dir/cooktuff"
chmod 755 "$install_dir/cooktuff"

echo "Installed $("$install_dir/cooktuff" version) to $install_dir/cooktuff"

case ":$PATH:" in
*":$install_dir:"*) ;;
*) echo "Add $install_dir to your PATH to run cooktuff from anywhere." ;;
esac
