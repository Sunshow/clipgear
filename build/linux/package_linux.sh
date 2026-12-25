#!/usr/bin/env bash
set -euo pipefail

RAW_ARCH="${1:-}"
RAW_VERSION="${2:-0.9.0}"
ICON_PATH="${3:-}"

if [[ -z "$RAW_ARCH" ]]; then
  echo "Usage: $0 <x64|amd64|arm64> [version] [icon_png_path]" >&2
  exit 2
fi

case "$RAW_ARCH" in
  x64|amd64|x86_64)
    GOARCH="amd64"
    ARCH_LABEL="x64"
    ;;
  arm64|aarch64)
    GOARCH="arm64"
    ARCH_LABEL="arm64"
    ;;
  *)
    echo "Unsupported Linux architecture: $RAW_ARCH" >&2
    exit 2
    ;;
esac

VERSION="${RAW_VERSION#v}"
OUT_DIR="${OUT_DIR:-build/bin}"
ARCHIVE_BASENAME="ClipGear_${VERSION}_linux_${ARCH_LABEL}"
TAR_NAME="${ARCHIVE_BASENAME}.tar.gz"
TAR_PATH="${OUT_DIR}/${TAR_NAME}"

mkdir -p "$OUT_DIR"

WORK_DIR="$(mktemp -d "${TMPDIR:-/tmp}/clipgear-linux-${ARCH_LABEL}-XXXXXX")"
cleanup() {
  rm -rf "$WORK_DIR"
}
trap cleanup EXIT

STAGE_DIR="${WORK_DIR}/${ARCHIVE_BASENAME}"
mkdir -p "$STAGE_DIR"

PNG_STAGE="${STAGE_DIR}/com.sunshow.clipgear.png"
if [[ -n "$ICON_PATH" && -f "$ICON_PATH" ]]; then
  cp "$ICON_PATH" "$PNG_STAGE"
else
  go run build/linux/gen_icon.go -size 256 "$PNG_STAGE"
fi
chmod 0644 "$PNG_STAGE"

BUILD_TAGS_ARGS=()
if [[ -n "${BUILD_TAGS:-}" ]]; then
  BUILD_TAGS_ARGS=(-tags "${BUILD_TAGS}")
fi

BIN_STAGE="${STAGE_DIR}/clipgear"
echo "==> Building ClipGear executable (linux/${GOARCH}, v${VERSION})..."
CGO_ENABLED=1 GOOS=linux GOARCH="$GOARCH" \
  go build "${BUILD_TAGS_ARGS[@]}" \
  -trimpath \
  -ldflags="-s -w -X clipgear/pkg/model.Version=${VERSION}" \
  -o "$BIN_STAGE" \
  ./cmd/desktop
chmod 0755 "$BIN_STAGE"

echo "==> Verifying ELF binary & packaging ${TAR_PATH}..."
go run build/linux/gen_icon.go -verify-elf "$BIN_STAGE" -arch "$GOARCH"

cp build/linux/com.sunshow.clipgear.desktop "${STAGE_DIR}/com.sunshow.clipgear.desktop"
chmod 0644 "${STAGE_DIR}/com.sunshow.clipgear.desktop"

cp build/linux/install.sh "${STAGE_DIR}/install.sh"
chmod 0755 "${STAGE_DIR}/install.sh"

rm -f "$TAR_PATH"
tar -C "$WORK_DIR" -czf "$TAR_PATH" "$ARCHIVE_BASENAME"
echo "==> Created ${TAR_PATH} ($(du -h "$TAR_PATH" | awk '{print $1}'))"
