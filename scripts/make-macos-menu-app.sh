#!/usr/bin/env bash
# Build the Cozy SOC menu-bar app (ADR 0012 §1) and assemble Cozy SOC.app
# around a built cozysoc executable, for local testing and CI.
#
#   Contents/MacOS/Cozy SOC                                  menu-bar app (main executable)
#   Contents/MacOS/cozysoc                                   the controller
#   Contents/Library/LaunchAgents/com.cozysoc.controller.plist  agent SMAppService registers
#   Contents/Resources/ui/dist                               built UI, when UI_DIST is given
#   Contents/Info.plist
#
# The bundle is always signed ad hoc: this script is not a release or a
# developer-identity signing path. Building and launching the app registers
# nothing; only the app's Turn On does.
set -euo pipefail

usage="usage: $0 DEST COZYSOC_BINARY [UI_DIST] (DEST must end in 'Cozy SOC.app' and not exist)"
if [[ $# -lt 2 || $# -gt 3 ]]; then
  echo "$usage" >&2
  exit 2
fi
if [[ $(uname -s) != Darwin ]]; then
  echo "the Cozy SOC menu app is built only on macOS" >&2
  exit 2
fi
app=$1
executable=$2
ui_dist=${3:-}
# A relative path starting with "-" would be read as an option by find and cp.
if [[ $ui_dist == -* ]]; then
  ui_dist=./$ui_dist
fi
if [[ $(basename "$app") != "Cozy SOC.app" ]]; then
  echo "DEST must be named 'Cozy SOC.app'" >&2
  exit 2
fi
if [[ -e $app || -L $app ]]; then
  echo "destination already exists: $app" >&2
  exit 2
fi
if [[ ! -f $executable || -L $executable || ! -x $executable ]]; then
  echo "not a regular executable file: $executable" >&2
  exit 2
fi
if [[ -n $ui_dist && ( ! -f $ui_dist/index.html || -L $ui_dist ) ]]; then
  echo "UI_DIST must be a built UI directory with index.html: $ui_dist" >&2
  exit 2
fi
# cp -R copies a symlink as a symlink, which could point the bundled UI outside
# the app, so refuse one anywhere in the tree.
if [[ -n $ui_dist && -n $(find -- "$ui_dist" -type l -print -quit) ]]; then
  echo "UI_DIST must not contain symlinks: $(find -- "$ui_dist" -type l -print -quit)" >&2
  exit 2
fi

repo_root=$(git -C "$(dirname "$0")" rev-parse --show-toplevel)
package="$repo_root/macos/CozySOCApp"

# xcrun selects Xcode's Swift, whose compiler matches the macOS SDK; another
# toolchain earlier on PATH may not.
xcrun swift build -c release --arch arm64 --package-path "$package" --product CozySOCApp
bin_dir=$(xcrun swift build -c release --arch arm64 --package-path "$package" --show-bin-path)
menu_executable="$bin_dir/CozySOCApp"

for binary in "$menu_executable" "$executable"; do
  archs=$(/usr/bin/lipo -archs "$binary")
  if [[ $archs != arm64 ]]; then
    echo "expected an arm64-only executable, got '$archs': $binary" >&2
    exit 1
  fi
done

app_parent=$(cd "$(dirname "$app")" && pwd -P)
app="$app_parent/Cozy SOC.app"
# `cozysoc service install` refuses group- or world-writable bundle paths.
umask 022
stage=$(mktemp -d "$app_parent/.cozysoc-menu-app.XXXXXX")
trap 'rm -rf "$stage"' EXIT
bundle="$stage/Cozy SOC.app"
mkdir -p "$bundle/Contents/MacOS" "$bundle/Contents/Library/LaunchAgents" "$bundle/Contents/Resources"
cp "$package/Bundle/Info.plist" "$bundle/Contents/Info.plist"
cp "$package/Bundle/LaunchAgents/com.cozysoc.controller.plist" "$bundle/Contents/Library/LaunchAgents/com.cozysoc.controller.plist"
cp "$menu_executable" "$bundle/Contents/MacOS/Cozy SOC"
cp "$executable" "$bundle/Contents/MacOS/cozysoc"
if [[ -n $ui_dist ]]; then
  mkdir -p "$bundle/Contents/Resources/ui/dist"
  cp -R "$ui_dist/." "$bundle/Contents/Resources/ui/dist/"
fi
chmod -R u=rwX,go=rX "$bundle"
/usr/bin/plutil -lint "$bundle/Contents/Info.plist" "$bundle/Contents/Library/LaunchAgents/com.cozysoc.controller.plist" >/dev/null

# Inside-out: the controller first, under a fixed identifier rather than the
# file name codesign would otherwise use, then the app, which seals it.
/usr/bin/codesign --force --sign - --timestamp=none --identifier com.cozysoc.controller.cozysoc "$bundle/Contents/MacOS/cozysoc"
/usr/bin/codesign --force --sign - --timestamp=none "$bundle"
/usr/bin/codesign --verify --strict --deep "$bundle"

if [[ -e $app || -L $app ]]; then
  echo "destination appeared during build: $app" >&2
  exit 2
fi
mv "$bundle" "$app"
echo "Built ad-hoc signed menu app: $app"
