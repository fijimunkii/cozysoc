#!/usr/bin/env bash
# Build, sign, notarize and check a Cozy SOC macOS release (ADR 0012 §3) and
# write its signed Sparkle appcast (§4) on the maintainer's Mac. It never runs
# in CI and uploads nothing: publishing to GitHub Releases is a later step. See
# docs/development/release.md.
#
#   COZYSOC_VERSION=0.1.0 COZYSOC_BUILD_NUMBER=1 \
#   COZYSOC_CODESIGN_IDENTITY='Developer ID Application: NAME (TEAMID)' \
#     scripts/release-macos.sh [--dry-run]
#
# COZYSOC_NOTARY_PROFILE names the notarytool keychain profile and defaults to
# cozysoc-notary. The working tree must be clean, and HEAD must carry the tag
# vCOZYSOC_VERSION. The update key comes from App-Info.plist.template: its
# SUFeedURL names the key generation kN (appcast-kN.xml) and its SUPublicEDKey
# the public key, which must not be the placeholder. The private key is read
# from the login keychain under the account cozysoc-sparkle-kN, which
# Sparkle's generate_keys created. Each step stops the release on failure:
#
#   1. build the stamped developer bundle with the identity (hardened runtime,
#      secure timestamp) through scripts/build-dev-bundle.sh;
#   2. check the app's layout: Cozy SOC.app (com.cozysoc.app, main executable
#      the menu-bar app) nesting Contents/Helpers/Cozy SOC Controller.app
#      (com.cozysoc.controller, main executable cozysoc) and
#      Contents/Frameworks/Sparkle.framework in its standard layout, without
#      XPC services. The apps, the framework and Updater.app must verify with
#      codesign --strict, the outer app --deep; the two apps' Info.plists must
#      be App-Info.plist.template and Controller-Info.plist.template rendered
#      with the version, and Sparkle's must name Sparkle's identifiers and the
#      version Package.resolved pins; the only symlinks are the framework's;
#      there must be no other bundle and no other Mach-O; each Mach-O and
#      bundle must be arm64 only where it applies and carry its identifier
#      (Sparkle's own org.sparkle-project.* for Sparkle's), the hardened
#      runtime, a secure timestamp, no entitlements and the identity's Team
#      ID; and the nested cozysoc must report the version;
#   3. notarize the app, staple it and validate the ticket;
#   4. build the .dmg (the app and an /Applications link), sign it, notarize
#      it, staple it and validate the ticket;
#   5. mount the .dmg read-only, check the app inside it again and run
#      Gatekeeper (spctl) on that app and on the .dmg;
#   6. check that the keychain's EdDSA key is the app's SUPublicEDKey, run
#      Sparkle's generate_appcast on the .dmg to write appcast-kN.xml, with the
#      feed and the enclosure EdDSA-signed, and check the feed's metadata and
#      both signatures;
#   7. write the .dmg, appcast-kN.xml, SHA256SUMS, RELEASE-INFO.txt, both
#      notarization logs, the SBOM, the third-party notices and the license to
#      dist/VERSION.
#
# --dry-run signs ad hoc unless COZYSOC_CODESIGN_IDENTITY names an identity,
# prints every notarytool, stapler and spctl command instead of running it,
# only warns about a missing tag and the placeholder update key, and writes to
# dist/VERSION-dry-run with "DRY RUN, NOT NOTARIZED" in the .dmg name and in
# RELEASE-INFO.txt and the volume name "Cozy SOC DRY RUN". It never reads the
# keychain for the update key: it prints the generate_appcast command a
# release runs, then runs generate_appcast with a throwaway key file made for
# the run and deleted with it, and writes appcast-kN-DRY-RUN-THROWAWAY-KEY.xml,
# whose download URLs name no release. It still builds the .dmg and runs the
# lipo and codesign checks that apply to its signature. A dirty tree is refused
# either way.
#
# Refusals exit with status 2 before anything is built; a failed step exits 1.
# Every path handed to a tool is absolute, so tools that do not accept "--"
# cannot read one as an option.
set -euo pipefail

usage() {
  echo "usage: $0 [--dry-run]" >&2
  echo "  needs COZYSOC_VERSION, COZYSOC_BUILD_NUMBER and COZYSOC_CODESIGN_IDENTITY;" >&2
  echo "  COZYSOC_NOTARY_PROFILE defaults to cozysoc-notary" >&2
}
refuse() {
  echo "release-macos: $*" >&2
  exit 2
}
fail() {
  echo "release-macos: FAILED: $*" >&2
  exit 1
}
step() {
  printf '\n==> %s\n' "$*"
}

dry_run=0
if [[ $# -gt 1 ]]; then
  usage
  exit 2
fi
if [[ $# -eq 1 ]]; then
  case $1 in
    --dry-run) dry_run=1 ;;
    -h | --help)
      usage
      exit 0
      ;;
    *)
      usage
      exit 2
      ;;
  esac
fi

# Inputs. The version patterns are those of cmd/cozysoc/version.go and
# scripts/build-dev-bundle.sh.
version=${COZYSOC_VERSION:-}
build_number=${COZYSOC_BUILD_NUMBER:-}
identity=${COZYSOC_CODESIGN_IDENTITY:-}
profile=${COZYSOC_NOTARY_PROFILE:-cozysoc-notary}
if [[ -z $version ]]; then
  refuse "COZYSOC_VERSION is required (MAJOR.MINOR.PATCH)"
fi
if [[ ! $version =~ ^(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})$ ]]; then
  refuse "COZYSOC_VERSION must be MAJOR.MINOR.PATCH without leading zeros, a prefix or a suffix: $version"
fi
if [[ -z $build_number ]]; then
  refuse "COZYSOC_BUILD_NUMBER is required (a positive integer)"
fi
if [[ ! $build_number =~ ^[1-9][0-9]{0,8}$ ]]; then
  refuse "COZYSOC_BUILD_NUMBER must be a positive integer: $build_number"
fi
if [[ $identity == *[[:cntrl:]]* ]]; then
  refuse "COZYSOC_CODESIGN_IDENTITY contains a control character"
fi
# The Team ID the signatures must carry, when the identity names one.
expected_team=""
developer_id_pattern='^Developer ID Application: .+ \(([A-Z0-9]{10})\)$'
if [[ $identity =~ $developer_id_pattern ]]; then
  expected_team=${BASH_REMATCH[1]}
fi
if [[ $dry_run -eq 1 ]]; then
  identity=${identity:--}
else
  if [[ -z $identity ]]; then
    refuse "COZYSOC_CODESIGN_IDENTITY is required: 'Developer ID Application: NAME (TEAMID)'"
  fi
  if [[ $identity == - ]]; then
    refuse "an ad-hoc signature (COZYSOC_CODESIGN_IDENTITY=-) is allowed only with --dry-run"
  fi
  if [[ -z $expected_team ]]; then
    refuse "COZYSOC_CODESIGN_IDENTITY must be a Developer ID Application identity, 'Developer ID Application: NAME (TEAMID)'"
  fi
fi
if [[ ! $profile =~ ^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$ ]]; then
  refuse "COZYSOC_NOTARY_PROFILE must be a keychain profile name of letters, digits, '.', '_' and '-'"
fi
adhoc=0
if [[ $identity == - ]]; then
  adhoc=1
fi
# Test hook for scripts/test-release-macos.sh: COZYSOC_RELEASE_TEST_VERIFY_APP
# names an ad-hoc signed app that step 2's checks run on instead of building
# anything, so the tests can show they refuse a tampered app. It is accepted
# only in an ad-hoc dry run, and the script stops after the checks.
verify_only=${COZYSOC_RELEASE_TEST_VERIFY_APP:-}
if [[ -n $verify_only ]]; then
  if [[ $dry_run -ne 1 || $adhoc -ne 1 ]]; then
    refuse "COZYSOC_RELEASE_TEST_VERIFY_APP is a test hook, allowed only in an ad-hoc --dry-run"
  fi
  if [[ $verify_only != /* || ! -d $verify_only || -L $verify_only ]]; then
    refuse "COZYSOC_RELEASE_TEST_VERIFY_APP must be the absolute path of an app directory"
  fi
fi

# Host and tools.
if [[ $(uname -s) != Darwin || $(uname -m) != arm64 ]]; then
  refuse "a macOS release is built only on an Apple Silicon Mac, not under Rosetta"
fi
if [[ $EUID -eq 0 ]]; then
  refuse "run as the maintainer, not as root: signing uses the login keychain"
fi
for tool in git go node npm python3; do
  if ! command -v "$tool" >/dev/null 2>&1; then
    refuse "$tool is required"
  fi
done
if ! xcrun --find swift >/dev/null 2>&1; then
  refuse "Xcode is required (xcrun swift)"
fi
if [[ $dry_run -eq 0 ]]; then
  for tool in notarytool stapler; do
    if ! xcrun --find "$tool" >/dev/null 2>&1; then
      refuse "Xcode's $tool is required (xcrun $tool)"
    fi
  done
fi

# Source state.
repo_root=$(git -C "$(dirname -- "$0")" rev-parse --show-toplevel)
cd "$repo_root"
dirty=$(git status --porcelain --untracked-files=all)
if [[ -n $dirty ]]; then
  head -n 20 <<<"$dirty" >&2
  refuse "the working tree has uncommitted or untracked changes; a release is built only from a clean, committed tree"
fi

# The build uses the maintainer's installed toolchains, recorded in
# RELEASE-INFO.txt, with the settings that could silently change what is built
# pinned: no go.work, no automatic Go toolchain download, no inherited GOFLAGS,
# and no inherited npm_config_* settings. npm ci still reads ~/.npmrc, but it
# installs only the lockfile's packages and checks each against the lockfile's
# integrity hash, with install scripts off.
export GOWORK=off GOTOOLCHAIN=local GOFLAGS=
for name in $(env | sed -n 's/^\([Nn][Pp][Mm]_[Cc][Oo][Nn][Ff][Ii][Gg]_[A-Za-z0-9_]*\)=.*/\1/p'); do
  unset "$name"
done
# With GOTOOLCHAIN=local an installed Go older than go.mod requires fails;
# say so before building rather than halfway through.
if ! go_check=$(go list -m 2>&1); then
  printf '%s\n' "$go_check" >&2
  refuse "the installed Go ($(go env GOVERSION 2>/dev/null || echo unknown)) cannot build this module with GOTOOLCHAIN=local; install the Go version go.mod requires"
fi
commit=$(git rev-parse --verify 'HEAD^{commit}')
tag="v$version"
tag_commit=$(git rev-parse -q --verify "refs/tags/$tag^{commit}" || true)
if [[ $tag_commit == "$commit" ]]; then
  tag_line=$tag
elif [[ $dry_run -eq 1 ]]; then
  echo "release-macos: warning: HEAD ($commit) is not tagged $tag; continuing because this is a dry run" >&2
  tag_line="none: $tag does not point at this commit (dry run)"
else
  refuse "HEAD ($commit) is not tagged $tag; tag the release commit first"
fi

# The update key and its feed (ADR 0012 §4 and §5), from the one place that
# names them: the app's Info.plist template. The feed URL ends in
# appcast-kN.xml, where kN is the key generation; the keychain account and the
# appcast's file name follow from it.
app_template="$repo_root/cmd/cozysoc/macos/App-Info.plist.template"
template_value() {
  /usr/bin/plutil -extract "$1" raw -o - "$app_template" 2>/dev/null || true
}
feed_url=$(template_value SUFeedURL)
feed_pattern='^https://github\.com/fijimunkii/cozysoc/releases/latest/download/appcast-(k[1-9][0-9]{0,2})\.xml$'
if [[ ! $feed_url =~ $feed_pattern ]]; then
  refuse "SUFeedURL in $app_template must be https://github.com/fijimunkii/cozysoc/releases/latest/download/appcast-kN.xml, not '$feed_url'"
fi
key_generation=${BASH_REMATCH[1]}
appcast_name="appcast-$key_generation.xml"
sparkle_account="cozysoc-sparkle-$key_generation"
for setting in SURequireSignedFeed=true SUVerifyUpdateBeforeExtraction=true SUEnableSystemProfiling=false SUPromptUserOnFirstLaunch=true; do
  if [[ $(template_value "${setting%%=*}") != "${setting#*=}" ]]; then
    refuse "$app_template must set ${setting%%=*} to ${setting#*=} (ADR 0012 §4)"
  fi
done
if /usr/bin/plutil -extract SUEnableAutomaticChecks raw -o - "$app_template" >/dev/null 2>&1; then
  refuse "$app_template must leave SUEnableAutomaticChecks unset, so checks stay off until the person agrees"
fi
public_key=$(template_value SUPublicEDKey)
public_key_placeholder=COZYSOC_SPARKLE_PUBLIC_ED_KEY_PLACEHOLDER
key_problem=""
if [[ $public_key == "$public_key_placeholder" ]]; then
  key_problem="SUPublicEDKey in $app_template is still the placeholder; run Sparkle's generate_keys --account $sparkle_account and put its public key there (docs/development/release.md)"
elif [[ ! $public_key =~ ^[A-Za-z0-9+/]{43}=$ || $(printf '%s' "$public_key" | /usr/bin/base64 -D 2>/dev/null | wc -c | tr -d ' ') != 32 ]]; then
  key_problem="SUPublicEDKey in $app_template is not a base64 Ed25519 public key as generate_keys prints it"
fi
if [[ -n $key_problem ]]; then
  if [[ $dry_run -eq 1 ]]; then
    echo "release-macos: warning: $key_problem; continuing because this is a dry run" >&2
  else
    refuse "$key_problem"
  fi
fi

# Outputs.
dist="$repo_root/dist"
if [[ $dry_run -eq 1 ]]; then
  output="$dist/$version-dry-run"
  dmg_name="Cozy-SOC-$version-DRY-RUN-NOT-NOTARIZED.dmg"
else
  output="$dist/$version"
  dmg_name="Cozy-SOC-$version.dmg"
fi
if [[ -L $dist || ( -e $dist && ! -d $dist ) ]]; then
  refuse "$dist must be a directory, not a symlink"
fi
if [[ -e $output || -L $output ]]; then
  refuse "the output directory already exists: $output"
fi

# A named identity is resolved to the SHA-1 hash of its one valid certificate,
# and everything is signed with that hash, so an expired or revoked duplicate
# with the same name cannot make codesign fail as ambiguous. The name is still
# what the signatures' Authority must show.
signing_identity=$identity
if [[ $adhoc -eq 0 ]]; then
  hashes=$(/usr/bin/security find-identity -v -p codesigning |
    grep -F -- " \"$identity\"" |
    sed -n 's/^ *[0-9][0-9]*) \([0-9A-F]\{40\}\) ".*"$/\1/p' |
    sort -u || true)
  matches=0
  if [[ -n $hashes ]]; then
    matches=$(wc -l <<<"$hashes" | tr -d ' ')
  fi
  if [[ $matches != 1 ]]; then
    refuse "expected exactly one valid '$identity' in the keychain, found $matches (security find-identity -v -p codesigning)"
  fi
  signing_identity=$hashes
fi

# notarytool keeps its profile in the data protection keychain, which
# `security find-generic-password` does not list and which cannot be read while
# the Mac is locked. Display sleep locks the Mac, so keep the display awake
# until this script exits, and check the profile now rather than after the
# build.
if [[ $dry_run -eq 1 ]]; then
  printf 'dry run, skipped: xcrun notarytool history --keychain-profile %q\n' "$profile"
else
  caffeinate -d -i -w $$ &
  awake_pid=$!
  if ! notary_check=$(xcrun notarytool history --keychain-profile "$profile" 2>&1 >/dev/null); then
    echo "$notary_check" >&2
    refuse "notarytool cannot use the keychain profile $profile: unlock the Mac, run this from Terminal in your login session (not over SSH) and check the network; store it again with xcrun notarytool store-credentials $profile only if it still fails there"
  fi
  # The background launch does not report whether caffeinate got its
  # assertion, so wait until power management lists it for that process.
  awake=0
  for _ in 1 2 3 4 5 6 7 8 9 10; do
    assertions=$(/usr/bin/pmset -g assertions) || assertions=""
    if grep -q "pid $awake_pid(caffeinate):.* PreventUserIdleDisplaySleep " <<<"$assertions"; then
      awake=1
      break
    fi
    kill -0 "$awake_pid" 2>/dev/null || break
    sleep 0.5
  done
  if [[ $awake -ne 1 ]]; then
    refuse "caffeinate could not keep the display awake, so the Mac could lock and hide the notary profile mid-build"
  fi
fi

umask 022
work=$(mktemp -d "${TMPDIR:-/tmp}/cozysoc-release.XXXXXX")
work=$(cd -- "$work" && pwd -P)
mount_point=""
output_stage=""
output_created=""
cleanup() {
  if [[ -n $mount_point ]]; then
    /usr/bin/hdiutil detach -quiet "$mount_point" 2>/dev/null ||
      /usr/bin/hdiutil detach -quiet -force "$mount_point" 2>/dev/null || true
  fi
  rm -rf -- "$work"
  if [[ -n $output_stage ]]; then
    rm -rf -- "$output_stage"
  fi
  # Only a directory this run created, and only if the run did not finish.
  if [[ -n $output_created ]]; then
    rm -rf -- "$output_created"
  fi
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

# Python helpers, kept in files: bash 3.2 misparses some here documents inside
# command substitution.
helpers="$work/helpers"
mkdir -p -- "$helpers" "$work/logs"
cat >"$helpers/macho-files.py" <<'PY'
import os
import sys

# Thin 32- and 64-bit Mach-O in both byte orders, and universal (fat) files
# with 32- and 64-bit headers (FAT_MAGIC, FAT_MAGIC_64).
MAGIC = {
    b"\xfe\xed\xfa\xce", b"\xce\xfa\xed\xfe", b"\xfe\xed\xfa\xcf",
    b"\xcf\xfa\xed\xfe", b"\xca\xfe\xba\xbe", b"\xbe\xba\xfe\xca",
    b"\xca\xfe\xba\xbf", b"\xbf\xba\xfe\xca",
}
root = sys.argv[1]
found = []
# os.walk does not descend into linked directories; linked files are skipped
# here, so each Mach-O is listed once, at its real path. The symlinks
# themselves are checked separately.
for directory, _, names in os.walk(root):
    for name in names:
        path = os.path.join(directory, name)
        if os.path.islink(path):
            continue
        with open(path, "rb") as source:
            if source.read(4) in MAGIC:
                if "\n" in path:
                    sys.exit("a Mach-O path contains a newline: " + repr(path))
                found.append(path)
print("\n".join(sorted(found)))
PY
cat >"$helpers/notary-result.py" <<'PY'
import json
import re
import sys

UUID = r"[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}"
try:
    with open(sys.argv[1], encoding="utf-8") as source:
        data = json.load(source)
except (OSError, ValueError):
    data = {}
if not isinstance(data, dict):
    data = {}
submission = data.get("id")
status = data.get("status")
if not isinstance(submission, str) or not re.fullmatch(UUID, submission, re.IGNORECASE):
    submission = ""
if not isinstance(status, str) or not re.fullmatch(r"[A-Za-z ]{1,40}", status):
    status = ""
print(submission)
print(status)
PY
# notary-log.py LOG ID checks that the log is for submission ID and accepted,
# and prints each issue it lists, one per line, as plain text.
cat >"$helpers/notary-log.py" <<'PY'
import json
import sys

def plain(value):
    text = value if isinstance(value, str) else json.dumps(value)
    return "".join(c if c.isprintable() else "?" for c in text)[:500]

with open(sys.argv[1], encoding="utf-8") as source:
    log = json.load(source)
if not isinstance(log, dict):
    sys.exit("the notarization log is not a JSON object")
if str(log.get("jobId", "")).lower() != sys.argv[2].lower():
    sys.exit("the notarization log is for another submission")
if log.get("status") != "Accepted":
    sys.exit("the notarization log does not say Accepted")
issues = log.get("issues") or []
if not isinstance(issues, list):
    sys.exit("the notarization log's issues are not a list")
for issue in issues:
    if not isinstance(issue, dict):
        issue = {"message": issue}
    print("%s: %s: %s" % (plain(issue.get("severity", "issue")), plain(issue.get("path", "")),
                          plain(issue.get("message", ""))))
PY
# appcast-check.py APPCAST DMG VERSION BUILD URL SIGNED_ENCLOSURE checks the
# feed generate_appcast wrote: an EdDSA signature block over the whole feed, as
# SURequireSignedFeed needs, and exactly one item for this release, for macOS
# 13.0 or later on arm64, whose enclosure is the .dmg at URL with its length.
# With SIGNED_ENCLOSURE 1 the enclosure must carry an EdDSA signature, which it
# prints; with 0 it must carry none.
cat >"$helpers/appcast-check.py" <<'PY'
import base64
import os
import re
import sys
import xml.etree.ElementTree as ET

SPARKLE = "{http://www.andymatuschak.org/xml-namespaces/sparkle}"
path, dmg, version, build, url, signed = sys.argv[1:7]
with open(path, "rb") as source:
    data = source.read(4 * 1024 * 1024 + 1)
if len(data) > 4 * 1024 * 1024:
    sys.exit("the appcast is too large")
marker = b"<!-- sparkle-signatures:\n"
at = data.rfind(marker)
if at < 0:
    sys.exit("the appcast is not signed: it has no sparkle-signatures block")
block = re.fullmatch(rb"<!-- sparkle-signatures:\nedSignature: ([A-Za-z0-9+/=]{88})\nlength: ([0-9]+)\n-->\n",
                     data[at:])
if block is None:
    sys.exit("the appcast's signature block is malformed or not at its end")
if len(base64.b64decode(block.group(1))) != 64 or int(block.group(2)) != at:
    sys.exit("the appcast's signature block does not cover exactly the feed before it")
root = ET.fromstring(data[:at])
items = root.findall("./channel/item")
if len(items) != 1:
    sys.exit("the appcast must hold exactly one item, found %d" % len(items))
item = items[0]
enclosures = item.findall("enclosure")
if len(enclosures) != 1:
    sys.exit("the appcast item must have exactly one enclosure")
enclosure = enclosures[0]


def value(name):
    found = item.findtext(SPARKLE + name)
    return found if found is not None else enclosure.get(SPARKLE + name)


checks = {
    "sparkle:version": (value("version"), build),
    "sparkle:shortVersionString": (value("shortVersionString"), version),
    "sparkle:minimumSystemVersion": (value("minimumSystemVersion"), "13.0"),
    "sparkle:hardwareRequirements": (value("hardwareRequirements"), "arm64"),
    "enclosure url": (enclosure.get("url"), url),
    "enclosure length": (enclosure.get("length"), str(os.path.getsize(dmg))),
}
for name, (found, expected) in checks.items():
    if found != expected:
        sys.exit("the appcast's %s is %r, not %r" % (name, found, expected))
signature = enclosure.get(SPARKLE + "edSignature")
if signed == "1":
    if signature is None or not re.fullmatch(r"[A-Za-z0-9+/=]{88}", signature):
        sys.exit("the appcast's enclosure has no EdDSA signature")
    print(signature)
elif signature is not None:
    sys.exit("the dry run's enclosure is unexpectedly signed")
PY

# The two Info.plists the app must carry: each template with the release
# version, rendered as scripts/make-macos-app.sh renders it.
for name in App-Info.plist Controller-Info.plist; do
  template="$repo_root/cmd/cozysoc/macos/$name.template"
  for placeholder in @COZYSOC_VERSION@ @COZYSOC_BUILD_NUMBER@; do
    if [[ $(grep -o "$placeholder" "$template" | wc -l | tr -d ' ') != 1 ]]; then
      fail "the Info.plist template $template must hold $placeholder exactly once"
    fi
  done
  sed -e "s/@COZYSOC_VERSION@/$version/" -e "s/@COZYSOC_BUILD_NUMBER@/$build_number/" "$template" >"$helpers/$name" ||
    fail "cannot render $template"
done

# The one Sparkle release the Swift package pins. The embedded framework and
# Updater.app must report that version, and the appcast tools come from it.
resolved="$repo_root/macos/CozySOCApp/Package.resolved"
if [[ $(/usr/bin/plutil -extract pins raw -o - "$resolved" 2>/dev/null) != 1 ||
  $(/usr/bin/plutil -extract pins.0.identity raw -o - "$resolved" 2>/dev/null) != sparkle ]]; then
  fail "$resolved must pin exactly one package, Sparkle"
fi
sparkle_version=$(/usr/bin/plutil -extract pins.0.state.version raw -o - "$resolved") || fail "cannot read $resolved"
if [[ ! $sparkle_version =~ ^2\.[0-9]+\.[0-9]+$ ]]; then
  fail "$resolved must pin a stable Sparkle 2 release, not '$sparkle_version'"
fi
sparkle_bin="$repo_root/macos/CozySOCApp/.build/artifacts/sparkle/Sparkle/bin"

# The checking functions below report through globals rather than standard
# output, because a command substitution does not inherit set -e.

# apple CMD... runs a notarytool, stapler or spctl command, or prints it in a
# dry run.
apple() {
  if [[ $dry_run -eq 1 ]]; then
    printf 'dry run, skipped:'
    printf ' %q' "$@"
    printf '\n'
    return 0
  fi
  "$@"
}

# signature_details PATH prints codesign's description of PATH's signature.
signature_details() {
  /usr/bin/codesign --display --verbose=4 -- "$1" 2>&1
}
# The layout scripts/make-macos-app.sh builds (docs/development/macos-app.md):
# the outer app runs the menu-bar app as its main executable under
# com.cozysoc.app, and nests the controller app, whose main executable is
# cozysoc, under com.cozysoc.controller, the identity Local Network privacy
# and Keychain access are tied to. It embeds Sparkle.framework in its
# standard layout, with Autoupdate and Updater.app and without the XPC
# services, each signed under Sparkle's own identifier. Nothing else in the
# app is a bundle, a Mach-O or a symlink.
app_identifier=com.cozysoc.app
controller_identifier=com.cozysoc.controller
controller_app_path="Contents/Helpers/Cozy SOC Controller.app"
sparkle_path="Contents/Frameworks/Sparkle.framework"
sparkle_identifier=org.sparkle-project.Sparkle
autoupdate_identifier=org.sparkle-project.Sparkle.Autoupdate
updater_identifier=org.sparkle-project.Sparkle.Updater
# The framework's symlinks, as `find | sort` lists them, with their targets.
sparkle_links="$sparkle_path/Autoupdate -> Versions/Current/Autoupdate
$sparkle_path/Resources -> Versions/Current/Resources
$sparkle_path/Sparkle -> Versions/Current/Sparkle
$sparkle_path/Updater.app -> Versions/Current/Updater.app
$sparkle_path/Versions/Current -> B"

# check_signature PATH IDENTIFIER checks the identifier, flags, timestamp,
# authority and entitlements of PATH's signature and sets signature_team to its
# Team ID ("not set" for an ad-hoc signature).
signature_team=""
check_signature() {
  local path=$1 identifier=$2 details entitlements team
  details=$(signature_details "$path") || fail "cannot read the signature of $path"
  if ! grep -qxF -- "Identifier=$identifier" <<<"$details"; then
    fail "$path is not signed with the identifier $identifier"
  fi
  entitlements=$(/usr/bin/codesign --display --entitlements - --xml -- "$path" 2>/dev/null) ||
    fail "cannot read the entitlements of $path"
  if [[ -n $entitlements ]]; then
    fail "$path carries entitlements; ADR 0012 allows none"
  fi
  if [[ $adhoc -eq 1 ]]; then
    if ! grep -qx 'Signature=adhoc' <<<"$details" ||
      ! grep -qE '^CodeDirectory .* flags=0x2\(adhoc\) ' <<<"$details"; then
      fail "$path is not signed ad hoc"
    fi
  else
    if ! grep -qE '^CodeDirectory .* flags=0x10000\(runtime\) ' <<<"$details"; then
      fail "$path is not signed with exactly the hardened runtime flag, flags=0x10000(runtime)"
    fi
    if ! grep -q '^Timestamp=' <<<"$details"; then
      fail "$path has no secure timestamp"
    fi
    if ! grep -qxF -- "Authority=$identity" <<<"$details"; then
      fail "$path is not signed by $identity"
    fi
  fi
  team=$(sed -n 's/^TeamIdentifier=//p' <<<"$details")
  if [[ -z $team || ( $adhoc -eq 0 && $team == "not set" ) ]]; then
    fail "$path has no Team ID"
  fi
  signature_team=$team
}

# check_team PATH records the first Team ID seen in app_team and requires every
# later one to match it.
check_team() {
  if [[ -z $app_team ]]; then
    app_team=$signature_team
  elif [[ $signature_team != "$app_team" ]]; then
    fail "$1 is signed by Team ID $signature_team, but another item in the app by $app_team"
  fi
}

# check_sparkle_plist PLIST IDENTIFIER EXECUTABLE checks one of Sparkle's own
# Info.plists and sets sparkle_build to its CFBundleVersion.
sparkle_build=""
check_sparkle_plist() {
  local plist=$1 value
  value=$(/usr/bin/plutil -extract CFBundleIdentifier raw -o - -- "$plist" 2>/dev/null) || value=""
  if [[ $value != "$2" ]]; then
    fail "$plist does not name Sparkle's identifier $2"
  fi
  value=$(/usr/bin/plutil -extract CFBundleExecutable raw -o - -- "$plist" 2>/dev/null) || value=""
  if [[ $value != "$3" ]]; then
    fail "$plist does not name Sparkle's executable $3"
  fi
  value=$(/usr/bin/plutil -extract CFBundleShortVersionString raw -o - -- "$plist" 2>/dev/null) || value=""
  if [[ $value != "$sparkle_version" ]]; then
    fail "$plist is not Sparkle $sparkle_version, the release Package.resolved pins"
  fi
  sparkle_build=$(/usr/bin/plutil -extract CFBundleVersion raw -o - -- "$plist" 2>/dev/null) || sparkle_build=""
  if [[ ! $sparkle_build =~ ^[1-9][0-9]{0,8}$ ]]; then
    fail "$plist has no Sparkle build number"
  fi
}

# verify_app APP checks the app's layout, Mach-O files, versions and signatures
# and sets app_team to its Team ID. It finds every symlink, bundle, Info.plist
# and Mach-O wherever it sits, and refuses any that the layout does not name.
app_team=""
verify_app() {
  local app=$1 controller_app macho binary archs plist expected found_plists=0 identifier
  local controller controller_version first_line sparkle updater links link bundles framework_build nested
  controller_app="$app/$controller_app_path"
  controller="$controller_app/Contents/MacOS/cozysoc"
  sparkle="$app/$sparkle_path"
  updater="$sparkle/Versions/B/Updater.app"
  # The only symlinks are Sparkle.framework's own, with their own targets.
  links=""
  while IFS= read -r link; do
    links+="${link#"$app/"} -> $(readlink -- "$link")"$'\n'
  done < <(find "$app" -type l | LC_ALL=C sort)
  if [[ ${links%$'\n'} != "$sparkle_links" ]]; then
    printf '%s' "$links" >&2
    fail "$app holds a symlink other than Sparkle.framework's standard Versions/Current layout, or lacks one of those"
  fi
  # The only bundles are the two apps, the framework and Updater.app.
  bundles=$(find "$app" -type d \( -name '*.app' -o -name '*.framework' -o -name '*.xpc' -o -name '*.bundle' \
    -o -name '*.plugin' -o -name '*.appex' -o -name '*.kext' -o -name '*.dylib' \) | LC_ALL=C sort)
  if [[ $bundles != "$app"$'\n'"$sparkle"$'\n'"$updater"$'\n'"$controller_app" ]]; then
    printf '%s\n' "$bundles" >&2
    fail "$app holds a bundle the release layout does not name"
  fi
  /usr/bin/codesign --verify --strict --deep --verbose=2 -- "$app" || fail "codesign --verify --strict --deep: $app"
  for nested in "$controller_app" "$sparkle" "$updater"; do
    /usr/bin/codesign --verify --strict --verbose=2 -- "$nested" || fail "codesign --verify --strict: $nested"
  done
  # Each app's Info.plist is exactly its template with the release version, as
  # scripts/make-macos-app.sh renders it and `cozysoc service install` checks
  # it. Sparkle's two carry Sparkle's identifiers and the pinned version. There
  # is no other Info.plist anywhere.
  while IFS= read -r plist; do
    case $plist in
      "$app/Contents/Info.plist") expected="$helpers/App-Info.plist" ;;
      "$controller_app/Contents/Info.plist") expected="$helpers/Controller-Info.plist" ;;
      "$sparkle/Versions/B/Resources/Info.plist") expected="" ;;
      "$updater/Contents/Info.plist") expected="" ;;
      *) fail "$app holds a bundle the release layout does not name: $plist" ;;
    esac
    if [[ -n $expected ]] && ! cmp -s -- "$expected" "$plist"; then
      fail "$plist is not $(basename -- "$expected").template rendered for $version ($build_number)"
    fi
    found_plists=$((found_plists + 1))
  done < <(find "$app" -type f -name Info.plist)
  if [[ $found_plists -ne 4 ]]; then
    fail "$app must hold exactly the two apps', Sparkle.framework's and Updater.app's Info.plist, found $found_plists"
  fi
  check_sparkle_plist "$sparkle/Versions/B/Resources/Info.plist" "$sparkle_identifier" Sparkle
  framework_build=$sparkle_build
  check_sparkle_plist "$updater/Contents/Info.plist" "$updater_identifier" Updater
  if [[ $sparkle_build != "$framework_build" ]]; then
    fail "Updater.app is Sparkle build $sparkle_build, but the framework is build $framework_build"
  fi
  # Every Mach-O, found by its magic number rather than its name or place: it
  # must be one of the two main executables or Sparkle's three, arm64 only, and
  # signed by the same team with the release options and its identifier.
  macho=$(python3 -I "$helpers/macho-files.py" "$app") || fail "cannot list the Mach-O files in $app"
  # macho-files.py sorts its list: Contents/Frameworks, Contents/Helpers, then
  # Contents/MacOS.
  if [[ $macho != "$sparkle/Versions/B/Autoupdate"$'\n'"$sparkle/Versions/B/Sparkle"$'\n'"$updater/Contents/MacOS/Updater"$'\n'"$controller"$'\n'"$app/Contents/MacOS/Cozy SOC" ]]; then
    printf '%s\n' "$macho" >&2
    fail "$app must hold exactly these Mach-O files: Contents/MacOS/Cozy SOC, $controller_app_path/Contents/MacOS/cozysoc, and Sparkle's Versions/B/Sparkle, Versions/B/Autoupdate and Updater.app/Contents/MacOS/Updater"
  fi
  app_team=""
  while IFS= read -r binary; do
    archs=$(/usr/bin/lipo -archs "$binary") || fail "lipo cannot read $binary"
    if [[ $archs != arm64 ]]; then
      fail "expected arm64 only, got '$archs': $binary"
    fi
    case $binary in
      "$controller") identifier=$controller_identifier ;;
      "$sparkle/Versions/B/Autoupdate") identifier=$autoupdate_identifier ;;
      "$sparkle/Versions/B/Sparkle") identifier=$sparkle_identifier ;;
      "$updater/Contents/MacOS/Updater") identifier=$updater_identifier ;;
      *) identifier=$app_identifier ;;
    esac
    check_signature "$binary" "$identifier"
    check_team "$binary"
    echo "  arm64, signed $identifier, Team ID $signature_team: ${binary#"$app/"}"
  done <<<"$macho"
  # Inside-out: Updater.app and the framework, then the controller app, each
  # signed and sealed on its own, then the outer app around them.
  check_signature "$updater" "$updater_identifier"
  check_team "$updater"
  check_signature "$sparkle" "$sparkle_identifier"
  check_team "$sparkle"
  check_signature "$controller_app" "$controller_identifier"
  check_team "$controller_app"
  check_signature "$app" "$app_identifier"
  check_team "$app"
  if [[ -n $expected_team && $app_team != "$expected_team" ]]; then
    fail "$app is signed by Team ID $app_team, not $expected_team from the identity"
  fi
  # Only the version command: it starts no controller and registers nothing.
  controller_version=$("$controller" version) || fail "cozysoc version failed: $controller"
  first_line=${controller_version%%$'\n'*}
  if [[ $first_line != "cozysoc $version (build $build_number)" ]]; then
    fail "$controller reports '$first_line', not 'cozysoc $version (build $build_number)'"
  fi
}

# notarize PATH LABEL LOG_NAME submits PATH, waits for the result and sets
# submission_id. It always fetches the notarization log: on rejection it prints
# the log and stops; on acceptance it keeps the log as $work/logs/LOG_NAME for
# the outputs and prints each issue the log lists as a warning.
submission_id=""
notarize() {
  local path=$1 label=$2 log_name=$3 result rc=0 parsed id status log issues
  if [[ $dry_run -eq 1 ]]; then
    apple xcrun notarytool submit "$path" --keychain-profile "$profile" --wait --output-format json
    apple xcrun notarytool log SUBMISSION-ID --keychain-profile "$profile" "$work/logs/$log_name"
    submission_id="none (dry run, not submitted)"
    return 0
  fi
  result="$work/notary-result.json"
  xcrun notarytool submit "$path" --keychain-profile "$profile" --wait --output-format json >"$result" || rc=$?
  parsed=$(python3 -I "$helpers/notary-result.py" "$result") || fail "cannot read the notarytool result"
  id=${parsed%%$'\n'*}
  status=${parsed#*$'\n'}
  if [[ $rc -ne 0 || $status != Accepted || -z $id ]]; then
    echo "notarytool exit status $rc, submission '${id:-unknown}', status '${status:-unknown}':" >&2
    cat -- "$result" >&2 || true
    if [[ -n $id ]]; then
      echo "notarization log for $id:" >&2
      xcrun notarytool log "$id" --keychain-profile "$profile" >&2 || true
    fi
    fail "notarization of the $label was not accepted"
  fi
  echo "notarization of the $label accepted: $id"
  log="$work/logs/$log_name"
  xcrun notarytool log "$id" --keychain-profile "$profile" "$log" >/dev/null ||
    fail "cannot fetch the notarization log for $id"
  issues=$(python3 -I "$helpers/notary-log.py" "$log" "$id") || fail "the notarization log for $id is not usable"
  if [[ -n $issues ]]; then
    while IFS= read -r line; do
      echo "release-macos: warning: notarization of the $label: $line" >&2
    done <<<"$issues"
  fi
  submission_id=$id
}

# gatekeeper KIND PATH [OPTION...] runs spctl and requires an accepted,
# notarized Developer ID assessment from the identity.
gatekeeper() {
  local kind=$1 path=$2 assessment
  shift 2
  if [[ $dry_run -eq 1 ]]; then
    apple /usr/sbin/spctl -a -vvv -t "$kind" "$@" "$path"
    return 0
  fi
  assessment=$(/usr/sbin/spctl -a -vvv -t "$kind" "$@" "$path" 2>&1) || {
    printf '%s\n' "$assessment" >&2
    fail "Gatekeeper rejected $path"
  }
  printf '%s\n' "$assessment"
  if ! grep -qE ': accepted$' <<<"$assessment" ||
    ! grep -qx 'source=Notarized Developer ID' <<<"$assessment" ||
    ! grep -qxF -- "origin=$identity" <<<"$assessment"; then
    fail "Gatekeeper did not accept $path as notarized Developer ID software from $identity"
  fi
}

if [[ -n $verify_only ]]; then
  step "Test hook: checking $verify_only only"
  verify_app "$verify_only"
  echo "test hook: the app passes the release checks; nothing was built or written"
  exit 0
fi

step "1. Building Cozy SOC $version ($build_number) from $commit"
# In the build environment set up before the refusals above.
toolchain_go=$(go env GOVERSION) || fail "cannot read the Go version"
toolchain_swift=$(xcrun swift --version 2>&1) || fail "cannot read the Swift version"
toolchain_swift=${toolchain_swift%%$'\n'*}
toolchain_xcode=$(xcodebuild -version 2>/dev/null | tr '\n' ' ' | sed 's/ *$//') || toolchain_xcode=""
toolchain_xcode=${toolchain_xcode:-unknown (no xcodebuild; Command Line Tools only?)}
toolchain_sdk=$(xcrun --show-sdk-version 2>/dev/null) || toolchain_sdk=unknown
toolchain_node=$(node --version) || fail "cannot read the Node version"
toolchain_npm=$(npm --version) || fail "cannot read the npm version"
toolchain_macos="$(sw_vers -productVersion) ($(sw_vers -buildVersion))"
bundle="$work/bundle"
# A dry run is not a release, so it keeps the developer label.
build_channel=release
if [[ $dry_run -eq 1 ]]; then
  build_channel=developer
fi
COZYSOC_VERSION=$version COZYSOC_BUILD_NUMBER=$build_number COZYSOC_CODESIGN_IDENTITY=$signing_identity \
  COZYSOC_BUILD_CHANNEL=$build_channel \
  bash "$repo_root/scripts/build-dev-bundle.sh" "$bundle" || fail "the bundle build failed"
if ! grep -qxF -- "Build channel: $build_channel" "$bundle/BUILD-INFO.txt"; then
  fail "the bundle does not carry the $build_channel build channel"
fi
# The UI records the channel it was built for beside its assets.
for channel_file in "$bundle/ui/dist/build-channel.txt" "$bundle/Cozy SOC.app/Contents/Resources/ui/dist/build-channel.txt"; do
  if [[ ! -f $channel_file || -L $channel_file || $(<"$channel_file") != "$build_channel" ]]; then
    fail "the UI in ${channel_file#"$bundle/"} was not built for the $build_channel build channel"
  fi
done
# The controller reads its channel from the link-time stamp; check the copy the
# app runs, not only the build record.
controller_version_output=$("$bundle/Cozy SOC.app/Contents/Helpers/Cozy SOC Controller.app/Contents/MacOS/cozysoc" version) ||
  fail "the app's controller cannot print its version"
if ! grep -q "^Build channel: $build_channel\. " <<<"$controller_version_output"; then
  printf '%s\n' "$controller_version_output" >&2
  fail "the app's controller does not report the $build_channel build channel"
fi
app="$bundle/Cozy SOC.app"
dirty=$(git status --porcelain --untracked-files=all)
if [[ -n $dirty ]]; then
  head -n 20 <<<"$dirty" >&2
  fail "the build changed the working tree"
fi
if ! grep -qxF -- "Source commit: $commit" "$bundle/BUILD-INFO.txt" ||
  ! grep -qx 'Source tree: clean' "$bundle/BUILD-INFO.txt"; then
  fail "the bundle was not built from the clean commit $commit"
fi
python3 "$repo_root/scripts/dev-bundle-checksums.py" verify "$bundle" || fail "the bundle checksums do not verify"

step "2. Checking architectures and signatures"
verify_app "$app"
team=$app_team
echo "arm64 only, signatures verified, Team ID: $team"

step "3. Notarizing the app"
app_zip="$work/Cozy-SOC-$version-app.zip"
/usr/bin/ditto -c -k --keepParent "$app" "$app_zip" || fail "cannot zip the app"
notarize "$app_zip" app notarization-log-app.json
app_submission=$submission_id
rm -f -- "$app_zip"
apple xcrun stapler staple "$app" || fail "stapling the app failed"
apple xcrun stapler validate "$app" || fail "the app's stapled ticket does not validate"
/usr/bin/codesign --verify --strict --deep -- "$app" || fail "the app's signature does not verify after stapling"

step "4. Building, signing and notarizing the disk image"
dmg_root="$work/dmg-root"
mkdir -p -- "$dmg_root"
/usr/bin/ditto "$app" "$dmg_root/Cozy SOC.app" || fail "cannot stage the app"
ln -s /Applications "$dmg_root/Applications"
dmg="$work/$dmg_name"
volume_name="Cozy SOC"
if [[ $dry_run -eq 1 ]]; then
  volume_name="Cozy SOC DRY RUN"
fi
# A freshly written image can be briefly busy while macOS scans it, so a
# failed create is retried, for three attempts in all.
attempt=1
until /usr/bin/hdiutil create -quiet -volname "$volume_name" -srcfolder "$dmg_root" -format UDZO -o "$dmg"; do
  if [[ $attempt -ge 3 ]]; then
    fail "hdiutil create failed"
  fi
  attempt=$((attempt + 1))
  rm -f -- "$dmg"
  sleep 5
done
rm -rf -- "$dmg_root"
if [[ $adhoc -eq 1 ]]; then
  /usr/bin/codesign --sign - --timestamp=none -- "$dmg" || fail "signing the disk image failed"
else
  /usr/bin/codesign --sign "$signing_identity" --timestamp -- "$dmg" || fail "signing the disk image failed"
fi
/usr/bin/codesign --verify --strict --verbose=2 -- "$dmg" || fail "the disk image's signature does not verify"
dmg_details=$(signature_details "$dmg") || fail "cannot read the disk image's signature"
if [[ $adhoc -eq 1 ]]; then
  if ! grep -qx 'Signature=adhoc' <<<"$dmg_details"; then
    fail "the disk image is not signed ad hoc"
  fi
elif ! grep -q '^Timestamp=' <<<"$dmg_details" ||
  ! grep -qxF -- "Authority=$identity" <<<"$dmg_details" ||
  ! grep -qxF -- "TeamIdentifier=$team" <<<"$dmg_details"; then
  fail "the disk image is not signed by $identity (Team ID $team) with a secure timestamp"
fi
notarize "$dmg" "disk image" notarization-log-dmg.json
dmg_submission=$submission_id
apple xcrun stapler staple "$dmg" || fail "stapling the disk image failed"
apple xcrun stapler validate "$dmg" || fail "the disk image's stapled ticket does not validate"

step "5. Checking the disk image's contents and Gatekeeper"
mount_point="$work/mount"
mkdir -p -- "$mount_point"
/usr/bin/hdiutil attach -quiet -nobrowse -readonly -noautoopen -mountpoint "$mount_point" "$dmg" ||
  fail "cannot mount the disk image read-only"
entries=$(ls -A -- "$mount_point")
if [[ $entries != $'Applications\nCozy SOC.app' ]]; then
  printf '%s\n' "$entries" >&2
  fail "the disk image must hold only Cozy SOC.app and the Applications link"
fi
if [[ ! -L $mount_point/Applications || $(readlink -- "$mount_point/Applications") != /Applications ]]; then
  fail "the disk image's Applications entry is not a link to /Applications"
fi
verify_app "$mount_point/Cozy SOC.app"
if [[ $app_team != "$team" ]]; then
  fail "the app in the disk image has Team ID $app_team, not $team"
fi
apple xcrun stapler validate "$mount_point/Cozy SOC.app" || fail "the app in the disk image has no valid ticket"
gatekeeper exec "$mount_point/Cozy SOC.app"
/usr/bin/hdiutil detach -quiet "$mount_point" || fail "cannot detach the disk image"
mount_point=""
gatekeeper open "$dmg" --context context:primary-signature

step "6. Generating the signed appcast"
for tool in generate_appcast sign_update generate_keys; do
  if [[ ! -x $sparkle_bin/$tool || -L $sparkle_bin/$tool ]]; then
    fail "Sparkle's $tool is not in $sparkle_bin; the Swift build should have fetched Sparkle $sparkle_version"
  fi
done
# generate_appcast reads every archive in its directory, so it gets one holding
# only this release's .dmg.
appcast_dir="$work/appcast"
mkdir -p -- "$appcast_dir"
cp -- "$dmg" "$appcast_dir/$dmg_name"
# Release notes: the annotated tag's message, embedded in the signed feed as
# plain text. A lightweight tag, or none in a dry run, gives no notes.
notes_args=()
if [[ $(git cat-file -t "refs/tags/$tag" 2>/dev/null || true) == tag ]]; then
  git tag -l --format='%(contents:subject)%0a%0a%(contents:body)' -- "$tag" >"$appcast_dir/${dmg_name%.dmg}.txt" ||
    fail "cannot read the message of $tag"
  if [[ -n $(tr -d '[:space:]' <"$appcast_dir/${dmg_name%.dmg}.txt") ]]; then
    notes_args=(--embed-release-notes)
  else
    rm -f -- "$appcast_dir/${dmg_name%.dmg}.txt"
  fi
fi
release_url_prefix="https://github.com/fijimunkii/cozysoc/releases/download/$tag/"
appcast_args=(--maximum-deltas 0 ${notes_args[@]+"${notes_args[@]}"})
if [[ $dry_run -eq 1 ]]; then
  printf 'dry run, would run with the keychain key:'
  printf ' %q' "$sparkle_bin/generate_keys" --account "$sparkle_account" -p
  printf '\ndry run, would run with the keychain key:'
  printf ' %q' "$sparkle_bin/generate_appcast" --account "$sparkle_account" --download-url-prefix "$release_url_prefix" \
    ${appcast_args[@]+"${appcast_args[@]}"} -o "$appcast_dir/$appcast_name" "$appcast_dir"
  printf '\n'
  # Instead, a throwaway Ed25519 seed made for this run and deleted with it,
  # never the keychain. generate_appcast signs the feed with it; the app's
  # SUPublicEDKey is not its public key, so the enclosure stays unsigned.
  # CFFIXED_USER_HOME keeps generate_appcast's cache in the temporary
  # directory too.
  appcast_name="appcast-$key_generation-DRY-RUN-THROWAWAY-KEY.xml"
  release_url_prefix="https://github.com/fijimunkii/cozysoc/releases/download/DRY-RUN-NOT-A-RELEASE/"
  throwaway_key="$work/dry-run-throwaway-ed25519.key"
  (umask 077 && /usr/bin/head -c 32 /dev/urandom | /usr/bin/base64 >"$throwaway_key") || fail "cannot make the throwaway key"
  key_args=(--ed-key-file "$throwaway_key")
  mkdir -p -- "$work/home"
  tool_env=(env "CFFIXED_USER_HOME=$work/home")
  signed_enclosure=0
else
  # The keychain's key must be the one the app trusts, or the enclosure would
  # be left unsigned and no installed app could verify the update.
  keychain_public_key=$("$sparkle_bin/generate_keys" --account "$sparkle_account" -p) ||
    fail "generate_keys found no EdDSA key for the account $sparkle_account in the login keychain"
  if [[ $keychain_public_key != "$public_key" ]]; then
    fail "the keychain's EdDSA key for $sparkle_account is not SUPublicEDKey in $app_template"
  fi
  key_args=(--account "$sparkle_account")
  tool_env=(env)
  signed_enclosure=1
fi
appcast="$appcast_dir/$appcast_name"
"${tool_env[@]}" "$sparkle_bin/generate_appcast" "${key_args[@]}" --download-url-prefix "$release_url_prefix" \
  ${appcast_args[@]+"${appcast_args[@]}"} -o "$appcast" "$appcast_dir" || fail "generate_appcast failed"
if [[ ! -f $appcast || -L $appcast ]]; then
  fail "generate_appcast did not write $appcast"
fi
enclosure_signature=$(python3 -I "$helpers/appcast-check.py" "$appcast" "$dmg" "$version" "$build_number" \
  "$release_url_prefix$dmg_name" "$signed_enclosure") || fail "the appcast is not what this release needs"
# Sparkle's own verifier, with the same key: the feed's embedded signature and,
# in a release, the enclosure's.
"${tool_env[@]}" "$sparkle_bin/sign_update" --verify "${key_args[@]}" "$appcast" >/dev/null ||
  fail "the appcast's EdDSA signature does not verify"
if [[ $signed_enclosure -eq 1 ]]; then
  "${tool_env[@]}" "$sparkle_bin/sign_update" --verify "${key_args[@]}" "$dmg" "$enclosure_signature" >/dev/null ||
    fail "the disk image's EdDSA signature in the appcast does not verify"
fi
echo "appcast: $appcast_name, feed signed$([[ $signed_enclosure -eq 1 ]] && echo ", enclosure signed" || echo " with a throwaway key, enclosure unsigned (dry run)")"

step "7. Writing $output"
mkdir -p -- "$dist"
output_stage=$(mktemp -d "$dist/.cozysoc-release.XXXXXX")
mv -- "$dmg" "$output_stage/$dmg_name"
cp -- "$appcast" "$output_stage/$appcast_name"
cp -- "$bundle/SBOM.json" "$output_stage/SBOM.json"
cp -- "$bundle/THIRD-PARTY-NOTICES.txt" "$output_stage/THIRD-PARTY-NOTICES.txt"
cp -- "$bundle/LICENSE.txt" "$output_stage/LICENSE.txt"
# The notarization logs, which a dry run does not have.
logs=""
for log in notarization-log-app.json notarization-log-dmg.json; do
  if [[ -f $work/logs/$log ]]; then
    cp -- "$work/logs/$log" "$output_stage/$log"
    logs="${logs:+$logs, }$log"
  fi
done
logs=${logs:-none (dry run, not submitted)}
if [[ $dry_run -eq 1 ]]; then
  title="Cozy SOC $version: DRY RUN, NOT NOTARIZED. Do not publish or distribute."
  feed_line="$appcast_name: DRY RUN, signed with a throwaway key that no app trusts, enclosure unsigned, download URL names no release. Never publish it."
  if [[ $adhoc -eq 1 ]]; then
    signed_by="ad hoc (dry run)"
    team_line="none (ad-hoc signature)"
  else
    signed_by="$identity (dry run)"
    team_line=$team
  fi
else
  title="Cozy SOC $version release"
  signed_by=$identity
  team_line=$team
  feed_line="$appcast_name: feed and enclosure EdDSA-signed with key generation $key_generation (keychain account $sparkle_account)"
fi
cat >"$output_stage/RELEASE-INFO.txt" <<EOF
$title
Version: $version
Build number: $build_number
Source commit: $commit
Tag: $tag_line
Signed by: $signed_by
Team ID: $team_line
App notarization submission: $app_submission
Disk image notarization submission: $dmg_submission
Notarization logs: $logs
Disk image: $dmg_name
Disk image volume: $volume_name
Sparkle: $sparkle_version
Update feed: $feed_line
Feed URL in the app: $feed_url
Built with the maintainer's toolchains:
  macOS: $toolchain_macos
  Xcode: $toolchain_xcode
  macOS SDK: $toolchain_sdk
  Swift: $toolchain_swift
  Go: $toolchain_go (GOWORK=off GOTOOLCHAIN=local GOFLAGS empty)
  Node: $toolchain_node
  npm: $toolchain_npm
SBOM: SBOM.json (CycloneDX)
Third-party notices: THIRD-PARTY-NOTICES.txt
License: LICENSE.txt
Checksums: SHA256SUMS. A checksum is not a signature: it shows that a download
is complete, not who made it. Authenticity comes from the Developer ID
signature and the notarization ticket, which
spctl -a -vvv -t open --context context:primary-signature checks.
Published: no. This script uploads nothing. Publishing attaches the disk image
and $appcast_name to the GitHub Release $tag (docs/development/release.md).
EOF
(
  cd -- "$output_stage"
  # Every file written so far; names have no spaces.
  # shellcheck disable=SC2035
  /usr/bin/shasum -a 256 -- * >"$work/SHA256SUMS"
  mv -- "$work/SHA256SUMS" SHA256SUMS
  /usr/bin/shasum -a 256 -c --quiet SHA256SUMS
) || fail "cannot write or verify SHA256SUMS"
chmod 0644 "$output_stage"/*
# mkdir without -p fails if the target exists, so a directory that appeared
# since the check above is never written into or replaced. The files are then
# moved in; a failure removes the partial directory this run created.
mkdir -m 0755 -- "$output" || fail "the output directory appeared during the release: $output"
output_created=$output
for file in "$output_stage"/*; do
  mv -- "$file" "$output/" || fail "cannot move $(basename -- "$file") into $output"
done
rmdir -- "$output_stage"
output_stage=""
output_created=""

if [[ $dry_run -eq 1 ]]; then
  printf '\nDRY RUN, NOT NOTARIZED: %s\n' "$output"
  echo "Nothing was submitted to Apple: the notarytool, stapler and spctl commands above were printed, not run."
else
  printf '\nRelease %s (%s) written to %s\n' "$version" "$build_number" "$output"
fi
echo "Nothing was uploaded. Publishing the disk image and $appcast_name to GitHub Releases is a later step."
