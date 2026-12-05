#!/usr/bin/env bash
set -euo pipefail

RAW_ARCH="${1:-}"
RAW_VERSION="${2:-0.5.3}"
ICON_PATH="${3:-}"

_CLI_IDENTITY="${CODESIGN_IDENTITY:-}"
_CLI_NOTARY_PROFILE="${NOTARY_PROFILE:-}"
if [[ -f ".env.signing" ]]; then
  # shellcheck disable=SC1091
  source ".env.signing"
fi
CODESIGN_IDENTITY="${_CLI_IDENTITY:-${CODESIGN_IDENTITY:--}}"
NOTARY_PROFILE="${_CLI_NOTARY_PROFILE:-${NOTARY_PROFILE:-}}"

if [[ -z "$RAW_ARCH" ]]; then
  echo "Usage: $0 <arm64|x64|amd64> [version] [icon_icns_path]" >&2
  exit 2
fi

case "$RAW_ARCH" in
  arm64|aarch64)
    GOARCH="arm64"
    ARCH_LABEL="arm64"
    EXPECTED_MACHO_ARCH="arm64"
    ;;
  x64|amd64|x86_64)
    GOARCH="amd64"
    ARCH_LABEL="x64"
    EXPECTED_MACHO_ARCH="x86_64"
    ;;
  *)
    echo "Unsupported macOS architecture: $RAW_ARCH" >&2
    exit 2
    ;;
esac

VERSION="${RAW_VERSION#v}"
OUT_DIR="build/bin"
DMG_NAME="ClipGear_${VERSION}_darwin_${ARCH_LABEL}.dmg"
DMG_PATH="${OUT_DIR}/${DMG_NAME}"

mkdir -p "$OUT_DIR"

WORK_DIR="$(mktemp -d "${TMPDIR:-/tmp}/clipgear-dmg-${ARCH_LABEL}-XXXXXX")"
cleanup() {
  rm -rf "$WORK_DIR"
}
trap cleanup EXIT

STAGE_DIR="${WORK_DIR}/stage"
APP_BUNDLE="${STAGE_DIR}/ClipGear.app"
mkdir -p "${APP_BUNDLE}/Contents/MacOS" "${APP_BUNDLE}/Contents/Resources"

echo "==> Building ClipGear binary (darwin/${GOARCH}, v${VERSION})..."
CGO_ENABLED=1 GOOS=darwin GOARCH="$GOARCH" \
  go build -trimpath -ldflags="-s -w -X clipgear/pkg/model.Version=${VERSION}" \
  -o "${APP_BUNDLE}/Contents/MacOS/clipgear" \
  ./cmd/desktop

ACTUAL_ARCH="$(lipo -archs "${APP_BUNDLE}/Contents/MacOS/clipgear")"
if [[ "$ACTUAL_ARCH" != "$EXPECTED_MACHO_ARCH" ]]; then
  echo "Architecture mismatch: expected ${EXPECTED_MACHO_ARCH}, got ${ACTUAL_ARCH}" >&2
  exit 1
fi

cp build/darwin/Info.plist "${APP_BUNDLE}/Contents/Info.plist"
/usr/libexec/PlistBuddy -c "Set :CFBundleShortVersionString ${VERSION}" "${APP_BUNDLE}/Contents/Info.plist"
/usr/libexec/PlistBuddy -c "Set :CFBundleVersion ${VERSION}" "${APP_BUNDLE}/Contents/Info.plist"

if [[ -n "$ICON_PATH" && -f "$ICON_PATH" ]]; then
  cp "$ICON_PATH" "${APP_BUNDLE}/Contents/Resources/AppIcon.icns"
else
  go run build/darwin/gen_icon.go "${APP_BUNDLE}/Contents/Resources/AppIcon.icns"
fi

CODESIGN_IDENTITY="$CODESIGN_IDENTITY" bash build/darwin/sign_app.sh "$APP_BUNDLE"

# 创建 /Applications 快捷软链，支持打开 DMG 后直接拖拽安装
ln -s /Applications "${STAGE_DIR}/Applications"

echo "==> Packaging ${DMG_PATH}..."
rm -f "$DMG_PATH"
for attempt in 1 2 3; do
  if hdiutil create -volname "ClipGear" -srcfolder "$STAGE_DIR" -ov -format UDZO "$DMG_PATH" >/dev/null; then
    break
  fi
  if [[ "$attempt" -eq 3 ]]; then
    echo "hdiutil create failed after 3 attempts" >&2
    exit 1
  fi
  sleep 2
done

if [[ "$CODESIGN_IDENTITY" != "-" ]]; then
  echo "==> Signing ${DMG_PATH}..."
  codesign --force --timestamp --sign "$CODESIGN_IDENTITY" "$DMG_PATH"
  codesign --verify --verbose=2 "$DMG_PATH"

  if [[ "${SKIP_NOTARIZE:-0}" != "1" ]]; then
    if [[ -n "$NOTARY_PROFILE" ]]; then
      echo "==> Submitting ${DMG_NAME} for Apple Notarization (profile: ${NOTARY_PROFILE})..."
      xcrun notarytool submit "$DMG_PATH" \
        --keychain-profile "$NOTARY_PROFILE" \
        --wait
      echo "==> Stapling notarization ticket to ${DMG_PATH}..."
      xcrun stapler staple "$DMG_PATH"
      xcrun stapler validate "$DMG_PATH"
    elif [[ -n "${APPLE_ID:-}" && -n "${APPLE_TEAM_ID:-}" && -n "${APPLE_APP_PASSWORD:-}" ]]; then
      echo "==> Submitting ${DMG_NAME} for Apple Notarization (Apple ID: ${APPLE_ID}, Team: ${APPLE_TEAM_ID})..."
      xcrun notarytool submit "$DMG_PATH" \
        --apple-id "$APPLE_ID" \
        --team-id "$APPLE_TEAM_ID" \
        --password "$APPLE_APP_PASSWORD" \
        --wait
      echo "==> Stapling notarization ticket to ${DMG_PATH}..."
      xcrun stapler staple "$DMG_PATH"
      xcrun stapler validate "$DMG_PATH"
    else
      echo "==> Skipping Apple Notarization (configure NOTARY_PROFILE or APPLE_ID/APPLE_TEAM_ID/APPLE_APP_PASSWORD to enable)"
    fi
  fi
fi

echo "==> Created ${DMG_PATH} ($(du -h "$DMG_PATH" | awk '{print $1}'))"
