#!/usr/bin/env bash
# Build, sign, notarize and check a Cozy SOC macOS release (ADR 0012 §3) on
# the maintainer's Mac. It never runs in CI and uploads nothing: publishing to
# GitHub Releases and the Sparkle appcast are a later step. See
# docs/development/release.md.
#
#   COZYSOC_VERSION=0.1.0 COZYSOC_BUILD_NUMBER=1 \
#   COZYSOC_CODESIGN_IDENTITY='Developer ID Application: NAME (TEAMID)' \
#     scripts/release-macos.sh [--dry-run]
#
# COZYSOC_NOTARY_PROFILE names the notarytool keychain profile and defaults to
# cozysoc-notary. The working tree must be clean, and HEAD must carry the tag
# vCOZYSOC_VERSION. Each step stops the release on failure:
#
#   1. build the stamped developer bundle with the identity (hardened runtime,
#      secure timestamp) through scripts/build-dev-bundle.sh;
#   2. check the app's layout: Cozy SOC.app (com.cozysoc.app, main executable
#      the menu-bar app) nesting Contents/Helpers/Cozy SOC Controller.app
#      (com.cozysoc.controller, main executable cozysoc). Both apps must verify
#      with codesign --strict, the outer one --deep; their Info.plists must be
#      App-Info.plist.template and Controller-Info.plist.template rendered with
#      the version; there must be no other bundle and no other Mach-O; each
#      Mach-O and each app must be arm64 only where it applies and carry its
#      app's identifier, the hardened runtime, a secure timestamp, no
#      entitlements and the identity's Team ID; and the nested cozysoc must
#      report the version;
#   3. notarize the app, staple it and validate the ticket;
#   4. build the .dmg (the app and an /Applications link), sign it, notarize
#      it, staple it and validate the ticket;
#   5. mount the .dmg read-only, check the app inside it again and run
#      Gatekeeper (spctl) on that app and on the .dmg;
#   6. write the .dmg, SHA256SUMS, RELEASE-INFO.txt, both notarization logs,
#      the SBOM, the third-party notices and the license to dist/VERSION.
#
# --dry-run signs ad hoc unless COZYSOC_CODESIGN_IDENTITY names an identity,
# prints every notarytool, stapler and spctl command instead of running it,
# only warns about a missing tag, and writes to dist/VERSION-dry-run with
# "DRY RUN, NOT NOTARIZED" in the .dmg name and in RELEASE-INFO.txt and the
# volume name "Cozy SOC DRY RUN". It still
# builds the .dmg and runs the lipo and codesign checks that apply to its
# signature. A dirty tree is refused either way.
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
for directory, _, names in os.walk(root):
    for name in names:
        path = os.path.join(directory, name)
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
# and Keychain access are tied to. Nothing else in the app is a bundle or a
# Mach-O.
app_identifier=com.cozysoc.app
controller_identifier=com.cozysoc.controller
controller_app_path="Contents/Helpers/Cozy SOC Controller.app"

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

# verify_app APP checks the app's layout, Mach-O files, versions and signatures
# and sets app_team to its Team ID. It finds every bundle Info.plist and every
# Mach-O wherever it sits, and refuses any that the layout does not name.
app_team=""
verify_app() {
  local app=$1 controller_app macho binary archs plist expected found_plists=0 identifier
  local controller controller_version first_line
  controller_app="$app/$controller_app_path"
  controller="$controller_app/Contents/MacOS/cozysoc"
  if [[ -n $(find "$app" -type l -print -quit) ]]; then
    fail "$app contains a symlink"
  fi
  /usr/bin/codesign --verify --strict --deep --verbose=2 -- "$app" || fail "codesign --verify --strict --deep: $app"
  /usr/bin/codesign --verify --strict --verbose=2 -- "$controller_app" ||
    fail "codesign --verify --strict: $controller_app"
  # Each app's Info.plist is exactly its template with the release version, as
  # scripts/make-macos-app.sh renders it and `cozysoc service install` checks
  # it, and there are no other bundles.
  while IFS= read -r plist; do
    case $plist in
      "$app/Contents/Info.plist") expected="$helpers/App-Info.plist" ;;
      "$controller_app/Contents/Info.plist") expected="$helpers/Controller-Info.plist" ;;
      *) fail "$app holds a bundle the release layout does not name: $plist" ;;
    esac
    if ! cmp -s -- "$expected" "$plist"; then
      fail "$plist is not $(basename -- "$expected").template rendered for $version ($build_number)"
    fi
    found_plists=$((found_plists + 1))
  done < <(find "$app" -type f -path '*/Contents/Info.plist')
  if [[ $found_plists -ne 2 ]]; then
    fail "$app must hold exactly the app's and the controller app's Info.plist, found $found_plists"
  fi
  # Every Mach-O, found by its magic number rather than its name or place:
  # it must be one of the two main executables, arm64 only, and signed by the
  # same team with the release options and its app's identifier.
  macho=$(python3 -I "$helpers/macho-files.py" "$app") || fail "cannot list the Mach-O files in $app"
  # macho-files.py sorts its list, and Contents/Helpers sorts first.
  if [[ $macho != "$controller"$'\n'"$app/Contents/MacOS/Cozy SOC" ]]; then
    printf '%s\n' "$macho" >&2
    fail "$app must hold exactly two Mach-O files, Contents/MacOS/Cozy SOC and $controller_app_path/Contents/MacOS/cozysoc"
  fi
  app_team=""
  while IFS= read -r binary; do
    archs=$(/usr/bin/lipo -archs "$binary") || fail "lipo cannot read $binary"
    if [[ $archs != arm64 ]]; then
      fail "expected arm64 only, got '$archs': $binary"
    fi
    identifier=$app_identifier
    if [[ $binary == "$controller" ]]; then
      identifier=$controller_identifier
    fi
    check_signature "$binary" "$identifier"
    check_team "$binary"
    echo "  arm64, signed $identifier, Team ID $signature_team: ${binary#"$app/"}"
  done <<<"$macho"
  # Inside-out: the controller app is signed and sealed on its own, then the
  # outer app around it.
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
COZYSOC_VERSION=$version COZYSOC_BUILD_NUMBER=$build_number COZYSOC_CODESIGN_IDENTITY=$signing_identity \
  bash "$repo_root/scripts/build-dev-bundle.sh" "$bundle" || fail "the bundle build failed"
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

step "6. Writing $output"
mkdir -p -- "$dist"
output_stage=$(mktemp -d "$dist/.cozysoc-release.XXXXXX")
mv -- "$dmg" "$output_stage/$dmg_name"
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
Published: no. This script uploads nothing; publishing to GitHub Releases and
the Sparkle appcast are a later step.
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
echo "Nothing was uploaded. Publishing to GitHub Releases and the Sparkle appcast are a later step."
