#!/usr/bin/env bash
set -euo pipefail

RAW_ARCH="${1:-}"
RAW_VERSION="${2:-0.1.2}"
ICON_PATH="${3:-}"

if [[ -z "$RAW_ARCH" ]]; then
  echo "Usage: $0 <x64|amd64|arm64> [version] [icon_ico_path]" >&2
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
    echo "Unsupported Windows architecture: $RAW_ARCH" >&2
    exit 2
    ;;
esac

VERSION="${RAW_VERSION#v}"
OUT_DIR="build/bin"
ZIP_NAME="ClipGear_${VERSION}_windows_${ARCH_LABEL}.zip"
ZIP_PATH="${OUT_DIR}/${ZIP_NAME}"
SETUP_NAME="ClipGear_${VERSION}_windows_${ARCH_LABEL}_setup.exe"
SETUP_PATH="${OUT_DIR}/${SETUP_NAME}"
SYSO_PATH="cmd/desktop/rsrc_windows_${GOARCH}.syso"

mkdir -p "$OUT_DIR"

WORK_DIR="$(mktemp -d "${TMPDIR:-/tmp}/clipgear-win-${ARCH_LABEL}-XXXXXX")"
cleanup() {
  rm -rf "$WORK_DIR" "$SYSO_PATH"
}
trap cleanup EXIT

STAGE_DIR="${WORK_DIR}/stage"
mkdir -p "$STAGE_DIR"

ICO_STAGE="${WORK_DIR}/ClipGear.ico"
if [[ -n "$ICON_PATH" && -f "$ICON_PATH" ]]; then
  cp "$ICON_PATH" "$ICO_STAGE"
  go run build/windows/gen_winres.go \
    -syso "$SYSO_PATH" \
    -arch "$GOARCH" \
    -version "$VERSION"
else
  go run build/windows/gen_winres.go \
    -ico "$ICO_STAGE" \
    -syso "$SYSO_PATH" \
    -arch "$GOARCH" \
    -version "$VERSION"
fi

EXE_STAGE="${STAGE_DIR}/ClipGear.exe"
echo "==> Building ClipGear executable (windows/${GOARCH}, v${VERSION})..."
CGO_ENABLED=0 GOOS=windows GOARCH="$GOARCH" \
  go build -trimpath -ldflags="-s -w -H=windowsgui -X clipgear/pkg/model.Version=${VERSION}" \
  -o "$EXE_STAGE" \
  ./cmd/desktop

rm -f "$SYSO_PATH"

echo "==> Verifying PE header & packaging ${ZIP_PATH}..."
rm -f "$ZIP_PATH"
go run build/windows/gen_winres.go \
  -verify-pe "$EXE_STAGE" \
  -arch "$GOARCH" \
  -zip "$ZIP_PATH" \
  -zip-exe "$EXE_STAGE"
echo "==> Created ${ZIP_PATH} ($(du -h "$ZIP_PATH" | awk '{print $1}'))"

if [[ "${SKIP_NSIS:-0}" != "1" ]]; then
  MAKENSIS_BIN=""
  if command -v makensis >/dev/null 2>&1; then
    MAKENSIS_BIN="$(command -v makensis)"
  elif [[ -x "/c/Program Files (x86)/NSIS/makensis.exe" ]]; then
    MAKENSIS_BIN="/c/Program Files (x86)/NSIS/makensis.exe"
  elif [[ -x "/c/Program Files/NSIS/makensis.exe" ]]; then
    MAKENSIS_BIN="/c/Program Files/NSIS/makensis.exe"
  fi

  if [[ -n "$MAKENSIS_BIN" ]]; then
    QUAD_VERSION="$(go run build/windows/gen_winres.go -print-quad-version -version "$VERSION")"
    NSIS_BIN_PATH="$EXE_STAGE"
    NSIS_ICO_PATH="$ICO_STAGE"
    NSIS_OUT_PATH="$(pwd)/${SETUP_PATH}"
    NSIS_SCRIPT_PATH="build/windows/installer.nsi"
    if command -v cygpath >/dev/null 2>&1; then
      NSIS_BIN_PATH="$(cygpath -w "$EXE_STAGE")"
      NSIS_ICO_PATH="$(cygpath -w "$ICO_STAGE")"
      NSIS_OUT_PATH="$(cygpath -w "$NSIS_OUT_PATH")"
      NSIS_SCRIPT_PATH="$(cygpath -w "$NSIS_SCRIPT_PATH")"
    fi

    echo "==> Building NSIS installer ${SETUP_PATH}..."
    rm -f "$SETUP_PATH"
    MSYS2_ARG_CONV_EXCL="*" "$MAKENSIS_BIN" -V2 \
      "-DVERSION=${VERSION}" \
      "-DQUAD_VERSION=${QUAD_VERSION}" \
      "-DARCH_LABEL=${ARCH_LABEL}" \
      "-DBIN_PATH=${NSIS_BIN_PATH}" \
      "-DICO_PATH=${NSIS_ICO_PATH}" \
      "-DOUT_PATH=${NSIS_OUT_PATH}" \
      "$NSIS_SCRIPT_PATH"
    echo "==> Created ${SETUP_PATH} ($(du -h "$SETUP_PATH" | awk '{print $1}'))"
  elif [[ "${REQUIRE_NSIS:-0}" == "1" ]]; then
    echo "makensis not found while REQUIRE_NSIS=1" >&2
    exit 1
  else
    echo "==> Skipping NSIS installer (install 'nsis' / 'makensis' to also generate ${SETUP_NAME})"
  fi
fi
