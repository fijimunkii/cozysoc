# macOS controller service

`cozysoc service` registers the controller as a **per-user launchd agent** so that
launchd, not a terminal or the UI, owns its lifetime. It is the developer
registration path; the notarized [menu-bar app](macos-app.md) registers the
same agent through `SMAppService`. `service install` is an **unsigned developer path**: it is not a signed
installer, does not authenticate the executable's publisher and is not a
platform support claim. Issue #28 owns installers, signing and updates.

The app-bundled `SMAppService` path in
[ADR 0006](../adr/0006-reference-platforms-and-service-lifecycle.md) is the one
the signed, notarized app uses: its menu-bar app registers the controller (see
[macOS app](macos-app.md) and [Releases](release.md)).

## Commands

```bash
cozysoc service install [--state-dir PATH]
cozysoc service status [--state-dir PATH]
cozysoc service uninstall
cozysoc service erase-data --state-dir PATH [--logs] [--leave-keychain-items]
```

All three are macOS-only, refuse to run as root and act only on the fixed label
`com.cozysoc.controller` in the calling user's `gui/<uid>` launchd domain. Other
platforms return an explicit unsupported error.

### Install

Install writes `~/Library/LaunchAgents/com.cozysoc.controller.plist` (mode 0600)
and bootstraps it. The definition runs exactly:

```text
<executable> serve --state-dir <state directory> --log-file <log file> \
  --experimental-gateway-checks --experimental-resolver-checks --experimental-https-checks
```

- `<executable>` is the copy inside `Cozy SOC.app` when there is one (see
  [Local Network access](#local-network-access)), otherwise this `cozysoc`
  executable. It is referenced **in place**; nothing is copied. Moving or
  deleting it breaks the service until `service install` is run again from the
  new location.
- The state directory defaults to the same directory the other commands use.
- The three flags make the gateway, resolver and HTTPS checks available in the
  installed controller, and its first run with them stores them as
  [check opt-ins](#check-opt-ins). They send nothing by themselves: each check runs only after its own
  one-shot approval in the browser or Terminal, as described in
  [network quality](network-quality.md), or under the standing approval of
  [automatic checks](automatic-checks.md) if the user turns them on.
- The definition does not pass `--launchd`, so a developer install keeps the
  explicit paths above and does not [restart itself](#restart-when-the-executable-is-replaced)
  when its executable changes.
- `RunAtLoad` and `KeepAlive` are set with a 10-second `ThrottleInterval`:
  launchd starts the controller at login and restarts it whenever it exits, at
  most once per 10 seconds.
- The controller writes its structured log to
  `~/Library/Logs/cozysoc/controller.log` itself (mode 0600, directory 0700).
  When the file would pass 4 MiB it becomes `controller.log.1`, replacing the
  previous one, so the log holds at most about 8 MiB.
- A fatal Go trace is written to `controller.crash.log` beside it. The file is
  recreated at each start; a non-empty one from the previous run is kept as
  `controller.crash.log.1`.
- launchd discards stdout and stderr (`/dev/null`). When the controller exits
  with an error it records the reason in the structured log as `controller_exit`.
  A failure before the log file opens is not recorded anywhere.

Install refuses, and registers nothing, when:

- it runs as root;
- the executable is not a regular executable file, is owned by another user, or
  is group- or world-writable;
- a `Cozy SOC.app` is present but its directories, its `Info.plist`, its main
  executable (`Contents/MacOS/Cozy SOC`), or the nested
  `Contents/Helpers/Cozy SOC Controller.app` with its directories, `Info.plist`
  and main executable `cozysoc` are missing, are symlinks, are owned by another
  user or are group- or world-writable; either `Info.plist` differs from the
  one this build renders for it (see [Versions](#versions)); or the nested
  `cozysoc` does not have the same Mach-O build UUID as the `cozysoc` running
  install;
- a directory above the executable is not owned by the user or root, or is
  group- or world-writable without being a root-owned sticky directory, so
  someone else could replace the program before launchd starts it; or an
  access control entry on the executable, the app or a directory above them
  lets another account write, delete, rename or take it over (an inherited
  entry naming the user counts as another account, because `ls` output cannot
  tell the two apart); or one of them is on a volume set to ignore ownership;
- the executable is inside an app bundle (a directory whose name ends in
  `.app`) but is not the controller nested at
  `Cozy SOC.app/Contents/Helpers/Cozy SOC Controller.app/Contents/MacOS/cozysoc`,
  for example the `Cozy SOC.app/Contents/MacOS/cozysoc` of an earlier
  developer bundle. macOS would deny such a service Local Network access, so
  install says to rebuild the bundle instead of registering a service without
  an app;
- the executable is inside the temporary directory, as with `go run`;
- a controller already answers for that state directory and launchd does not
  manage it; or
- launchd rejects the bootstrap. The definition is removed again in that case.

After bootstrap, install waits up to 20 seconds for the controller to answer on
its authenticated local socket and compares its PID with the PID launchd
reports. If the controller does not answer, the command fails but leaves the
agent registered, because launchd keeps retrying; the message names the log and
the uninstall command.

Running install again replaces the existing registration: the old job is
unloaded and confirmed gone before the new definition is loaded. A definition
from a build that did not enable the checks is still recognized, and `service
status` says the checks are not enabled until install runs again. Any other
format is reported as unrecognized; running install again replaces it.

### Local Network access

macOS lets a per-user launchd agent reach devices on the local network only
with the user's Local Network permission, and it can ask for and remember that
permission only for an app that LaunchServices knows
([TN3179](https://developer.apple.com/documentation/technotes/tn3179-understanding-local-network-privacy)).
Until then, on macOS 15 and later, traffic to the gateway or a local resolver
fails with `EHOSTUNREACH` ("no route to host"), while traffic to the internet
still works. Apple exempts traffic to the Mac's configured DNS server when it
is on the local network, so a resolver check of that server can pass without
the permission. Apple documents command-line tools run from Terminal as exempt, which
is why the same checks pass when `serve` is started from Terminal.

Local Network privacy keys the permission on the responsible app's code
signature and main executable. A controller that runs as a second executable
of an app whose main executable is something else is denied: the first gateway
check fails with `EHOSTUNREACH` and macOS shows no prompt. The controller
therefore runs as the main executable of its own app,
`com.cozysoc.controller`.

On macOS, `scripts/build-dev-bundle.sh` therefore adds `Cozy SOC.app` next to
`cozysoc`, built by `scripts/make-macos-app.sh` (layout in [macOS menu-bar
app](macos-app.md#bundle-layout)); building it needs Xcode. Its main executable
is the [menu-bar app](macos-app.md), `Contents/MacOS/Cozy SOC`, under the bundle
identifier `com.cozysoc.app`. It nests the controller app,
`Contents/Helpers/Cozy SOC Controller.app`, whose main executable is a copy of
`cozysoc` and whose `Info.plist` is rendered from
`cmd/cozysoc/macos/Controller-Info.plist.template` (bundle identifier
`com.cozysoc.controller`, main executable `cozysoc`, `LSUIElement`, a Local
Network usage description, macOS 13.0 as the minimum and the build's
[version](#versions)). The outer app's `Info.plist` is rendered from
`cmd/cozysoc/macos/App-Info.plist.template`. The outer app also holds the
embedded agent definition and the UI. Signing the bundle rewrites only the
copy's code signature, so the two `cozysoc` executables share their Mach-O
build UUID (`LC_UUID`), which is also what Local Network privacy keys on, and
the top-level one keeps a signature that verifies on its own.

Install finds the app from the executable's path: when the executable is
`Cozy SOC.app/Contents/Helpers/Cozy SOC Controller.app/Contents/MacOS/cozysoc`,
the app around it; otherwise a `Cozy SOC.app` in the same directory, whose
nested `cozysoc` must have the same build UUID. Either way it checks both apps
as listed above, including the menu-bar executable it does not run. When
install finds that app, it:

1. runs the controller app's `cozysoc`, so the program launchd starts is the
   main executable of `com.cozysoc.controller`;
2. sets `AssociatedBundleIdentifiers` to `com.cozysoc.controller`, so macOS
   attributes the agent's traffic to the controller app (TN3179 asks for this
   key on a launchd agent not installed with `SMAppService`); and
3. after writing the definition and before bootstrapping it, registers the
   outer app and then the controller app with LaunchServices
   (`lsregister -f`). Registering the outer app again replaces a record an
   earlier build left that gave it the controller's bundle identifier (see
   [Upgrading from an earlier developer bundle](#upgrading-from-an-earlier-developer-bundle)).
   A refusal before that point leaves LaunchServices untouched.

This is the relationship every developer build had before the menu-bar app
existed, when `com.cozysoc.controller` was the whole app and `cozysoc` its main
executable, and those builds kept their Local Network access across rebuilds
and reinstalls. With this nested layout the developer `service install` path
was confirmed on the reference Mac on 2026-12-05: the installed service's first
automatic gateway check got three of three replies. Registration through
`SMAppService` from the notarized menu-bar app ([ADR 0012
§2](../adr/0012-macos-installer-and-updates.md#2-service-registration)) was
confirmed there on 2026-12-06, replacing that developer service: the service it
registered kept Local Network access with no new prompt (see the
[gate status](../architecture/v0.1-gate-status.md)). The first check that
reaches the local network is expected to make macOS ask whether Cozy SOC may
find and connect to devices on your local network, unless it already has a
choice for the controller app. The attempt that raised the prompt fails; choose **Allow** and run the check again. After **Don't
Allow**, macOS does not ask again; turn Cozy SOC on in System Settings > Privacy
& Security > Local Network, where the choice can also be changed later. macOS identifies the
app by its code signature, and an ad-hoc signature changes with every build,
so a newly installed developer build may need to be allowed again. To keep the
permission across rebuilds, build with `COZYSOC_CODESIGN_IDENTITY` set to a
code-signing identity in your keychain (for example a Developer ID Application
or Apple Development identity listed by `security find-identity -v -p
codesigning`); `make-macos-app.sh` then signs the controller app and then the
outer app with it instead of ad-hoc, with the hardened runtime
(`--options runtime`) and a secure timestamp, which notarization needs. The timestamp comes from Apple's timestamp service, so
signing with an identity needs network access; the ad-hoc path does not. It adds no entitlements. `BUILD-INFO.txt` records
the signature kind, whether the hardened runtime and a secure timestamp were
used, and each signature's identifier, read back from the signatures; an
ad-hoc build has neither. A named identity is still a local developer
signature, not the project's release signing, which
[ADR 0012](../adr/0012-macos-installer-and-updates.md) describes. If
LaunchServices registration fails, install still registers the service and
says that local network traffic may be blocked.

#### Upgrading from an earlier developer bundle

Developer bundles built while the menu-bar app was the main executable of
`com.cozysoc.controller` (#310 and #311) differ from the current layout in
three ways:

- **The outer app's bundle identifier** changed from `com.cozysoc.controller`
  to `com.cozysoc.app`; `com.cozysoc.controller` is now only the nested
  controller app's. Install registers both apps with LaunchServices again, so
  a stale record for the old outer app is replaced. If you turned the service
  on from such a build's menu-bar app, System Settings > General > Login Items
  & Extensions (Login Items on macOS 13 and 14) may still list a Cozy SOC item
  under **Allow in the Background** for the old app. Turn it off there and
  move the old app to the Trash.
- **The controller's signing identifier** returns to `com.cozysoc.controller`,
  as the main executable of the controller app, which is what developer builds
  used before the menu-bar app existed. #311's builds signed the controller as
  `com.cozysoc.controller.cozysoc`. Keychain items that an identity-signed
  build with that identifier created may become unreadable to a newer build,
  or macOS may prompt for access to them; re-enter those integration
  credentials if that happens. Ad-hoc installs, the default, are unaffected:
  their signature already changed with every build.
- **The controller's path** moved from `Cozy SOC.app/Contents/MacOS/cozysoc`
  to the nested controller app. Install refuses the old path; a definition
  installed from it is reported as unrecognized, and running install from the
  new bundle replaces it.

Without the app (for example, a `go build` executable, or a bundle built on
another platform), install still enables the checks but warns that macOS 15
and later can block their local network traffic.

### Status

Status reports three separate facts: whether the definition file exists and is
the one this command writes, whether launchd has the job loaded and with which
PID, and whether a controller answers for the state directory and whether its
PID is the launchd one. A controller started by hand is reported as **not
confirmed** as the launchd-managed process. It also says whether the definition
enables the checks and whether it runs from `Cozy SOC.app`.

`launchctl print` output is not a stable interface. If its PID line cannot be
read, status and install say that no PID was reported and do not claim a match.

Status describes service lifetime only. It is not network coverage; use
`cozysoc coverage`.

### Uninstall

Uninstall unloads the job, waits up to 30 seconds for launchd to confirm it is
gone, and only then removes the definition file. If launchd does not confirm,
the command fails and leaves the definition in place so it can be run again.

It removes only the registration. It keeps the state directory, the executable,
the log directory and any integration credentials in the login keychain, prints
their locations, and prints the `erase-data` command for that state directory.
It also says that adding `--logs` deletes the service logs, which hold the
history of every state directory the service has run with.
It names the directory only when the controller answering there was the
process launchd reported for the job, resolving a symlink to the directory it
points to, since `erase-data` refuses symlinks. Otherwise, for example when the job was
already stopped by an interrupted uninstall, it shows the directory the
definition names, asks you to check that it is the one you used, and leaves it
out of the printed command.
It does not contact or change connected AdGuard Home or OPNsense systems.
Running it with nothing registered changes nothing.

### Erase data

`erase-data` deletes a stopped controller's data: device history and labels,
network enrollment, saved check settings and results, DNS query records read
from AdGuard Home, and audit records. It runs only when no service is
registered, so run `uninstall` first; launchd then cannot start a controller
during it. `--state-dir` is required and may not be empty: a deletion never
falls back to the default directory.

It deletes only the names a controller creates in that directory
(`config.json`, `cozysoc.db` and its SQLite `-journal`, `-wal` and `-shm`
files, `controller.auth`, `controller.sock`, and `.config-DIGITS.tmp` /
`.controller-auth-DIGITS.tmp` temporary files), with `config.json` last, then
the directory if nothing else is left in it. It deletes a name only when the
directory lists exactly that name, and only as the kind of file a controller
creates: a socket for `controller.sock`, a regular file otherwise. It refuses,
changing nothing, when the state or log directory holds a file that the volume
treats as one of these names under another spelling, such as `Config.json` or
`Controller.log` on a case-insensitive volume: it checks whether each name
resolves to a file the directory does not list under exactly that name. Anything else is kept and listed.
It does not touch the executable.

The service log files (`controller.log`, `controller.crash.log` and their `.1`
generations) are shared by every controller run with the service's log path, so
they are deleted only with `--logs`, which the command uninstall prints leaves
out.
Without it, the output names the log files to delete by hand if they belong to
this controller, since the state directory is gone by then.
With `--logs` it deletes those that exist when it starts and that it locks; a
log file a controller creates or rotates while the command runs is left alone
and named in the output. It keeps the log directory, which an install running at
the same time may have just prepared, and refuses if its own output or errors
go to one of those log files.

If it refuses after printing the Keychain list, the error says to ignore that
list, and if it stops partway before deleting `config.json`, to keep those items
until a rerun finishes, since the configuration still uses them. The rerun
command it prints keeps the options it was given.

Every controller holds a shared lock on each log file it has open. A
controller that starts while an erase holds the log files waits for it, up to 10
seconds before it gives up with an error, and opens a new file if its log was
deleted meanwhile. A controller stopped while it waits does not go on to create
its state directory.

It first takes the [state-directory lock](controller.md) that every controller
holds while it runs, so no controller is running in the directory or can start
there while it deletes, and makes every check through the directories it opened.
It refuses, and changes nothing, when:

- a service is still registered;
- `--state-dir` contains `..`, which is resolved before any symlink in the path
  is followed and so can name a different directory;
- a controller answers for the directory, or holds its lock without answering,
  such as one still starting or stopping;
- the state or log directory is not a directory owned by the user (a symlink is
  refused), or changes while it is checked;
- `config.json` is a symlink, is not a regular file, or is not a valid Cozy SOC
  configuration by the controller's own strict rules;
- the directory has no `config.json` and is not empty, such as a parent of the
  state directory given by mistake;
- the directory has a `config.json` but neither `cozysoc.db` nor the marker of
  an erase that stopped partway, since a matching `config.json` alone could be
  another tool's file;
- an AdGuard Home or OPNsense connection still has a saved credential. Deleting
  the configuration would leave that Keychain item behind. The message says how
  to remove it: start a controller for the directory with `cozysoc serve`, run
  `cozysoc adguard-disconnect` or `cozysoc opnsense-disconnect` with the same
  `--state-dir`, stop the controller, and erase again. If the controller cannot
  start, for example because its database is damaged, `--leave-keychain-items`
  erases anyway. Before it deletes anything it names each item left behind by
  its Keychain name, `com.cozysoc.credentials.v1`, and its exact account, which
  only `config.json` records; delete only those accounts in Keychain Access,
  since other installations use the same name. A copy of the state directory
  that is still in use shares the same accounts, so keep them for it; the same
  applies to disconnecting from the old directory. If the deletion stops partway,
  the printed retry command keeps the option; or
- the command is interrupted before it deletes anything.

Before deleting anything it writes a marker, `.cozysoc-erase-in-progress`, into
the state directory. It deletes the log files first, then the controller's
files with `config.json` and the marker last, so if it stops partway the marker
is still there and running the command again finishes the job, even after the
database or `config.json` is gone and other files such as Finder's `.DS_Store`
remain.
The one exception is a deletion that removed every file but not the directory:
an empty directory is accepted and removed, and nothing else is touched. A
missing state directory is refused, since it usually means a mistyped path (a
quoted `~` is not expanded by the shell), and so is the service log directory
given as the state directory, with or without `--logs`. Just before deleting anything, after anything that
can block such as writing the Keychain notice, it checks again that no service is
registered and that it was not interrupted, and changes nothing otherwise.
If a service is registered in the instant after that check, its controller can
go on writing to a deleted log file, so its log is lost until that controller
restarts and creates a new one.

Known limits: a controller from a version before the state-directory lock does
not hold it, so stop any such controller before erasing. A controller locks its
state directory by path and then opens its files by path, so if the directory is
renamed and replaced during the controller's startup, the controller can be
using a directory it has not locked. The files are deleted normally. This is
not a secure erase, and backups such as Time Machine may still hold copies.

## Versions

`cozysoc version` prints the version stamped at link time with
`-ldflags "-X main.version=MAJOR.MINOR.PATCH -X main.buildNumber=N"`, for
example `cozysoc 1.2.3 (build 42)`. An unstamped build, or one whose stamp is not
in that form, reports the Go module version or `dev`, as before. The controller
reports the same version in its status. It reports the release build channel
only when the build also carries `-X main.buildChannel=release` with a valid
version and build number, which `scripts/build-dev-bundle.sh` adds for
`COZYSOC_BUILD_CHANNEL=release` (set by `scripts/release-macos.sh`, except in a
dry run); every other build reports the developer channel. The channel is a
label, not a signature.

`scripts/build-dev-bundle.sh` stamps the build when `COZYSOC_VERSION`
(`MAJOR.MINOR.PATCH` without leading zeros) and `COZYSOC_BUILD_NUMBER` (a positive
integer) are both set, refuses other values and a partial stamp (one set without
the other), and records both in `BUILD-INFO.txt` (`unstamped` when unset). `scripts/make-macos-app.sh` reads the same variables
and fills them into both apps' `Info.plist`s as `CFBundleShortVersionString` and
`CFBundleVersion`, or `0.0.0` and `0` when they are unset. The menu-bar app
compares the same keys with `cozysoc version` before it registers the service,
and treats `0.0.0` and `0` as an unstamped developer build.

Install compares each app's `Info.plist` byte for byte with its own template
(`Controller-Info.plist.template` for the controller app,
`App-Info.plist.template` for the outer app) filled with the installing
executable's own stamped version and build number; the controller embeds both
templates. Both renderers replace two placeholders, each present exactly once,
with values of digits and dots only, so they produce the same bytes. An app
built with different values from its executable, an unstamped executable
beside a stamped app, or either `Info.plist` in the other's place, is refused.

## Running from a fixed launchd definition

[ADR 0012](../adr/0012-macos-installer-and-updates.md) has the app carry a
launchd definition that is fixed when the app is signed, so it cannot name
per-user paths or options. `cozysoc serve --launchd` runs from such a definition:

- **State directory.** Without `--state-dir` it uses the default directory, as
  every command does.
- **Log.** Without `--log-file` it writes the [service log](#install) to
  `~/Library/Logs/cozysoc/controller.log`, creating the directory with mode 0700.
  Without `--launchd`, `serve` keeps logging to stderr unless `--log-file` is
  given.
- **Checks.** The [check opt-ins](#check-opt-ins) come from storage.
- **Updates.** It [restarts itself](#restart-when-the-executable-is-replaced)
  when its executable is replaced.

`--launchd` is accepted only on macOS. The controller does not guess that it
runs under launchd from its environment. `cozysoc service install` does not pass
the flag.

### Check opt-ins

The gateway, resolver and HTTPS checks are each available in a run only when
that check is opted in. An opt-in sends nothing by itself; every check still
needs its own approval, or the standing approval of automatic checks.

The opt-ins are stored in the controller's database (storage schema 11, table
`check_opt_ins`), one row per check that has been chosen:

1. A check's `--experimental-*-checks` flag always makes it available for that
   run.
2. The first run with a flag also stores that check as on, as chosen by a serve
   flag, when nothing is stored for it yet. Existing developer installs, whose
   definitions pass all three flags, therefore keep the checks when they move to
   a definition without flags.
3. Otherwise the stored choice applies. A check with nothing stored is off.
4. `cozysoc controller checks set CHECK on|off` stores the local user's choice.
   A flag never replaces it, but still makes the check available for the runs
   it is passed to, so a `service install` definition keeps all three checks
   available. Each run in which a flag makes available a check the user stored
   as off writes a `check-opt-in-override` audit event naming the check, and
   logs `check_opt_ins_loaded` with the number of such overrides.

The stored opt-ins belong to the state directory, not to one launch path: every
controller started on it uses them, including plain `serve` and `cozysoc dev`,
which pass no flags. After the service has stored them, a `cozysoc dev`
controller on the same state directory therefore has the checks available, and
if [automatic checks](automatic-checks.md) are on it runs their cycles under the
standing approval. Turn a check off with `cozysoc controller checks set CHECK
off` to stop that.

Availability is fixed when the controller starts. A stored change applies at
the next start; under launchd, `cozysoc controller restart` starts it again
now. Every stored change writes a `check-opt-in` audit event with the check, the
previous and new value and the source. On platforms other than macOS nothing is
stored from flags (they are refused), stored opt-ins are ignored, and turning a
check on is refused.

```bash
cozysoc controller checks [--state-dir PATH]
cozysoc controller checks set [--state-dir PATH] gateway|resolver|https on|off
```

`checks` shows, for each check, the stored choice and who made it, and whether
it is available in this run and whether that run was started with its flag.
Both use the verified-peer native methods `controller.check-opt-ins` and
`controller.check-opt-in-set`.

### Restart when the executable is replaced

macOS keeps a running process alive when the file behind it is replaced, so
after an update the old build would keep running. Under `--launchd` the
controller records the Mach-O build UUID (`LC_UUID`) of the executable at its
own path when it starts, and reads that path again every minute. When it holds
a different build that reads the same again 10 seconds later, with the same
size and modification time, the controller logs `controller_executable_replaced`
and `controller_restart_starting` with reason `executable-replaced`, shuts down
exactly as on `SIGTERM`, and exits 0. The definition's unconditional
`KeepAlive` makes launchd start the new build from the same path, within its
10-second `ThrottleInterval`.

The watch never stops the controller for:

- the same build, including one that was signed again, which keeps its build
  UUID;
- a path that is missing, is not a regular executable file, or is not a Mach-O
  file with a build UUID, since launchd could not start it; or
- a run without `--launchd`, such as `serve` from Terminal, `cozysoc dev` or a
  `service install` definition.

If the executable cannot be identified when the controller starts, it logs
`executable_watch_unavailable` and runs without the watch. A file replaced
between the process starting and that first read is not noticed. The log lines
carry no paths or identifiers.

### Restarting the controller

```bash
cozysoc controller restart [--state-dir PATH]
```

This calls the verified-peer native method `controller.restart`, which takes an
empty object. The controller answers first, then shuts down cleanly and exits
0, so launchd starts it again; a controller started by hand stays stopped. The
first request returns `stopping`; a request while it stops returns
`already-stopping` and changes nothing. The log records the number of requests
and a fixed reason. The menu-bar app runs it at launch when the running
controller's version differs from its bundled one, as after an update (see
[After an update](macos-app.md#after-an-update)).

## What the agent does not provide

- **No pre-login or boot-time monitoring.** A per-user agent starts at login. A
  Mac waiting at the login window after a reboot runs no controller.
- **No monitoring during sleep.** The controller records the gap; it cannot
  observe through it.
- **No privilege.** The controller runs as the logged-in user with the same
  file access it has from a terminal. macOS ties Keychain and Local Network
  permissions to the code signature, so the app's ad-hoc signed copy can be
  asked again for credentials a differently signed build saved.
- **No update, repair or signature check.** Replacing the executable in place
  changes what a `service install` definition runs at its next start. Only a
  `serve --launchd` controller restarts itself for a replaced build, and it
  checks the build UUID, not a signature.

## Authority boundary

The command is CLI-only. The web process and the controller API cannot invoke
it, and it accepts no program, label or argument list from the caller. It runs
the system `/bin/launchctl` directly, without a shell, with the fixed
subcommands `print`, `bootstrap` and `bootout`. A definition file that differs
in any byte from what install writes is reported as unrecognized.

`controller.restart` and the executable watch only stop the controller. They
start, register and run nothing; launchd starts the controller again from the
definition it already holds. The web process has no route to either.

## Recorded check: November 30, 2026

One developer-machine run on an Apple M4 Mac16,13, macOS 27.2.1, with a
disposable state directory and an unsigned local build at main commit `5f7c691`
plus the first version of this command, whose definition let launchd capture
stdout and stderr in one unbounded file:

| Step | Result |
| --- | --- |
| Install | Registered; controller answered as the launchd PID |
| `SIGKILL` after more than 10 s of uptime | New PID answered 0.07 s later |
| `SIGKILL` immediately after that restart | New PID answered 10.10 s later (launchd throttle) |
| Install over a running registration | Replaced; one controller, new PID |
| Uninstall | Job gone from launchd, definition removed, state directory kept |
| Uninstall again | Reported nothing registered, changed nothing |

The second restart is 0.10 s over the 10-second recovery target in the
[resource budgets](../architecture/resource-budgets.md); the budget table
already notes that recovery is subject to service-manager backoff.

Not exercised, and still required by #56: reboot and login, sleep/resume,
network-interface change, registration denied through System Settings, UI
close/reopen against the installed service, resource measurements and a
sustained run. This single run is not that evidence. The CI launchd test opens
and closes a scripted `cozysoc web` process against the installed agent (see
[testing](testing.md)); closing a real browser window is still unrecorded.
