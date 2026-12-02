#!/usr/bin/env bash
# Wrap a built cozysoc executable in the minimal Cozy SOC.app bundle the
# installed service runs from. macOS grants Local Network access to a launchd
# agent only through an app that LaunchServices knows, so the service needs
# this bundle to reach the gateway and local resolvers.
#
# The bundle is ad-hoc signed unless COZYSOC_CODESIGN_IDENTITY names a
# code-signing identity in your keychain (see `security find-identity -v -p
# codesigning`). macOS remembers Local Network and Keychain permissions by code
# signature: an ad-hoc signature changes with every build, while a stable
# identity keeps them across rebuilds. Either way this is a developer build, not
# a release signature.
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

repo_root=$(git -C "$(dirname "$0")" rev-parse --show-toplevel)
# `cozysoc service install` refuses group- or world-writable bundle paths.
umask 022
mkdir -p "$app/Contents/MacOS"
chmod 0755 "$app" "$app/Contents" "$app/Contents/MacOS"
cp "$repo_root/cmd/cozysoc/macos/Info.plist" "$app/Contents/Info.plist"
cp "$executable" "$app/Contents/MacOS/cozysoc"
chmod 0755 "$app/Contents/MacOS/cozysoc"
chmod 0644 "$app/Contents/Info.plist"
identity=${COZYSOC_CODESIGN_IDENTITY:--}
/usr/bin/codesign --force --sign "$identity" --timestamp=none "$app"
/usr/bin/codesign --verify --strict "$app"
