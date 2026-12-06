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
# COZYSOC_BUILD_CHANNEL=release is for scripts/release-macos.sh, which signs
# and notarizes what this builds. It labels the controller, the UI and the
# SBOM and notices as a release; it is not a signature, and every other build
# is a developer build.
build_channel=${COZYSOC_BUILD_CHANNEL:-developer}
if [[ $build_channel != developer && $build_channel != release ]]; then
  echo "COZYSOC_BUILD_CHANNEL must be developer or release" >&2
  exit 2
fi
if [[ $build_channel == release && -z ${COZYSOC_VERSION:-} ]]; then
  echo "COZYSOC_BUILD_CHANNEL=release needs COZYSOC_VERSION and COZYSOC_BUILD_NUMBER" >&2
  exit 2
fi
# A release is the signed macOS app; an ad-hoc or unsigned build is never one.
if [[ $build_channel == release && ( $(uname -s) != Darwin || -z ${COZYSOC_CODESIGN_IDENTITY:-} || ${COZYSOC_CODESIGN_IDENTITY:-} == - ) ]]; then
  echo "COZYSOC_BUILD_CHANNEL=release needs the macOS app signed with COZYSOC_CODESIGN_IDENTITY" >&2
  exit 2
fi
export COZYSOC_BUILD_CHANNEL=$build_channel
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
# Build the UI into the stage, not the shared ui/dist, so a concurrent build of
# another channel cannot swap the assets and nothing a later `cozysoc dev`
# serves is left behind. The build writes build-channel.txt beside them.
npm --prefix ui run build -- --outDir "$stage/ui/dist" --emptyOutDir
if [[ $(<"$stage/ui/dist/build-channel.txt") != "$build_channel" ]]; then
  echo "the UI build does not carry the $build_channel build channel" >&2
  exit 1
fi
ldflags=""
if [[ -n ${COZYSOC_VERSION:-} ]]; then
  ldflags="-X main.version=$COZYSOC_VERSION"
fi
if [[ -n ${COZYSOC_BUILD_NUMBER:-} ]]; then
  ldflags="${ldflags:+$ldflags }-X main.buildNumber=$COZYSOC_BUILD_NUMBER"
fi
if [[ $build_channel == release ]]; then
  ldflags="$ldflags -X main.buildChannel=release"
fi
CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags "$ldflags" -o "$stage/cozysoc" ./cmd/cozysoc
if [[ $(uname -s) == Darwin ]]; then
  # Cozy SOC.app holds the menu-bar app as its main executable and nests Cozy
  # SOC Controller.app, whose main executable is a copy of cozysoc that both
  # the app's service and `cozysoc service install` run (see
  # scripts/make-macos-app.sh). Signing the bundle rewrites only that copy's
  # code signature; install matches it to the top-level executable by their
  # shared Mach-O build UUID.
  bash scripts/make-macos-app.sh "$stage/cozysoc" "$stage/Cozy SOC.app" "$stage/ui/dist"
fi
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
  # Record what the signatures actually carry, read back from each signed
  # item: the outer app and its menu executable, the nested controller app and
  # its cozysoc, and Sparkle's framework, Updater.app and Autoupdate. The
  # summary lines hold only when every signature agrees.
  sparkle_dir="Cozy SOC.app/Contents/Frameworks/Sparkle.framework"
  signed_names=("Cozy SOC.app" "Cozy SOC.app/Contents/MacOS/Cozy SOC"
    "Cozy SOC.app/Contents/Helpers/Cozy SOC Controller.app"
    "Cozy SOC.app/Contents/Helpers/Cozy SOC Controller.app/Contents/MacOS/cozysoc"
    "$sparkle_dir" "$sparkle_dir/Versions/B/Updater.app" "$sparkle_dir/Versions/B/Autoupdate")
  all_adhoc=yes all_runtime=yes all_timestamp=yes
  per_item_lines=""
  for name in "${signed_names[@]}"; do
    if ! details=$(/usr/bin/codesign --display --verbose=2 "$stage/$name" 2>&1); then
      printf '%s\n' "$details" >&2
      echo "codesign cannot read the signature of $name" >&2
      exit 1
    fi
    identifier=$(sed -n 's/^Identifier=//p' <<<"$details")
    kind="local identity"
    if grep -q '^Signature=adhoc$' <<<"$details"; then
      kind="ad-hoc"
    else
      all_adhoc=no
    fi
    runtime=no
    if grep -q '(runtime)' <<<"$details"; then
      runtime=yes
    else
      all_runtime=no
    fi
    timestamp=no
    if grep -q '^Timestamp=' <<<"$details"; then
      timestamp=yes
    else
      all_timestamp=no
    fi
    per_item_lines+="macOS signature: $name: identifier ${identifier:-none}, $kind, hardened runtime $runtime, secure timestamp $timestamp"$'\n'
  done
  if [[ $build_channel == release && $all_adhoc == yes ]]; then
    echo "a release-channel build was signed ad hoc; it needs COZYSOC_CODESIGN_IDENTITY" >&2
    exit 1
  elif [[ $build_channel == release ]]; then
    # scripts/release-macos.sh verifies the signatures and notarizes the app.
    title="Cozy SOC release-channel bundle before notarization"
    signature_lines+="macOS app signature: local identity from COZYSOC_CODESIGN_IDENTITY; not yet verified or notarized by scripts/release-macos.sh"$'\n'
  elif [[ $all_adhoc == yes ]]; then
    title="Cozy SOC ad-hoc signed developer bundle"
    signature_lines+="macOS app signature: ad-hoc"$'\n'
  else
    title="Cozy SOC developer bundle signed with a local identity, not a release signature"
    signature_lines+="macOS app signature: local identity from COZYSOC_CODESIGN_IDENTITY, not a release signature"$'\n'
  fi
  signature_lines+="macOS hardened runtime: $all_runtime"$'\n'
  signature_lines+="macOS secure timestamp: $all_timestamp"$'\n'
  signature_lines+=$per_item_lines
fi
cat > "$stage/BUILD-INFO.txt" <<EOF
$title
Source commit: $source_commit
Source tree: $source_state
Platform: $(go env GOOS)/$(go env GOARCH)
Version: ${COZYSOC_VERSION:-unstamped}
Build number: ${COZYSOC_BUILD_NUMBER:-unstamped}
Build channel: $build_channel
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
