#!/bin/bash
# Builds the app and ewake-server into dist/. Runs on a Mac.
# Icon and Windows resources are checked in (rebuild: build/icon/build.sh).
set -euo pipefail
cd "$(dirname "$0")"
T=dist/tmp; APP="dist/ewake.app"
rm -rf $T; mkdir -p $T/ewake.app/Contents/{MacOS,Resources}

pids=()
for a in arm64 amd64; do
  CGO_ENABLED=1 GOARCH=$a MACOSX_DEPLOYMENT_TARGET=13.0 CGO_LDFLAGS="-framework UniformTypeIdentifiers" \
    CGO_CFLAGS="-Wno-deprecated-declarations" go build -trimpath -tags desktop,production -ldflags "-s -w" -o $T/mac-$a . & pids+=($!)
  CGO_ENABLED=0 GOOS=windows GOARCH=$a \
    go build -trimpath -tags desktop,production -ldflags "-s -w -H windowsgui" -o $T/ewake-windows-$a.exe . & pids+=($!)
done
for p in "${pids[@]}"; do wait "$p"; done

# ewake-server
srv() { go build -trimpath -ldflags "-s -w" -o "$T/srv/$1/ewake-server$2" ./cmd/ewake-server; }
pids=()
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 srv linux-amd64 "" & pids+=($!)
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 srv linux-arm64 "" & pids+=($!)
CGO_ENABLED=0 GOOS=linux GOARCH=arm GOARM=6 srv linux-armv6 "" & pids+=($!)
for a in arm64 amd64; do
  CGO_ENABLED=0 GOOS=windows GOARCH=$a srv windows-$a .exe & pids+=($!)
  CGO_ENABLED=1 GOARCH=$a MACOSX_DEPLOYMENT_TARGET=13.0 CGO_CFLAGS="-Wno-deprecated-declarations" srv mac-$a "" & pids+=($!)
done
for p in "${pids[@]}"; do wait "$p"; done
mkdir $T/srv/macos
lipo -create $T/srv/mac-{arm64,amd64}/ewake-server -output $T/srv/macos/ewake-server
codesign --force --sign - $T/srv/macos/ewake-server
rm -f dist/ewake-server-*
for s in macos linux-amd64 linux-arm64 linux-armv6; do
  COPYFILE_DISABLE=1 tar --no-xattrs --uid 0 --gid 0 -czf dist/ewake-server-$s.tar.gz -C $T/srv/$s ewake-server
done
for a in amd64 arm64; do zip -qXj dist/ewake-server-windows-$a.zip $T/srv/windows-$a/ewake-server.exe; done

lipo -create $T/mac-arm64 $T/mac-amd64 -output $T/ewake.app/Contents/MacOS/ewake
cp build/Info.plist $T/ewake.app/Contents/Info.plist
V=$(sed -n 's/.*id="version">\([0-9.]*\)<.*/\1/p' frontend/index.html) # single source of the version: About dialog
plutil -replace CFBundleShortVersionString -string "$V" $T/ewake.app/Contents/Info.plist
cp build/icon/ewake.icns $T/ewake.app/Contents/Resources/ewake.icns
codesign --force --sign - $T/ewake.app
rm -rf "$APP"; mv $T/ewake.app "$APP"; mv $T/ewake-windows-*.exe dist/
rm -f dist/ewake-macos.zip; ditto -c -k --norsrc --keepParent "$APP" dist/ewake-macos.zip
rm -rf $T

# Files for the GitHub release; the README links to the latest one. Publish after pushing:
# gh release create v$V dist/release/* --title "ewake $V"
(cd dist
for a in amd64 arm64; do rm -f ewake-windows-$a.zip; zip -qX ewake-windows-$a.zip ewake-windows-$a.exe; done
rm -rf release; mkdir release; mv ewake-macos.zip ewake-windows-{amd64,arm64}.zip ewake-server-*.{zip,tar.gz} release/
cd release; shasum -a 256 *.zip *.tar.gz > SHA256SUMS)
sed -i '' "s/^\*\*Download ([0-9.]*):/**Download ($V):/" README.md
ls -lh dist dist/release
