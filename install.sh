#!/bin/bash
set -e

SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
cd "$SCRIPT_DIR"

echo "=========================================="
echo " DAG Installer"
echo "=========================================="

# 1. Build binary if needed
if [ ! -f "bin/dag" ]; then
    echo "==> Building DAG binary..."
    mkdir -p bin
    go build -ldflags="-s -w" -o bin/dag .
fi

# 2. System-wide installation
SUDO=""
if [ "$EUID" -ne 0 ]; then
    if command -v sudo &>/dev/null; then
        SUDO="sudo"
    else
        echo "ERROR: Please run as root or install sudo." >&2
        exit 1
    fi
fi

echo "==> Installing DAG binary to /usr/local/bin/dag..."
$SUDO mkdir -p /usr/local/bin /usr/share/applications /usr/share/pixmaps /usr/share/icons/hicolor/48x48/apps
$SUDO cp -f bin/dag /usr/local/bin/dag
$SUDO chmod 755 /usr/local/bin/dag

echo "==> Installing desktop launcher and icon..."
$SUDO cp -f assets/dag.desktop /usr/share/applications/dag.desktop
$SUDO chmod 644 /usr/share/applications/dag.desktop
$SUDO cp -f assets/dag.png /usr/share/pixmaps/dag.png
$SUDO cp -f assets/dag.png /usr/share/icons/hicolor/48x48/apps/dag.png

$SUDO update-desktop-database /usr/share/applications 2>/dev/null || true
$SUDO gtk-update-icon-cache -f /usr/share/icons/hicolor 2>/dev/null || true

# 3. Synchronize into nearby GopiOS source tree if present
GOPIOS_SRC="$(cd "$SCRIPT_DIR/.." && pwd)/gopios/gopios/src"
if [ -d "$GOPIOS_SRC" ]; then
    echo "==> Synchronizing DAG into GopiOS OS image tree ($GOPIOS_SRC)..."
    mkdir -p "$GOPIOS_SRC/usr/bin" "$GOPIOS_SRC/usr/local/bin" "$GOPIOS_SRC/usr/share/applications" "$GOPIOS_SRC/usr/share/pixmaps" "$GOPIOS_SRC/usr/share/icons/hicolor/48x48/apps"
    cp -f bin/dag "$GOPIOS_SRC/usr/bin/dag"
    chmod 755 "$GOPIOS_SRC/usr/bin/dag"
    ln -sf /usr/bin/dag "$GOPIOS_SRC/usr/local/bin/dag"
    cp -f assets/dag.desktop "$GOPIOS_SRC/usr/share/applications/dag.desktop"
    cp -f assets/dag.png "$GOPIOS_SRC/usr/share/pixmaps/dag.png"
    cp -f assets/dag.png "$GOPIOS_SRC/usr/share/icons/hicolor/48x48/apps/dag.png"
fi

echo "=========================================="
echo " DAG installation complete!"
echo " Binary:   /usr/local/bin/dag"
echo " Launcher: /usr/share/applications/dag.desktop"
echo " Icon:     /usr/share/pixmaps/dag.png"
echo "=========================================="
