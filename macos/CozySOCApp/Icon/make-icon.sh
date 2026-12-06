#!/usr/bin/env bash
# Regenerates macos/CozySOCApp/Bundle/Resources/AppIcon.icns from
# make-icon.swift. The .icns is checked in, so bundle builds do not run this.
set -euo pipefail

here=$(cd -- "$(dirname -- "$0")" && pwd)
out="$here/../Bundle/Resources/AppIcon.icns"
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT

xcrun swift "$here/make-icon.swift" "$work/AppIcon.iconset"
mkdir -p -- "$(dirname -- "$out")"
/usr/bin/iconutil --convert icns --output "$out" "$work/AppIcon.iconset"
echo "wrote $out"
