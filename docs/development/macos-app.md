# macOS menu-bar app

`macos/CozySOCApp` is the native Swift menu-bar app that
[ADR 0012](../adr/0012-macos-installer-and-updates.md) makes the main executable
of `Cozy SOC.app`. It is built and tested ad hoc and is **not yet part of the
developer bundle**: `scripts/build-dev-bundle.sh` still adds the minimal app from
[macOS service registration](service.md). Nothing here is signed for release,
notarized or updated; Sparkle, the `.dmg` and notarization are later steps.

## Bundle layout

`scripts/make-macos-menu-app.sh DEST COZYSOC_BINARY [UI_DIST]` builds the app
with `xcrun swift build -c release --arch arm64` and assembles:

| Path | Contents |
| --- | --- |
| `Contents/MacOS/Cozy SOC` | the menu-bar app, the bundle's main executable |
| `Contents/MacOS/cozysoc` | the controller binary given as `COZYSOC_BINARY`, unchanged |
| `Contents/Library/LaunchAgents/com.cozysoc.controller.plist` | the agent the app registers, from `macos/CozySOCApp/Bundle/LaunchAgents` |
| `Contents/Resources/ui/dist` | the built UI, only when `UI_DIST` is given |
| `Contents/Info.plist` | from `macos/CozySOCApp/Bundle/Info.plist` |

`DEST` must be named `Cozy SOC.app` and must not exist. The script refuses an
executable that is not arm64-only, assembles in a temporary directory beside
`DEST`, and moves the bundle into place only after signing succeeds.

The script always signs ad hoc: first `cozysoc` with the fixed identifier
`com.cozysoc.controller.cozysoc` (codesign would otherwise use the file name),
then the app, which seals it. It then runs `codesign --verify --strict --deep`.
There is no hardened runtime, secure timestamp or developer identity. It uses
`xcrun` so that Xcode's Swift compiler, which matches the macOS SDK, is used even
when another Swift toolchain comes first on `PATH`.

The app targets macOS 13 on Apple Silicon. `LSUIElement` keeps it out of the
Dock. Launching it registers nothing.

### Bundle identifier

The app keeps the bundle identifier `com.cozysoc.controller`, which equals the
launchd label, as the developer bundle's app does. Labels and bundle identifiers
are separate namespaces, so the equality is harmless. Under
[TN3179](https://developer.apple.com/documentation/technotes/tn3179-understanding-local-network-privacy)
the app is the agent's responsible code, and the agent's
`AssociatedBundleIdentifiers` names that identifier. Keeping it means both
install paths name the same app identity in Local Network privacy and Login
Items, and the developer `service install` path needs no change. A separate
identifier would need both plists to change together and would gain nothing.

## Menu

- **Open Cozy SOC.** Starts `Contents/MacOS/cozysoc web` as a child process,
  adding `--ui-dir Contents/Resources/ui/dist` when the bundle has a UI. It reads
  the child's standard output until the line
  `cozysoc web ready: http://127.0.0.1:PORT/#bootstrap=TOKEN` and opens that URL
  in the default browser. The line is accepted only as a loopback `http` URL
  with a port, path `/`, no query or user and a 43-character bootstrap value;
  partial lines are buffered, a line over 4 KiB is discarded, and nothing else
  is opened. The URL is never logged. If the child exits or prints nothing
  within 20 seconds, the app shows the last line of its standard error.
  - While that child runs, choosing the item again opens its origin without the
    one-time value, which the browser has already used; the browser's session
    cookie still applies. Holding Option shows **Open Cozy SOC in a New
    Session**, which stops the child and starts a new one, for a browser that
    has lost its session.
  - Quitting the app stops the child (SIGTERM, then SIGKILL after 2 seconds).
    The controller is not affected. If the app is killed instead of quitting,
    the child keeps running until it is stopped by hand.
- **Background service.** Shows the registration status from
  `SMAppService.status`, with the actions available for it:

  | Status | Shown as | Actions |
  | --- | --- | --- |
  | `enabled` | On | Turn Off |
  | `notRegistered` | Off | Turn On |
  | `notFound` | Off (macOS also reports this for an agent never registered) | Turn On |
  | `requiresApproval` | Needs approval | Open Login Items Settings, Turn Off |
  | a later, unknown status | Unknown status | Open Login Items Settings |

  When `~/Library/LaunchAgents/com.cozysoc.controller.plist` exists, the menu
  also says a developer service is installed. This is registration status only,
  not network coverage.
- **Check for Updates…** A marked placeholder in the source; there is no menu
  item and no updater.
- **Uninstall…** See [Uninstall](#uninstall).
- **Quit Cozy SOC.**

## Turning the service on

The app registers `SMAppService.agent(plistName: "com.cozysoc.controller.plist")`
only when the person chooses **Turn On**. In order:

1. **Version check.** It runs `Contents/MacOS/cozysoc version` and compares the
   result with the app's `CFBundleShortVersionString` and `CFBundleVersion`.
   It refuses, registering nothing, on any mismatch:
   - A **developer build** has neither key in the app (or has them set to
     `dev`), and its controller prints `cozysoc dev`. A developer app with a
     developer controller is treated as a match, because neither carries a
     version to compare.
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
   may not be readable. Declining changes nothing. A path that is not a regular
   file is refused. When the person agrees:
   1. `launchctl bootout gui/<uid>/com.cozysoc.controller`;
   2. `launchctl print` until launchd no longer reports the job, for up to 30
      seconds;
   3. the plist is removed;
   4. the agent is registered.

   If a step fails, later steps do not run and the app says what remains: still
   registered (bootout), possibly still running with its plist in place (stop
   not confirmed), stopped but loaded again at next login (plist not removed),
   or nothing registered at all with the data kept (registration failed).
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

## The embedded agent

`Bundle/LaunchAgents/com.cozysoc.controller.plist` is checked in and fixed when
the app is signed:

- `Label` `com.cozysoc.controller`;
- `BundleProgram` `Contents/MacOS/cozysoc`;
- `ProgramArguments` `cozysoc serve --launchd`, with no per-user paths;
- `AssociatedBundleIdentifiers` `com.cozysoc.controller`;
- `RunAtLoad`, `KeepAlive`, a 10-second `ThrottleInterval`, `Umask` 63 (077) and
  `/dev/null` for standard output and error, as the developer definition has.

The controller is expected to use its default state directory,
`~/Library/Application Support/cozysoc`, and log directory,
`~/Library/Logs/cozysoc`. The app assumes these paths when it describes what
stays and prints the erase command.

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
   '/Applications/Cozy SOC.app/Contents/MacOS/cozysoc' service erase-data --state-dir '/Users/NAME/Library/Application Support/cozysoc'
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
`SMAppService`, `launchctl`, the developer plist and `cozysoc version`; the tests
use fakes and never touch launchd or the Login Items database. They cover the
URL parser, the status-to-menu mapping, the version check, each migration step
(refusal, success and failure at every step), Turn Off, the uninstall report and
the checked-in plists.

CI runs those tests and the assembly script on both native macOS runners. It
registers nothing.

Not covered by automated tests: the AppKit menu, the `WebSession` child
process, the real `SMAppService` and `launchctl` adapters, approval in Login
Items, and Local Network attribution through the app. None of the reference-Mac
evidence ADR 0012 requires exists yet, and no
[gate status](../architecture/v0.1-gate-status.md) changes.

## Pending integration

The controller changes for running from a fixed plist are being made separately.
Integrating the two needs:

1. **Launchd mode.** `--launchd` in the embedded plist stands for the
   controller's flag for running under launchd with no per-user arguments. If
   the flag has another name, change the plist and `BundlePlistTests`. That mode
   must use the default state and log paths above and read the check opt-ins
   from stored settings.
2. **Versions.** `cozysoc version` must print a release version and build number
   in one of the accepted shapes above, and a developer build must keep printing
   `cozysoc dev`. The release `Info.plist` must carry the same
   `CFBundleShortVersionString` and `CFBundleVersion`.
3. **One `Info.plist`.** The app's `Info.plist` names `Cozy SOC` as
   `CFBundleExecutable`. `cozysoc service install` requires the bundle's
   `Info.plist` to equal the embedded `cmd/cozysoc/macos/Info.plist`, which names
   `cozysoc`, so today it refuses a menu-app bundle. Keep one template in
   `cmd/cozysoc/macos/Info.plist` with the menu app's keys and the version
   keys, have `make-macos-menu-app.sh` copy it instead of
   `macos/CozySOCApp/Bundle/Info.plist`, and update the Go test that pins it.
4. **Signing.** Move the ad hoc signing here into the hardened-runtime signing
   of `make-macos-app.sh`, inside-out: `cozysoc` with a fixed identifier, then
   the app. The identifier is part of what Keychain access depends on across
   releases, so fix it before the first signed release.
5. **Developer bundle.** In `build-dev-bundle.sh`, replace the
   `make-macos-app.sh` call with
   `bash scripts/make-macos-menu-app.sh "$stage/Cozy SOC.app" "$stage/cozysoc" ui/dist`
   after the UI build. The Mac that builds the bundle then needs Xcode. The SBOM
   and notices need an entry for the Swift executable, which uses only Apple
   system frameworks. The launchd lifecycle test in CI may then use this script
   too.
6. **Running controller version.** ADR 0012 §4 has the app check, at launch,
   that the running controller matches its version and ask it to restart. That
   uses the controller's restart method and is not built here.
