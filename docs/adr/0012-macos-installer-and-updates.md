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

- **`Contents/MacOS/Cozy SOC`:** the menu-bar app.
- **`Contents/MacOS/cozysoc`:** the Go controller, unchanged in role.
- **`Contents/Library/LaunchAgents/com.cozysoc.controller.plist`:** the
  controller's LaunchAgent, which names the controller by `BundleProgram`.
- **`Contents/Frameworks/Sparkle.framework`:** the updater.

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
the person's `gui/<uid>` domain:

- The LaunchAgent's label stays `com.cozysoc.controller`.
- The state directory stays `~/Library/Application Support/cozysoc`.
- Keychain items are kept, because releases are signed with the same Developer
  ID and Team ID.

Registration and its outcome:

- Registration happens only when the person turns the service on. It never
  happens silently on launch.
- When macOS needs approval in Login Items, the app says so and opens that
  settings pane.
- Local Network permission is attributed to the app.
- Nothing runs as root, and no helper or system daemon is added.

`cozysoc service install` remains for developer bundles.

**Moving from a developer install.** When the app finds an existing developer
LaunchAgent plist with the same label, it asks before replacing it. It unloads
it with `bootout` and removes it, then registers through `SMAppService`. If any
step fails, it says what state remains.

### 3. Build, signing and notarization

A release script runs on the maintainer's Mac. Signing material never reaches
CI:

- **Versions.**
  - Releases are tagged `vMAJOR.MINOR.PATCH`.
  - `CFBundleShortVersionString` carries that version.
  - `CFBundleVersion` is a build number that only ever increases.
  - The Go binary gets the same version through `-ldflags -X`.
  - The menu app refuses to register a controller whose version differs from
    its own.
- **Signing.**
  - Every Mach-O is signed inside-out with the Developer ID Application
    identity: Sparkle's helpers, the framework, `cozysoc`, then the app.
  - Every signature uses the hardened runtime and a secure timestamp.
  - No entitlement exceptions are used unless a tested need is documented here
    first.
- **Notarization.**
  - The app goes in a `.dmg`, also signed.
  - The `.dmg` is submitted with `notarytool` using the `cozysoc-notary`
    keychain profile.
  - Both the app and the `.dmg` are stapled.
  - The script stops if any step fails or Gatekeeper (`spctl`) rejects the
    result.
- **Provenance.** The release keeps the existing `BUILD-INFO.txt`, SBOM,
  notices and checksums, now beside a signed artifact. The checksums file is
  still not a signature.
- **CI.** CI builds and tests the app ad hoc on its macOS runners. Pull-request
  workflows hold no secrets, and CI has no release job in this version.

### 4. Updates

The menu app uses Sparkle 2. Its trust and download rules:

- **Feed.** The appcast lives at a fixed GitHub Releases URL, and updates are
  the notarized `.dmg`s attached to GitHub Releases.
- **Signatures.** Each update carries an EdDSA signature. The public key is in
  `SUPublicEDKey` in Info.plist, and the private key stays in the maintainer's
  keychain.
- **Code signature.** Sparkle also requires the update's Apple code signature
  to match the running app's Team ID.
- **Refusals.**
  - Sparkle never installs a lower `CFBundleVersion`.
  - The feed refuses anything that is not for arm64.
  - The feed refuses updates that need a newer macOS.
  - The feed refuses updates whose `minimumAutoupdateVersion` the running
    version does not meet.

**Privacy.** An update check sends the app's version and an IP address to
GitHub, and nothing else:

- System profiling stays off.
- Automatic checks are off until the person turns them on. Sparkle asks the
  first time, and checking by hand always works.
- The documentation lists this traffic separately from household data,
  alongside other network traffic the product sends.

**Installing an update.** Before Sparkle replaces the app, the menu app
unregisters the controller and waits for launchd to stop it. After relaunch,
the new app checks that its controller matches its version and registers it
again.

**Recovery.**

- *An interrupted install.* Sparkle replaces the app atomically. If an install
  is interrupted, the app left in place, old or new, registers its own
  controller at next launch.
- *A newer database schema.* A controller that finds a newer storage schema
  already refuses to start, and the app reports it.
- *Going back to an older release.* The supported way back is to restore a
  backup ([ADR 0009](0009-settings-and-label-backup.md)) into a fresh state.
  The database is never downgraded in place.

### 5. Keys

**EdDSA keys.**

- The maintainer generates the key with Sparkle's `generate_keys`, which keeps
  it in the login keychain.
- The maintainer exports one offline backup. Losing the key means existing
  installs cannot verify further updates and must reinstall by hand.
- To rotate the key, ship one release that carries the new public key and is
  signed with the old key. Every later release is signed with the new key.
- If the key is compromised, stop publishing to the feed and announce a manual
  reinstall. The Developer ID signature check stops a forged update signed by
  another team, but not one signed by ours.

**The Developer ID certificate.** Its rotation and revocation follow Apple's
process. The Team ID must stay the same, or Keychain items and Sparkle's
code-signature check break.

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
