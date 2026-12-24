#!/usr/bin/env sh
# Kamui binary installer for Linux and macOS (no Go required).
#
# Usage:
#   curl -fsSL https://raw.githubusercontent.com/Sakshamcozykun/Kamui/main/scripts/install.sh | sh
#
# Optional environment variables:
#   KAMUI_INSTALL_DIR  install directory (default: $HOME/.local/bin)
#   KAMUI_VERSION      release tag such as v0.4.0 (default: latest)
set -eu

repo="Sakshamcozykun/Kamui"
version="${KAMUI_VERSION:-latest}"
if [ "$version" = "latest" ]; then
  base="https://github.com/$repo/releases/latest/download"
else
  base="https://github.com/$repo/releases/download/$version"
fi

uname_s="$(uname -s)"
case "$uname_s" in
  Linux) os=linux ;;
  Darwin) os=darwin ;;
  *)
    echo "install: unsupported OS: $uname_s" >&2
    echo "install: Windows users should run scripts/install.ps1 in PowerShell." >&2
    exit 1
    ;;
esac

uname_m="$(uname -m)"
case "$uname_m" in
  x86_64|amd64) arch=amd64 ;;
  arm64|aarch64) arch=arm64 ;;
  *)
    echo "install: unsupported CPU architecture: $uname_m" >&2
    exit 1
    ;;
esac

asset="kamui-${os}-${arch}"
install_dir="${KAMUI_INSTALL_DIR:-$HOME/.local/bin}"

download() {
  url="$1"
  dest="$2"
  if command -v curl >/dev/null 2>&1; then
    curl -fsSL "$url" -o "$dest"
  elif command -v wget >/dev/null 2>&1; then
    wget -qO "$dest" "$url"
  else
    echo "install: curl or wget is required." >&2
    exit 1
  fi
}

tmp_dir="$(mktemp -d 2>/dev/null || mktemp -d -t kamui-install)"
trap 'rm -rf "$tmp_dir"' EXIT HUP INT TERM

echo "Downloading Kamui..."
download "$base/$asset" "$tmp_dir/$asset"
download "$base/sha256sums.txt" "$tmp_dir/sha256sums.txt"

expected="$(awk -v name="$asset" '$2 == name || $2 == "*" name { print tolower($1); exit }' "$tmp_dir/sha256sums.txt")"
if [ -z "$expected" ]; then
  echo "install: no checksum found for $asset" >&2
  exit 1
fi
if command -v sha256sum >/dev/null 2>&1; then
  actual="$(sha256sum "$tmp_dir/$asset" | awk '{ print tolower($1) }')"
elif command -v shasum >/dev/null 2>&1; then
  actual="$(shasum -a 256 "$tmp_dir/$asset" | awk '{ print tolower($1) }')"
else
  echo "install: sha256sum or shasum is required." >&2
  exit 1
fi
if [ "$actual" != "$expected" ]; then
  echo "install: checksum mismatch for $asset" >&2
  exit 1
fi

mkdir -p "$install_dir"
dest="$install_dir/kamui"
cp "$tmp_dir/$asset" "$dest.new"
chmod +x "$dest.new"
mv -f "$dest.new" "$dest"
echo "Installed Kamui to $dest"

case ":$PATH:" in
  *":$install_dir:"*) ;;
  *)
    echo "Add this directory to PATH:"
    echo "  export PATH=\"$install_dir:\$PATH\""
    ;;
esac
echo "Run 'kamui' to start, or 'kamui doctor' to install mpv, yt-dlp, and ffmpeg for playback."
