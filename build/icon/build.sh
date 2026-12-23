#!/bin/bash
# Rebuilds all icon files and the Windows resources (needs macOS for iconutil).
set -euo pipefail
cd "$(dirname "$0")/../.."
go run ./build/icon
iconutil -c icns build/icon/ewake.iconset -o build/icon/ewake.icns
rm -r build/icon/ewake.iconset
