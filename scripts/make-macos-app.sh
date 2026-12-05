#!/usr/bin/env bash
# Build the Cozy SOC menu-bar app (ADR 0012 §1, macos/CozySOCApp) and assemble
# Cozy SOC.app around a built cozysoc executable:
#
#   Contents/MacOS/Cozy SOC                                     menu-bar app, the main executable
#   Contents/Info.plist                                         rendered from cmd/cozysoc/macos/App-Info.plist.template (com.cozysoc.app)
#   Contents/Helpers/Cozy SOC Controller.app                    the controller app (com.cozysoc.controller):
#     Contents/MacOS/cozysoc                                      copy of EXECUTABLE, its main executable
#     Contents/Info.plist                                         rendered from cmd/cozysoc/macos/Controller-Info.plist.template
#   Contents/Library/LaunchAgents/com.cozysoc.controller.plist  agent the app registers with SMAppService
#   Contents/Resources/ui/dist                                  built UI, when UI_DIST is given
#
# macOS grants a launchd agent Local Network access only through an app that
# LaunchServices knows, and keys the grant on that app's signature and main
# executable (Apple TN3179). The controller is therefore the main executable of
# its own app, com.cozysoc.controller, nested where Apple places helper apps;
# both the app's own service and the developer `cozysoc service install` run
# it. A cozysoc that is only an extra executable of an app whose main
# executable is the menu app is denied Local Network access.
#
# Each Info.plist is its template with COZYSOC_VERSION (MAJOR.MINOR.PATCH) and
# COZYSOC_BUILD_NUMBER (a positive integer) filled in, or 0.0.0 and 0 when they
# are unset. They must be the values stamped into EXECUTABLE with -ldflags:
# `cozysoc service install` accepts only the Info.plists its own version and
# build number render, and the menu app registers only a controller that
# reports its own version.
#
# The bundle is ad-hoc signed unless COZYSOC_CODESIGN_IDENTITY names a
# code-signing identity in your keychain (see `security find-identity -v -p
# codesigning`). macOS remembers Local Network and Keychain permissions by code
# signature: an ad-hoc signature changes with every build, while a stable
# identity keeps them across rebuilds. A named identity also signs with the
# hardened runtime and a secure timestamp, which notarization needs; no
# entitlements are added. Either way this is a developer build, not a release
# signature. Building and launching the app registers nothing; only the app's
# Turn On does.
#
# Needs Xcode (xcrun swift) and an Apple Silicon EXECUTABLE.
set -euo pipefail

usage="usage: $0 EXECUTABLE APP_DIR [UI_DIST] (APP_DIR must end in 'Cozy SOC.app' and not exist)"
if [[ $# -lt 2 || $# -gt 3 ]]; then
  echo "$usage" >&2
  exit 2
fi
if [[ $(uname -s) != Darwin ]]; then
  echo "the Cozy SOC.app bundle is built only on macOS" >&2
  exit 2
fi
executable=$1
app=$2
ui_dist=${3:-}
# A relative path starting with "-" would be read as an option by cd, find, cp
# or lipo.
if [[ $executable == -* ]]; then
  executable=./$executable
fi
if [[ $app == -* ]]; then
  app=./$app
fi
if [[ $ui_dist == -* ]]; then
  ui_dist=./$ui_dist
fi
if [[ $(basename -- "$app") != "Cozy SOC.app" ]]; then
  echo "APP_DIR must be named 'Cozy SOC.app'" >&2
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
# The same patterns as cmd/cozysoc/version.go.
app_version=${COZYSOC_VERSION:-0.0.0}
app_build=${COZYSOC_BUILD_NUMBER:-0}
if [[ -n ${COZYSOC_VERSION:-} && ! $COZYSOC_VERSION =~ ^(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})$ ]]; then
  echo "COZYSOC_VERSION must be MAJOR.MINOR.PATCH without leading zeros" >&2
  exit 2
fi
if [[ -n ${COZYSOC_BUILD_NUMBER:-} && ! $COZYSOC_BUILD_NUMBER =~ ^[1-9][0-9]{0,8}$ ]]; then
  echo "COZYSOC_BUILD_NUMBER must be a positive integer" >&2
  exit 2
fi
# A stamp needs both values: the app's Info.plist carries both, and the menu
# app and `cozysoc service install` refuse a version without a build number.
if [[ -n ${COZYSOC_VERSION:-} && -z ${COZYSOC_BUILD_NUMBER:-} || -z ${COZYSOC_VERSION:-} && -n ${COZYSOC_BUILD_NUMBER:-} ]]; then
  echo "set both COZYSOC_VERSION and COZYSOC_BUILD_NUMBER, or neither" >&2
  exit 2
fi
identity=${COZYSOC_CODESIGN_IDENTITY:--}

repo_root=$(git -C "$(dirname -- "$0")" rev-parse --show-toplevel)
app_template="$repo_root/cmd/cozysoc/macos/App-Info.plist.template"
controller_template="$repo_root/cmd/cozysoc/macos/Controller-Info.plist.template"
package="$repo_root/macos/CozySOCApp"
agent_plist="$package/Bundle/LaunchAgents/com.cozysoc.controller.plist"
for template in "$app_template" "$controller_template"; do
  for placeholder in @COZYSOC_VERSION@ @COZYSOC_BUILD_NUMBER@; do
    if [[ $(grep -o "$placeholder" "$template" | wc -l | tr -d ' ') != 1 ]]; then
      echo "the Info.plist template $template must hold $placeholder exactly once" >&2
      exit 2
    fi
  done
done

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

app_parent=$(cd -- "$(dirname -- "$app")" && pwd -P)
app="$app_parent/Cozy SOC.app"
# `cozysoc service install` refuses group- or world-writable bundle paths.
umask 022
stage=$(mktemp -d "$app_parent/.cozysoc-app.XXXXXX")
trap 'rm -rf "$stage"' EXIT
bundle="$stage/Cozy SOC.app"
controller="$bundle/Contents/Helpers/Cozy SOC Controller.app"
mkdir -p "$bundle/Contents/MacOS" "$bundle/Contents/Library/LaunchAgents" "$bundle/Contents/Resources" "$controller/Contents/MacOS"
render() {
  sed -e "s/@COZYSOC_VERSION@/$app_version/" -e "s/@COZYSOC_BUILD_NUMBER@/$app_build/" "$1" > "$2"
}
render "$app_template" "$bundle/Contents/Info.plist"
render "$controller_template" "$controller/Contents/Info.plist"
cp -- "$agent_plist" "$bundle/Contents/Library/LaunchAgents/com.cozysoc.controller.plist"
cp -- "$menu_executable" "$bundle/Contents/MacOS/Cozy SOC"
cp -- "$executable" "$controller/Contents/MacOS/cozysoc"
if [[ -n $ui_dist ]]; then
  mkdir -p "$bundle/Contents/Resources/ui/dist"
  cp -R -- "$ui_dist/." "$bundle/Contents/Resources/ui/dist/"
fi
chmod -R u=rwX,go=rX "$bundle"
# Stray extended attributes (quarantine, Finder info, provenance) are outside
# the signature and can make codesign or notarization fail.
/usr/bin/xattr -cr "$bundle"
/usr/bin/plutil -lint "$bundle/Contents/Info.plist" "$controller/Contents/Info.plist" "$bundle/Contents/Library/LaunchAgents/com.cozysoc.controller.plist" >/dev/null

# sign BUNDLE IDENTIFIER signs one app ad hoc, or with the named identity, the
# hardened runtime and a secure timestamp. Signing an app signs its main
# executable with the app's identifier and seals the rest of the app.
sign() {
  local options=(--force --identifier "$2")
  if [[ $identity == - ]]; then
    options+=(--sign - --timestamp=none)
  else
    options+=(--sign "$identity" --options runtime --timestamp)
  fi
  /usr/bin/codesign "${options[@]}" "$1"
}
# Inside-out: the controller app first, so its main executable cozysoc carries
# the identifier com.cozysoc.controller that the Local Network grant and
# Keychain access depend on, then the outer app, which signs the menu
# executable as com.cozysoc.app and seals the signed controller app inside it.
sign "$controller" com.cozysoc.controller
sign "$bundle" com.cozysoc.app
/usr/bin/codesign --verify --strict --deep "$bundle"
# Read the identifiers back: a signature is only what codesign reports.
signed_paths=("$controller/Contents/MacOS/cozysoc" "$controller" "$bundle/Contents/MacOS/Cozy SOC" "$bundle")
signed_identifiers=(com.cozysoc.controller com.cozysoc.controller com.cozysoc.app com.cozysoc.app)
for i in "${!signed_paths[@]}"; do
  # Captured first: grep -q stops reading at the first match, and with
  # pipefail the writer's SIGPIPE would fail the check.
  if ! details=$(/usr/bin/codesign --display --verbose=2 "${signed_paths[i]}" 2>&1); then
    printf '%s\n' "$details" >&2
    echo "codesign cannot read the signature of ${signed_paths[i]}" >&2
    exit 1
  fi
  if ! grep -qx "Identifier=${signed_identifiers[i]}" <<<"$details"; then
    echo "codesign did not record the identifier ${signed_identifiers[i]} for ${signed_paths[i]}" >&2
    exit 1
  fi
done

if [[ -e $app || -L $app ]]; then
  echo "destination appeared during build: $app" >&2
  exit 2
fi
mv "$bundle" "$app"
echo "Built Cozy SOC.app: $app"
