# macOS release

`scripts/release-macos.sh` builds, signs, notarizes and checks a macOS release
as [ADR 0012 §3](../adr/0012-macos-installer-and-updates.md#3-build-signing-and-notarization)
describes. Its output is a notarized, stapled `.dmg` holding `Cozy SOC.app`,
with checksums, an SBOM and notices beside it.

- **Where it runs.** The script runs only on the maintainer's Mac, with the
  maintainer's Developer ID and notarization credentials. It never runs in CI,
  and no workflow holds signing material. CI runs only its `--dry-run`, signed
  ad hoc (see [Tests](#tests)).
- **What it does not do.** It uploads nothing. Publishing to GitHub Releases
  and the Sparkle appcast are a later step (see [Not built yet](#not-built-yet)).
- **Status.** The Apple-side steps (Developer ID signing, `notarytool`,
  `stapler` and `spctl`) have not yet been run against Apple. No release
  exists, and no [gate status](../architecture/v0.1-gate-status.md) changes.

## Prerequisites

On an Apple Silicon Mac, not under Rosetta, as the maintainer and not as root:

- **Build tools.** Xcode, which provides `xcrun swift`, `notarytool` and
  `stapler`, plus Go, Node with npm and Python 3, as for
  `scripts/build-dev-bundle.sh`.
- **Developer ID.** The *Developer ID Application* certificate and its private
  key in the login keychain. `security find-identity -v -p codesigning` must
  list exactly one valid identity with its full name,
  `Developer ID Application: NAME (TEAMID)`. The script resolves that name to
  the certificate's SHA-1 hash and signs with the hash. An expired or revoked
  certificate with the same name therefore cannot make codesign fail as
  ambiguous.
- **Notarization credentials.** A `notarytool` keychain profile, which the
  maintainer creates once:

  ```bash
  xcrun notarytool store-credentials cozysoc-notary
  ```

  It asks for an Apple ID with an app-specific password and the Team ID, or an
  App Store Connect API key, and keeps them in the keychain. The script uses
  only the profile name and never sees the credentials.
- **Source.** A clean, committed tree whose `HEAD` carries the tag
  `vMAJOR.MINOR.PATCH`, and a build number higher than that of every earlier
  release. Sparkle never installs a lower `CFBundleVersion`.

## Running it

```bash
git switch --detach v0.1.0
COZYSOC_VERSION=0.1.0 \
COZYSOC_BUILD_NUMBER=1 \
COZYSOC_CODESIGN_IDENTITY='Developer ID Application: NAME (TEAMID)' \
  scripts/release-macos.sh
```

| Variable | Meaning |
| --- | --- |
| `COZYSOC_VERSION` | Required. `MAJOR.MINOR.PATCH` without leading zeros, a `v` or a suffix. |
| `COZYSOC_BUILD_NUMBER` | Required. A positive integer of up to nine digits. |
| `COZYSOC_CODESIGN_IDENTITY` | Required. The full `Developer ID Application: NAME (TEAMID)` name. `-` (ad hoc) is refused outside `--dry-run`. |
| `COZYSOC_NOTARY_PROFILE` | The `notarytool` keychain profile. Defaults to `cozysoc-notary`. |

The script refuses with exit status 2, before building anything, when:

- a variable is missing or malformed, or the identity is not a Developer ID
  Application identity;
- the tree has modified, staged or untracked files (ignored files do not
  count);
- the installed Go is older than `go.mod` requires (with `GOTOOLCHAIN=local`
  Go does not download a newer one);
- `HEAD` is not the commit tagged `vVERSION`;
- the output directory already exists; or
- the keychain does not hold exactly one valid identity with that name.

Each step then stops the release with exit status 1 if it fails:

1. **Build.** It runs `scripts/build-dev-bundle.sh` with the version, build
   number and identity hash, so `scripts/make-macos-app.sh` signs inside-out
   across both bundles, first the nested controller app as
   `com.cozysoc.controller` and then the outer app as `com.cozysoc.app`, with
   the hardened runtime and a secure timestamp. It then checks that the
   build left the tree clean and that `BUILD-INFO.txt` names the clean commit.
   See [Build environment](#build-environment).
2. **Checks.** They require the [bundle layout](macos-app.md#bundle-layout):
   `Cozy SOC.app` (`com.cozysoc.app`), whose main executable is the menu-bar
   app, nesting `Contents/Helpers/Cozy SOC Controller.app`
   (`com.cozysoc.controller`), whose main executable is `cozysoc`. They find
   every bundle and every Mach-O wherever it sits, and refuse any the layout
   does not name.
   - The outer app passes `codesign --verify --strict --deep`, and the
     controller app passes `codesign --verify --strict` on its own.
   - Every `Contents/Info.plist` in the app is one of the two, and each is
     byte for byte its template, `cmd/cozysoc/macos/App-Info.plist.template`
     or `Controller-Info.plist.template`, rendered with the version and build
     number as the bundle build renders it.
   - The Mach-O files, found by their magic number, are exactly
     `Contents/MacOS/Cozy SOC` and the controller app's
     `Contents/MacOS/cozysoc`, each exactly `arm64` according to
     `lipo -archs`.
   - For each Mach-O and each app, `codesign -dv` shows its app's identifier
     (`com.cozysoc.app` for the outer app and the menu-bar app,
     `com.cozysoc.controller` for the controller app and `cozysoc`),
     `flags=0x10000(runtime)`, a `Timestamp=` and the identity as
     `Authority`, with no entitlements.
   - All of them carry the same Team ID, which matches the identity's.
   - The nested `cozysoc` reports the version and build number through
     `cozysoc version`.
3. **App notarization.** The app is zipped with `ditto -c -k --keepParent` and
   submitted with
   `xcrun notarytool submit --keychain-profile PROFILE --wait --output-format json`.
   The JSON result must name a submission ID and the status `Accepted`.
   Either way the script fetches the log with `xcrun notarytool log ID`:
   - on rejection, it prints the log and stops;
   - on acceptance, it keeps the log for the output, checks that the log is
     for that submission and says `Accepted`, and prints each issue it lists
     as a warning.

   It then runs `xcrun stapler staple` and `xcrun stapler validate` on the app.
4. **Disk image.** A staging folder holds the stapled app and an
   `Applications` link to `/Applications`. `hdiutil create -volname "Cozy SOC"
   -srcfolder STAGING -format UDZO` makes the `.dmg`. If the image is busy,
   the script tries again, for three attempts in total. The image is signed
   with the identity and `--timestamp`, notarized the same way as the app, then
   stapled and validated.
5. **Gatekeeper.** The `.dmg` is mounted read-only. It must hold only
   `Cozy SOC.app` and the `Applications` link. The mounted app gets the checks
   of step 2 again, plus `stapler validate`, and then
   `spctl -a -vvv -t exec`. The `.dmg` gets
   `spctl -a -vvv -t open --context context:primary-signature`. Both must
   report `accepted`, `source=Notarized Developer ID` and the identity as
   `origin`.
6. **Output.** It writes the files below into a temporary directory under
   `dist/` and checks `SHA256SUMS`. It then creates `dist/VERSION` with a
   `mkdir` that fails if the directory has appeared in the meantime, and moves
   the files in.

Temporary files, including the zip, the staging folder and the mounted image,
are removed or detached on exit, whether the release succeeds or not. So is an
output directory the run created but did not finish filling.

### Build environment

The release is built with the maintainer's installed toolchains, not pinned
ones. `RELEASE-INFO.txt` records the macOS version, the Xcode version, the
macOS SDK version and the Swift, Go, Node and npm versions used. For the build
the script sets:

- `GOWORK=off`, so no `go.work` file changes the modules;
- `GOTOOLCHAIN=local`, so Go never downloads another toolchain;
- an empty `GOFLAGS`, so no inherited flags change the build.

It also unsets every inherited `npm_config_*` variable. `npm ci` still reads
the maintainer's `~/.npmrc`. That file can change where packages are fetched
from, but not which packages are installed: `npm ci` installs only what
`ui/package-lock.json` lists, checks each package against the lockfile's
integrity hash, and runs with install scripts off.

## Output

`dist/VERSION/`, ignored by Git:

| File | Contents |
| --- | --- |
| `Cozy-SOC-VERSION.dmg` | the signed, notarized and stapled disk image |
| `SHA256SUMS` | SHA-256 of every other file, in `shasum -a 256` format |
| `RELEASE-INFO.txt` | version, build number, source commit, tag, signing identity, Team ID, both notarization submission IDs, the file names, the volume name, the [toolchain versions](#build-environment), and a reminder that the checksums are not a signature |
| `notarization-log-app.json`, `notarization-log-dmg.json` | the `notarytool log` of each accepted submission |
| `SBOM.json` | the bundle's CycloneDX SBOM from `scripts/dev-bundle-metadata.py` |
| `THIRD-PARTY-NOTICES.txt` | the bundle's third-party license notices |
| `LICENSE.txt` | the project license |

The developer bundle's `BUILD-INFO.txt` is not copied, because it describes a
developer signature. `RELEASE-INFO.txt` takes its place. `SHA256SUMS` shows
only that a download is complete. It is not a signature: authenticity comes
from the Developer ID signature and the notarization ticket.

## Verifying a release

Run these from the output directory:

```bash
shasum -a 256 -c SHA256SUMS
spctl -a -vvv -t open --context context:primary-signature Cozy-SOC-VERSION.dmg
xcrun stapler validate Cozy-SOC-VERSION.dmg
hdiutil attach -nobrowse -readonly -mountpoint /tmp/cozysoc-check Cozy-SOC-VERSION.dmg
spctl -a -vvv -t exec '/tmp/cozysoc-check/Cozy SOC.app'
codesign -dv --verbose=4 '/tmp/cozysoc-check/Cozy SOC.app'
codesign -dv --verbose=4 '/tmp/cozysoc-check/Cozy SOC.app/Contents/Helpers/Cozy SOC Controller.app'
hdiutil detach /tmp/cozysoc-check
```

Both `spctl` calls must print `accepted`, `source=Notarized Developer ID` and
`origin=Developer ID Application: NAME (TEAMID)`. Checking does not open the
app or register anything.

## Dry run

`scripts/release-macos.sh --dry-run` exercises everything that does not need
Apple:

- It signs ad hoc, unless `COZYSOC_CODESIGN_IDENTITY` names an identity. Then
  it uses that identity, which need not be a Developer ID, and checks it as a
  release would.
- It prints each `notarytool`, `stapler` and `spctl` command as
  `dry run, skipped: ...` instead of running it.
- It only warns when `HEAD` lacks the tag, but still refuses a dirty tree.
- It still builds, signs and mounts the `.dmg`, and runs the `lipo` and
  `codesign` checks. With an ad-hoc signature it requires `flags=0x2(adhoc)`
  and no entitlements instead of the runtime flag, timestamp and Team ID.
- It writes to `dist/VERSION-dry-run/`, names the image
  `Cozy-SOC-VERSION-DRY-RUN-NOT-NOTARIZED.dmg` and its volume
  `Cozy SOC DRY RUN`, and starts `RELEASE-INFO.txt` with
  `DRY RUN, NOT NOTARIZED`. It has no notarization logs. A dry run's output
  must never be published.

## Tests

`scripts/test-release-macos.sh` needs no credentials and contacts no Apple
service. It runs in both native macOS CI jobs, with `contents: read` and no
secrets. Every part runs under the `bash` on `PATH` and again under macOS's
`/bin/bash` 3.2. Each dry run took 15 to 20 seconds on an Apple Silicon Mac
with warm caches. It tests:

- **Refusals.** Unknown options; a missing version, build number or identity; a
  malformed version or build number; an ad-hoc, non-Developer ID or malformed
  identity outside a dry run; a control character in the identity; and a bad
  profile name; and the verify test hook outside an ad-hoc dry run or with a
  relative path.
- **Tree and tag refusals**, in a temporary clone. These cover untracked,
  modified and staged changes (also in a dry run), an untagged commit, a tag on
  another commit, and an existing output directory. A dry run in that clone
  must warn about the missing tag.
- **An end-to-end `--dry-run`**, from the repository's clean, committed tree.
  - It requires each skipped Apple command to be printed, the expected output
    files, a `SHA256SUMS` that verifies and lists every other file, and each
    `RELEASE-INFO.txt` line, including the dry-run marking.
  - It requires a valid SBOM and an ad-hoc `.dmg` signature that verifies.
  - The `.dmg` must mount read-only with `hdiutil attach -nobrowse -readonly`
    and hold only `Cozy SOC.app` and the `Applications` link. The app and the
    nested controller app must verify; each must carry its bundle identifier,
    main executable and the version, and be signed, with its main executable,
    under its identifier; the outer app's `Contents/MacOS` must hold no
    `cozysoc`; and the Mach-O files in it, found with `find` and `file`, must
    be exactly the two main executables, arm64 only.
  - Afterwards the image is detached, `dist/0.0.1-dry-run` is removed, and the
    tree must still be clean.

- **Tampered apps.** Copies of the dry run's app are changed and re-signed
  ad hoc: an extra bundle, an extra Mach-O in `Contents/Resources`, a
  `cozysoc` beside the menu-bar app as in an earlier layout, the controller
  app signed as `com.cozysoc.controller.cozysoc`, an edited controller
  `Info.plist` and the outer app at another build number. Step 2's checks run
  on each through the test hook `COZYSOC_RELEASE_TEST_VERIFY_APP`, which the
  script accepts only in an ad-hoc `--dry-run` and which builds nothing; each
  must fail with its own message, and the untampered copy must pass. The hook
  also refuses outside an ad-hoc dry run and refuses a relative path.

Nothing in CI or the tests signs with a Developer ID or calls `notarytool`,
`stapler` or `spctl`. So the runtime, timestamp, Team ID and Gatekeeper checks
are not tested.

## Not built yet

- **Sparkle** ([ADR 0012 §4](../adr/0012-macos-installer-and-updates.md#4-updates)).
  The app does not embed Sparkle yet, so the signing order has no Sparkle
  items. There is no EdDSA signature, no appcast and no `generate_appcast` or
  `sign_update` step. Embedding `Sparkle.framework` will need the verifier
  extended for:
  - the framework's internal symlinks (`Versions/Current` and the top-level
    links), which the script now refuses anywhere in the app;
  - `org.sparkle-project.*` signing and bundle identifiers, Sparkle's own
    versions and its extra Mach-O files and bundles, where the script now
    allows only the two apps and their main executables;
  - framework `Info.plist` files, which live at `Resources/Info.plist`, not
    `Contents/Info.plist`.
- **Publishing.** Nothing creates a GitHub Release, uploads the `.dmg` or its
  files, or writes release notes.
- **Build-number history.** The script cannot check that the build number is
  higher than every published release; the maintainer must.
- **Evidence.** No release has been notarized, and none of the reference-Mac
  evidence ADR 0012 requires exists.
