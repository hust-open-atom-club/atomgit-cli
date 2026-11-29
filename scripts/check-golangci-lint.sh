#!/bin/sh
# Use the same tool release locally and in CI, including explicit overrides.
set -eu
ROOT=$(cd "$(dirname "$0")/.." && pwd)
expected=$(cat "$ROOT/.golangci-lint-version")
case "$expected" in
  ''|*[!0-9.]*) echo "Invalid .golangci-lint-version" >&2; exit 1 ;;
esac
tool=${1:-${GOLANGCI_LINT:-golangci-lint}}
if ! command -v "$tool" >/dev/null 2>&1; then
  echo "golangci-lint $expected is required; executable not found: $tool. See CONTRIBUTING.md." >&2
  exit 1
fi
if ! actual=$("$tool" version --short 2>&1); then
  echo "Cannot query golangci-lint version: $tool. See CONTRIBUTING.md." >&2
  exit 1
fi
if [ "$actual" != "$expected" ]; then
  echo "golangci-lint version mismatch: expected $expected; received ${actual:-unknown}. See CONTRIBUTING.md." >&2
  exit 1
fi
printf 'golangci-lint %s verified\n' "$expected"
