# Unified `cozysoc` command surface

Issue #84 tracks consolidation of Cozy SOC's user-facing command surface under one executable while preserving independent production process lifetimes.

Current modes:

- `cozysoc serve` — independently managed controller process; `serve --launchd` runs it from a fixed macOS launchd definition with the default log file, stored check opt-ins and a restart when its executable is replaced, described in the [service guide](service.md#running-from-a-fixed-launchd-definition);
- `cozysoc version` — this executable's version and build channel, without contacting a controller: the version stamped at link time, with its build number, or the module version or `dev` when unstamped; a build `scripts/release-macos.sh` made for publishing (not a dry run) reports the release channel, and every other build reports itself as an unsigned developer build;
- `cozysoc status`, `health`, `capabilities`, `devices`, `networks`, `coverage`, and capability-specific typed commands — local authenticated CLI access;
- `cozysoc web` — separate authenticated loopback UI process backed by the controller's protected UDS client;
- `cozysoc service install`, `status`, `uninstall` and `erase-data` — macOS-only registration of `cozysoc serve` as a per-user launchd agent, described in the [service guide](service.md);
- `cozysoc automatic-checks status`, `on` and `off` — macOS-only standing approval for the gateway check, and optionally one saved resolver check, every 15 minutes, described in [automatic checks](automatic-checks.md); `on` asks for a typed approval in a foreground terminal;
- `cozysoc backup export FILE` — writes device labels and saved checks to a new private file, and `cozysoc backup restore [--apply] FILE` — previews restoring them, and with `--apply` asks for the typed word `restore` in a foreground terminal (macOS only; there is no `--yes`) before writing them in one transaction; both are described in [backup](backup.md);
- `cozysoc device delete [--apply] DEVICE_ID` — previews deleting a device with the evidence that identifies it, and with `--apply` asks for the typed word `delete` in a foreground terminal (macOS only; there is no `--yes`) before accepting it; `cozysoc device deletions` shows pending, stuck and completed deletions; both are described in [device deletion](device-deletion.md);
- `cozysoc storage retention` — shows the standard retention duration, any change being applied and why the other classes are fixed, and `cozysoc storage retention set [--apply] standard DAYS` — previews changing it to a preset, and with `--apply` asks for the number of days, typed in a foreground terminal (macOS only; there is no `--yes`), before applying it; both are described in [retention settings](retention-settings.md);
- `cozysoc controller checks` — shows the stored opt-ins for the gateway, resolver and HTTPS checks and which are available in the running controller, `cozysoc controller checks set gateway|resolver|https on|off` — stores the user's choice for the next start, and `cozysoc controller restart` — stops the controller cleanly so launchd starts it again; all three are described in the [service guide](service.md#check-opt-ins); and
- `cozysoc dev` — **development-only** orchestration for the controller + web experience.

The native external-router candidate uses `cozysoc opnsense-connect --endpoint
https://PRIVATE_IP[:PORT] [--trust-pem-file PATH]`, `opnsense-status`, and
`opnsense-disconnect`, and `opnsense-collect ENROLLED_SCOPE_ID`. Connect,
disconnect and collect require a normal-user foreground
macOS terminal and explicit typed approval. The API key and secret are read
with terminal echo disabled, never supplied on the command line. An optional
PEM must be an explicitly chosen regular file; its SHA-256 is shown for
independent review. Setup and status read the exact OPNsense 26.7.4 version
endpoint only. Collection separately approves one scoped ARP/NDP read, stores
only in-scope router reports for ephemeral retention, and returns counts.
These commands do not change the router.
The [OPNsense boundary](opnsense-readonly.md) records the remaining lab gates.

`cozysoc dev` first validates the same loopback/UI inputs required by `cozysoc web`. It then checks the configured state directory for a healthy authenticated controller. If one already exists, dev reuses it and never starts, stops, or rotates that controller. If none is available, dev starts the **same `cozysoc` executable with the fixed `serve --state-dir ...` subcommand**, waits for the authenticated UDS status to report the child PID, and treats only that child as temporary dev-owned state.

When dev exits, it stops only a temporary controller that it started itself. A pre-existing service continues with the same PID and controller session secret. Web startup failure also cleans up a dev-owned controller rather than leaving an accidental background service behind.

The self-spawn is a fixed internal orchestration path, not a generic process-execution API: users cannot supply another executable, subcommand, or arbitrary argv through `dev`. Nothing about this development helper grants process authority to React or the browser.

Production lifecycle evidence must continue to exercise the independently service-managed `cozysoc serve` path, which on macOS is the agent that `cozysoc service install` registers. A successful `cozysoc dev` run is intentionally **not** proof that monitoring survives UI exit, login-session exit, or reboot.

The single executable is a packaging and operator-experience choice, not a collapse of trust or lifecycle boundaries.
