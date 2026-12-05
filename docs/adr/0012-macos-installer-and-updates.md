# ADR 0012: Ship the macOS desktop as a notarized app with signed Sparkle updates

- **Status:** Proposed
- **Date:** 2026-12-04
- **Decision owners:** Cozy SOC maintainers
- **Issues:** #28, #29
- **Requirements:** [SEC-022, SEC-035](../security/security-requirements.md)
- **Related:** [ADR 0004](0004-tauri-desktop-shell.md), [ADR 0006](0006-reference-platforms-and-service-lifecycle.md)

## Context

The v0.1 gate fails on a tested installer and on authenticated updates and
provenance. It is only partial on safe uninstall. See the [v0.1 gate
status](../architecture/v0.1-gate-status.md).

### What exists today

Today's `Cozy SOC.app` is a developer bundle around the Go controller binary
and has no interface of its own:

- It exists so that macOS grants the controller's LaunchAgent Local Network
  access.
- Double-clicking it prints usage.
- People open the browser UI by running `cozysoc web` themselves.
- `cozysoc service install` writes a per-user LaunchAgent plist that points at
  the binary where it sits. The binary refuses a group-writable parent
  directory, so an app in `/Applications` would be refused.
- The bundle is signed ad hoc or with a local identity, without the hardened
  runtime or a secure timestamp, so it cannot be notarized.
- It has no version keys, and the binary reports "dev".

### What the controller needs at runtime

None of this needs root or the App Sandbox exemptions:

- a routing socket;
- unprivileged ICMP datagram sockets;
- UDP and TCP sockets bound to an interface;
- running `/usr/sbin/arp` and `/usr/sbin/ndp`;
- Keychain items tied to its code identity;
- Local Network permission.

### What the gate requires

SEC-022 and the gate require:

- signed and notarized artifacts;
- authenticated updates that refuse tampered, wrong-platform, incompatible or
  downgraded artifacts;
- no silent privilege expansion;
- signing material kept away from untrusted pull-request workflows;
- recovery from an interrupted update.

## Decision

### 1. The app

`Cozy SOC.app` becomes a small native Swift menu-bar app (`LSUIElement`). It is
the bundle's main executable and contains:

- **`Contents/MacOS/Cozy SOC`:** the menu-bar app, under the bundle
  identifier `com.cozysoc.app`.
- **`Contents/Helpers/Cozy SOC Controller.app`:** the controller app, bundle
  identifier `com.cozysoc.controller`, `LSUIElement`, with a Local Network
  usage description. Its main executable, `Contents/MacOS/cozysoc`, is the Go
  controller, unchanged in role. `Contents/Helpers` is where Apple places
  helper apps.
- **`Contents/Library/LaunchAgents/com.cozysoc.controller.plist`:** the
  controller's LaunchAgent, which names the controller app's executable by
  `BundleProgram`.
- **`Contents/Frameworks/Sparkle.framework`:** the updater.

The controller is the main executable of its own nested app, not a second
executable beside the menu app, because Local Network attribution follows the
controller's own bundle. macOS keys the permission on the responsible app's
code signature and main executable ([TN3179](https://developer.apple.com/documentation/technotes/tn3179-understanding-local-network-privacy)).
Every developer build in which the controller was the main executable of
`com.cozysoc.controller` kept its Local Network access across rebuilds and
reinstalls. A build that made the menu app the main executable of
`com.cozysoc.controller` and ran the controller beside it was denied: its
first gateway check failed with `EHOSTUNREACH` and no prompt. Each bundle
identity therefore has exactly one main executable, and the controller keeps
the identity that holds the grant. This section was amended in place for that
reason; it first placed the controller at `Contents/MacOS/cozysoc` of the menu
app.

The menu offers:

- **Open Cozy SOC.** Starts `cozysoc web` as a child process and opens its
  one-time URL in the default browser.
- **Background service status.** Shows the service's status and lets the person
  turn it on or off.
- **Check for Updates…**
- **Uninstall…**
- **Quit.** Quitting the menu app stops only the web process. The controller
  keeps running under launchd.

It targets macOS 13 or later on Apple Silicon ([ADR 0006](0006-reference-platforms-and-service-lifecycle.md)).
The Tauri shell ([ADR 0004](0004-tauri-desktop-shell.md)) stays deferred. A
later shell has to keep the service, signing and update behaviour decided here.

### 2. Service registration

The menu app registers the controller with `SMAppService.agent(plistName:)` in
the person's `gui/<uid>` domain. The LaunchAgent keeps the label
`com.cozysoc.controller` and the same state directory.

The registration happens only when the person turns the service on, never
silently on launch. When macOS needs approval in Login Items, the app says so
and opens that settings pane.

Once registered, the agent runs at login with `KeepAlive`, whether or not the
menu app is open. Nothing runs as root, and no helper or system daemon is
added.

**What the embedded plist can and cannot carry.** The plist is fixed when the
app is signed and launchd does not expand `~`, so the plist names only
`BundleProgram` and `serve`. Everything per-user moves out of it:

- The controller works out its state directory and log file from the user's
  home, as `serve` already does for its state directory by default.
- The experimental check opt-ins that `cozysoc service install` passes as flags
  move into controller settings stored in its database.

**Local Network permission.** The permission is attributed to the controller
app, `com.cozysoc.controller`, whose main executable the agent runs. The
agent's `AssociatedBundleIdentifiers` names that app in both install paths,
because it is the identity that holds the grant: TN3179 asks for the key on an
agent not installed with `SMAppService`, which is the developer path, and the
embedded plist names the same identity so both paths agree. Tests must show
that the permission survives an update, is not split between copies of the
app, and is attributed to the controller app when the agent is registered
through `SMAppService` from the outer app.

`cozysoc service install` remains for developer bundles.

**Moving from a developer install.** When the app finds a developer
LaunchAgent plist with the same label, it asks before replacing it. It unloads
it with `bootout`, removes it and registers through `SMAppService`, and says
what state remains if a step fails.

The state directory carries over, but credentials may not. Keychain items are
created with access for the code identity that made them. Items made by an
ad hoc or locally signed developer build cannot be read silently by the
Developer ID build, so the app tells the person that integration credentials
may need entering again.

Across signed releases, access holds only while the Team ID and the
controller's signing identifier stay the same.

### 3. Build, signing and notarization

A release script runs on the maintainer's Mac. Signing material never reaches
CI.

**Versions.**

- Releases are tagged `vMAJOR.MINOR.PATCH`, which goes into
  `CFBundleShortVersionString`.
- `CFBundleVersion` is a build number that only ever increases.
- The Go binary gets the same version through `-ldflags -X`, replacing today's
  `debug.ReadBuildInfo` "dev".
- The menu app refuses to register a controller whose version differs from its
  own.

**Signing.**

- Every Mach-O is signed inside-out with the Developer ID Application identity,
  with the hardened runtime and a secure timestamp. The order is: Sparkle's
  `Autoupdate` and `Updater.app`, the framework, the controller app (which
  signs `cozysoc` with the identifier `com.cozysoc.controller`), then the
  outer app (which signs the menu app with `com.cozysoc.app`).
- Sparkle's XPC services exist for sandboxed apps. They are removed from this
  non-sandboxed app, so no entitlement exceptions remain.
- Any entitlement added later must first be justified here with a tested need.
- Re-signing `Autoupdate` with our identity also lets Sparkle swap the app
  atomically.

**Notarization.**

1. The app is notarized and stapled.
2. It is placed in a `.dmg`, which is signed with the Developer ID.
3. The `.dmg` is notarized and stapled.

Both submissions use `notarytool` with the `cozysoc-notary` keychain profile.

**Checks.** The script stops if any of these fails:

- a signing or notarization step;
- the Gatekeeper check (`spctl`);
- `lipo` showing anything other than arm64.

**Provenance.** The release keeps the existing `BUILD-INFO.txt`, SBOM, notices
and checksums beside the signed artifact. The checksums file is still not a
signature.

**CI.** CI builds and tests the app ad hoc on its macOS runners. Pull-request
workflows hold no secrets, and there is no release job in this version.

### 4. Updates

The menu app uses Sparkle 2, version 2.9 or later, pinned to a stable release. Its appcast lives at a fixed
GitHub Releases URL, and its updates are the notarized `.dmg`s attached to
releases.

**Trust model.** Sparkle accepts an update when either of two checks passes:

- the update's EdDSA signature verifies against the running app's
  `SUPublicEDKey`, and the new app's code signature is valid; or
- the new app's code signature satisfies the running app's designated
  requirement, which means our Developer ID and Team ID.

This either-one rule is what makes key rotation possible. It also means a
stolen EdDSA private key or a stolen Developer ID is enough, on its own, to
publish an update that installs. Both are protected as release keys (section
5).

**Required settings.** The app sets these:

- `SURequireSignedFeed`, so the appcast itself is EdDSA-signed and its
  version, OS and hardware metadata is authenticated;
- `SUVerifyUpdateBeforeExtraction`, so the archive is verified before it is
  opened.

`SURequireFeedBundleIdentifier` needs Sparkle 2.11, which is still in beta, so
it is not relied on. The feed is ours and signed with our key, so a feed
naming another app cannot verify anyway.

**What is refused, and how.**

- **Downgrades.** Sparkle never installs a lower `CFBundleVersion`. Build
  numbers only increase, so a release with the same number is never published.
- **Hardware and OS.** `sparkle:hardwareRequirements` (arm64) and
  `sparkle:minimumSystemVersion` hide updates this Mac cannot run. These
  filters look at the host, not the artifact, so the release script's `lipo`
  check is what guarantees the artifact's architecture.
- **Incompatible versions.** `minimumAutoupdateVersion` only stops silent
  installation; Sparkle still offers the update. A release that older versions
  must not install directly sets `sparkle:minimumUpdateVersion`. Sparkle then
  does not offer it to those versions, and the release notes say what to do.

**Privacy.**

- **What a check sends.** A check requests the appcast from GitHub. The
  request carries the app's name and version, Sparkle's version, the standard
  headers macOS adds and the Mac's IP address. GitHub may redirect it to its
  asset host.
- **What is not sent.** System profiling (`SUEnableSystemProfiling`) stays
  off.
- **When checks run.** Automatic checks are off until the person agrees.
  `SUEnableAutomaticChecks` stays unset and `SUPromptUserOnFirstLaunch` is set,
  so the app asks on first launch. Checking by hand always works.
- **Documentation.** The docs list this traffic separately from household
  data.

**Installing without losing the service.** The controller stays registered
throughout an update; it is never unregistered first. Sparkle may install
without relaunching, for example on quit, so nothing may depend on a relaunch:

- macOS keeps a running binary alive when the file behind it is replaced. The
  old controller keeps running from its old file.
- The controller checks, at intervals, whether its executable on disk has
  changed version. When it has, it shuts down cleanly and launchd's
  `KeepAlive` starts the new one from the same `BundleProgram` path.
- When the new menu app launches, it checks that the running controller
  matches its version. If not, it asks the controller to exit through its
  local API, and `KeepAlive` starts the new one. If the controller does not
  answer, it falls back to `launchctl kickstart -k
  gui/<uid>/com.cozysoc.controller`, which needs no root for the person's own
  job.
- launchd keeps the job definition from registration time. The embedded plist
  is therefore kept stable. A release that changes it makes the new menu app
  unregister and register the agent once, after asking.

**Recovery.**

- *An interrupted install.* Sparkle swaps the app atomically when its
  `Autoupdate` tool and the update are signed by the same team and are on the
  same volume. Both hold for a release installed in `/Applications`. Either the
  old or the new app is then in place, and the registration points at
  whichever it is. Otherwise Sparkle falls back to a move that is not atomic,
  and the release tests cover that case.
- *A newer database schema.* A controller that finds a newer storage schema
  refuses to start, and the app reports it.
- *Going back to an older release.* The supported way back is to restore a
  backup ([ADR 0009](0009-settings-and-label-backup.md)) into a fresh state.

### 5. Keys

There are two release keys, and either one can authorize an update.

**The EdDSA private key.**

- Generated with Sparkle's `generate_keys`, which keeps it in the
  maintainer's login keychain.
- Backed up once, offline.

**The Developer ID certificate.**

- Kept in the same keychain.
- Its expiry and revocation follow Apple's process.

**Rotation.** Sparkle allows changing only one of the two keys in a release.
The signed feed is checked against the installed app's EdDSA key only, with no
Developer ID fallback. So the feed's address changes whenever the EdDSA key
changes: each EdDSA key has its own appcast file.

*Rotating the EdDSA key:*

1. Publish one rotation release in the old feed. Its feed entry and enclosure
   are signed with the old key. The app it delivers carries the new
   `SUPublicEDKey` and an `SUFeedURL` that points at the new key's feed.
2. Sign every later release with the new key in the new feed.
3. The old feed keeps the rotation release as its last entry, so an old
   install reaches the new feed through that release.

An enclosure carries one EdDSA signature, so a release is signed with one key,
never both.

*Changing the Developer ID:* keep the EdDSA key and the feed the same for that
release. Keychain items made under the old Team ID are still lost, so the
release notes say credentials must be entered again.

**Losing the EdDSA key.** If the key is lost, the old feed cannot be signed
again:

- Installed apps refuse an unsigned or re-signed feed.
- After `SUSignedFeedFailureExpirationInterval` (20 days by default), Sparkle
  falls back to accepting the feed without authenticating its metadata. It
  still checks the update itself through the Developer ID path.
- The plan for a lost key is therefore:
  1. Announce a manual reinstall of a release that carries a new key and feed.
  2. Do not rely on that 20-day fallback.
- The offline backup is what avoids this.

**Compromise.** Either key alone can authorize an update, so a compromise of
either one is treated as a compromise of updates:

1. Stop publishing.
2. Revoke the certificate through Apple, or rotate away from the stolen key
   with a release signed by the other.
3. Announce what installed versions must do.

### 6. Uninstall

**Uninstall…** does the following:

1. It unregisters the controller and confirms that launchd stopped it.
2. It explains what stays, as `cozysoc service uninstall` does today:
   - the state directory;
   - logs;
   - Keychain items;
   - backups the person saved.
3. It offers the existing explicit data erase.
4. It tells the person to drag the app to the Trash.

Dragging the app to the Trash without uninstalling leaves a registered agent
whose program is gone. The documentation says so, and says how to remove it in
Login Items.

## Consequences

- The repository gains a Swift package for the menu app. This needs the Xcode
  command-line tools on the release Mac and the macOS CI runners.
- Sparkle becomes a pinned third-party dependency, with its version and
  checksum recorded in the SBOM and notices.
- `cozysoc service install`'s location checks are bypassed for the bundled path:
  `SMAppService` owns the program path inside a signed, notarized app.
- The controller learns to run from a fixed plist:
  - It works out its own state and log paths.
  - It reads its check opt-ins from stored settings instead of flags.
  - It restarts itself when its executable is replaced.
- The gate rows also need a test that Local Network permission and Keychain
  access survive an update.
- The gate rows move only with tested evidence. Each of these runs on the
  reference Mac:
  - install;
  - denied approval;
  - reboot;
  - upgrade from one signed release to the next;
  - interrupted upgrade;
  - refused tampered, downgraded and wrong-key updates;
  - uninstall.

## Alternatives considered

- **A `.pkg` installer.** It needs an administrator password and an installer
  script for a per-user service that needs neither.
- **Signing in GitHub Actions.** Releases would not depend on one Mac. But the
  Developer ID private key and notarization credential would sit in repository
  secrets, so an early project would take on secret-exposure risk for little
  gain.
- **A manifest of our own, checked by the Go controller.** No new toolchain,
  but we would write and secure the download, verification, swap and relaunch
  that Sparkle already does.
- **Bringing the Tauri shell forward.** It gives a real app window, but it is
  the largest change and adds a Rust toolchain. The browser UI already works.
