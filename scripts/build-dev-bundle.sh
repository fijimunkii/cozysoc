#!/usr/bin/env bash
set -euo pipefail

if [[ $# -ne 1 ]]; then
  echo "usage: $0 DESTINATION (an unused directory)" >&2
  exit 2
fi

repo_root=$(git -C "$(dirname -- "$0")" rev-parse --show-toplevel)
destination_name=$(basename -- "$1")
if [[ $destination_name == . || $destination_name == .. || $destination_name == / ]]; then
  echo "destination must name a new directory" >&2
  exit 2
fi
# Optional release stamp, validated with the same patterns as
# cmd/cozysoc/version.go and scripts/make-macos-app.sh, which reads the same
# variables for the app's Info.plist.
# A stamp needs both values: the app's Info.plist carries both, and the menu
# app and `cozysoc service install` refuse a version without a build number.
if [[ -n ${COZYSOC_VERSION:-} && -z ${COZYSOC_BUILD_NUMBER:-} || -z ${COZYSOC_VERSION:-} && -n ${COZYSOC_BUILD_NUMBER:-} ]]; then
  echo "set both COZYSOC_VERSION and COZYSOC_BUILD_NUMBER, or neither" >&2
  exit 2
fi
if [[ -n ${COZYSOC_VERSION:-} && ! $COZYSOC_VERSION =~ ^(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})$ ]]; then
  echo "COZYSOC_VERSION must be MAJOR.MINOR.PATCH without leading zeros" >&2
  exit 2
fi
if [[ -n ${COZYSOC_BUILD_NUMBER:-} && ! $COZYSOC_BUILD_NUMBER =~ ^[1-9][0-9]{0,8}$ ]]; then
  echo "COZYSOC_BUILD_NUMBER must be a positive integer" >&2
  exit 2
fi
# On macOS the bundle includes the Swift menu-bar app, which needs Xcode.
if [[ $(uname -s) == Darwin ]] && ! xcrun --find swift >/dev/null 2>&1; then
  echo "building the macOS bundle needs Xcode (xcrun swift) for Cozy SOC.app" >&2
  exit 2
fi
destination_parent=$(cd -- "$(dirname -- "$1")" && pwd -P)
destination="$destination_parent/$destination_name"
if [[ -e $destination || -L $destination ]]; then
  echo "destination already exists: $destination" >&2
  exit 2
fi

cd "$repo_root"
# `cozysoc service install` refuses group- or world-writable bundle paths.
umask 022
stage=$(mktemp -d "$destination.tmp.XXXXXX")
trap 'rm -rf "$stage"' EXIT

npm --prefix ui ci --ignore-scripts --no-audit --no-fund
npm --prefix ui run build
ldflags=""
if [[ -n ${COZYSOC_VERSION:-} ]]; then
  ldflags="-X main.version=$COZYSOC_VERSION"
fi
if [[ -n ${COZYSOC_BUILD_NUMBER:-} ]]; then
  ldflags="${ldflags:+$ldflags }-X main.buildNumber=$COZYSOC_BUILD_NUMBER"
fi
CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags "$ldflags" -o "$stage/cozysoc" ./cmd/cozysoc
if [[ $(uname -s) == Darwin ]]; then
  # Cozy SOC.app holds the menu-bar app as its main executable and a copy of
  # cozysoc, which both the app's service and `cozysoc service install` run
  # (see scripts/make-macos-app.sh). Signing the bundle rewrites only that
  # copy's code signature; install matches it to the top-level executable by
  # their shared Mach-O build UUID.
  bash scripts/make-macos-app.sh "$stage/cozysoc" "$stage/Cozy SOC.app" ui/dist
fi
mkdir -p "$stage/ui/dist"
cp -R ui/dist/. "$stage/ui/dist/"
cp LICENSE "$stage/LICENSE.txt"

source_commit=$(git rev-parse HEAD)
source_state=clean
if [[ -n $(git status --porcelain) ]]; then
  source_state=modified
fi
# The first line names the signature kind read back from the app; a bundle
# without an app (Linux) is unsigned.
title="Cozy SOC unsigned developer bundle"
signature_lines=""
if [[ -d "$stage/Cozy SOC.app" ]]; then
  # Record what the signatures actually carry, for the app and for the
  # controller inside it.
  signature_details() { /usr/bin/codesign --display --verbose=2 "$1" 2>&1; }
  app_signature=$(signature_details "$stage/Cozy SOC.app")
  controller_signature=$(signature_details "$stage/Cozy SOC.app/Contents/MacOS/cozysoc")
  if grep -q '^Signature=adhoc$' <<<"$app_signature"; then
    title="Cozy SOC ad-hoc signed developer bundle"
    signature_lines+="macOS app signature: ad-hoc"$'\n'
  else
    title="Cozy SOC developer bundle signed with a local identity, not a release signature"
    signature_lines+="macOS app signature: local identity from COZYSOC_CODESIGN_IDENTITY, not a release signature"$'\n'
  fi
  if grep -q '(runtime)' <<<"$app_signature" && grep -q '(runtime)' <<<"$controller_signature"; then
    signature_lines+="macOS hardened runtime: yes"$'\n'
  else
    signature_lines+="macOS hardened runtime: no"$'\n'
  fi
  if grep -q '^Timestamp=' <<<"$app_signature" && grep -q '^Timestamp=' <<<"$controller_signature"; then
    signature_lines+="macOS secure timestamp: yes"$'\n'
  else
    signature_lines+="macOS secure timestamp: no"$'\n'
  fi
fi
cat > "$stage/BUILD-INFO.txt" <<EOF
$title
Source commit: $source_commit
Source tree: $source_state
Platform: $(go env GOOS)/$(go env GOARCH)
Version: ${COZYSOC_VERSION:-unstamped}
Build number: ${COZYSOC_BUILD_NUMBER:-unstamped}
Release support: none
EOF
printf '%s' "$signature_lines" >> "$stage/BUILD-INFO.txt"
python3 scripts/dev-bundle-metadata.py "$stage/cozysoc" ui/package-lock.json ui/node_modules "$stage"
python3 scripts/dev-bundle-checksums.py create "$stage"
python3 scripts/dev-bundle-checksums.py verify "$stage"

if [[ -e $destination || -L $destination ]]; then
  echo "destination appeared during build: $destination" >&2
  exit 2
fi
mv "$stage" "$destination"
trap - EXIT
echo "Built developer bundle: $destination"
