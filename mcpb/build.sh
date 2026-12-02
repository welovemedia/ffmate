#!/usr/bin/env bash
# Packages a single ffmate binary into an mcp bundle (.mcpb), see https://github.com/modelcontextprotocol/mcpb
# Called by goreleaser as build post hook: mcpb/build.sh <binary path> <os> <arch> <version>
set -euo pipefail

BINARY_PATH="$1"
GOOS="$2"
GOARCH="$3"
VERSION="$4"

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
# goreleaser builds into <dist>/<build id>/<binary>, the bundle is written next to the archives in <dist>
OUT_DIR="$(cd "$(dirname "$BINARY_PATH")/.." && pwd)"

case "$GOOS" in
  darwin) PLATFORM="darwin"; OS_NAME="Darwin" ;;
  linux) PLATFORM="linux"; OS_NAME="Linux" ;;
  windows) PLATFORM="win32"; OS_NAME="Windows" ;;
  *) echo "unsupported os: $GOOS" >&2; exit 1 ;;
esac

# same naming as the release archives (eg. ffmate_Darwin_x86_64)
case "$GOARCH" in
  amd64) ARCH_NAME="x86_64" ;;
  *) ARCH_NAME="$GOARCH" ;;
esac

BINARY="ffmate"
if [ "$GOOS" = "windows" ]; then
  BINARY="ffmate.exe"
fi

STAGE="$(mktemp -d)"
trap 'rm -rf "$STAGE"' EXIT

mkdir -p "$STAGE/server"
cp "$BINARY_PATH" "$STAGE/server/$BINARY"
chmod +x "$STAGE/server/$BINARY"
cp "$ROOT/mcpb/icon.png" "$STAGE/icon.png"
# the template is a valid manifest on its own (version 0.0.0, all platforms), narrow it down to this build
sed -e "s|\"version\": \"0.0.0\"|\"version\": \"${VERSION}\"|" \
    -e "s|server/ffmate\"|server/${BINARY}\"|g" \
    -e "s|\"platforms\": \[.*\]|\"platforms\": [\"${PLATFORM}\"]|" \
    "$ROOT/mcpb/manifest.json" > "$STAGE/manifest.json"

for placeholder in '"0.0.0"' '"darwin", "win32", "linux"'; do
  if grep -q "$placeholder" "$STAGE/manifest.json"; then
    echo "failed to set $placeholder in manifest.json" >&2
    exit 1
  fi
done

mkdir -p "$OUT_DIR"
TARGET="${OUT_DIR}/ffmate_${OS_NAME}_${ARCH_NAME}.mcpb"
rm -f "$TARGET"
(cd "$STAGE" && zip -q -r -X "$TARGET" manifest.json icon.png server)

echo "created $TARGET"
