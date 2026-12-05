#!/usr/bin/env bash
# Wrap a built cozysoc executable in the minimal Cozy SOC.app bundle the
# installed service runs from. macOS grants Local Network access to a launchd
# agent only through an app that LaunchServices knows, so the service needs
# this bundle to reach the gateway and local resolvers.
#
# The Info.plist is cmd/cozysoc/macos/Info.plist.template with
# COZYSOC_VERSION (MAJOR.MINOR.PATCH) and COZYSOC_BUILD_NUMBER (a positive
# integer) filled in, or 0.0.0 and 0 when they are unset. They must be the
# values stamped into EXECUTABLE with -ldflags, because `cozysoc service
# install` accepts only the Info.plist its own version and build number render.
#
# The bundle is ad-hoc signed unless COZYSOC_CODESIGN_IDENTITY names a
# code-signing identity in your keychain (see `security find-identity -v -p
# codesigning`). macOS remembers Local Network and Keychain permissions by code
# signature: an ad-hoc signature changes with every build, while a stable
# identity keeps them across rebuilds. A named identity also signs with the
# hardened runtime and a secure timestamp, which notarization needs; no
# entitlements are added. Either way this is a developer build, not a release
# signature.
set -euo pipefail

if [[ $# -ne 2 ]]; then
  echo "usage: $0 EXECUTABLE APP_DIR (APP_DIR must end in 'Cozy SOC.app' and not exist)" >&2
  exit 2
fi
if [[ $(uname -s) != Darwin ]]; then
  echo "the Cozy SOC.app bundle is built only on macOS" >&2
  exit 2
fi
executable=$1
app=$2
if [[ $(basename "$app") != "Cozy SOC.app" ]]; then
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

repo_root=$(git -C "$(dirname "$0")" rev-parse --show-toplevel)
template="$repo_root/cmd/cozysoc/macos/Info.plist.template"
for placeholder in @COZYSOC_VERSION@ @COZYSOC_BUILD_NUMBER@; do
  if [[ $(grep -o "$placeholder" "$template" | wc -l | tr -d ' ') != 1 ]]; then
    echo "the Info.plist template must hold $placeholder exactly once" >&2
    exit 2
  fi
done
# `cozysoc service install` refuses group- or world-writable bundle paths.
umask 022
mkdir -p "$app/Contents/MacOS"
chmod 0755 "$app" "$app/Contents" "$app/Contents/MacOS"
sed -e "s/@COZYSOC_VERSION@/$app_version/" -e "s/@COZYSOC_BUILD_NUMBER@/$app_build/" "$template" > "$app/Contents/Info.plist"
cp "$executable" "$app/Contents/MacOS/cozysoc"
chmod 0755 "$app/Contents/MacOS/cozysoc"
chmod 0644 "$app/Contents/Info.plist"
identity=${COZYSOC_CODESIGN_IDENTITY:--}
if [[ $identity == - ]]; then
  /usr/bin/codesign --force --sign - --timestamp=none "$app"
else
  /usr/bin/codesign --force --sign "$identity" --options runtime --timestamp "$app"
fi
/usr/bin/codesign --verify --strict "$app"
