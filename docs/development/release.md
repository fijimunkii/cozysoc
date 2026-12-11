# macOS release

`scripts/release-macos.sh` builds, signs, notarizes and checks a macOS release
as [ADR 0012 §3](../adr/0012-macos-installer-and-updates.md#3-build-signing-and-notarization)
describes. Its output is a notarized, stapled `.dmg` holding `Cozy SOC.app`,
the EdDSA-signed Sparkle [appcast](#appcast) for it
([§4](../adr/0012-macos-installer-and-updates.md#4-updates)), and checksums, an
SBOM and notices beside them.

- **Where it runs.** The script runs only on the maintainer's Mac, with the
  maintainer's Developer ID, notarization credentials and update key. It never
  runs in CI, and no workflow holds signing material. CI runs only its
  `--dry-run`, signed ad hoc, which never reads the keychain for the update key
  (see [Tests](#tests)).
- **What it does not do.** It uploads nothing. Publishing to GitHub Releases is
  a later step (see [Publishing](#publishing)).
- **Status.** The script has run end to end against Apple on the reference
  Mac: Developer ID signing, `notarytool`, `stapler` and `spctl` all passed for
  0.1.0 build 1, which was not published, 0.1.1 build 2, the first
  published release, 0.1.2 build 3, 0.1.3 build 4, 0.1.4 build 5 and 0.1.5
  build 6 (see
  [gate status](../architecture/v0.1-gate-status.md)). The k1 update key's
  public key is in `App-Info.plist.template`.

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

  The profile is in the data protection keychain, so
  `security find-generic-password` does not list it, and nothing can read it
  while the Mac is locked. To check it, run
  `xcrun notarytool history --keychain-profile cozysoc-notary`. A
  `No Keychain password item found` error for a profile that was stored usually
  means the Mac was locked, or that the command ran outside the maintainer's
  login session (over SSH, for example). Store the profile again only if the
  error persists in a Terminal window of an unlocked login session. Before building, the script
  checks the profile the same way, and it keeps the display awake with
  `caffeinate -d -i` until it exits, because display sleep locks the Mac. It
  refuses to build unless, after the profile check, `pmset -g assertions`
  lists the `caffeinate` display assertion within ten checks half a second
  apart.
- **Update key.** The EdDSA key of the current generation, `k1`, in the login
  keychain under the account `cozysoc-sparkle-k1`, with its public key in
  `SUPublicEDKey` (see [Update keys](#update-keys)).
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
- in `App-Info.plist.template`, `SUPublicEDKey` is still the placeholder or is
  not a base64 Ed25519 public key, `SUFeedURL` is not
  `…/releases/latest/download/appcast-kN.xml`, or an
  [update setting](macos-app.md#update-settings) is weakened
  (`SURequireSignedFeed`, `SUVerifyUpdateBeforeExtraction`,
  `SUEnableSystemProfiling`, `SUPromptUserOnFirstLaunch`, or
  `SUEnableAutomaticChecks` set at all);
- the output directory already exists; or
- the keychain does not hold exactly one valid identity with that name.

Each step then stops the release with exit status 1 if it fails:

1. **Build.** It runs `scripts/build-dev-bundle.sh` with the version, build
   number and identity hash, so `scripts/make-macos-app.sh` signs inside-out,
   with the hardened runtime and a secure timestamp: Sparkle's `Autoupdate`,
   `Updater.app` and framework under Sparkle's own identifiers, then the
   nested controller app as `com.cozysoc.controller`, the menu executable and
   the outer app as `com.cozysoc.app` (see [Signing](macos-app.md#signing)).
   The build sets `COZYSOC_BUILD_CHANNEL=release` (a dry run keeps
   `developer`), which labels the controller, the UI, the SBOM and the
   third-party notices as a release. It then checks that the build left the
   tree clean, that `BUILD-INFO.txt` names the clean commit and the channel,
   that the app's nested `cozysoc version` reports the same channel, and that
   the UI's `build-channel.txt`, in the bundle and in the app, names it too.
   A release-channel build refuses an ad-hoc signature. See
   [Build environment](#build-environment).
2. **Checks.** They require the [bundle layout](macos-app.md#bundle-layout):
   `Cozy SOC.app` (`com.cozysoc.app`), whose main executable is the menu-bar
   app, nesting `Contents/Helpers/Cozy SOC Controller.app`
   (`com.cozysoc.controller`), whose main executable is `cozysoc`, and
   `Contents/Frameworks/Sparkle.framework`. They find every symlink, bundle,
   `Info.plist` and Mach-O wherever it sits, and refuse any the layout does not
   name.
   - The only symlinks are Sparkle's standard framework layout, each with its
     own target: `Versions/Current -> B`, and `Sparkle`, `Resources`,
     `Autoupdate` and `Updater.app` pointing into `Versions/Current`.
   - The only bundles are the two apps, `Sparkle.framework` and its
     `Versions/B/Updater.app`. Sparkle's XPC services are therefore refused.
   - The outer app passes `codesign --verify --strict --deep`, and the
     controller app, the framework and `Updater.app` pass
     `codesign --verify --strict` on their own.
   - There are exactly four `Info.plist` files. The two apps' are byte for
     byte their templates, `cmd/cozysoc/macos/App-Info.plist.template` and
     `Controller-Info.plist.template`, rendered with the version and build
     number as the bundle build renders them. The framework's
     `Versions/B/Resources/Info.plist` and `Updater.app`'s name Sparkle's
     identifiers and executables (`org.sparkle-project.Sparkle`, `Sparkle`;
     `org.sparkle-project.Sparkle.Updater`, `Updater`), the version
     `macos/CozySOCApp/Package.resolved` pins, and the same build number.
   - The Mach-O files, found by their magic number, are exactly
     `Contents/MacOS/Cozy SOC`, the controller app's `Contents/MacOS/cozysoc`,
     and Sparkle's `Versions/B/Sparkle`, `Versions/B/Autoupdate` and
     `Versions/B/Updater.app/Contents/MacOS/Updater`, each exactly `arm64`
     according to `lipo -archs`.
   - For each Mach-O and bundle, `codesign -dv` shows its identifier
     (`com.cozysoc.app` for the outer app and the menu-bar app,
     `com.cozysoc.controller` for the controller app and `cozysoc`, and
     `org.sparkle-project.Sparkle`, `org.sparkle-project.Sparkle.Autoupdate`
     and `org.sparkle-project.Sparkle.Updater` for Sparkle's),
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
6. **Appcast.** See [Appcast](#appcast). It checks that `generate_keys
   --account cozysoc-sparkle-k1 -p` prints exactly `SUPublicEDKey`, then runs
   Sparkle's `generate_appcast` from
   `macos/CozySOCApp/.build/artifacts/sparkle/Sparkle/bin` on a directory
   holding only the stapled `.dmg`, signing with that keychain account. It
   then checks the feed and both signatures.
7. **Output.** It writes the files below into a temporary directory under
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
| `appcast-k1.xml` | the EdDSA-signed Sparkle appcast with this release as its one item; see [Appcast](#appcast) |
| `SHA256SUMS` | SHA-256 of every other file, in `shasum -a 256` format |
| `RELEASE-INFO.txt` | version, build number, source commit, tag, signing identity, Team ID, both notarization submission IDs, the file names, the volume name, the Sparkle version, the appcast and its key generation and keychain account, the feed URL the app carries, the [toolchain versions](#build-environment), and a reminder that the checksums are not a signature |
| `notarization-log-app.json`, `notarization-log-dmg.json` | the `notarytool log` of each accepted submission |
| `SBOM.json` | the bundle's CycloneDX SBOM from `scripts/dev-bundle-metadata.py` |
| `THIRD-PARTY-NOTICES.txt` | the bundle's third-party license notices |
| `LICENSE.txt` | the project license |

The bundle's `BUILD-INFO.txt` is not copied, because it describes the app
before notarization. `RELEASE-INFO.txt` takes its place. `SHA256SUMS` shows
only that a download is complete. It is not a signature: authenticity comes
from the Developer ID signature and the notarization ticket.

## Update keys

[ADR 0012 §5](../adr/0012-macos-installer-and-updates.md#5-keys) has two release
keys, and either one can authorize an update: the Developer ID certificate and
an EdDSA key for Sparkle. Each EdDSA key has a generation, `kN`, which names its
keychain account, `cozysoc-sparkle-kN`, and its feed, `appcast-kN.xml`. The
current generation is `k1`. `cmd/cozysoc/macos/App-Info.plist.template` is the
one place that names it: `SUFeedURL` ends in `appcast-k1.xml` and
`SUPublicEDKey` holds the key's public half. The release script derives the
account and the appcast's file name from `SUFeedURL`.

Sparkle's tools come with the pinned release. Fetch them once with
`xcrun swift package resolve --package-path macos/CozySOCApp`; they are then in
`macos/CozySOCApp/.build/artifacts/sparkle/Sparkle/bin`.

### Generating the key

Once, on the maintainer's Mac, as the maintainer:

```bash
xcrun swift package resolve --package-path macos/CozySOCApp
macos/CozySOCApp/.build/artifacts/sparkle/Sparkle/bin/generate_keys --account cozysoc-sparkle-k1
```

`generate_keys` creates the private key in the login keychain, as the item
"Private key for signing Sparkle updates" with the account
`cozysoc-sparkle-k1`, and prints the public key. Replace
`COZYSOC_SPARKLE_PUBLIC_ED_KEY_PLACEHOLDER` in `App-Info.plist.template` with
that public key and commit the change. To print the public key again:

```bash
macos/CozySOCApp/.build/artifacts/sparkle/Sparkle/bin/generate_keys --account cozysoc-sparkle-k1 -p
```

Until the placeholder is replaced, the app does not start its updater and the
release script refuses to build a release. Generation k1 was created on
2026-12-05; its public key is `k/vx5M941upgeiPOtOOzlmC9d9Ek54gfDnoGL2J94Zc=`.

### Backing it up

Export the private key once to offline storage, such as an encrypted external
disk kept apart from the Mac, never to the repository, a synced folder or
the network:

```bash
macos/CozySOCApp/.build/artifacts/sparkle/Sparkle/bin/generate_keys --account cozysoc-sparkle-k1 -x /Volumes/OFFLINE/cozysoc-sparkle-k1.key
```

The file holds the private key in plain text. To restore it into a keychain:

```bash
macos/CozySOCApp/.build/artifacts/sparkle/Sparkle/bin/generate_keys --account cozysoc-sparkle-k1 -f /Volumes/OFFLINE/cozysoc-sparkle-k1.key
```

Then check that `-p` prints the `SUPublicEDKey` the template holds. Without the
backup, a lost key means every installed app must be reinstalled by hand (ADR
0012 §5, *Losing the EdDSA key*).

### Rotating the EdDSA key

Sparkle lets a release change only one of the two keys. The signed feed is
checked against the installed app's EdDSA key alone, so each key has its own
feed. To move from `k1` to `k2`:

1. Generate and back up `k2` as above, with `--account cozysoc-sparkle-k2`.
2. **The rotation release.** In `App-Info.plist.template`, set
   `SUPublicEDKey` to the `k2` public key and `SUFeedURL` to
   `…/releases/latest/download/appcast-k2.xml`. Commit, tag and run the
   release script as usual. It signs with `cozysoc-sparkle-k2` and writes
   `appcast-k2.xml`, the first entry of the new feed.
3. Write the old feed's last entry, signed with the old key, for the same
   `.dmg`. The release script cannot: `generate_appcast` signs an enclosure only
   with the key the app inside it carries, which is now `k2`. With `TOOLS` for
   the `bin` directory above and `DMG` for the release's `.dmg`:

   ```bash
   mkdir rotation && cp "$DMG" rotation/
   "$TOOLS/generate_appcast" --account cozysoc-sparkle-k1 --maximum-deltas 0 \
     --download-url-prefix https://github.com/fijimunkii/cozysoc/releases/download/vVERSION/ \
     -o rotation/appcast-k1.xml rotation
   "$TOOLS/sign_update" --account cozysoc-sparkle-k1 "rotation/$(basename "$DMG")"
   ```

   The last command prints `sparkle:edSignature="…" length="…"`. Add that
   `sparkle:edSignature` attribute to the `<enclosure>` in
   `rotation/appcast-k1.xml`, then sign the feed again and check both
   signatures:

   ```bash
   "$TOOLS/sign_update" --account cozysoc-sparkle-k1 rotation/appcast-k1.xml
   "$TOOLS/sign_update" --verify --account cozysoc-sparkle-k1 rotation/appcast-k1.xml
   "$TOOLS/sign_update" --verify --account cozysoc-sparkle-k1 "$DMG" 'SIGNATURE'
   ```

   An enclosure carries one EdDSA signature, so this release's entry in each
   feed is signed with that feed's key, never both in one entry.
4. Publish the release with both `appcast-k1.xml` and `appcast-k2.xml`.
   Installed `k1` apps read `appcast-k1.xml`, verify it and the enclosure with
   `k1`, and install an app that carries `k2` and the `k2` feed.
5. Every later release is signed with `k2` only. `appcast-k1.xml` is frozen
   with the rotation release as its last entry, and every later release
   attaches it again, unchanged: `releases/latest/download/appcast-k1.xml`
   must keep answering for installs that have not updated yet.

Changing the Developer ID instead keeps the EdDSA key and the feed the same for
that release, and its release notes say that integration credentials must be
entered again. If either key is lost or stolen, follow ADR 0012 §5: stop
publishing, revoke or rotate away, and announce what installed versions must
do.

## Appcast

Step 6 writes `appcast-kN.xml`, the Sparkle feed for the
[`SUFeedURL`](macos-app.md#update-settings) the app carries:

- **URL scheme.** The app reads
  `https://github.com/fijimunkii/cozysoc/releases/latest/download/appcast-kN.xml`,
  which GitHub answers with the asset of that name from the latest release.
  Each feed entry's enclosure is the release's own `.dmg` at
  `https://github.com/fijimunkii/cozysoc/releases/download/vVERSION/Cozy-SOC-VERSION.dmg`.
- **One item.** `generate_appcast` runs on a directory holding only this
  release's `.dmg`, with `--maximum-deltas 0`, so the feed has exactly this
  release and no delta updates.
- **Requirements.** `generate_appcast` infers `sparkle:minimumSystemVersion`
  `13.0` from `LSMinimumSystemVersion` and `sparkle:hardwareRequirements`
  `arm64` from the arm64-only menu executable. The script requires both, with
  `sparkle:version` the build number and `sparkle:shortVersionString` the
  version, and the enclosure's URL and length. These filters look at the Mac,
  not the artifact, so step 2's `lipo` check is what guarantees arm64.
- **Signatures.** The app sets `SURequireSignedFeed`, so `generate_appcast`
  signs the whole feed with the EdDSA key and appends Sparkle's
  `sparkle-signatures` block, and signs the enclosure because the app's
  `SUPublicEDKey` is that key. The script requires the block to cover exactly
  the feed before it and the enclosure to carry `sparkle:edSignature`, and
  checks both with `sign_update --verify`.
- **Release notes.** When the release tag is annotated, its message is
  embedded in the feed as plain text with `--embed-release-notes`, inside the
  signed feed. A lightweight tag gives no notes.
- **Incompatible versions.** A release that older versions must not install
  directly needs `sparkle:minimumUpdateVersion` (ADR 0012 §4). The script does
  not set it; such a release needs `--minimum-update-version` added to the
  `generate_appcast` call.

`generate_appcast` caches what it unpacks in
`~/Library/Caches/Sparkle_generate_appcast`.

## Publishing

Nothing is uploaded by the script. To publish:

1. Create the GitHub Release for the tag as a draft.
2. Attach the `.dmg` and `appcast-kN.xml`, plus every frozen older
   `appcast-kM.xml` after a [rotation](#rotating-the-eddsa-key). A k1 install
   that never received the rotation release is stranded if `appcast-k1.xml`
   is missing from the latest release. `SHA256SUMS`, `RELEASE-INFO.txt`, the
   SBOM, the notices and the license may be attached beside them.
3. Check that every attached appcast downloads, then publish the draft as a
   full release, not a pre-release. GitHub's `latest` skips drafts and
   pre-releases, so the feed URL does not change until this step, and never
   returns 404 in between.

`latest` follows whichever release was published most recently. Publishing
a fix for an older version line would make it the served feed: Sparkle never
installs a lower version, but newer installs would then see no updates. Only
the newest line is published as a full release.

The feed holds one item, the newest release. An install that release's
`sparkle:minimumUpdateVersion` excludes is offered nothing in-app, not an
intermediate release, and needs the manual path in the release notes. Never
attach a dry run's files.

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
- It only warns when `HEAD` lacks the tag or `SUPublicEDKey` is the
  placeholder or malformed, but still refuses a dirty tree and a weakened
  update setting.
- It still builds, signs and mounts the `.dmg`, and runs the `lipo` and
  `codesign` checks. With an ad-hoc signature it requires `flags=0x2(adhoc)`
  and no entitlements instead of the runtime flag, timestamp and Team ID.
- It never reads the keychain for the update key. It prints the
  `generate_keys -p` and `generate_appcast --account cozysoc-sparkle-k1`
  commands a release runs as `dry run, would run with the keychain key: ...`.
  It then makes a throwaway Ed25519 key file in its temporary directory,
  deleted with it, and runs `generate_appcast --ed-key-file` with it, with
  `CFFIXED_USER_HOME` pointing into the temporary directory so that
  `generate_appcast`'s cache stays there too. The feed is signed with the
  throwaway key, which no app trusts; the enclosure stays unsigned, because the
  app's `SUPublicEDKey` is not that key. The script checks the feed as a
  release's, except that it requires the enclosure to be unsigned, and checks
  the feed's signature with `sign_update --verify --ed-key-file`.
- It writes to `dist/VERSION-dry-run/`, names the image
  `Cozy-SOC-VERSION-DRY-RUN-NOT-NOTARIZED.dmg` and its volume
  `Cozy SOC DRY RUN`, names the feed `appcast-k1-DRY-RUN-THROWAWAY-KEY.xml`
  with download URLs under `releases/download/DRY-RUN-NOT-A-RELEASE/`, and
  starts `RELEASE-INFO.txt` with `DRY RUN, NOT NOTARIZED`. It has no
  notarization logs. A dry run's output must never be published.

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
  must warn about the missing tag. On a tagged commit outside a dry run, the
  placeholder `SUPublicEDKey` (while the template holds it), a malformed key, a
  feed URL without a key generation, `SURequireSignedFeed` off, system
  profiling on and `SUEnableAutomaticChecks` set are each refused.
- **An end-to-end `--dry-run`**, from the repository's clean, committed tree.
  - It requires each skipped Apple command and each keychain command a release
    runs to be printed, the placeholder warning while the template holds the
    placeholder, no `generate_appcast` cache in the home directory, the
    expected output files, a `SHA256SUMS` that verifies and lists every other
    file, and each `RELEASE-INFO.txt` line, including the dry-run marking,
    the Sparkle version and the feed.
  - It requires a valid SBOM that lists Sparkle at the pinned version under
    the MIT license with a SHA-256, notices with Sparkle's license, and an
    ad-hoc `.dmg` signature that verifies.
  - The appcast must end in a signature block covering the feed, hold exactly
    one item with the version, build number, `13.0` and `arm64`, point at the
    dry-run download URL and leave the enclosure unsigned.
  - The `.dmg` must mount read-only with `hdiutil attach -nobrowse -readonly`
    and hold only `Cozy SOC.app` and the `Applications` link. The app and the
    nested controller app must verify; each must carry its bundle identifier,
    main executable and the version, and be signed, with its main executable,
    under its identifier; the outer app's `Contents/MacOS` must hold no
    `cozysoc`; Sparkle's framework, `Autoupdate` and `Updater.app` must be
    re-signed under Sparkle's identifiers; the only symlinks must be the
    framework's standard ones; the XPC services and headers must be absent;
    and the Mach-O files in it, found with `find` and `file`, must be exactly
    the two main executables and Sparkle's three, arm64 only.
  - Afterwards the image is detached, `dist/0.0.1-dry-run` is removed, and the
    tree must still be clean.

- **Tampered apps.** Copies of the dry run's app are changed and re-signed
  ad hoc: an extra bundle, an extra Mach-O in `Contents/Resources`, a
  `cozysoc` beside the menu-bar app as in an earlier layout, the controller
  app signed as `com.cozysoc.controller.cozysoc`, an edited controller
  `Info.plist`, the outer app at another build number, a symlink outside
  Sparkle's layout, a retargeted framework symlink, Sparkle's XPC services put
  back, the universal `Sparkle` executable from the release archive,
  `Autoupdate` signed under another identifier, and the framework at another
  Sparkle version. Step 2's checks run
  on each through the test hook `COZYSOC_RELEASE_TEST_VERIFY_APP`, which the
  script accepts only in an ad-hoc `--dry-run` and which builds nothing; each
  must fail with its own message, and the untampered copy must pass. The hook
  also refuses outside an ad-hoc dry run and refuses a relative path.

Nothing in CI or the tests signs with a Developer ID, calls `notarytool`,
`stapler` or `spctl`, or reads an update key from the keychain. So the runtime,
timestamp, Team ID and Gatekeeper checks, the keychain key check, and the
enclosure's EdDSA signature are not tested.

## Not built yet

- **Publishing.** Nothing creates a GitHub Release or uploads the `.dmg` or the
  appcast; see [Publishing](#publishing).
- **Key rotation.** The script builds ordinary releases. The old feed's entry
  for a rotation release is made by hand (see
  [Rotating the EdDSA key](#rotating-the-eddsa-key)).
- **Minimum update version.** The script never sets
  `sparkle:minimumUpdateVersion`.
- **Build-number history.** The script cannot check that the build number is
  higher than every published release; the maintainer must.
- **Evidence.** 0.1.0, 0.1.1, 0.1.2, 0.1.3, 0.1.4 and 0.1.5 were notarized; 0.1.0 was installed and
  registered its service on the reference Mac, then updated to 0.1.1 in the
  app. The rest of the reference-Mac evidence ADR 0012 requires, including
  refused tampered and downgraded updates, is not recorded (see the
  [gate status](../architecture/v0.1-gate-status.md)).
