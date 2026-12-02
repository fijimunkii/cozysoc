# macOS controller service

`cozysoc service` registers the controller as a **per-user launchd agent** so that
launchd, not a terminal or the UI, owns its lifetime. It is the v0.1 alpha
registration path and an **unsigned developer path**: it is not a signed
installer, does not authenticate the executable's publisher and is not a
platform support claim. Issue #28 owns installers, signing and updates.

The app-bundled `SMAppService` path in
[ADR 0006](../adr/0006-reference-platforms-and-service-lifecycle.md) needs a
signed bundle, which v0.1 does not have.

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
  installed controller. They send nothing by themselves: each check runs only after its own
  one-shot approval in the browser or Terminal, as described in
  [network quality](network-quality.md), or under the standing approval of
  [automatic checks](automatic-checks.md) if the user turns them on.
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
- a `Cozy SOC.app` is present but its directories, `Info.plist` or executable
  are symlinks, are owned by another user or are group- or world-writable; its
  `Info.plist` differs from the one this build ships; or its executable does not
  have the same Mach-O build UUID as the `cozysoc` running install;
- a directory above the executable is not owned by the user or root, or is
  group- or world-writable without being a root-owned sticky directory, so
  someone else could replace the program before launchd starts it; or an
  access control entry on the executable, the app or a directory above them
  lets another account write, delete, rename or take it over (an inherited
  entry naming the user counts as another account, because `ls` output cannot
  tell the two apart); or one of them is on a volume set to ignore ownership;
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

On macOS, `scripts/build-dev-bundle.sh` therefore adds a minimal `Cozy SOC.app`
next to `cozysoc`. It holds the fixed `Info.plist` from
`cmd/cozysoc/macos/Info.plist` (bundle identifier `com.cozysoc.controller` and a
Local Network usage description) and a copy of the executable, and it is
ad-hoc signed by `scripts/make-macos-app.sh`. Signing the bundle rewrites only
the copy's code signature, so the two executables share their Mach-O build
UUID (`LC_UUID`), which is also what Local Network privacy keys on, and the
top-level one keeps a signature that verifies on its own.

When install finds that app beside the executable (or runs from inside it), it:

1. runs the executable inside the app;
2. sets `AssociatedBundleIdentifiers` to `com.cozysoc.controller`, so macOS
   attributes the agent's traffic to the app; and
3. after writing the definition and before bootstrapping it, registers the app
   with LaunchServices (`lsregister -f`). A refusal before that point leaves
   LaunchServices untouched.

The first check that reaches the local network makes macOS ask whether Cozy SOC
may find and connect to devices on your local network. The attempt that raised
the prompt fails; choose **Allow** and run the check again. After **Don't
Allow**, macOS does not ask again; turn Cozy SOC on in System Settings > Privacy
& Security > Local Network, where the choice can also be changed later. macOS identifies the
app by its code signature, and an ad-hoc signature changes with every build,
so a newly installed developer build may need to be allowed again. To keep the
permission across rebuilds, build with `COZYSOC_CODESIGN_IDENTITY` set to a
code-signing identity in your keychain (for example a Developer ID Application
or Apple Development identity listed by `security find-identity -v -p
codesigning`); `make-macos-app.sh` then signs the app with it instead of
ad-hoc. That is a local developer signature, not the project's release
signing, which #28 still has to decide. If
LaunchServices registration fails, install still registers the service and
says that local network traffic may be blocked.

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
  changes what the service runs at its next start.

## Authority boundary

The command is CLI-only. The web process and the controller API cannot invoke
it, and it accepts no program, label or argument list from the caller. It runs
the system `/bin/launchctl` directly, without a shell, with the fixed
subcommands `print`, `bootstrap` and `bootout`. A definition file that differs
in any byte from what install writes is reported as unrecognized.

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
