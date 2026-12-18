#!/bin/bash
set -euo pipefail
version=$1
exe=$2
out=$3
mkdir -p "$out"
out=$(cd "$out" && pwd)
test "$(sed -n 's/^var version = "\([0-9.]*\)".*/\1/p' cmd/"$exe"/main.go)" = "$version"
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
icon="$stage/AppIcon.iconset"
mkdir "$icon"
for s in 16 32 128 256 512; do
  sips -z "$s" "$s" assets/icon/AppIcon.png --out "$icon/icon_${s}x${s}.png" >/dev/null
  sips -z "$((s*2))" "$((s*2))" assets/icon/AppIcon.png --out "$icon/icon_${s}x${s}@2x.png" >/dev/null
done
python3 - "$icon" "$stage/AppIcon.icns" <<'PY'
import pathlib, struct, sys
def chunk(key,data):
    return key.encode()+struct.pack('>I',8+len(data))+data
parts=[]
for n,key,retina in [(16,'icp4','ic11'),(32,'icp5','ic12'),(128,'ic07','ic13'),(256,'ic08','ic14'),(512,'ic09','ic10')]:
    for code,suffix in [(key,''),(retina,'@2x')]:
        png=(pathlib.Path(sys.argv[1])/f'icon_{n}x{n}{suffix}.png').read_bytes()
        assert png.startswith(b'\x89PNG')
        assert struct.unpack('>II',png[16:24])==(n*(2 if suffix else 1),)*2
        parts.append(chunk(code,png))
pathlib.Path(sys.argv[2]).write_bytes(chunk('icns',b''.join(parts)))
PY
sed "s/{{VERSION}}/$version/g" platform/macos/Info.plist > "$stage/Info.plist"
/usr/libexec/PlistBuddy -c 'Set :LSMinimumSystemVersion 13.0' "$stage/Info.plist"
appname=$(/usr/libexec/PlistBuddy -c 'Print CFBundleName' "$stage/Info.plist")
export CGO_ENABLED=1 MACOSX_DEPLOYMENT_TARGET=13.0
for arch in amd64 arm64;do
  chip=Intel; cpu=x86_64
  if [[ "$arch" == arm64 ]];then chip=AppleSilicon;cpu=arm64;fi
  app="$stage/$chip/$appname.app"
  mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources"
  cp "$stage/Info.plist" "$app/Contents/"
  cp "$stage/AppIcon.icns" "$app/Contents/Resources/"
  GOARCH=$arch CC="clang -arch $cpu" go build -trimpath -tags no_emoji -ldflags "-s -w -X main.version=$version" -o "$app/Contents/MacOS/$exe" "./cmd/$exe"
  codesign --force --deep --sign - "$app"
  zip="$out/${appname// /}-$version-macOS-$chip.zip"
  ditto -c -k --sequesterRsrc --keepParent "$app" "$zip"
  ditto -x -k "$zip" "$stage/check-$chip"
  check="$stage/check-$chip/$appname.app"
  codesign --verify --deep --strict "$check"
  test "$(lipo -archs "$check/Contents/MacOS/$exe")" = "$cpu"
  test "$(/usr/libexec/PlistBuddy -c 'Print CFBundleShortVersionString' "$check/Contents/Info.plist")" = "$version"
  if [[ "$(uname -m)" == "$cpu" ]]; then "$check/Contents/MacOS/$exe" -help 2>&1 | grep 'smoke-test' >/dev/null; fi
done
cd "$out"
shasum -a 256 "${appname// /}-$version-macOS-"*.zip > "${appname// /}-$version-macOS-SHA256SUMS.txt"
shasum -a 256 -c "${appname// /}-$version-macOS-SHA256SUMS.txt"
