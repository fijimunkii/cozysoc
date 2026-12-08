# macOS menu-bar app

`macos/CozySOCApp` is the native Swift menu-bar app that
[ADR 0012](../adr/0012-macos-installer-and-updates.md) makes the main executable
of `Cozy SOC.app`. The controller is the main executable of a second app nested
inside it. On macOS, `scripts/build-dev-bundle.sh` builds both into the
developer bundle's `Cozy SOC.app`, which the developer `cozysoc service install`
of [macOS service registration](service.md) also uses. The bundle is signed ad
hoc, or with a local identity. On the maintainer's Mac,
[`scripts/release-macos.sh`](release.md) signs the same build with the
Developer ID, notarizes it, packages it in a `.dmg` and writes the signed
Sparkle appcast for it; 0.1.1 is the first release published this way. The app
embeds [Sparkle 2](#updates) for updates.

## Bundle layout

`scripts/make-macos-app.sh EXECUTABLE APP_DIR [UI_DIST]` builds the app with
`xcrun swift build -c release --arch arm64` and assembles:

| Path | Contents |
| --- | --- |
| `Contents/MacOS/Cozy SOC` | the menu-bar app, the outer app's main executable |
| `Contents/Info.plist` | `cmd/cozysoc/macos/App-Info.plist.template` (`com.cozysoc.app`) with the [version](service.md#versions) filled in |
| `Contents/Helpers/Cozy SOC Controller.app` | the controller app (`com.cozysoc.controller`) |
| `…/Cozy SOC Controller.app/Contents/MacOS/cozysoc` | the controller binary given as `EXECUTABLE`, the controller app's main executable, unchanged until signed |
| `…/Cozy SOC Controller.app/Contents/Info.plist` | `cmd/cozysoc/macos/Controller-Info.plist.template` with the version filled in |
| `Contents/Library/LaunchAgents/com.cozysoc.controller.plist` | the agent the app registers, from `macos/CozySOCApp/Bundle/LaunchAgents` |
| `Contents/Frameworks/Sparkle.framework` | the [updater](#updates), from the Swift package's pinned Sparkle release |
| `Contents/Resources/AppIcon.icns` | the app icon that `CFBundleIconFile` names, from `macos/CozySOCApp/Bundle/Resources` |
| `Contents/Resources/ui/dist` | the built UI, only when `UI_DIST` is given |

The outer app's `Contents/MacOS` holds only the menu-bar app. The controller
app has no icon of its own.

The icon is checked in. `macos/CozySOCApp/Icon/make-icon.sh` regenerates it:
`make-icon.swift` draws every size with Core Graphics and `iconutil` packs them
into `AppIcon.icns`.

### Sparkle

`Package.swift` pins Sparkle with `exact:`, and `Package.resolved` records the
version and source revision. Sparkle's own `Package.swift` at that revision
names the SHA-256 of the release archive, which SwiftPM checks when it
downloads it. The menu executable links `@rpath/Sparkle.framework` and carries
the rpath `@executable_path/../Frameworks`, which the script checks.

The script copies the framework from the Swift build with `ditto --arch arm64`,
so each Mach-O keeps only its arm64 slice, and removes:

- `XPCServices` (`Downloader.xpc` and `Installer.xpc`), which Sparkle uses only
  for sandboxed apps, as its sandboxing guide describes; this app is not
  sandboxed;
- `Headers`, `PrivateHeaders` and `Modules`, which only a compiler reads;

each with its top-level link. `Autoupdate` and `Updater.app` stay. The script
then requires exactly Sparkle's layout: `Versions/B`, `Versions/Current -> B`,
and the top-level links `Sparkle`, `Resources`, `Autoupdate` and `Updater.app`
into `Versions/Current`. These are the only symlinks anywhere in the app. The
framework and `Updater.app` must report the version `Package.resolved` pins,
and every Sparkle Mach-O must be arm64 only.

To move to a later Sparkle release, change the `exact:` version in
`Package.swift`, run `xcrun swift package update --package-path
macos/CozySOCApp`, and commit both files. Use only a stable release, never a
beta. The SBOM, notices and the release checks follow `Package.resolved`.
`Contents/Helpers` is where Apple's
[Placing content in a bundle](https://developer.apple.com/documentation/bundleresources/placing-content-in-a-bundle)
puts a helper app.

`scripts/build-dev-bundle.sh` runs it on macOS after the UI build, as
`make-macos-app.sh "$stage/cozysoc" "$stage/Cozy SOC.app" "$stage/ui/dist"`, so the
developer bundle holds the UI twice: in `ui/dist` beside the top-level
`cozysoc`, and in the app's `Contents/Resources/ui/dist` for **Open Cozy SOC**.
Building the bundle on macOS therefore needs Xcode; the build stops early
without `xcrun swift`. The Linux bundle has no app.

`APP_DIR` must be named `Cozy SOC.app` and must not exist. The script refuses
an executable that is not arm64-only, a `UI_DIST` that contains a symlink
anywhere and a malformed version, assembles in a temporary directory beside
`APP_DIR`, and moves the bundle into place only after signing succeeds. It uses
`xcrun` so that Xcode's Swift compiler, which matches the macOS SDK, is used even
when another Swift toolchain comes first on `PATH`.

### Two Info.plists

Each app has one `Info.plist` source in `cmd/cozysoc/macos`:

- `Controller-Info.plist.template`: bundle identifier `com.cozysoc.controller`,
  `CFBundleExecutable` `cozysoc`. It is the developer app's `Info.plist` from
  before the menu-bar app existed, unchanged.
- `App-Info.plist.template`: bundle identifier `com.cozysoc.app`,
  `CFBundleExecutable` `Cozy SOC`.

The app's template also carries the [update settings](#update-settings); the
controller app has none. Otherwise the two are the same: both carry
`LSUIElement`, `NSLocalNetworkUsageDescription`, `LSMinimumSystemVersion` 13.0
and the `@COZYSOC_VERSION@` and `@COZYSOC_BUILD_NUMBER@` placeholders. The script fills
them from `COZYSOC_VERSION` and `COZYSOC_BUILD_NUMBER`, or with `0.0.0` and `0`
when they are unset. The controller embeds both templates and renders them with
its own stamp for the install check (see [How install checks the
app](service.md#local-network-access)). The app treats the unstamped pair
`0.0.0` and `0` as a developer build.

The menu-bar app makes no local network connections itself; its usage
description is there so that, if macOS ever attributes the agent the app
registers to the outer app rather than to the controller app, it can still ask
instead of failing silently.

### Signing

The script signs inside-out, replacing every signature Sparkle shipped with:

1. Sparkle's `Versions/B/Autoupdate` as `org.sparkle-project.Sparkle.Autoupdate`,
   then `Updater.app` as `org.sparkle-project.Sparkle.Updater`, then the
   framework as `org.sparkle-project.Sparkle`. These are Sparkle's own
   identifiers. Re-signing drops the entitlement Sparkle's ad-hoc build gave
   `Autoupdate`, so nothing in the app carries entitlements. `Autoupdate`
   signed with the app's identity is also what lets Sparkle swap the app
   atomically.
2. The controller app as `com.cozysoc.controller`.
3. The menu executable as `com.cozysoc.app`.
4. The outer app as `com.cozysoc.app`, which seals everything inside it.

Signing an app signs its main executable with the app's identifier, so
`cozysoc` carries `com.cozysoc.controller` and `Cozy SOC` carries
`com.cozysoc.app`. The script then runs `codesign --verify --strict --deep` on
the outer app and reads all seven identifiers back, failing if one differs.

- Without `COZYSOC_CODESIGN_IDENTITY`, or with `-`, everything is signed ad hoc
  with no timestamp and no hardened runtime.
- With a code-signing identity from your keychain, everything is signed with
  it, `--options runtime` and `--timestamp`. No entitlements are added. This is
  still a local developer signature, not the release signing of ADR 0012.

Before signing, the script clears extended attributes from the staged app
(`xattr -cr`), so a quarantine or Finder attribute cannot break the signature or
a later notarization. `BUILD-INFO.txt` names the signature kind in its first
line, records whether every signature carries the hardened runtime and a secure
timestamp, and lists each of the seven signatures (both apps, both main
executables, and Sparkle's framework, `Updater.app` and `Autoupdate`) with its
identifier, kind, hardened runtime and timestamp, as read back from it. `COZYSOC_VERSION` and `COZYSOC_BUILD_NUMBER` must be set together
or not at all. The controller's signing identifier, `com.cozysoc.controller`,
is part of what Local Network privacy and Keychain access depend on across
releases, so it must not change. It is the identifier developer builds used
before the menu-bar app existed; #311's builds, which ran the controller beside
the menu-bar app, used `com.cozysoc.controller.cozysoc` instead (see
[Upgrading from an earlier developer bundle](service.md#upgrading-from-an-earlier-developer-bundle)).

The app targets macOS 13 on Apple Silicon. `LSUIElement` keeps it out of the
Dock. Launching it registers nothing.

### Bundle identifiers

The controller app has the bundle identifier `com.cozysoc.controller`, which
equals the launchd label and is the one the developer app had before the
menu-bar app existed. Labels and bundle identifiers are separate namespaces, so
the equality is harmless. Under
[TN3179](https://developer.apple.com/documentation/technotes/tn3179-understanding-local-network-privacy)
macOS tracks Local Network access by the responsible app's code signature and
main executable. The controller is the main executable of the controller app,
so that app is the identity that holds the grant, and the agent's
`AssociatedBundleIdentifiers` names it in both install paths, the app's
**Turn On** and the developer `service install`.

The outer app has its own identifier, `com.cozysoc.app`, because its main
executable is the menu-bar app. A build that made the menu-bar app the main
executable of `com.cozysoc.controller` and ran the controller as a second
executable beside it was denied Local Network access: the first gateway check
after install failed with `EHOSTUNREACH` and no prompt, while every build in
which the controller was that app's main executable kept its access. Each
identity therefore has exactly one main executable.

The outer app's identifier was `com.cozysoc.controller` in the developer
bundles of #310 and #311 and is now `com.cozysoc.app`. `cozysoc service
install` registers both apps with LaunchServices again so that stale record is
replaced. A Login Items entry registered from such a build may remain under
the old identifier in System Settings > General > Login Items & Extensions,
under **Allow in the Background**; turn it off there and trash the old app.
See [Upgrading from an earlier developer bundle](service.md#upgrading-from-an-earlier-developer-bundle).

## Menu

- **Open Cozy SOC.** Starts the controller app's `cozysoc web --parent-pipe` as a
  child process, adding `--ui-dir Contents/Resources/ui/dist` when the bundle
  has a UI, and keeps the write end of the child's standard input. It reads the
  child's standard output until the line
  `cozysoc web ready: http://127.0.0.1:PORT/#bootstrap=TOKEN` and opens that URL
  in the default browser. The line is accepted only as a loopback `http` URL
  with a port, path `/`, no query or user and a 43-character bootstrap value;
  partial lines are buffered, a line over 4 KiB is discarded, a ready line the
  app did not ask for is ignored, and nothing else is opened. The URL is never
  logged. If the child exits, or prints nothing within 20 seconds of starting,
  the app stops it and shows the last line of its standard error.
  - While that child runs, choosing the item again writes `new-bootstrap` to
    its standard input. The child replaces its one-time value with a new one
    and prints a new ready line, which the app opens. So the item always signs
    the browser in, including after the browser restarts or in another browser
    or profile. Tabs that already have a session keep it. A child that does not
    answer within 10 seconds is replaced by a new one.
  - Quitting the app closes the child's standard input and stops it (SIGTERM,
    then SIGKILL after 2 seconds), including a child that is still starting.
    If the app crashes or is force quit, the system closes the pipe and the
    child exits at end of input. The controller is not affected either way.
- **Background service.** Shows the registration status from
  `SMAppService.status`, with the actions available for it:

  | Status | Shown as | Actions |
  | --- | --- | --- |
  | `enabled` | On | Repair…, Turn Off |
  | `notRegistered` | Off | Turn On |
  | `notFound` | Off (macOS also reports this for an agent never registered) | Turn On |
  | `requiresApproval` | Needs approval | Open Login Items Settings, Turn Off |
  | a later, unknown status | Unknown status | Open Login Items Settings |

  When `~/Library/LaunchAgents/com.cozysoc.controller.plist` exists, the menu
  also says a developer service is installed. This is registration status only,
  not network coverage.
- **Check for Updates…** Sparkle's standard check, enabled while Sparkle can
  check. In a build that does not start the updater it is disabled, with the
  reason under it: a developer build, a build whose update key is still the
  placeholder, or one whose update settings are not the release settings. See
  [Updates](#updates).
- **Repair…** See [Repair](#repair). Offered only while the service is on, the
  app runs from Applications and no developer service shares the label.
- **Uninstall…** See [Uninstall](#uninstall).
- **Quit Cozy SOC.** Quit, logout, restart and shutdown are handled alike:
  - With no service step running, or with only a question on screen and
    nothing changed yet (such as whether to replace a developer service), the
    app quits at once and abandons the operation.
  - While Turn On, Turn Off, Repair… or Uninstall… is changing the service, the app
    defers the quit until that step finishes, then quits without showing the
    step's result. No question is asked once a quit is waiting; a pending
    replacement counts as declined.
  - If the step has not finished 35 seconds after the quit, which covers its
    30-second wait for launchd, the app quits anyway. Every point a step can
    be cut off at is recoverable:
    - while stopping a developer service: launchd may have stopped it, but its
      plist is still in `~/Library/LaunchAgents`, so launchd loads it again at
      the next login, or at once with `cozysoc service install`;
    - after the plist is removed and before registration, including while
      retrying a refused registration: nothing is registered and the data is
      kept; open the app and choose **Turn On**;
    - while turning off or uninstalling: the menu shows the registration state
      at the next launch; choose **Turn Off** or **Uninstall…** again;
    - while repairing: the service is still registered and **Repair…** can
      run again; or, after its registration was removed, nothing is
      registered and the data is kept: choose **Turn On**, which refuses while
      launchd still reports the old job and works once it has stopped; or the
      service was registered again and waits for approval, which the menu
      shows as **Needs approval** with **Open Login Items Settings**.

### Running from a temporary copy or a disk image

A service registered by `SMAppService` names the app's path, so the app must
not register from a place that goes away:

- a randomized read-only copy that macOS runs instead of a quarantined app
  opened where it was downloaded or unpacked (App Translocation), whose path
  contains `AppTranslocation`;
- a path under `/Volumes/`, such as the mounted disk image; or
- any read-only volume.

In those cases the app offers no **Turn On** (choosing it would be refused
anyway), tells the person to move Cozy SOC to the Applications folder and open
it again, and leaves the erase command out of the Uninstall… report, since it
would name that path. Turn Off and the rest of Uninstall… still work. An app
installed on another disk, under `/Volumes/NAME/Applications`, is refused too.

## Turning the service on

The app registers `SMAppService.agent(plistName: "com.cozysoc.controller.plist")`
only when the person chooses **Turn On**. In order:

1. **Version check.** It runs the controller app's `cozysoc version` and
   compares the result with the outer app's `CFBundleShortVersionString` and
   `CFBundleVersion`.
   It refuses, registering nothing, on any mismatch:
   - A **developer build** has neither key in the app, has them set to `dev`,
     or has the unstamped `0.0.0` and `0` that the bundle build renders, and
     its controller prints `cozysoc dev`. A developer app with a developer
     controller is treated as a match, because neither carries a version to
     compare. `0.0.0` with any other build number is an ordinary version.
   - A developer build on one side only is a mismatch. That includes a
     controller built without `-buildvcs=false`, which reports a Go
     pseudo-version instead of `dev`.
   - A versioned app needs both keys. The controller must report the same
     version, ignoring a leading `v`, and the same build number, as
     `cozysoc VERSION (BUILD)`, `cozysoc VERSION (build BUILD)`, or a later
     `Build number: BUILD` or `Build: BUILD` line. Output in any other shape is
     a mismatch.
2. **Developer install.** If the developer plist exists, the app asks before
   replacing it. The question names the plist, compares the state directory it
   names with the app's default, and says integration credentials may need to
   be entered again, since Keychain items made by a differently signed build
   may not be readable. When `SMAppService.statusForLegacyPlist(at:)` reports
   the developer service as switched off in Login Items (`requiresApproval`),
   the question also says macOS may refuse the app's service for about a
   minute after the developer service is removed. Declining changes nothing. A
   path that is not a regular file is refused. When the person agrees:
   1. `launchctl bootout gui/<uid>/com.cozysoc.controller`;
   2. `launchctl print` until launchd no longer reports the job, for up to 30
      seconds;
   3. the plist is removed;
   4. the agent is registered. If `register()` throws POSIX `EPERM`, the app
      tries again every 5 seconds while the next attempt still falls within 90
      seconds of the first, on `mach_continuous_time`, which counts time the
      Mac spends asleep and ignores wall-clock changes; other errors are not
      retried. A failed call whose
      agent turns out to be registered anyway, as when another copy of the app
      registered it, counts as registered.

   If a step fails, later steps do not run and the app says what remains: still
   registered (bootout), possibly still running with its plist in place (stop
   not confirmed), stopped but loaded again at next login (plist not removed),
   or nothing registered at all with the data kept (registration failed).

   **Why registration can be refused.** The Login Items database keys the
   developer agent and the app's agent by the same label. While it still holds
   the removed developer item, it applies that item's state to the app's
   agent, so a developer item switched off in Login Items makes `smd` refuse
   the app's agent ("Job is not allowed to bootstrap"), and `register()` throws
   `EPERM`. macOS forgets the removed item about a minute later, after which
   registration succeeds. If the retries run out, the message says the
   developer service is already removed, nothing is registered and the data is
   unchanged, and asks the person to wait a minute, choose **Turn On** again
   and check that Cozy SOC is allowed in System Settings > General > Login
   Items & Extensions. Every registration failure after a replacement names
   the developer service's own state directory, and its reinstall command
   passes that directory with `--state-dir` when it is not the default. A
   directory that cannot be shown exactly as one printable line is described
   instead of named, and gets the instruction without a command to paste. An `EPERM` without a replacement is not retried; its
   message gives the same advice.
3. Without a developer plist, the app refuses if launchd already has a job with
   the label that the app did not register.
4. After registering, if macOS needs approval, the app says so and offers
   **Open Login Items Settings** (`SMAppService.openSystemSettingsLoginItems()`).

**Turn Off** unregisters the agent and waits up to 30 seconds for launchd to stop
reporting the job. If a developer plist with the same label exists, launchd's
view of the label says nothing about the app's controller, so the app reports
that plist instead of claiming the controller stopped.

The `launchctl` calls use `/bin/launchctl` with the fixed subcommands `print`
and `bootout` on the fixed label, without a shell. Only the exit status of
`print` is used.

## Repair

**Repair…** brings a service that is on back to the one this copy of the app
defines. It never removes a developer service, never deletes data, logs or
credentials, and runs nothing but the bundled `cozysoc` and `/bin/launchctl`
with fixed arguments. After the person confirms, in order, stopping at the
first step that works:

1. **Checks.** As for Turn On, it refuses, changing nothing, when the app runs
   from a temporary copy or a mounted volume, when the service is not on (the
   result says to choose Turn On, to approve Cozy SOC in Login Items, or, for
   a status this build does not know, to check Login Items), and when a
   developer service shares the label, since the job under that label may
   then not be this app's. When the bundled controller's version cannot be
   read or does not match the app's, the app reports itself as damaged and
   says to download Cozy SOC again: registering that controller again would
   not help.
2. **Probe.** It asks which controller answers on the state directory
   (`cozysoc status`, which reports the version and process ID) and inspects
   that process (`proc_pidpath`). The service's own controller is the process
   whose ID `launchctl print` reports for the job; its parent is not enough,
   since a process whose launcher exited is reparented to launchd too. If the
   job's process is the bundled executable, with symlinks resolved, at the
   bundled version, nothing is changed. If it is another copy's controller,
   Repair… goes on to restart it and register the service from this copy. If
   the process that answered is not the job's and is still running, it holds
   the state directory and the service's controller cannot start: the result
   names it and says to stop it, and nothing is changed. A process that has
   exited by then, as when launchd was replacing it, counts as not answering
   yet. While launchd reports the job not running, as when it exits at startup
   because another process holds the state directory, a process launchd did
   not start is named at once, and one whose parent is launchd is named if it
   is still answering when the time is up. When launchd's report cannot be
   read, nothing is concluded about who answered. A controller that answers is service
   health, not network coverage.
3. **Restart.** `launchctl kickstart -k gui/<uid>/com.cozysoc.controller`, then
   waits for the service's controller to answer at the bundled version, which
   covers launchd's 10-second throttle and startup. A refused kickstart goes on
   to the next step.
4. **Register again.** As Turn Off does, it unregisters the agent and waits up
   to 30 seconds, on the monotonic clock, for launchd to confirm the job
   stopped. If that is not
   confirmed it stops there: the registration is removed but the old job may
   still run, and the result says to choose Turn On once launchd has stopped
   it. Just before registering it reads the developer plist again, since
   `cozysoc service install` may have written one while launchd stopped the
   job. It then registers the agent once, without the retry that
   follows replacing a developer service, and waits again for the service's
   controller. If macOS needs approval, the result offers Login Items
   Settings.

The probe waits up to 10 seconds and each confirmation up to 45, measured on
the monotonic clock, so a status call that hangs counts against the wait, and
no status call starts once the time is up, even after the Mac slept.
Before the restart and before unregistering, it reads the registration and
the developer plist again: if the service was turned off or changed, for
example by another copy of the app, or a developer service appeared, the
repair stops and says so. An unregister that fails because the service was
already turned off is reported that way, not as still registered. Every
success is reported only if the service is still on when the reply arrives;
if approval was withdrawn meanwhile, the result offers Login Items Settings. If registering fails and nothing is registered, the
result says to choose Turn On; if the registration call fails but the agent is
registered anyway, as when another copy of the app registered it meanwhile,
the result says to quit other copies and choose Repair… again rather than
reporting success; if it is waiting for approval, the result offers Login
Items Settings. If another process takes the state directory after the
service is registered again, the result says the service is registered and
starts once that process stops. If the controller still does not answer, the result says
the data is kept and to download Cozy SOC again, replace the app in
Applications and choose Repair… again; if approval was withdrawn meanwhile, it
offers Login Items Settings instead. Repair does not check the app's own code
signature: macOS refuses to open an app whose signature no longer matches, and
a fresh copy is the remedy either way.

## The embedded agent

`Bundle/LaunchAgents/com.cozysoc.controller.plist` is checked in and fixed when
the app is signed:

- `Label` `com.cozysoc.controller`;
- `BundleProgram` `Contents/Helpers/Cozy SOC Controller.app/Contents/MacOS/cozysoc`,
  relative to the outer app, which holds the plist;
- `ProgramArguments` `cozysoc serve --launchd`, with no per-user paths;
- `AssociatedBundleIdentifiers` `com.cozysoc.controller`, the controller app
  that holds the Local Network grant, as the developer install writes it;
- `RunAtLoad`, `KeepAlive`, a 10-second `ThrottleInterval`, `Umask` 63 (077) and
  `/dev/null` for standard output and error, as the developer definition has.

The controller is expected to use its default state directory,
`~/Library/Application Support/cozysoc`, and log directory,
`~/Library/Logs/cozysoc`. The app assumes these paths when it describes what
stays and prints the erase command.

## Updates

The app updates itself with Sparkle 2's `SPUStandardUpdaterController`
([ADR 0012 §4](../adr/0012-macos-installer-and-updates.md#4-updates)). Only the
outer app has an updater; it replaces the whole `Cozy SOC.app`, the controller
app inside it included.

### Update settings

`cmd/cozysoc/macos/App-Info.plist.template` is the one place that names the
update key and its feed:

| Key | Value | Why |
| --- | --- | --- |
| `SUFeedURL` | `https://github.com/fijimunkii/cozysoc/releases/latest/download/appcast-k1.xml` | A fixed GitHub Releases URL per EdDSA key. `k1` is the key generation; a [key rotation](release.md#rotating-the-eddsa-key) moves to `appcast-k2.xml`. |
| `SUPublicEDKey` | the EdDSA public key of generation `k1`, generated on 2026-12-05 | Sparkle checks each update's EdDSA signature against it. |
| `SURequireSignedFeed` | `YES` | The appcast itself must be EdDSA-signed, so its version, OS and hardware metadata are authenticated. After 20 days of failed feed signatures (`SUSignedFeedFailureExpirationInterval`), Sparkle accepts the feed unauthenticated; the update itself is still checked ([ADR 0012](../adr/0012-macos-installer-and-updates.md)). |
| `SUVerifyUpdateBeforeExtraction` | `YES` | The archive is verified before it is opened. |
| `SUEnableSystemProfiling` | `NO` | No system profile is sent. |
| `SUPromptUserOnFirstLaunch` | `YES` | Sparkle asks on first launch whether to check automatically. |
| `SUEnableAutomaticChecks` | unset | Automatic checks stay off until the person agrees. |

The app starts the updater only when all of these hold: the build carries a
version stamp (an unstamped developer build never checks, but a developer
bundle stamped with `COZYSOC_VERSION` does), `SUPublicEDKey` is a 32-byte base64 key and not the
placeholder, `SUFeedURL` has exactly the shape above, and every other row is as
shown. Otherwise it does not create the updater at all and disables **Check for
Updates…**. The k1 key exists ([update keys](release.md#update-keys)), and 0.1.1
published the first feed.
On 2026-12-08 the reference Mac's 0.1.0 install was offered 0.1.1 through its
feed and installed it; the app relaunched as 0.1.1, still accepted as notarized
Developer ID, and launchd restarted the controller as 0.1.1 on the release
channel. Its first automatic cycle after the update completed with three of
three gateway replies and a matching router DNS answer, so Local Network access
survived it ([gate status](../architecture/v0.1-gate-status.md)).

The controller's install check compares the app's `Info.plist` byte for byte
with this template, and `BundlePlistTests` and the Go Info.plist tests pin each
row, so the three cannot drift apart.

### When checks run and what they send

- **When.** Automatic checks are off until the person agrees. Sparkle asks on
  the first launch of a release build. Starting the updater sends nothing.
  **Check for Updates…** always works by hand.
- **What a check sends.** One HTTPS request for the appcast to `github.com`,
  which may redirect it to GitHub's release-asset host. The request carries the
  app's name and version, Sparkle's version, the standard headers macOS adds,
  and the Mac's IP address. System profiling is off, so nothing else is sent.
  Downloading an update fetches the `.dmg` from the same hosts.
- **What is not sent.** Nothing from the controller: no devices, networks,
  findings, settings or other household data. The app adds nothing to
  Sparkle's request.

This update traffic is separate from the household-network traffic the
controller's checks send, which each have their own consent.

### What an update accepts

Sparkle installs an update when either its EdDSA signature verifies against
`SUPublicEDKey` and the new app's code signature is valid, or the new app's code
signature satisfies the running app's designated requirement (the Developer
ID and Team ID). A lower `CFBundleVersion` is never installed. The signed feed
hides updates for other hardware or an older macOS:
`sparkle:hardwareRequirements` is `arm64` and `sparkle:minimumSystemVersion` is
`13.0`, both inferred by `generate_appcast` from the app and checked by the
release script. See [release.md](release.md#appcast) for the feed itself.

### After an update

The background service stays registered throughout an update; the app never
unregisters it around one. The updater has no delegate, and nothing hooks the
install. Sparkle may install without relaunching, for example on quit, so
nothing depends on a relaunch:

- macOS keeps the old controller running from its replaced file. The controller
  [restarts itself](service.md#restart-when-the-executable-is-replaced) when it
  sees its executable change, within about a minute.
- When the new menu-bar app launches, it runs a check in the background. If the
  service is on, the app is not running from a temporary copy, and no developer
  plist with the same label is installed, it compares the running controller's
  `controller_version` from the bundled `cozysoc status` with the bundled
  `cozysoc version`, waiting up to 15 seconds for a controller that is still
  starting.
- If they differ, it runs the bundled `cozysoc controller restart`. The
  controller stops cleanly and launchd's `KeepAlive` starts the bundled build
  from the same `BundleProgram` path. Only if the controller does not answer
  that request does the app run `/bin/launchctl kickstart -k
  gui/<uid>/com.cozysoc.controller`, which needs no root for the person's own
  job and changes no registration.
- It then waits up to 45 seconds, which covers launchd's 10-second throttle,
  for the bundled version to answer, and logs the outcome under the subsystem
  `com.cozysoc.app`, category `update`. It does not restart again if the old
  version still answers, for example when the registration belongs to another
  copy of the app.
- A controller that does not answer `cozysoc status` at all is left alone: its
  version is unknown, and it may be starting up or migrating its database.
  Its own executable watch still restarts it.

The comparison is by version, ignoring a leading `v`, as the registration check
compares. `cozysoc status` reports no build number, so two builds with the same
version count as the same; releases never share a version, and the
controller's executable watch, which compares Mach-O build UUIDs, covers any
other rebuild. Developer builds both report `dev` and match.

## Uninstall

**Uninstall…** follows ADR 0012 §6 after the person confirms:

1. It unregisters the agent and waits for launchd to confirm that the controller
   stopped, as **Turn Off** does. If it was not registered, it still checks that
   launchd reports no job.
2. It lists what stays: the state directory, the log directory, integration
   credentials in the login keychain, and backups the person saved.
3. It shows the exact erase command, which the person copies and runs in
   Terminal before trashing the app:

   ```text
   '/Applications/Cozy SOC.app/Contents/Helpers/Cozy SOC Controller.app/Contents/MacOS/cozysoc' service erase-data --state-dir '/Users/NAME/Library/Application Support/cozysoc'
   ```

   It also says that `--logs` deletes the service logs, and that the command
   refuses while integration credentials are saved and explains how to remove
   them. The app does not run the erase itself.
4. It tells the person to quit the app and drag it to the Trash, and offers to
   show the app in Finder.

If the stop is not confirmed, the app offers no erase command and says not to
trash the app yet. If a developer plist remains, it says to run
`cozysoc service uninstall` first, since `erase-data` refuses while any service
is registered. Trashing the app without uninstalling leaves a background item
whose program is gone; remove it in System Settings > General > Login Items.

## Tests

`xcrun swift test --package-path macos/CozySOCApp` runs the unit tests. The
decision logic lives in the `CozySOCCore` target behind protocols for
`SMAppService`, `launchctl`, the developer plist, `cozysoc version` and the
running controller's `cozysoc status` and `cozysoc controller restart`; the
tests use fakes and never touch launchd or the Login Items database. They cover
the URL parser, how ready lines are matched to requests (start, new bootstrap,
timeout, child exit), the status-to-menu mapping, the app-location checks, the
quit decisions (idle, question only, step running, step finishing, bound
reached), the version check, each migration step
(refusal, success and failure at every step), Turn Off, Repair… (each
refusal with nothing changed, the service's controller left alone when it
answers, another process or a controller started outside the service named
with nothing changed, a restart, registering again after a refused or
unhelpful restart, approval, changes made meanwhile, waits bounded in elapsed
time, and failure at every step), the uninstall report,
the checked-in plists including the update settings, when the updater may start
(developer build, placeholder or malformed key, other feed URLs, each weakened
setting), and the [launch-time check](#after-an-update): a match, a restart that
the bundled version answers, the kickstart fallback only when the restart
request is not answered, both failing, a restart never confirmed, a controller
that does not answer or reports an unreadable version, each skip, and that no
path registers, unregisters or boots out the agent.

CI runs those tests on both native macOS runners, builds the stamped developer
bundle ad hoc and checks its layout, both `Info.plist`s, the agent's
`BundleProgram`, all seven signature identifiers, Sparkle's version,
architecture and missing XPC services, the version both controller copies
report, the SBOM entries and the checksums. That step registers nothing.
The real launchd lifecycle test then runs `cozysoc service install` from the
controller app nested in that bundle (see [Testing](testing.md)). On macOS,
`TestStampedBuildAndAdHocAppBundle` in `cmd/cozysoc` also runs the assembly
script and checks that install accepts the result.

`cozysoc web --parent-pipe` has Go tests for the new one-time value and for
stopping at end of input or on an overlong line.

Not covered by automated tests: the AppKit menu, the `WebSession` process
handling around the tested monitor, the real `SMAppService`, `launchctl`,
`cozysoc status` and `cozysoc controller restart` adapters, approval in Login
Items, Local Network attribution through the controller app, for either install
path, and Sparkle itself. On the reference Mac, the notarized 0.1.0 app has
registered the controller through `SMAppService` and kept Local Network access
(see the [gate status](../architecture/v0.1-gate-status.md)), and updated
from 0.1.0 to 0.1.1 with Local Network access intact. The rest of the
reference-Mac evidence ADR 0012 requires is not recorded, including an
interrupted update, refused tampered, downgraded and wrong-key updates, and
Keychain access surviving an update.
