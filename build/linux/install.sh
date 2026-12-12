#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

UNINSTALL=0
CUSTOM_PREFIX="${PREFIX:-}"
DEST_ROOT="${DESTDIR:-}"
BIN_SRC=""
DESKTOP_SRC=""
ICON_SRC=""

while [[ $# -gt 0 ]]; do
  case "$1" in
    --uninstall|-u)
      UNINSTALL=1
      shift
      ;;
    --prefix)
      CUSTOM_PREFIX="${2:-}"
      shift 2
      ;;
    --bin)
      BIN_SRC="${2:-}"
      shift 2
      ;;
    --desktop)
      DESKTOP_SRC="${2:-}"
      shift 2
      ;;
    --icon)
      ICON_SRC="${2:-}"
      shift 2
      ;;
    --help|-h)
      cat <<'EOF'
Usage: ./install.sh [options]

Options:
  --prefix <dir>     Install prefix (default: ~/.local for user, /usr/local for root)
  --bin <path>       Path to compiled clipgear binary
  --desktop <path>   Path to com.sunshow.clipgear.desktop
  --icon <path>      Path to com.sunshow.clipgear.png (256x256)
  --uninstall, -u    Remove installed ClipGear files
  --help, -h         Show this help message
EOF
      exit 0
      ;;
    *)
      echo "Unknown option: $1" >&2
      exit 2
      ;;
  esac
done

if [[ -z "$CUSTOM_PREFIX" ]]; then
  if [[ "${EUID:-$(id -u)}" -eq 0 ]]; then
    CUSTOM_PREFIX="/usr/local"
  else
    CUSTOM_PREFIX="${HOME}/.local"
  fi
fi

TARGET_PREFIX="${DEST_ROOT}${CUSTOM_PREFIX}"
BIN_DEST="${TARGET_PREFIX}/bin/clipgear"
APP_DIR="${TARGET_PREFIX}/share/applications"
DESKTOP_DEST="${APP_DIR}/com.sunshow.clipgear.desktop"
ICON_DIR="${TARGET_PREFIX}/share/icons/hicolor/256x256/apps"
ICON_DEST="${ICON_DIR}/com.sunshow.clipgear.png"

refresh_desktop_caches() {
  if [[ -n "$DEST_ROOT" ]]; then
    return 0
  fi
  if command -v update-desktop-database >/dev/null 2>&1 && [[ -d "$APP_DIR" ]]; then
    update-desktop-database -q "$APP_DIR" 2>/dev/null || true
  fi
  if command -v gtk-update-icon-cache >/dev/null 2>&1 && [[ -d "${TARGET_PREFIX}/share/icons/hicolor" ]]; then
    gtk-update-icon-cache -q -t -f "${TARGET_PREFIX}/share/icons/hicolor" 2>/dev/null || true
  fi
}

if [[ "$UNINSTALL" -eq 1 ]]; then
  rm -f "$BIN_DEST" "$DESKTOP_DEST" "$ICON_DEST"
  if [[ -z "$DEST_ROOT" && "${EUID:-$(id -u)}" -ne 0 ]]; then
    AUTOSTART_FILE="${XDG_CONFIG_HOME:-${HOME}/.config}/autostart/com.sunshow.clipgear.desktop"
    rm -f "$AUTOSTART_FILE"
  fi
  refresh_desktop_caches
  echo "Uninstalled ClipGear from ${TARGET_PREFIX}"
  exit 0
fi

if [[ -z "$BIN_SRC" ]]; then
  if [[ -f "${SCRIPT_DIR}/clipgear" ]]; then
    BIN_SRC="${SCRIPT_DIR}/clipgear"
  elif [[ -f "${SCRIPT_DIR}/../../bin/clipgear" ]]; then
    BIN_SRC="${SCRIPT_DIR}/../../bin/clipgear"
  fi
fi

if [[ -z "$DESKTOP_SRC" ]]; then
  if [[ -f "${SCRIPT_DIR}/com.sunshow.clipgear.desktop" ]]; then
    DESKTOP_SRC="${SCRIPT_DIR}/com.sunshow.clipgear.desktop"
  fi
fi

if [[ -z "$ICON_SRC" ]]; then
  if [[ -f "${SCRIPT_DIR}/com.sunshow.clipgear.png" ]]; then
    ICON_SRC="${SCRIPT_DIR}/com.sunshow.clipgear.png"
  elif [[ -f "${SCRIPT_DIR}/../../build/bin/com.sunshow.clipgear.png" ]]; then
    ICON_SRC="${SCRIPT_DIR}/../../build/bin/com.sunshow.clipgear.png"
  fi
fi

if [[ -z "$BIN_SRC" || ! -f "$BIN_SRC" ]]; then
  echo "clipgear binary not found (build first or pass --bin <path>)" >&2
  exit 1
fi
if [[ -z "$DESKTOP_SRC" || ! -f "$DESKTOP_SRC" ]]; then
  echo "com.sunshow.clipgear.desktop not found (pass --desktop <path>)" >&2
  exit 1
fi
if [[ -z "$ICON_SRC" || ! -f "$ICON_SRC" ]]; then
  echo "com.sunshow.clipgear.png not found (pass --icon <path>)" >&2
  exit 1
fi

install -Dm755 "$BIN_SRC" "$BIN_DEST"
install -Dm644 "$ICON_SRC" "$ICON_DEST"

mkdir -p "$APP_DIR"
EXEC_LINE="${CUSTOM_PREFIX}/bin/clipgear"
if [[ "$CUSTOM_PREFIX" == "/usr" || "$CUSTOM_PREFIX" == "/usr/local" ]]; then
  EXEC_LINE="clipgear"
fi
sed -e "s|^Exec=.*|Exec=${EXEC_LINE}|" -e "s|^TryExec=.*|TryExec=${EXEC_LINE}|" "$DESKTOP_SRC" > "$DESKTOP_DEST"
chmod 0644 "$DESKTOP_DEST"

refresh_desktop_caches

echo "Installed ClipGear to ${TARGET_PREFIX}"
echo "  Binary : ${BIN_DEST}"
echo "  Desktop: ${DESKTOP_DEST}"
echo "  Icon   : ${ICON_DEST}"
if [[ -z "$DEST_ROOT" && ":$PATH:" != *":${CUSTOM_PREFIX}/bin:"* ]]; then
  echo "Note: Add ${CUSTOM_PREFIX}/bin to your PATH so 'clipgear' can be invoked from terminal and Hyprland bindings."
fi
