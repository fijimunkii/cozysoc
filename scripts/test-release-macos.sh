#!/usr/bin/env bash
# Tests scripts/release-macos.sh without Apple's services or any credentials:
#
# - its refusals (missing or malformed inputs, an ad-hoc or non-Developer ID
#   identity outside a dry run, a dirty tree, an untagged commit and an
#   existing output directory), which stop before anything is built; and
# - an end-to-end --dry-run, signed ad hoc, whose .dmg must mount read-only
#   and hold the app and the Applications link, whose app must have the nested
#   controller-app layout with both identifiers and Sparkle.framework without
#   its XPC services, whose appcast must be signed with the run's throwaway key
#   and name the release's version, macOS 13.0 and arm64, and whose SHA256SUMS
#   and RELEASE-INFO.txt must match; and
# - the release checks on copies of that app tampered with an extra bundle, an
#   extra Mach-O, a wrong signing identifier, a mismatched Info.plist, an extra
#   or retargeted symlink, Sparkle's XPC services, a universal or wrongly
#   identified Sparkle executable and another Sparkle version, run through the
#   script's ad-hoc dry-run test hook, each of which must fail.
#
# Both run under the bash on PATH and again under /bin/bash (3.2) when that is
# a different shell. The dry run builds from this repository, whose tree must be clean and
# committed, writes dist/0.0.1-dry-run and removes it afterwards. The tree and
# tag tests use a temporary clone. Nothing is signed with a real identity,
# submitted to Apple, registered or launched, and the keychain is never read
# for an update key: the dry run signs its appcast with a throwaway key file.
# Needs an Apple Silicon Mac with
# Xcode, Go, Node and Python, like scripts/build-dev-bundle.sh.
set -euo pipefail

if [[ $(uname -s) != Darwin || $(uname -m) != arm64 ]]; then
  echo "test-release-macos: needs an Apple Silicon Mac" >&2
  exit 2
fi

repo_root=$(git -C "$(dirname -- "$0")" rev-parse --show-toplevel)
script="$repo_root/scripts/release-macos.sh"
version=0.0.1
build_number=1
output="$repo_root/dist/$version-dry-run"
dmg_name="Cozy-SOC-$version-DRY-RUN-NOT-NOTARIZED.dmg"
developer_id='Developer ID Application: Cozy SOC Test (ABCDE12345)'
key_placeholder=COZYSOC_SPARKLE_PUBLIC_ED_KEY_PLACEHOLDER
sparkle_account=cozysoc-sparkle-k1
appcast_name=appcast-k1-DRY-RUN-THROWAWAY-KEY.xml
sparkle_version=$(/usr/bin/plutil -extract pins.0.state.version raw -o - "$repo_root/macos/CozySOCApp/Package.resolved")
sparkle_artifact="$repo_root/macos/CozySOCApp/.build/artifacts/sparkle/Sparkle/Sparkle.xcframework/macos-arm64_x86_64/Sparkle.framework"
# generate_appcast caches what it unpacks here unless told otherwise; the dry
# run must keep it in its temporary directory.
sparkle_cache="$HOME/Library/Caches/Sparkle_generate_appcast"
sparkle_cache_existed=0
if [[ -e $sparkle_cache ]]; then
  sparkle_cache_existed=1
fi

work=$(mktemp -d "${TMPDIR:-/tmp}/cozysoc-release-test.XXXXXX")
work=$(cd -- "$work" && pwd -P)
mount_point=""
created_output=0
cleanup() {
  if [[ -n $mount_point ]]; then
    /usr/bin/hdiutil detach -quiet "$mount_point" 2>/dev/null ||
      /usr/bin/hdiutil detach -quiet -force "$mount_point" 2>/dev/null || true
  fi
  if [[ $created_output -eq 1 ]]; then
    rm -rf -- "$output"
    rmdir -- "$repo_root/dist" 2>/dev/null || true
  fi
  rm -rf -- "$work"
}
trap cleanup EXIT

failures=0
pass() {
  echo "ok: $*"
}
problem() {
  echo "FAIL: $*" >&2
  failures=$((failures + 1))
}

# release SCRIPT [VAR=VALUE...] [-- ARG...] runs the release script with only
# the given COZYSOC_ variables set, and leaves its combined output in
# $work/output and its exit status in $status.
status=0
release() {
  local target=$1
  shift
  local assignments=()
  while [[ $# -gt 0 && $1 != -- ]]; do
    assignments+=("$1")
    shift
  done
  if [[ $# -gt 0 ]]; then
    shift
  fi
  status=0
  env -u COZYSOC_VERSION -u COZYSOC_BUILD_NUMBER -u COZYSOC_CODESIGN_IDENTITY -u COZYSOC_NOTARY_PROFILE \
    -u COZYSOC_RELEASE_TEST_VERIFY_APP \
    ${assignments[@]+"${assignments[@]}"} "$shell" "$target" ${1+"$@"} >"$work/output" 2>&1 || status=$?
}

# Each test runs under the bash on PATH and under macOS's /bin/bash 3.2, which
# a maintainer may run the script with.
shell=bash
shells=(bash)
if [[ $(command -v bash) != /bin/bash ]]; then
  shells+=(/bin/bash)
fi

# expect_refusal NAME MESSAGE SCRIPT [VAR=VALUE...] [-- ARG...] requires exit
# status 2 and MESSAGE in the output, and that nothing was built.
expect_refusal() {
  local name=$1 message=$2
  shift 2
  release "$@"
  if [[ $status -ne 2 ]]; then
    problem "$name: expected exit status 2, got $status"
    sed 's/^/  | /' "$work/output" >&2
  elif ! grep -qF -- "$message" "$work/output"; then
    problem "$name: output lacks '$message'"
    sed 's/^/  | /' "$work/output" >&2
  elif grep -q '^==> 1\.' "$work/output"; then
    problem "$name: refused only after starting the build"
  else
    pass "$name"
  fi
}

valid=(COZYSOC_VERSION=$version COZYSOC_BUILD_NUMBER=$build_number)

refusal_tests() {
  echo "--- input refusals ($shell: $("$shell" -c 'echo "$BASH_VERSION"'))"
  expect_refusal "unknown option" "usage:" "$script" -- --publish
  expect_refusal "two options" "usage:" "$script" -- --dry-run --dry-run
  expect_refusal "missing version" "COZYSOC_VERSION is required" "$script" -- --dry-run
  expect_refusal "missing build number" "COZYSOC_BUILD_NUMBER is required" "$script" COZYSOC_VERSION=$version -- --dry-run
  expect_refusal "missing identity" "COZYSOC_CODESIGN_IDENTITY is required" "$script" "${valid[@]}"
  for bad in 1.2 1.2.3.4 01.2.3 1.02.3 v1.2.3 1.2.3-rc.1 '1.2.3 ' ' 1.2.3' 1.2.x; do
    expect_refusal "non-semver version '$bad'" "MAJOR.MINOR.PATCH" "$script" \
      "COZYSOC_VERSION=$bad" COZYSOC_BUILD_NUMBER=$build_number -- --dry-run
  done
  for bad in 0 01 -1 1.5 abc 1234567890; do
    expect_refusal "bad build number '$bad'" "positive integer" "$script" \
      COZYSOC_VERSION=$version "COZYSOC_BUILD_NUMBER=$bad" -- --dry-run
  done
  expect_refusal "ad-hoc identity without --dry-run" "allowed only with --dry-run" "$script" \
    "${valid[@]}" COZYSOC_CODESIGN_IDENTITY=-
  for bad in 'Apple Development: Cozy SOC Test (ABCDE12345)' 'Developer ID Installer: Cozy SOC Test (ABCDE12345)' \
    'Developer ID Application: Cozy SOC Test' 'Developer ID Application: Cozy SOC Test (abcde12345)' \
    'Developer ID Application: (ABCDE12345)' 0123456789ABCDEF0123456789ABCDEF01234567; do
    expect_refusal "non-Developer ID identity '$bad'" "must be a Developer ID Application identity" "$script" \
      "${valid[@]}" "COZYSOC_CODESIGN_IDENTITY=$bad"
  done
  expect_refusal "identity with a newline" "control character" "$script" \
    "${valid[@]}" "COZYSOC_CODESIGN_IDENTITY=$developer_id"$'\n'"x"
  expect_refusal "bad notary profile" "COZYSOC_NOTARY_PROFILE" "$script" \
    "${valid[@]}" "COZYSOC_CODESIGN_IDENTITY=$developer_id" "COZYSOC_NOTARY_PROFILE=a profile;x"
  expect_refusal "verify hook outside a dry run" "allowed only in an ad-hoc --dry-run" "$script" \
    "${valid[@]}" "COZYSOC_CODESIGN_IDENTITY=$developer_id" "COZYSOC_RELEASE_TEST_VERIFY_APP=$work"
  expect_refusal "verify hook with a named identity" "allowed only in an ad-hoc --dry-run" "$script" \
    "${valid[@]}" "COZYSOC_CODESIGN_IDENTITY=$developer_id" "COZYSOC_RELEASE_TEST_VERIFY_APP=$work" -- --dry-run
  expect_refusal "verify hook with a relative path" "absolute path of an app directory" "$script" \
    "${valid[@]}" "COZYSOC_RELEASE_TEST_VERIFY_APP=Cozy SOC.app" -- --dry-run

  echo "--- tree and tag refusals in a temporary clone ($shell)"
  # The clone holds this checkout's commit plus the working copy of the release
  # script, committed, so uncommitted edits to the script are what is tested.
  clone="$work/clone"
  git clone -q --no-local -- "$repo_root" "$clone"
  git -C "$clone" checkout -q --detach "$(git -C "$repo_root" rev-parse HEAD)"
  cp -- "$script" "$clone/scripts/release-macos.sh"
  git -C "$clone" add -- scripts/release-macos.sh
  if [[ -n $(git -C "$clone" status --porcelain) ]]; then
    git -C "$clone" -c user.name=test -c user.email=test@example.invalid commit -q -m "test: working copy of the release script"
  fi
  clone_script="$clone/scripts/release-macos.sh"

  echo untracked >"$clone/untracked.txt"
  expect_refusal "untracked file" "uncommitted or untracked changes" "$clone_script" \
    "${valid[@]}" "COZYSOC_CODESIGN_IDENTITY=$developer_id"
  expect_refusal "untracked file in a dry run" "uncommitted or untracked changes" "$clone_script" \
    "${valid[@]}" -- --dry-run
  rm -- "$clone/untracked.txt"
  echo modified >>"$clone/README.md"
  expect_refusal "modified tracked file" "uncommitted or untracked changes" "$clone_script" \
    "${valid[@]}" "COZYSOC_CODESIGN_IDENTITY=$developer_id"
  git -C "$clone" checkout -q -- README.md
  git -C "$clone" rm -q --cached -- README.md
  expect_refusal "staged change" "uncommitted or untracked changes" "$clone_script" \
    "${valid[@]}" -- --dry-run
  git -C "$clone" reset -q
  if [[ -n $(git -C "$clone" status --porcelain) ]]; then
    problem "the clone did not return to a clean tree"
  fi

  expect_refusal "untagged commit" "is not tagged v$version" "$clone_script" \
    "${valid[@]}" "COZYSOC_CODESIGN_IDENTITY=$developer_id"
  git -C "$clone" tag "v$version"
  git -C "$clone" -c user.name=test -c user.email=test@example.invalid commit -q --allow-empty -m "test: after the tag"
  expect_refusal "tag on another commit" "is not tagged v$version" "$clone_script" \
    "${valid[@]}" "COZYSOC_CODESIGN_IDENTITY=$developer_id"
  git -C "$clone" tag -d "v$version" >/dev/null

  # The update key and feed in App-Info.plist.template, on a tagged commit so
  # that nothing earlier refuses first: the placeholder key is refused outside
  # a dry run, and so are a malformed key and a weakened setting.
  template="$clone/cmd/cozysoc/macos/App-Info.plist.template"
  if grep -qF "<string>$key_placeholder</string>" "$template"; then
    git -C "$clone" tag "v$version"
    expect_refusal "placeholder update key" "is still the placeholder" "$clone_script" \
      "${valid[@]}" "COZYSOC_CODESIGN_IDENTITY=$developer_id"
  fi
  for edit in \
    "is not a base64 Ed25519 public key|s|<key>SUPublicEDKey</key><string>[^<]*</string>|<key>SUPublicEDKey</key><string>bm90LWEta2V5</string>|" \
    "SUFeedURL in|s|appcast-k1.xml|appcast.xml|" \
    "must set SURequireSignedFeed to true|s|<key>SURequireSignedFeed</key><true/>|<key>SURequireSignedFeed</key><false/>|" \
    "must set SUEnableSystemProfiling to false|s|<key>SUEnableSystemProfiling</key><false/>|<key>SUEnableSystemProfiling</key><true/>|" \
    "must leave SUEnableAutomaticChecks unset|s|<key>SUPromptUserOnFirstLaunch</key>|<key>SUEnableAutomaticChecks</key><true/><key>SUPromptUserOnFirstLaunch</key>|"; do
    message=${edit%%|*}
    git -C "$clone" checkout -q -- "$template"
    /usr/bin/sed -i '' -e "${edit#*|}" "$template"
    git -C "$clone" -c user.name=test -c user.email=test@example.invalid commit -q -am "test: $message"
    git -C "$clone" tag -f "v$version" >/dev/null
    expect_refusal "update settings: $message" "$message" "$clone_script" \
      "${valid[@]}" "COZYSOC_CODESIGN_IDENTITY=$developer_id"
    git -C "$clone" reset -q --hard HEAD~1
  done
  git -C "$clone" tag -d "v$version" >/dev/null 2>&1 || true

  # dist/ is ignored, so the tree stays clean. A dry run only warns about the
  # missing tag and then refuses the existing output directory.
  mkdir -p -- "$clone/dist/$version-dry-run"
  expect_refusal "existing output directory" "output directory already exists" "$clone_script" \
    "${valid[@]}" -- --dry-run
  if ! grep -qF "is not tagged v$version; continuing because this is a dry run" "$work/output"; then
    problem "a dry run did not warn about the missing tag"
  fi
  rm -rf -- "$clone"
}

dry_run_test() {
  echo "--- end-to-end dry run ($shell)"
  started=$SECONDS
  dirty=$(git -C "$repo_root" status --porcelain --untracked-files=all)
  if [[ -n $dirty ]]; then
    head -n 20 <<<"$dirty" >&2
    echo "test-release-macos: the dry run needs a clean, committed tree; the release script refuses this one" >&2
    exit 1
  fi
  if [[ -e $output || -L $output ]]; then
    echo "test-release-macos: $output already exists; remove it first" >&2
    exit 1
  fi
  created_output=1
  release "$script" "${valid[@]}" -- --dry-run
  cat -- "$work/output"
  if [[ $status -ne 0 ]]; then
    echo "test-release-macos: the dry run failed with exit status $status" >&2
    exit 1
  fi
  commit=$(git -C "$repo_root" rev-parse HEAD)

  for command in 'xcrun notarytool history --keychain-profile cozysoc-notary' 'xcrun notarytool submit' 'xcrun notarytool log' 'xcrun stapler staple' 'xcrun stapler validate' '/usr/sbin/spctl -a -vvv -t exec' \
    '/usr/sbin/spctl -a -vvv -t open --context context:primary-signature'; do
    if grep -q "^dry run, skipped: $command" "$work/output"; then
      pass "printed, not run: $command"
    else
      problem "the dry run did not print '$command'"
    fi
  done
  if [[ $(grep -c '^dry run, skipped: xcrun notarytool submit .* --keychain-profile cozysoc-notary --wait --output-format json$' "$work/output") -ne 2 ]]; then
    problem "the dry run did not print two notarytool submissions with the default profile"
  fi
  # The commands a release runs with the keychain's key are printed, not run.
  for command in "generate_keys --account $sparkle_account -p" \
    "generate_appcast --account $sparkle_account --download-url-prefix https://github.com/fijimunkii/cozysoc/releases/download/v$version/"; do
    if grep -q "^dry run, would run with the keychain key: .*/bin/$command" "$work/output"; then
      pass "printed, not run: $command"
    else
      problem "the dry run did not print '$command'"
    fi
  done
  if grep -qF "<string>$key_placeholder</string>" "$repo_root/cmd/cozysoc/macos/App-Info.plist.template"; then
    if grep -qF "is still the placeholder" "$work/output" && grep -qF "continuing because this is a dry run" "$work/output"; then
      pass "the dry run warns about the placeholder update key"
    else
      problem "the dry run did not warn about the placeholder update key"
    fi
  fi
  if [[ $sparkle_cache_existed -eq 0 && -e $sparkle_cache ]]; then
    problem "the dry run wrote generate_appcast's cache to $sparkle_cache"
  else
    pass "the dry run kept generate_appcast's cache out of the home directory"
  fi

  expected_files=$(printf '%s\n' "$dmg_name" "$appcast_name" LICENSE.txt RELEASE-INFO.txt SBOM.json SHA256SUMS THIRD-PARTY-NOTICES.txt | LC_ALL=C sort)
  if [[ $(ls -A -- "$output" | LC_ALL=C sort) == "$expected_files" ]]; then
    pass "output files"
  else
    problem "unexpected output files: $(ls -A -- "$output" | tr '\n' ' ')"
  fi

  if (cd -- "$output" && /usr/bin/shasum -a 256 -c --quiet SHA256SUMS); then
    pass "SHA256SUMS verifies"
  else
    problem "SHA256SUMS does not verify"
  fi
  if [[ $(awk '{ print $2 }' "$output/SHA256SUMS" | LC_ALL=C sort) == "$(grep -vx SHA256SUMS <<<"$expected_files")" ]]; then
    pass "SHA256SUMS lists every other output"
  else
    problem "SHA256SUMS does not list exactly the other outputs"
  fi

  info="$output/RELEASE-INFO.txt"
  first_line=$(head -n 1 -- "$info")
  if [[ $first_line == *"DRY RUN, NOT NOTARIZED"* ]]; then
    pass "RELEASE-INFO.txt is marked as a dry run"
  else
    problem "RELEASE-INFO.txt starts with '$first_line'"
  fi
  tag_commit=$(git -C "$repo_root" rev-parse -q --verify "refs/tags/v$version^{commit}" || true)
  if [[ $tag_commit == "$commit" ]]; then
    expected_tag="Tag: v$version"
  else
    expected_tag="Tag: none: v$version does not point at this commit (dry run)"
  fi
  for line in "Version: $version" "Build number: $build_number" "Source commit: $commit" "$expected_tag" \
    "Signed by: ad hoc (dry run)" "Team ID: none (ad-hoc signature)" \
    "App notarization submission: none (dry run, not submitted)" \
    "Disk image notarization submission: none (dry run, not submitted)" \
    "Notarization logs: none (dry run, not submitted)" \
    "Disk image: $dmg_name" "Disk image volume: Cozy SOC DRY RUN" \
    "Sparkle: $sparkle_version" \
    "Update feed: $appcast_name: DRY RUN, signed with a throwaway key that no app trusts, enclosure unsigned, download URL names no release. Never publish it." \
    "Feed URL in the app: https://github.com/fijimunkii/cozysoc/releases/latest/download/appcast-k1.xml" \
    "SBOM: SBOM.json (CycloneDX)" "Third-party notices: THIRD-PARTY-NOTICES.txt" \
    "Built with the maintainer's toolchains:" "  Go: $(GOTOOLCHAIN=local go env GOVERSION) (GOWORK=off GOTOOLCHAIN=local GOFLAGS empty)" \
    "  Node: $(node --version)" "  npm: $(npm --version)" \
    "Published: no. This script uploads nothing. Publishing attaches the disk image"; do
    if grep -qxF -- "$line" "$info"; then
      pass "RELEASE-INFO.txt: $line"
    else
      problem "RELEASE-INFO.txt lacks '$line'"
    fi
  done
  for prefix in "  macOS: " "  Xcode: " "  macOS SDK: " "  Swift: "; do
    if grep -q "^$prefix." "$info"; then
      pass "RELEASE-INFO.txt records${prefix%: }"
    else
      problem "RELEASE-INFO.txt does not record${prefix%: }"
    fi
  done
  if grep -qF "A checksum is not a signature" "$info"; then
    pass "RELEASE-INFO.txt says the checksum is not a signature"
  else
    problem "RELEASE-INFO.txt does not say the checksum is not a signature"
  fi
  if python3 -m json.tool "$output/SBOM.json" >/dev/null && grep -q '"name": "Cozy SOC menu-bar app"' "$output/SBOM.json"; then
    pass "SBOM.json parses and names the menu-bar app"
  else
    problem "SBOM.json is invalid or lacks the menu-bar app"
  fi
  if [[ -s $output/THIRD-PARTY-NOTICES.txt ]]; then
    pass "THIRD-PARTY-NOTICES.txt is present"
  else
    problem "THIRD-PARTY-NOTICES.txt is empty"
  fi
  if python3 -I -c 'import json, sys
sbom = json.load(open(sys.argv[1]))
sparkle = [c for c in sbom["components"] if c.get("name") == "Sparkle"]
assert len(sparkle) == 1 and sparkle[0]["version"] == sys.argv[2], sparkle
assert sparkle[0]["licenses"] == [{"expression": "MIT AND BSD-2-Clause AND Zlib"}], sparkle
assert len(sparkle[0]["hashes"]) == 1 and sparkle[0]["hashes"][0]["alg"] == "SHA-256", sparkle' "$output/SBOM.json" "$sparkle_version" &&
    grep -qF "Swift package: Sparkle $sparkle_version" "$output/THIRD-PARTY-NOTICES.txt"; then
    pass "the SBOM and notices list Sparkle $sparkle_version under the MIT license"
  else
    problem "the SBOM or notices do not list Sparkle $sparkle_version"
  fi
  # The dry run's appcast: signed with the throwaway key, for this release on
  # macOS 13.0 and arm64, downloading from a URL that names no release.
  if python3 -I -c 'import re, sys
import xml.etree.ElementTree as ET
data = open(sys.argv[1], "rb").read()
at = data.rfind(b"<!-- sparkle-signatures:\n")
assert at > 0 and re.fullmatch(rb"<!-- sparkle-signatures:\nedSignature: [A-Za-z0-9+/=]{88}\nlength: %d\n-->\n" % at, data[at:]), "unsigned"
S = "{http://www.andymatuschak.org/xml-namespaces/sparkle}"
items = ET.fromstring(data[:at]).findall("./channel/item")
assert len(items) == 1, items
item = items[0]
enclosure = item.find("enclosure")
assert item.findtext(S + "version") == sys.argv[3] and item.findtext(S + "shortVersionString") == sys.argv[2]
assert item.findtext(S + "minimumSystemVersion") == "13.0" and item.findtext(S + "hardwareRequirements") == "arm64"
assert enclosure.get("url") == "https://github.com/fijimunkii/cozysoc/releases/download/DRY-RUN-NOT-A-RELEASE/" + sys.argv[4]
assert enclosure.get(S + "edSignature") is None' "$output/$appcast_name" "$version" "$build_number" "$dmg_name"; then
    pass "the dry run's appcast is signed and names $version ($build_number), macOS 13.0 and arm64"
  else
    problem "the dry run's appcast is not what a release would write"
    cat -- "$output/$appcast_name" >&2 || true
  fi

  dmg="$output/$dmg_name"
  if /usr/bin/codesign --verify --strict -- "$dmg"; then
    pass "the disk image's ad-hoc signature verifies"
  else
    problem "the disk image's signature does not verify"
  fi
  mount_point="$work/mount"
  mkdir -p -- "$mount_point"
  /usr/bin/hdiutil attach -quiet -nobrowse -readonly -noautoopen -mountpoint "$mount_point" "$dmg"
  if mount | grep -F " on $mount_point (" | grep -q 'read-only'; then
    pass "the disk image mounts read-only"
  else
    problem "the disk image is not mounted read-only"
  fi
  if /usr/sbin/diskutil info "$mount_point" | grep -qE '^ *Volume Name: +Cozy SOC DRY RUN$'; then
    pass "the dry run's volume is named Cozy SOC DRY RUN"
  else
    problem "the dry run's volume is not named Cozy SOC DRY RUN"
  fi
  if [[ $(ls -A -- "$mount_point") == $'Applications\nCozy SOC.app' ]]; then
    pass "the disk image holds only Cozy SOC.app and Applications"
  else
    problem "the disk image holds: $(ls -A -- "$mount_point" | tr '\n' ' ')"
  fi
  if [[ -L $mount_point/Applications && $(readlink -- "$mount_point/Applications") == /Applications ]]; then
    pass "Applications links to /Applications"
  else
    problem "Applications is not a link to /Applications"
  fi
  mounted_app="$mount_point/Cozy SOC.app"
  controller_app="$mounted_app/Contents/Helpers/Cozy SOC Controller.app"
  if /usr/bin/codesign --verify --strict --deep -- "$mounted_app" &&
    /usr/bin/codesign --verify --strict -- "$controller_app"; then
    pass "the app and the nested controller app in the disk image verify"
  else
    problem "the app or the nested controller app in the disk image does not verify"
  fi
  # The outer app and the controller app nested in it, with their own
  # identities, both stamped with the release version.
  for check in "$mounted_app|com.cozysoc.app|Cozy SOC" "$controller_app|com.cozysoc.controller|cozysoc"; do
    bundle=${check%%|*}
    rest=${check#*|}
    identifier=${rest%%|*}
    executable=${rest#*|}
    plist="$bundle/Contents/Info.plist"
    if [[ $(/usr/bin/plutil -extract CFBundleIdentifier raw -- "$plist") == "$identifier" &&
      $(/usr/bin/plutil -extract CFBundleExecutable raw -- "$plist") == "$executable" &&
      $(/usr/bin/plutil -extract CFBundleShortVersionString raw -- "$plist") == "$version" &&
      $(/usr/bin/plutil -extract CFBundleVersion raw -- "$plist") == "$build_number" ]]; then
      pass "${bundle#"$mount_point/"} is $identifier running $executable at $version ($build_number)"
    else
      problem "${bundle#"$mount_point/"} is not $identifier running $executable at $version ($build_number)"
    fi
    for signed in "$bundle" "$bundle/Contents/MacOS/$executable"; do
      details=$(/usr/bin/codesign --display --verbose=2 -- "$signed" 2>&1)
      if grep -qxF -- "Identifier=$identifier" <<<"$details"; then
        pass "${signed#"$mount_point/"} is signed as $identifier"
      else
        problem "${signed#"$mount_point/"} is not signed as $identifier"
      fi
    done
  done
  if [[ ! -e $mounted_app/Contents/MacOS/cozysoc ]]; then
    pass "the outer app's Contents/MacOS holds no controller"
  else
    problem "the outer app's Contents/MacOS holds a controller"
  fi
  # Every Mach-O, wherever the layout puts it, independently of the release
  # script's own search: exactly the two main executables, arm64 only.
  machos=""
  while IFS= read -r -d '' file; do
    if [[ $(/usr/bin/file -b --mime-type -- "$file" | head -n 1) == application/x-mach-binary ]]; then
      machos+="${file#"$mounted_app/"}"$'\n'
      if [[ $(/usr/bin/lipo -archs "$file") != arm64 ]]; then
        problem "not arm64 only: ${file#"$mounted_app/"}"
      fi
    fi
  done < <(find "$mounted_app" -type f -print0)
  expected_machos="Contents/Frameworks/Sparkle.framework/Versions/B/Autoupdate
Contents/Frameworks/Sparkle.framework/Versions/B/Sparkle
Contents/Frameworks/Sparkle.framework/Versions/B/Updater.app/Contents/MacOS/Updater
Contents/Helpers/Cozy SOC Controller.app/Contents/MacOS/cozysoc
Contents/MacOS/Cozy SOC"
  if [[ $(LC_ALL=C sort <<<"${machos%$'\n'}") == "$expected_machos" ]]; then
    pass "the disk image's app holds exactly the menu app, the nested controller and Sparkle's three executables as Mach-O files, arm64 only"
  else
    problem "unexpected Mach-O files in the disk image's app: $(tr '\n' ' ' <<<"$machos")"
  fi
  # Sparkle: its own identifiers, its standard symlinks only, no XPC services.
  sparkle="$mounted_app/Contents/Frameworks/Sparkle.framework"
  for item in "$sparkle=org.sparkle-project.Sparkle" "$sparkle/Versions/B/Autoupdate=org.sparkle-project.Sparkle.Autoupdate" \
    "$sparkle/Versions/B/Updater.app=org.sparkle-project.Sparkle.Updater"; do
    details=$(/usr/bin/codesign --display --verbose=2 -- "${item%=*}" 2>&1)
    if grep -qxF -- "Identifier=${item##*=}" <<<"$details" && grep -qx 'Signature=adhoc' <<<"$details"; then
      pass "${item%=*} is re-signed ad hoc as ${item##*=}"
    else
      problem "${item%=*} is not re-signed as ${item##*=}"
    fi
  done
  links=$(cd -- "$mounted_app" && find . -type l | LC_ALL=C sort | while IFS= read -r link; do printf '%s -> %s\n' "$link" "$(readlink -- "$link")"; done)
  if [[ $links == "./Contents/Frameworks/Sparkle.framework/Autoupdate -> Versions/Current/Autoupdate
./Contents/Frameworks/Sparkle.framework/Resources -> Versions/Current/Resources
./Contents/Frameworks/Sparkle.framework/Sparkle -> Versions/Current/Sparkle
./Contents/Frameworks/Sparkle.framework/Updater.app -> Versions/Current/Updater.app
./Contents/Frameworks/Sparkle.framework/Versions/Current -> B" ]]; then
    pass "the only symlinks are Sparkle.framework's standard layout"
  else
    problem "unexpected symlinks in the disk image's app: $links"
  fi
  if [[ ! -e $sparkle/Versions/B/XPCServices && ! -L $sparkle/XPCServices && ! -e $sparkle/Versions/B/Headers ]]; then
    pass "Sparkle's XPC services and headers are not shipped"
  else
    problem "the app ships Sparkle's XPC services or headers"
  fi
  # A copy for the tampering tests below.
  rm -rf -- "$work/verify"
  mkdir -p -- "$work/verify"
  /usr/bin/ditto "$mounted_app" "$work/verify/good/Cozy SOC.app"
  /usr/bin/hdiutil detach -quiet "$mount_point"
  mount_point=""

  if [[ -z $(git -C "$repo_root" status --porcelain --untracked-files=all) ]]; then
    pass "the dry run left the working tree clean"
  else
    problem "the dry run changed the working tree"
  fi
  rm -rf -- "$output"
  tamper_tests
  echo "dry run under $shell took $((SECONDS - started)) s"
}

# resign APP re-signs a tampered copy ad hoc, inside-out with the release
# identifiers, so that only the release checks, not a broken seal, can refuse
# it.
# A second argument replaces the controller app's identifier, a third
# Autoupdate's.
resign() {
  local controller_app="$1/Contents/Helpers/Cozy SOC Controller.app" sparkle="$1/Contents/Frameworks/Sparkle.framework"
  local adhoc=(--force --sign - --timestamp=none)
  /usr/bin/codesign "${adhoc[@]}" --identifier "${3:-org.sparkle-project.Sparkle.Autoupdate}" -- "$sparkle/Versions/B/Autoupdate" 2>/dev/null || return 1
  /usr/bin/codesign "${adhoc[@]}" --identifier org.sparkle-project.Sparkle.Updater -- "$sparkle/Versions/B/Updater.app" 2>/dev/null || return 1
  /usr/bin/codesign "${adhoc[@]}" --identifier org.sparkle-project.Sparkle -- "$sparkle" 2>/dev/null || return 1
  /usr/bin/codesign "${adhoc[@]}" --identifier "${2:-com.cozysoc.controller}" -- "$controller_app" 2>/dev/null || return 1
  /usr/bin/codesign "${adhoc[@]}" --identifier com.cozysoc.app -- "$1" 2>/dev/null || return 1
}

# expect_verify NAME MESSAGE APP runs the release checks on APP through the
# test hook and requires them to fail with MESSAGE, or to pass when MESSAGE
# is empty.
expect_verify() {
  local name=$1 message=$2 app=$3
  release "$script" "${valid[@]}" "COZYSOC_RELEASE_TEST_VERIFY_APP=$app" -- --dry-run
  if grep -q '^==> 1\.' "$work/output"; then
    problem "$name: the test hook started a build"
  elif [[ -z $message ]]; then
    if [[ $status -eq 0 ]] && grep -qF "the app passes the release checks" "$work/output"; then
      pass "$name"
    else
      problem "$name: expected the checks to pass, got exit status $status"
      sed 's/^/  | /' "$work/output" >&2
    fi
  elif [[ $status -ne 1 ]]; then
    problem "$name: expected exit status 1, got $status"
    sed 's/^/  | /' "$work/output" >&2
  elif ! grep -qF -- "$message" "$work/output"; then
    problem "$name: output lacks '$message'"
    sed 's/^/  | /' "$work/output" >&2
  else
    pass "$name"
  fi
}

tamper_tests() {
  echo "--- release checks refuse a tampered app ($shell)"
  local good="$work/verify/good/Cozy SOC.app" copy controller_app
  expect_verify "the untampered copy passes the release checks" "" "$good"

  copy="$work/verify/extra-bundle/Cozy SOC.app"
  /usr/bin/ditto "$good" "$copy"
  /usr/bin/ditto "$copy/Contents/Helpers/Cozy SOC Controller.app" "$copy/Contents/Helpers/Other.app"
  resign "$copy" || problem "cannot re-sign the copy with an extra bundle"
  expect_verify "an extra bundle is refused" "holds a bundle the release layout does not name" "$copy"

  copy="$work/verify/extra-macho/Cozy SOC.app"
  /usr/bin/ditto "$good" "$copy"
  cp -- "$copy/Contents/Helpers/Cozy SOC Controller.app/Contents/MacOS/cozysoc" "$copy/Contents/Resources/extra-tool"
  resign "$copy" || problem "cannot re-sign the copy with an extra Mach-O"
  expect_verify "an extra Mach-O is refused" "must hold exactly these Mach-O files" "$copy"

  copy="$work/verify/old-layout/Cozy SOC.app"
  /usr/bin/ditto "$good" "$copy"
  cp -- "$copy/Contents/Helpers/Cozy SOC Controller.app/Contents/MacOS/cozysoc" "$copy/Contents/MacOS/cozysoc"
  # Signed on its own, as the earlier layout signed it: the copy's signature
  # is bound to the controller app's Info.plist.
  /usr/bin/codesign --force --sign - --timestamp=none --identifier com.cozysoc.controller.cozysoc -- "$copy/Contents/MacOS/cozysoc" 2>/dev/null ||
    problem "cannot sign the earlier layout's controller"
  resign "$copy" || problem "cannot re-sign the copy with the earlier layout"
  expect_verify "a controller beside the menu app is refused" "must hold exactly these Mach-O files" "$copy"

  copy="$work/verify/wrong-identifier/Cozy SOC.app"
  /usr/bin/ditto "$good" "$copy"
  resign "$copy" com.cozysoc.controller.cozysoc || problem "cannot re-sign the copy with another identifier"
  expect_verify "a wrong signing identifier is refused" "is not signed with the identifier com.cozysoc.controller" "$copy"

  copy="$work/verify/wrong-plist/Cozy SOC.app"
  /usr/bin/ditto "$good" "$copy"
  controller_app="$copy/Contents/Helpers/Cozy SOC Controller.app"
  /usr/bin/plutil -replace CFBundleIdentifier -string com.cozysoc.other -- "$controller_app/Contents/Info.plist"
  resign "$copy" || problem "cannot re-sign the copy with an edited Info.plist"
  expect_verify "a mismatched Info.plist is refused" "is not Controller-Info.plist.template rendered" "$copy"

  copy="$work/verify/wrong-version/Cozy SOC.app"
  /usr/bin/ditto "$good" "$copy"
  /usr/bin/plutil -replace CFBundleVersion -string 999 -- "$copy/Contents/Info.plist"
  resign "$copy" || problem "cannot re-sign the copy with another build number"
  expect_verify "the outer app at another build number is refused" "is not App-Info.plist.template rendered" "$copy"

  # Sparkle.framework: exactly its standard layout, under its own identifiers
  # and the pinned version, arm64 only and without the XPC services.
  local sparkle
  copy="$work/verify/extra-symlink/Cozy SOC.app"
  /usr/bin/ditto "$good" "$copy"
  ln -s ../Info.plist "$copy/Contents/Resources/link"
  resign "$copy" || problem "cannot re-sign the copy with an extra symlink"
  expect_verify "a symlink outside Sparkle's layout is refused" "holds a symlink other than Sparkle.framework's" "$copy"

  copy="$work/verify/retargeted-symlink/Cozy SOC.app"
  /usr/bin/ditto "$good" "$copy"
  sparkle="$copy/Contents/Frameworks/Sparkle.framework"
  rm -- "$sparkle/Resources"
  ln -s Versions/B/Resources "$sparkle/Resources"
  resign "$copy" || problem "cannot re-sign the copy with a retargeted symlink"
  expect_verify "a retargeted framework symlink is refused" "holds a symlink other than Sparkle.framework's" "$copy"

  if [[ -d $sparkle_artifact/Versions/B/XPCServices ]]; then
    copy="$work/verify/xpc-services/Cozy SOC.app"
    /usr/bin/ditto "$good" "$copy"
    sparkle="$copy/Contents/Frameworks/Sparkle.framework"
    /usr/bin/ditto --arch arm64 "$sparkle_artifact/Versions/B/XPCServices" "$sparkle/Versions/B/XPCServices"
    resign "$copy" || problem "cannot re-sign the copy with Sparkle's XPC services"
    expect_verify "Sparkle's XPC services are refused" "holds a bundle the release layout does not name" "$copy"

    copy="$work/verify/universal-sparkle/Cozy SOC.app"
    /usr/bin/ditto "$good" "$copy"
    sparkle="$copy/Contents/Frameworks/Sparkle.framework"
    cp -- "$sparkle_artifact/Versions/B/Sparkle" "$sparkle/Versions/B/Sparkle"
    resign "$copy" || problem "cannot re-sign the copy with a universal Sparkle"
    expect_verify "a universal Sparkle executable is refused" "expected arm64 only, got 'x86_64 arm64'" "$copy"
  else
    problem "Sparkle's release archive is not unpacked at $sparkle_artifact"
  fi

  copy="$work/verify/autoupdate-identifier/Cozy SOC.app"
  /usr/bin/ditto "$good" "$copy"
  resign "$copy" "" Autoupdate || problem "cannot re-sign Autoupdate with another identifier"
  expect_verify "Autoupdate under another identifier is refused" "is not signed with the identifier org.sparkle-project.Sparkle.Autoupdate" "$copy"

  copy="$work/verify/sparkle-version/Cozy SOC.app"
  /usr/bin/ditto "$good" "$copy"
  sparkle="$copy/Contents/Frameworks/Sparkle.framework"
  /usr/bin/plutil -replace CFBundleShortVersionString -string 2.9.6 -- "$sparkle/Versions/B/Resources/Info.plist"
  resign "$copy" || problem "cannot re-sign the copy with another Sparkle version"
  expect_verify "a Sparkle version other than the pinned one is refused" "is not Sparkle $sparkle_version, the release Package.resolved pins" "$copy"
  rm -rf -- "$work/verify"
}

for shell in "${shells[@]}"; do
  refusal_tests
done
for shell in "${shells[@]}"; do
  dry_run_test
done

if [[ $failures -ne 0 ]]; then
  echo "test-release-macos: $failures check(s) failed" >&2
  exit 1
fi
echo "test-release-macos: all checks passed"
