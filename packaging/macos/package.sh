#!/bin/sh
# Build a self-contained macOS .app bundle for ParenPoint.
#
# Usage:
#   packaging/macos/package.sh [--dmg]
#
# Environment overrides:
#   VERSION       CFBundleShortVersionString (default: 0.1.0)
#   BUILD         CFBundleVersion (default: 1)
#   BUNDLE_ID     CFBundleIdentifier (default: com.parenpoint.ParenPoint)
#   MIN_OS        LSMinimumSystemVersion (default: 27.0, matching Homebrew SDL3)
#   SDL3_DYLIB    path to libSDL3.dylib to bundle (default: detect via brew/system)
#   DIST_DIR      output directory (default: <repo>/dist)
set -eu

ROOT="$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd)"
cd "$ROOT"

APP_NAME="ParenPoint"
BUNDLE_ID="${BUNDLE_ID:-com.parenpoint.ParenPoint}"
VERSION="${VERSION:-0.1.0}"
BUILD="${BUILD:-1}"
MIN_OS="${MIN_OS:-27.0}"
DIST_DIR="${DIST_DIR:-$ROOT/dist}"
APP="$DIST_DIR/$APP_NAME.app"

MAKE_DMG=0
for arg in "$@"; do
	case "$arg" in
	--dmg)
		MAKE_DMG=1
		;;
	-h | --help)
		sed -n '2,14p' "$0" | sed 's/^# \{0,1\}//'
		exit 0
		;;
	*)
		echo "unknown option: $arg (try --help)" >&2
		exit 2
		;;
	esac
done

SDL3_DYLIB="${SDL3_DYLIB:-}"
if [ -z "$SDL3_DYLIB" ]; then
	for p in \
		"$(brew --prefix sdl3 2>/dev/null || true)/lib/libSDL3.dylib" \
		/opt/homebrew/lib/libSDL3.dylib \
		/usr/local/lib/libSDL3.dylib \
		/opt/local/lib/libSDL3.dylib; do
		if [ -f "$p" ]; then
			SDL3_DYLIB="$p"
			break
		fi
	done
fi
if [ -z "$SDL3_DYLIB" ] || [ ! -f "$SDL3_DYLIB" ]; then
	echo "error: libSDL3.dylib not found; install SDL3 (brew install sdl3) or set SDL3_DYLIB" >&2
	exit 1
fi

# The bundled dylib must only depend on macOS system libraries; anything else
# would need to be copied and rewritten with install_name_tool as well.
non_system="$(otool -L "$SDL3_DYLIB" | tail -n +3 | awk '{print $1}' | grep -Ev '^(/usr/lib/|/System/Library/)' || true)"
if [ -n "$non_system" ]; then
	echo "error: $SDL3_DYLIB has non-system dependencies that are not bundled:" >&2
	echo "$non_system" >&2
	exit 1
fi

WORK="$(mktemp -d "${TMPDIR:-/tmp}/parenpoint-package.XXXXXX")"
trap 'rm -rf "$WORK"' EXIT

echo "==> Building $APP_NAME $VERSION ($(uname -m))"
rm -rf "$APP"
mkdir -p "$APP/Contents/MacOS" "$APP/Contents/Resources" "$APP/Contents/Frameworks"
go build -tags gui -trimpath -ldflags="-s -w" -o "$APP/Contents/MacOS/$APP_NAME" ./cmd/calc-emacs

echo "==> Writing Info.plist"
sed \
	-e "s/__VERSION__/$VERSION/g" \
	-e "s/__BUILD__/$BUILD/g" \
	-e "s/__MIN_OS__/$MIN_OS/g" \
	packaging/macos/Info.plist >"$APP/Contents/Info.plist"

echo "==> Building AppIcon.icns"
ICON_SRC="$ROOT/packaging/macos/AppIcon.png"
mkdir -p "$WORK/AppIcon.iconset"
for spec in \
	"16 icon_16x16.png" \
	"32 icon_16x16@2x.png" \
	"32 icon_32x32.png" \
	"64 icon_32x32@2x.png" \
	"128 icon_128x128.png" \
	"256 icon_128x128@2x.png" \
	"256 icon_256x256.png" \
	"512 icon_256x256@2x.png" \
	"512 icon_512x512.png" \
	"1024 icon_512x512@2x.png"; do
	set -- $spec
	sips -z "$1" "$1" "$ICON_SRC" --out "$WORK/AppIcon.iconset/$2" >/dev/null
done
iconutil -c icns "$WORK/AppIcon.iconset" -o "$APP/Contents/Resources/AppIcon.icns"

echo "==> Bundling SDL3 ($SDL3_DYLIB)"
cp -fL "$SDL3_DYLIB" "$APP/Contents/Frameworks/libSDL3.dylib"
chmod u+w "$APP/Contents/Frameworks/libSDL3.dylib"
install_name_tool -id "@rpath/libSDL3.dylib" "$APP/Contents/Frameworks/libSDL3.dylib"

echo "==> Signing (ad-hoc)"
codesign --force --sign - "$APP/Contents/Frameworks/libSDL3.dylib"
codesign --force --sign - "$APP"
codesign --verify --deep --strict "$APP"

echo "==> Ready: $APP"
if [ "$MAKE_DMG" = 1 ]; then
	echo "==> Creating DMG"
	STAGE="$WORK/dmg"
	mkdir -p "$STAGE"
	cp -R "$APP" "$STAGE/"
	ln -s /Applications "$STAGE/Applications"
	DMG="$DIST_DIR/$APP_NAME-$VERSION-$(uname -m).dmg"
	rm -f "$DMG"
	hdiutil create -quiet -volname "$APP_NAME" -srcfolder "$STAGE" -ov -format UDZO "$DMG"
	echo "==> Ready: $DMG"
fi
