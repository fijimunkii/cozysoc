#!/usr/bin/env bash
set -euo pipefail

if [[ $# -ne 1 ]]; then
  echo "usage: $0 DESTINATION (an unused directory)" >&2
  exit 2
fi

repo_root=$(git -C "$(dirname "$0")" rev-parse --show-toplevel)
destination_name=$(basename "$1")
if [[ $destination_name == . || $destination_name == .. || $destination_name == / ]]; then
  echo "destination must name a new directory" >&2
  exit 2
fi
# Optional release stamp, validated with the same patterns as
# cmd/cozysoc/version.go and scripts/make-macos-app.sh, which reads the same
# variables for the app's Info.plist.
if [[ -n ${COZYSOC_VERSION:-} && ! $COZYSOC_VERSION =~ ^(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})$ ]]; then
  echo "COZYSOC_VERSION must be MAJOR.MINOR.PATCH without leading zeros" >&2
  exit 2
fi
if [[ -n ${COZYSOC_BUILD_NUMBER:-} && ! $COZYSOC_BUILD_NUMBER =~ ^[1-9][0-9]{0,8}$ ]]; then
  echo "COZYSOC_BUILD_NUMBER must be a positive integer" >&2
  exit 2
fi
destination_parent=$(cd "$(dirname "$1")" && pwd -P)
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
  # The installed service runs the copy inside Cozy SOC.app (see
  # scripts/make-macos-app.sh). Signing the bundle rewrites only that copy's
  # code signature; `cozysoc service install` matches it to the top-level
  # executable by their shared Mach-O build UUID.
  bash scripts/make-macos-app.sh "$stage/cozysoc" "$stage/Cozy SOC.app"
fi
mkdir -p "$stage/ui/dist"
cp -R ui/dist/. "$stage/ui/dist/"
cp LICENSE "$stage/LICENSE.txt"

source_commit=$(git rev-parse HEAD)
source_state=clean
if [[ -n $(git status --porcelain) ]]; then
  source_state=modified
fi
cat > "$stage/BUILD-INFO.txt" <<EOF
Cozy SOC unsigned developer bundle
Source commit: $source_commit
Source tree: $source_state
Platform: $(go env GOOS)/$(go env GOARCH)
Version: ${COZYSOC_VERSION:-unstamped}
Build number: ${COZYSOC_BUILD_NUMBER:-unstamped}
Release support: none
EOF
if [[ -d "$stage/Cozy SOC.app" ]]; then
  if [[ -n ${COZYSOC_CODESIGN_IDENTITY:-} && ${COZYSOC_CODESIGN_IDENTITY} != - ]]; then
    echo "macOS app signature: local identity from COZYSOC_CODESIGN_IDENTITY, not a release signature" >> "$stage/BUILD-INFO.txt"
    echo "macOS hardened runtime: yes, with a secure timestamp" >> "$stage/BUILD-INFO.txt"
  else
    echo "macOS app signature: ad-hoc" >> "$stage/BUILD-INFO.txt"
    echo "macOS hardened runtime: no" >> "$stage/BUILD-INFO.txt"
  fi
fi
python3 scripts/dev-bundle-metadata.py "$stage/cozysoc" ui/package-lock.json ui/node_modules "$stage"
python3 scripts/dev-bundle-checksums.py create "$stage"
python3 scripts/dev-bundle-checksums.py verify "$stage"

if [[ -e $destination || -L $destination ]]; then
  echo "destination appeared during build: $destination" >&2
  exit 2
fi
mv "$stage" "$destination"
trap - EXIT
echo "Built unsigned developer bundle: $destination"
