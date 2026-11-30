#!/usr/bin/env bash
set -euo pipefail

APP_BUNDLE="${1:-}"
if [[ -z "$APP_BUNDLE" || ! -d "$APP_BUNDLE" ]]; then
  echo "Usage: $0 <path/to/App.app>" >&2
  exit 2
fi

_CLI_IDENTITY="${CODESIGN_IDENTITY:-}"
if [[ -f ".env.signing" ]]; then
  # shellcheck disable=SC1091
  source ".env.signing"
fi
IDENTITY="${_CLI_IDENTITY:-${CODESIGN_IDENTITY:--}}"

if [[ "$IDENTITY" == "-" ]]; then
  echo "==> Signing ${APP_BUNDLE} (ad-hoc)..."
  codesign --force --deep --sign - "$APP_BUNDLE"
  codesign --verify --deep --strict "$APP_BUNDLE"
else
  echo "==> Signing ${APP_BUNDLE} with Developer ID: ${IDENTITY}"
  codesign --force --options runtime --timestamp --sign "$IDENTITY" "$APP_BUNDLE"
  codesign --verify --deep --strict --verbose=2 "$APP_BUNDLE"
fi
