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
cozysoc service uninstall [--delete-data]
```

All three are macOS-only, refuse to run as root and act only on the fixed label
`com.cozysoc.controller` in the calling user's `gui/<uid>` launchd domain. Other
platforms return an explicit unsupported error.

### Install

Install writes `~/Library/LaunchAgents/com.cozysoc.controller.plist` (mode 0600)
and bootstraps it. The definition runs exactly:

```text
<this cozysoc executable> serve --state-dir <state directory> --log-file <log file>
```

- The executable is referenced **in place**; nothing is copied. Moving or deleting
  it breaks the service until `service install` is run again from the new location.
- The state directory defaults to the same directory the other commands use.
- No experimental check flag is passed, so experimental checks stay off.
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
written by a build that used a different format is reported as unrecognized by
`service status`; running install again replaces it.

### Status

Status reports three separate facts: whether the definition file exists and is
the one this command writes, whether launchd has the job loaded and with which
PID, and whether a controller answers for the state directory and whether its
PID is the launchd one. A controller started by hand is reported as **not
confirmed** as the launchd-managed process.

`launchctl print` output is not a stable interface. If its PID line cannot be
read, status and install say that no PID was reported and do not claim a match.

Status describes service lifetime only. It is not network coverage; use
`cozysoc coverage`.

### Uninstall

Uninstall unloads the job, waits up to 30 seconds for launchd to confirm it is
gone, and only then removes the definition file. If launchd does not confirm,
the command fails and leaves the definition in place so it can be run again.

By default it removes only the registration. It keeps the state directory, the executable,
the log directory and any integration credentials in the login keychain, and
prints their locations. It does not contact or change connected AdGuard Home or OPNsense
systems. Running it with nothing registered changes nothing.

`--delete-data` also deletes the controller's data: device history and labels,
network enrollment, saved check settings and results, DNS query records read from
AdGuard Home, and audit records. It deletes only the state directory named in the
registration, and only the names a controller creates there (`config.json`,
`cozysoc.db` and its SQLite `-journal`, `-wal` and `-shm` files,
`controller.auth`, `controller.sock`, and `.config-DIGITS.tmp` /
`.controller-auth-DIGITS.tmp` temporary files), then the directory if nothing
else is left in it. Anything else in that directory is kept and listed. It also
deletes the service logs (`controller.log`, `controller.crash.log` and their
`.1` generations) and the log directory if it is then empty. It keeps the
executable.

Before it changes anything, it refuses, and changes nothing, when:

- the registration's definition cannot be parsed, or its log path is not the
  one install writes;
- the state or log directory is not a directory owned by the user (a symlink is
  refused);
- the state directory's `config.json` is missing, is a symlink, or is not a
  valid Cozy SOC configuration by the controller's own strict rules;
- an AdGuard Home or OPNsense connection still has a saved credential. Deleting
  the configuration would leave that Keychain item behind, so run
  `cozysoc adguard-disconnect` or `cozysoc opnsense-disconnect` first; or
- a controller answers for that directory and launchd does not report it as the
  process it runs, including when launchd reports no process ID.

It then stops the job and takes the [state-directory lock](controller.md) that
every controller holds for its lifetime, so no controller is running in the
directory or can start there while it deletes. A controller that holds the lock
without answering, such as one still starting or shutting down, makes it stop.
Under the lock it checks the configuration again, then deletes through the
directories it opened and checked, so a path swapped for a symlink is not
followed. `config.json` is deleted last. The registration's definition is
removed only after the data is deleted: if anything fails, the controller stays
stopped, the definition is kept and the command can be run again. Until then
launchd starts the controller again at the next login. With nothing registered,
`--delete-data` fails and changes nothing.

The files are deleted normally. This is not a secure erase, and backups such as
Time Machine may still hold copies.

## What the agent does not provide

- **No pre-login or boot-time monitoring.** A per-user agent starts at login. A
  Mac waiting at the login window after a reboot runs no controller.
- **No monitoring during sleep.** The controller records the gap; it cannot
  observe through it.
- **No privilege.** The controller runs as the logged-in user with the same
  access it has from a terminal.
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
