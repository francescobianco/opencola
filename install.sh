#!/bin/sh
# Install OpenCola from its GitHub releases.
#
#   curl -fsSL https://raw.githubusercontent.com/francescobianco/opencola/main/install.sh | sh
#
# Environment:
#   OPENCOLA_VERSION       release tag to install, e.g. v2.0.0 (default: the latest)
#   OPENCOLA_INSTALL_DIR   where to put the binary (default: ~/.local/bin)
#
# Linux and macOS, x86_64 and ARM64. On Windows, see the README.

set -eu

REPO="francescobianco/opencola"
INSTALL_DIR="${OPENCOLA_INSTALL_DIR:-$HOME/.local/bin}"

if [ -t 1 ]; then
  bold=$(printf '\033[1m'); purple=$(printf '\033[1;38;2;150;100;230m')
  red=$(printf '\033[31m'); dim=$(printf '\033[2m'); reset=$(printf '\033[0m')
else
  bold=; purple=; red=; dim=; reset=
fi

say()  { printf '%s\n' "$*"; }
step() { printf '%s==>%s %s\n' "$purple" "$reset" "$*"; }
die()  { printf '%serror:%s %s\n' "$red" "$reset" "$*" >&2; exit 1; }

# fetch URL [FILE]: to FILE, or to stdout.
if command -v curl >/dev/null 2>&1; then
  fetch() { if [ $# -gt 1 ]; then curl -fsSL -o "$2" "$1"; else curl -fsSL "$1"; fi; }
elif command -v wget >/dev/null 2>&1; then
  fetch() { if [ $# -gt 1 ]; then wget -qO "$2" "$1"; else wget -qO- "$1"; fi; }
else
  die "curl or wget is required"
fi

case "$(uname -s)" in
  Linux)  os=linux ;;
  Darwin) os=darwin ;;
  MINGW*|MSYS*|CYGWIN*) die "on Windows, install from the zip on the releases page: https://github.com/$REPO/releases/latest" ;;
  *) die "unsupported system: $(uname -s)" ;;
esac

case "$(uname -m)" in
  x86_64|amd64)  arch=amd64 ;;
  arm64|aarch64) arch=arm64 ;;
  *) die "unsupported architecture: $(uname -m)" ;;
esac

# Rosetta reports x86_64 on Apple Silicon: prefer the native build.
if [ "$os" = darwin ] && [ "$arch" = amd64 ] && [ "$(sysctl -n hw.optional.arm64 2>/dev/null || echo 0)" = 1 ]; then
  arch=arm64
fi

tag="${OPENCOLA_VERSION:-}"
if [ -z "$tag" ]; then
  step "Looking up the latest release"
  tag=$(fetch "https://api.github.com/repos/$REPO/releases/latest" | sed -n 's/.*"tag_name": *"\([^"]*\)".*/\1/p') || true
  [ -n "$tag" ] || die "could not find the latest release (GitHub API rate limit?); set OPENCOLA_VERSION=vX.Y.Z"
fi
case "$tag" in v*) ;; *) tag="v$tag" ;; esac

name="opencola-$tag-$os-$arch"
base="https://github.com/$REPO/releases/download/$tag"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT INT TERM

step "Downloading OpenCola $tag for $os/$arch"
fetch "$base/$name.tar.gz" "$tmp/$name.tar.gz" || die "no build for $os/$arch in release $tag"

if fetch "$base/SHA256SUMS" "$tmp/SHA256SUMS" 2>/dev/null; then
  expected=$(grep " $name.tar.gz\$" "$tmp/SHA256SUMS" | cut -d' ' -f1)
  if command -v sha256sum >/dev/null 2>&1; then
    actual=$(sha256sum "$tmp/$name.tar.gz" | cut -d' ' -f1)
  elif command -v shasum >/dev/null 2>&1; then
    actual=$(shasum -a 256 "$tmp/$name.tar.gz" | cut -d' ' -f1)
  else
    actual=
  fi
  if [ -n "$expected" ] && [ -n "$actual" ]; then
    [ "$expected" = "$actual" ] || die "checksum mismatch for $name.tar.gz"
    step "Checksum verified"
  else
    say "${dim}    checksum not verified (no sha256 tool or no entry)${reset}"
  fi
fi

tar -xzf "$tmp/$name.tar.gz" -C "$tmp"
mkdir -p "$INSTALL_DIR"
install -m 0755 "$tmp/$name/opencola" "$INSTALL_DIR/opencola"
# Downloaded with curl, so no quarantine flag; clear it anyway in case.
if [ "$os" = darwin ]; then
  xattr -d com.apple.quarantine "$INSTALL_DIR/opencola" 2>/dev/null || true
fi

step "Installed $("$INSTALL_DIR/opencola" --version 2>/dev/null || echo opencola) in $INSTALL_DIR"

case ":$PATH:" in
  *":$INSTALL_DIR:"*) ;;
  *)
    say ""
    say "${bold}$INSTALL_DIR is not on your PATH.${reset} Add it with:"
    say "    echo 'export PATH=\"$INSTALL_DIR:\$PATH\"' >> ~/.$(basename "${SHELL:-sh}")rc"
    ;;
esac

say ""
say "Start a model on this machine (llama.cpp, Ollama, LM Studio or vLLM), then run:"
say "    ${bold}opencola${reset}"
