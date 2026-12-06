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
#   Contents/Frameworks/Sparkle.framework                       the updater (ADR 0012 §4), arm64 only, without
#                                                               its XPC services, headers and module maps
#   Contents/Resources/AppIcon.icns                             the app icon, from macos/CozySOCApp/Bundle/Resources
#   Contents/Resources/ui/dist                                  built UI, when UI_DIST is given
#
# Sparkle comes from the Swift package's pinned release (Package.swift and
# Package.resolved). The app is not sandboxed, so Sparkle's XPC services, which
# exist for sandboxed apps, are removed; Autoupdate and Updater.app stay.
# Everything is re-signed with this script's identity, inside-out: Sparkle's
# Autoupdate, Updater.app and the framework, keeping Sparkle's own
# org.sparkle-project.* identifiers, then the controller app, the menu
# executable and the outer app.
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
app_icon="$package/Bundle/Resources/AppIcon.icns"
resolved="$package/Package.resolved"
for template in "$app_template" "$controller_template"; do
  for placeholder in @COZYSOC_VERSION@ @COZYSOC_BUILD_NUMBER@; do
    if [[ $(grep -o "$placeholder" "$template" | wc -l | tr -d ' ') != 1 ]]; then
      echo "the Info.plist template $template must hold $placeholder exactly once" >&2
      exit 2
    fi
  done
done

# The one Sparkle release Package.resolved pins; the embedded framework must be
# that version.
if [[ $(/usr/bin/plutil -extract pins raw -o - "$resolved" 2>/dev/null) != 1 ||
  $(/usr/bin/plutil -extract pins.0.identity raw -o - "$resolved" 2>/dev/null) != sparkle ]]; then
  echo "$resolved must pin exactly one package, Sparkle" >&2
  exit 2
fi
sparkle_version=$(/usr/bin/plutil -extract pins.0.state.version raw -o - "$resolved")
if [[ ! $sparkle_version =~ ^2\.[0-9]+\.[0-9]+$ ]]; then
  echo "$resolved must pin a stable Sparkle 2 release, not '$sparkle_version'" >&2
  exit 2
fi

# xcrun selects Xcode's Swift, whose compiler matches the macOS SDK; another
# toolchain earlier on PATH may not.
xcrun swift build -c release --arch arm64 --package-path "$package" --product CozySOCApp
bin_dir=$(xcrun swift build -c release --arch arm64 --package-path "$package" --show-bin-path)
menu_executable="$bin_dir/CozySOCApp"
sparkle_source="$bin_dir/Sparkle.framework"
if [[ ! -d $sparkle_source || -L $sparkle_source ]]; then
  echo "the Swift build did not produce Sparkle.framework: $sparkle_source" >&2
  exit 1
fi

for binary in "$menu_executable" "$executable"; do
  archs=$(/usr/bin/lipo -archs "$binary")
  if [[ $archs != arm64 ]]; then
    echo "expected an arm64-only executable, got '$archs': $binary" >&2
    exit 1
  fi
done
# The menu executable loads Sparkle from Contents/Frameworks (Package.swift).
if ! load_commands=$(/usr/bin/otool -l "$menu_executable") ||
  ! grep -qE '^ +path @executable_path/\.\./Frameworks \(offset [0-9]+\)$' <<<"$load_commands"; then
  echo "the menu executable has no @executable_path/../Frameworks rpath for Sparkle" >&2
  exit 1
fi

app_parent=$(cd -- "$(dirname -- "$app")" && pwd -P)
app="$app_parent/Cozy SOC.app"
# `cozysoc service install` refuses group- or world-writable bundle paths.
umask 022
stage=$(mktemp -d "$app_parent/.cozysoc-app.XXXXXX")
trap 'rm -rf "$stage"' EXIT
bundle="$stage/Cozy SOC.app"
controller="$bundle/Contents/Helpers/Cozy SOC Controller.app"
sparkle="$bundle/Contents/Frameworks/Sparkle.framework"
mkdir -p "$bundle/Contents/MacOS" "$bundle/Contents/Library/LaunchAgents" "$bundle/Contents/Resources" "$bundle/Contents/Frameworks" "$controller/Contents/MacOS"
render() {
  sed -e "s/@COZYSOC_VERSION@/$app_version/" -e "s/@COZYSOC_BUILD_NUMBER@/$app_build/" "$1" > "$2"
}
render "$app_template" "$bundle/Contents/Info.plist"
render "$controller_template" "$controller/Contents/Info.plist"
cp -- "$agent_plist" "$bundle/Contents/Library/LaunchAgents/com.cozysoc.controller.plist"
cp -- "$app_icon" "$bundle/Contents/Resources/AppIcon.icns"
cp -- "$menu_executable" "$bundle/Contents/MacOS/Cozy SOC"
cp -- "$executable" "$controller/Contents/MacOS/cozysoc"
# ditto keeps the framework's symlinks and, with --arch, only the arm64 slice of
# each universal Mach-O.
/usr/bin/ditto --arch arm64 "$sparkle_source" "$sparkle"
# Not used by a non-sandboxed app (Sparkle's sandboxing guide) or at run time:
# the XPC services, headers and module maps, with their top-level links.
for name in XPCServices Headers PrivateHeaders Modules; do
  rm -rf -- "$sparkle/Versions/B/$name" "$sparkle/$name"
done
# Exactly Sparkle's framework layout: Versions/B, Versions/Current -> B, and
# the top-level links into Versions/Current. No other symlink anywhere.
expected_links="Autoupdate -> Versions/Current/Autoupdate
Resources -> Versions/Current/Resources
Sparkle -> Versions/Current/Sparkle
Updater.app -> Versions/Current/Updater.app
Versions/Current -> B"
found_links=""
while IFS= read -r link; do
  found_links+="${link#"$sparkle/"} -> $(readlink -- "$link")"$'\n'
done < <(find "$sparkle" -type l | LC_ALL=C sort)
if [[ ${found_links%$'\n'} != "$expected_links" || -n $(find "$bundle" -type l ! -path "$sparkle/*" -print -quit) ]]; then
  printf '%s' "$found_links" >&2
  echo "Sparkle.framework does not have the expected layout, or the app holds another symlink" >&2
  exit 1
fi
if [[ $(ls -A -- "$sparkle/Versions") != $'B\nCurrent' ||
  $(ls -A -- "$sparkle/Versions/B" | LC_ALL=C sort) != $'Autoupdate\nResources\nSparkle\nUpdater.app\n_CodeSignature' ]]; then
  echo "Sparkle.framework/Versions must hold exactly B and Current, and B only Sparkle's runtime parts" >&2
  exit 1
fi
for plist in "$sparkle/Versions/B/Resources/Info.plist" "$sparkle/Versions/B/Updater.app/Contents/Info.plist"; do
  if [[ $(/usr/bin/plutil -extract CFBundleShortVersionString raw -o - "$plist") != "$sparkle_version" ]]; then
    echo "$plist is not Sparkle $sparkle_version, the release Package.resolved pins" >&2
    exit 1
  fi
done
for binary in "$sparkle/Versions/B/Sparkle" "$sparkle/Versions/B/Autoupdate" "$sparkle/Versions/B/Updater.app/Contents/MacOS/Updater"; do
  archs=$(/usr/bin/lipo -archs "$binary")
  if [[ $archs != arm64 ]]; then
    echo "expected an arm64-only Sparkle executable after thinning, got '$archs': $binary" >&2
    exit 1
  fi
done
if [[ -n $ui_dist ]]; then
  mkdir -p "$bundle/Contents/Resources/ui/dist"
  cp -R -- "$ui_dist/." "$bundle/Contents/Resources/ui/dist/"
fi
chmod -R u=rwX,go=rX "$bundle"
# Stray extended attributes (quarantine, Finder info, provenance) are outside
# the signature and can make codesign or notarization fail.
/usr/bin/xattr -cr "$bundle"
/usr/bin/plutil -lint "$bundle/Contents/Info.plist" "$controller/Contents/Info.plist" "$bundle/Contents/Library/LaunchAgents/com.cozysoc.controller.plist" >/dev/null

# sign PATH IDENTIFIER signs one app, framework or executable ad hoc, or with
# the named identity, the hardened runtime and a secure timestamp. Signing an
# app signs its main executable with the app's identifier and seals the rest of
# the app. --force replaces Sparkle's own ad-hoc signatures and drops the
# entitlements they carried; ADR 0012 allows none.
sign() {
  local options=(--force --identifier "$2")
  if [[ $identity == - ]]; then
    options+=(--sign - --timestamp=none)
  else
    options+=(--sign "$identity" --options runtime --timestamp)
  fi
  /usr/bin/codesign "${options[@]}" "$1"
}
# Inside-out. Sparkle first, under its own identifiers: Autoupdate, then
# Updater.app, then the framework, which seals both. Autoupdate signed with the
# app's identity is also what lets Sparkle swap the app atomically (ADR 0012
# §3). Then the controller app, so its main executable cozysoc carries the
# identifier com.cozysoc.controller that the Local Network grant and Keychain
# access depend on; then the menu executable; then the outer app, which signs
# the menu executable again as its main executable and seals everything.
sign "$sparkle/Versions/B/Autoupdate" org.sparkle-project.Sparkle.Autoupdate
sign "$sparkle/Versions/B/Updater.app" org.sparkle-project.Sparkle.Updater
sign "$sparkle" org.sparkle-project.Sparkle
sign "$controller" com.cozysoc.controller
sign "$bundle/Contents/MacOS/Cozy SOC" com.cozysoc.app
sign "$bundle" com.cozysoc.app
/usr/bin/codesign --verify --strict --deep "$bundle"
# Read the identifiers back: a signature is only what codesign reports.
signed_paths=("$sparkle/Versions/B/Autoupdate" "$sparkle/Versions/B/Updater.app" "$sparkle"
  "$controller/Contents/MacOS/cozysoc" "$controller" "$bundle/Contents/MacOS/Cozy SOC" "$bundle")
signed_identifiers=(org.sparkle-project.Sparkle.Autoupdate org.sparkle-project.Sparkle.Updater org.sparkle-project.Sparkle
  com.cozysoc.controller com.cozysoc.controller com.cozysoc.app com.cozysoc.app)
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
