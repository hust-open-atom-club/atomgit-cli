#!/bin/sh
# Install a pinned upstream binary only after checking reviewed local hashes.
set -eu
ROOT=$(cd "$(dirname "$0")/.." && pwd)
if [ "$#" -ne 1 ] || [ -z "$1" ]; then
  echo "Usage: $0 <destination-directory>" >&2
  exit 1
fi
version=$(cat "$ROOT/.golangci-lint-version")
case "$version" in
  ''|*[!0-9.]*) echo "Invalid .golangci-lint-version" >&2; exit 1 ;;
esac
platform=$(uname -s)
case "$platform" in Linux) platform=linux ;; Darwin) platform=darwin ;; *) echo "Unsupported lint host: $platform" >&2; exit 1 ;; esac
arch=$(uname -m)
case "$arch" in aarch64|arm64) arch=arm64 ;; x86_64|amd64) arch=amd64 ;; loongarch64|loong64) arch=loong64 ;; *) echo "Unsupported lint architecture: $arch" >&2; exit 1 ;; esac
package="golangci-lint-$version-$platform-$arch"
archive="$package.tar.gz"
expected=$(awk -v name="$archive" '$2 == name { print $1 }' "$ROOT/scripts/golangci-lint-checksums.txt")
if [ "${#expected}" -ne 64 ]; then
  echo "Missing or ambiguous pinned checksum for $archive" >&2
  exit 1
fi
work=$(mktemp -d)
trap 'rm -rf "$work"' 0 HUP INT TERM
curl --fail --location --silent --show-error --proto '=https' --proto-redir '=https' \
  "https://github.com/golangci/golangci-lint/releases/download/v$version/$archive" -o "$work/$archive"
if command -v sha256sum >/dev/null 2>&1; then
  actual=$(sha256sum "$work/$archive" | awk '{print $1}')
else
  actual=$(shasum -a 256 "$work/$archive" | awk '{print $1}')
fi
if [ "$actual" != "$expected" ]; then
  echo "Checksum mismatch for $archive; refusing to extract or execute it." >&2
  exit 1
fi
tar -xzf "$work/$archive" -C "$work" "$package/golangci-lint"
sh "$ROOT/scripts/check-golangci-lint.sh" "$work/$package/golangci-lint"
mkdir -p "$1"
install -m 755 "$work/$package/golangci-lint" "$1/golangci-lint"
printf 'Installed golangci-lint %s to %s/golangci-lint\n' "$version" "$1"
