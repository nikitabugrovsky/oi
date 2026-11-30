#!/bin/sh
# Install the latest oi release from GitHub for the current platform.
#
# Detects the host OS/architecture, downloads the matching release
# tarball, verifies it against the release's checksums.txt, and installs
# the binary into INSTALL_DIR (default: ~/.local/bin).
#
# Usage:
#   sh scripts/install.sh
#   INSTALL_DIR=/usr/local/bin sh scripts/install.sh
set -eu

REPO="nikitabugrovsky/oi"
INSTALL_DIR="${INSTALL_DIR:-$HOME/.local/bin}"

fail() {
	echo "install: $*" >&2
	exit 1
}

# Map uname(1) output to GoReleaser's asset naming (oi_Linux_x86_64 etc.).
os=$(uname -s)
case "$os" in
	Linux) os="Linux" ;;
	Darwin) os="Darwin" ;;
	*) fail "unsupported OS: $os (oi ships for Linux and macOS)" ;;
esac

arch=$(uname -m)
case "$arch" in
	x86_64 | amd64) arch="x86_64" ;;
	aarch64 | arm64) arch="arm64" ;;
	*) fail "unsupported architecture: $arch (oi ships for amd64 and arm64)" ;;
esac

asset="oi_${os}_${arch}.tar.gz"

# Resolve the latest release tag by following GitHub's "latest" redirect,
# which lands on .../tag/<tag>. This avoids the API (and its rate limits)
# and any dependency on jq.
latest_url=$(curl -fsSL -o /dev/null -w '%{url_effective}' \
	"https://github.com/${REPO}/releases/latest") ||
	fail "could not resolve the latest release of ${REPO}"
tag=${latest_url##*/}

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

base="https://github.com/${REPO}/releases/download/${tag}"
echo "downloading ${asset} from ${tag}..."
curl -fsSL -o "$tmp/$asset" "${base}/${asset}" ||
	fail "download failed; no ${asset} asset in ${tag}?"
curl -fsSL -o "$tmp/checksums.txt" "${base}/checksums.txt"

echo "verifying checksum..."
if command -v sha256sum >/dev/null 2>&1; then
	(cd "$tmp" && grep "  ${asset}\$" checksums.txt | sha256sum -c -)
elif command -v shasum >/dev/null 2>&1; then
	(cd "$tmp" && grep "  ${asset}\$" checksums.txt | shasum -a 256 -c -)
else
	fail "neither sha256sum nor shasum found; cannot verify the download"
fi

mkdir -p "$INSTALL_DIR"
tar -xzf "$tmp/$asset" -C "$tmp" oi
if command -v install >/dev/null 2>&1; then
	install -m 0755 "$tmp/oi" "$INSTALL_DIR/oi"
else
	cp "$tmp/oi" "$INSTALL_DIR/oi"
	chmod 0755 "$INSTALL_DIR/oi"
fi

echo "installed oi ${tag} to ${INSTALL_DIR}/oi"
case ":$PATH:" in
*":$INSTALL_DIR:"*) ;;
*) echo "note: $INSTALL_DIR is not on your PATH" ;;
esac
