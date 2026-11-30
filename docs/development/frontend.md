# Shared frontend and local web surface

Issue #13 owns the first user-facing Cozy SOC experience. ADR 0003 is **Accepted** for a shared TypeScript/React UI. ADR 0004 remains **Proposed** for Tauri v2 and is deferred until after v0.1: the v0.1 alpha interface is this shared UI served to a local browser by `cozysoc web`, with no native renderer privileges.

The [product roadmap](../roadmap.md) specifies one user-facing **`cozysoc` executable with multiple explicit modes**. A single executable does not imply a single process lifetime: production service management owns `cozysoc serve`; closing `cozysoc web` or a future desktop window must not stop that controller process.

## Workspace

The shared UI lives in `ui/` and uses pinned React, TypeScript, Vite, Vitest, Playwright, and axe dependencies with a committed npm lockfile. Normal CI runs type checking, component/unit tests, a production build, a rendered Chromium setup/accessibility journey, and a real-process web/controller E2E in addition to the existing Go/controller gates.

The Vite development server still binds to `127.0.0.1`. It is a frontend developer convenience and is not a Cozy SOC management endpoint.

## `cozysoc web`

`cozysoc web` is a separate, unprivileged local UI process. In this v0.1 slice it:

- binds only to a **literal loopback IP**; wildcard, LAN, hostname, and public bind targets are rejected;
- chooses an ephemeral loopback port by default and prints the resulting authenticated local URL;
- serves built `ui/dist/` assets beside the resolved executable when a sibling `ui/` exists, otherwise `ui/dist` from the working directory; `--ui-dir` explicitly selects another built UI directory;
- exposes only allowlisted browser routes: the one-time `POST /api/session` bootstrap, authenticated session/CSRF metadata, typed reads for status/capabilities/coverage/devices/activity/networks/network quality, narrow enrollment / Device Watch and selected-target settings mutations, and explicitly reviewed one-shot gateway, saved-resolver and saved-HTTPS checks;
- exposes authenticated, parameterless `GET /api/adguard/status` only when the user requests a fresh external AdGuard Home status, including at most 32 reported blocklist and 32 allowlist sources with IDs, names, rule counts and optional update times. The browser receives no configured username, credential, query history, source URL, custom rule text or local controller secret;
- offers separate CSRF-protected `POST /api/adguard/collection/review` and `/run` actions from Tools. The short-lived, one-use review shows the external origin and enrolled interface/prefixes plus the 100-query and 24-hour eligibility bounds. Approval is rechecked against the same connection and scope in the controller before private history is read; responses contain counts only and uncertain outcomes require inspecting saved history before a new approval;
- uses strict Host matching and, when an `Origin` header is present, requires the exact same local HTTP origin;
- requires the exact local origin on the browser-session bootstrap;
- rejects request bodies and query parameters on the parameterless coverage endpoint;
- rejects unknown `/api/*` paths instead of proxying arbitrary controller method names;
- applies bounded header/request-URI/body/time limits and local security headers; and
- talks to `cozysoc serve` through the existing `localapi.Client` over the authenticated Unix-domain socket.

### Separate browser session

Loopback and Host/origin checks are not treated as authentication. Each `cozysoc web` process generates three independent 256-bit random values:

1. a **one-time bootstrap value** printed only in the URL fragment (`#bootstrap=...`), which browsers do not send in HTTP requests; and
2. a separate **web-session value** that never appears in the URL or React state; and
3. a separate **CSRF value** that is returned only by authenticated same-origin session metadata and is not an authentication credential.

On first load, React reads the bootstrap value from the fragment, sends it once to the same-origin `POST /api/session`, and removes the fragment from browser history in a `finally` path. A valid, unused bootstrap is atomically consumed and replaced by an HttpOnly, Path `/`, SameSite=Strict session cookie. Reusing the bootstrap fails. The typed read endpoints require that cookie and otherwise return `401 web_session_required` without contacting the controller.

This browser session is deliberately separate from the controller credential. The controller session secret is loaded only inside the native Go process by the existing local API client. It is never returned by the web API, stored in React/browser storage, placed in a URL, reused as the web cookie, or made available to frontend code. The real-process E2E checks that the controller secret, one-time bootstrap, and web-session cookie are all absent from the coverage response.

The cookie is intentionally scoped to loopback HTTP for this local v0.1 surface, so it cannot use the `Secure` attribute without changing the transport. Remote/headless browser management remains separately gated by SEC-031 and must use authenticated encrypted transport; this local mechanism is not that future remote design.

`cozysoc web` can run while the controller is unavailable. After an authenticated browser session is established, a controller read failure returns a bounded `503 controller_unavailable` response and the UI presents an actionable unavailable state. The web process does **not** spawn, supervise, restart, or stop the controller.

State-changing browser endpoints require an additional mutation guard; the SameSite cookie alone is insufficient CSRF protection. `GET /api/session` requires the HttpOnly web-session cookie and returns only the process-local CSRF value. A mutation is accepted only when all of the following hold:

- the HttpOnly web-session cookie authenticates;
- the request method is `POST`;
- `Origin` is present and exactly equals the current loopback origin;
- `X-Cozy-CSRF` matches the independent process-local CSRF value using constant-time comparison; and
- the endpoint-specific body/query/content-type contract validates before native controller access.

The CSRF value is designed for in-memory frontend use only. It is not stored in a URL, localStorage, controller configuration, or the UDS credential file. Cross-origin requests cannot obtain it through a readable response, and unknown `/api/*` routes remain unavailable.

The onboarding mutation routes are `POST /api/networks/enroll`, `POST /api/networks/retire`, `POST /api/device-watch/enable`, and `POST /api/device-watch/disable`; `GET /api/networks` supplies the read-only enrollment state needed by onboarding. They map only to typed controller methods. Browser enrollment requires the reviewed interface index and prefix snapshot alongside its name; the controller compares it with a fresh binding before storage. No arbitrary method name, command, or file path enters the native bridge; the gateway route accepts only one validated private IPv4 target. The setup UI uses these routes for network enrollment, explicit retirement, and Device Watch enable/disable. Retirement requires a reviewed scope ID and a stopped Device Watch runtime; a stale scope cannot retire a replacement.

The [experimental browser gateway check](browser-gateway-check.md) adds two fixed POST routes. Review returns the selected private IPv4 target, route-associated source, enrolled interface/prefixes and fixed request budget without sending traffic. A separate approval consumes a short-lived web review, starts the controller's connection-bound native consent session, and proceeds only if its fresh review exactly matches those details. The native ticket and challenge remain inside the controller/native bridge. This route does not offer scheduling, generic execution, HTTPS or resolver checks.

The [experimental browser resolver check](resolver-consent.md) uses an explicit saved-selection read and fixed review/run POST routes. The selection read is user-triggered and shows private endpoint/question settings only in the authenticated local UI. Review validates the saved selection, current source/interface/prefixes and complete DNS budget without sending traffic. A separate one-use approval invokes the connection-bound native consent session only if the fresh native review matches the displayed selection, DNS question, binding and budget. Native challenge and ticket never enter the browser. An uncertain response after approval is never retried automatically.

The [experimental browser HTTPS check](https-consent.md) likewise uses a user-triggered saved-selection read and fixed review/run routes. The review validates and displays the exact HTTP request bytes, TLS policy, numeric endpoint, source, route freshness, privacy text and all traffic ceilings. A one-use browser approval enters the native consent session only if the fresh review still matches the displayed execution details.

The candidate [OPNsense browser collection](opnsense-readonly.md) uses separate authenticated, CSRF-protected review/run routes. Review shows the saved private router origin and enrolled interface/prefixes without reading neighbor tables. Approval consumes a short-lived one-use review, then the controller revalidates that origin and scope and performs one audited, bounded ARP/NDP read. The browser receives counts only; retained router reports are read separately on demand. This does not establish router support or whole-network coverage.

The browser also has fixed `POST /api/network-quality/{resolver,https}/selections/save` and `/retire` routes backed by the existing native settings methods. Each save requires every supported target field and rejects duplicate, unknown or extra JSON. It stores private settings under the enrolled scope, with random immutable references; it does not inspect routes, send traffic, grant check consent or schedule a run. Retirement takes only a selected saved reference and requires a separate review in the UI. The browser response projects only the saved selection and settings, never scope or other controller internals. After an uncertain write response the UI requires a fresh selection read before another attempt. The check panels require a separate user-triggered selection load and one-shot review, so saving settings never starts a check. There is no generic RPC or arbitrary request builder.

Expected typed controller mutation errors are mapped to bounded HTTP outcomes (`400`, `404`, `409`, `412`, `501`); transport/internal failures remain a generic `503 controller_unavailable` without copying controller diagnostic strings into the browser.

## Generic live coverage

The controller's existing detailed `device-watch.coverage` method remains the authoritative live read for the current capability. Native code projects that response into a generic envelope:

```json
{
  "as_of": "...",
  "reports": [
    {
      "capability_id": "device-watch",
      "configured": false,
      "state": "unconfigured",
      "reason": "...",
      "observation_points": [],
      "next_step": "..."
    }
  ]
}
```

The same envelope is available through `cozysoc coverage` and authenticated `GET /api/coverage`. Device-Watch-only operational/storage/queue detail is deliberately not copied into this browser-facing contract. When a second capability has a real coverage producer, the envelope can add another validated shared report without widening the browser API into arbitrary RPC.

The React loader accepts the envelope as `unknown`, validates the outer timestamp/report bounds, then passes each report through the existing strict shared coverage parser. Duplicate capability reports, malformed timestamps, unsupported shared fields, and oversized collections fail closed.

## Current product surface

`CoveragePanel` presents:

- aggregate capability state using calm, bounded copy;
- one or more explicit observation points;
- configured scope;
- currently verified scope;
- expected-but-unverified scope as a separate concept;
- evidence time/freshness and observation cadence;
- directions only when evidence says they are observed;
- first-class known limits with one next step each; and
- technical source state behind a secondary disclosure.

There is no percentage, protection score, or green "safe" badge. `active-limited` is rendered as **Active, with limits**.

## Live, unavailable, and demo states

The root UI establishes or reuses its local web session and then attempts the same-origin live coverage endpoint.

- A successful response is labeled **Live controller data**.
- Missing/invalid web session, failed bootstrap, or controller unavailability is labeled **Live monitoring unavailable** with actionable copy and retry plus an explicit demo choice.
- Synthetic data is **never** substituted automatically.
- Demo mode requires user action and remains labeled **Synthetic demo — This screen is not connected to live monitoring.**
- Returning from demo to live coverage is explicit and retries the authenticated local endpoint.
- While a live tab is visible, read-only evidence refreshes automatically once per minute; the user can also request an immediate read. Hidden tabs do not poll, and returning to a tab marks the prior snapshot out of date until a new read succeeds.
- If a later refresh fails, the last successful read time remains visible with an out-of-date warning. Prior device, activity, coverage and tool data are withheld until a live read succeeds again, so old presence is not described as current. Setup, label and network-quality actions are also withheld. Neither a failed refresh nor tab resume starts an active network check.
- If only the device projection fails while a fresh coverage read succeeds, Overview keeps that coverage and other successful views available. Presence becomes explicitly unknown, the Devices page offers a retry, and setup controls pause because the current Device Watch intent cannot be inferred from missing device data. An empty device list is never synthesized from a failed read.

Core browser reads for coverage, devices, activity, device detail, tools, storage, diagnostics and setup accept at most 4 MiB of JSON before decoding and schema validation. Setup error JSON has an 8 KiB limit. The shared reader requires a JSON content type and valid UTF-8 and cancels an oversized stream; individual projections retain their tighter field and collection bounds. Failed live reads show fixed retry/session guidance rather than copying parser or transport diagnostics into the interface. Narrow quality-history and check readers retain their separate smaller limits.

Demo data remains source code only; it is not written into controller storage or mixed with real observations/findings.

## Static asset boundary

Vite build output is not committed. `scripts/build-dev-bundle.sh DESTINATION` creates a relocatable unsigned developer directory with the unified executable, sibling `ui/dist/` assets, source/platform metadata, the first-party license, a CycloneDX inventory of the Go standard library, modules embedded in the executable and browser production packages, their top-level license/notice/patent texts, and a versioned `CHECKSUMS.json` inventory. Build-only npm tools are not shipped. The builder refuses an existing destination and verifies checksums before publishing the directory; `python3 scripts/dev-bundle-checksums.py verify DESTINATION` checks every expected file and rejects changes, omissions, extras, and symlinks. This detects accidental/tampered content against that local manifest, but the unsigned manifest cannot prove publisher identity. `cozysoc web` resolves the executable path (including executable symlinks) and prefers its sibling `ui/dist/` when a sibling `ui/` exists. An incomplete sibling UI fails startup; it does not silently serve an unrelated working-directory copy. Without sibling assets it uses the repository's `ui/dist` developer path. An explicit `--ui-dir` overrides either default. `cozysoc dev` continues to use the repository build path and its temporary-controller lifecycle.

The bundle does not install or supervise a controller, register a service, or establish signed release support. Production installer format, service registration, update trust and recovery remain #28 work.

Static serving refuses directory listings and resolves symlinks before serving files so a requested path cannot escape the approved UI root. A regression fixture creates a symlink from the UI tree to an outside file and requires a 404 without serving the target.


## Product navigation and live devices

Current typed device read surfaces:

- **Devices** shows bounded Device Watch presence, scoped user labels, and a per-device evidence view that separates current presence from current/historical identity associations.
- **Activity** shows a bounded 24-hour Device Watch timeline: first observations, proven same-family address changes, and only the latest positive observation per otherwise-stable device. Silence never creates a departure event.
- `GET /api/devices/detail?device_id=...` — bounded current-scope identity evidence and retained source provenance for one device, plus up to 100 recent AdGuard Home DNS observations associated only through unique, time-valid Device Watch IP evidence. Other raw observation payloads are not exposed. DNS names remain out of the identity-evidence JSON export.
- `GET /api/activity` — bounded low-noise Device Watch activity derived from retained normalized evidence; no raw payloads or inferred departures.

Live Activity offers an explicit preview and local JSON download of its current bounded 24-hour view. The versioned file contains only the validated activity projection, including the original window, read time and truncation flag. It can include labels, IP/MAC addresses and source identifiers. It does not include unobserved devices or a complete history, and Cozy SOC neither rereads the controller nor uploads data at save time. Synthetic demo Activity has no export action. Full-history export, deletion and restore remain #30 work.

The Findings page makes an on-demand authenticated read of at most 100 retained informational Device Watch first-arrival findings, newest by controller recording time. Initial and post-gap collections establish a baseline without arrival findings; subsequent newly observed identities during continuous collection appear here. It includes the original observation reference and marks whether that observation still has an unexpired storage reference at read time. The browser receives no raw finding payload, IP/MAC address, or notification authority. A local user can mark one retained arrival as reviewed through the authenticated, CSRF-protected route; the acknowledgement and audit event commit together, survive controller restart, and remain idempotent. This is review state only: it does not verify identity, suppress later findings, resolve an incident, or trigger a notification. A first-observed identity can reflect address rotation or a visibility gap; this view is not an incident verdict or complete history. A failed read stays visibly unavailable, and the synthetic demo has no findings.

Overview's manually read gateway, DNS and HTTPS history cards likewise offer a reviewed, versioned JSON download of their current bounded browser snapshot. Each export revalidates the projected records and retains the original 24-hour window, read time and list/scan truncation flags. Gateway history may include private target/source addresses; DNS and HTTPS history include saved-selection references without private target settings. Preview and save are local read-only actions, and a fresh history read clears the old preview. Demo mode has no export.

The validated information architecture now exposes **Overview**, **Devices**, **Activity**, **Coverage**, and **Tools**. Tools is backed by the real capability catalog rather than an empty navigation placeholder; broader Settings stays deferred until there are additional user-facing configuration choices.

Changing sections moves keyboard focus to the new page heading without moving it again on evidence refresh. Device evidence loading, error and detail views take focus at their heading, and returning from detail restores focus to the device-list heading.

An open device detail is tied to the scope and device in the current live list. If a fresh list changes scope or removes that device, the old detail closes and focus returns to the list. A detail response for a different scope is rejected rather than presented under the current live connection banner.

Authenticated `GET /api/devices` is parameterless and read-only. It is backed by the existing controller `devices.list` method and returns only the bounded device-presence read model: configured scope, stable device ID, optional user label, first/last seen timestamps, `visible`/`uncertain` presence, and truncation. It does not expose raw observations, identity claims, database access, controller credentials, or a device mutation surface.

The Overview page summarizes only the current device-presence and shared-coverage evidence. Known limits remain explicit counts and next steps rather than a protection percentage. The Devices page does not invent `offline`; absence of recent positive evidence remains `uncertain` as defined by #11.

When no network is authorized, Devices opens the guided setup on Overview directly. A configured scope with no retained device evidence offers a fresh read and a direct Coverage link, while explaining that silence is not an offline or safe verdict. Neither action starts an active network check.

Synthetic demo data spans the same navigation but keeps the persistent synthetic-data banner on every section. Live and synthetic records are never mixed.

## Desktop shell boundary

v0.1 does not include Tauri or Wails; the [roadmap](../roadmap.md#v01-desktop-alpha) scopes the alpha to the local browser UI. ADR 0004 remains Proposed and is evaluated after the alpha. Service registration, UI-close/controller-survival, permission failure, sleep/reboot, resource, upgrade, and uninstall behavior are v0.1 requirements for the installed controller regardless of shell. If Tauri is promoted, it should reuse the same `cozysoc` executable and web/shared-UI contract rather than create another controller or generic native bridge.

## Next steps

The Chromium setup journey checks keyboard focus through authorization and enablement, semantic labels and automated WCAG A/AA rules at choose/review/verified states, and 320-pixel reduced-motion layout at 200% root text size. A separate synthetic-demo journey scans the five primary sections for automated WCAG A/AA violations and verifies focus and 320-pixel reflow at 200% text size. The live device-evidence journey exercises failed-read, retry, current/historical evidence, expanded provenance, Back focus, and 320-pixel reflow. A live observation-split journey checks reviewed claim values, cancel/confirm focus, scoped split and undo requests, CSRF headers, automated accessibility, and 320-pixel reflow at 200% text size. The live recovery journey checks initial controller unavailability, a later failed refresh, manual recovery, withheld stale evidence, automated accessibility, and 320-pixel reduced-motion layout at 200% text size. These browser tests use fixtures, so real controller authority remains covered by process E2E and human screen-reader/usability validation remains separate.

Useful #13 follow-ons are:

1. extend real-browser accessibility coverage to remaining live error/recovery states, including human screen-reader and usability sessions;
2. add validated external deep-link handling only when a capability actually declares a safe destination/context contract; and
3. let #28 choose the production static-asset packaging path without changing controller lifetime ownership.


## Live device labels

The Devices view can update or clear a user label only in live mode. Browser writes use the same process-local session, exact-Origin, and CSRF boundary as guided setup and call only `POST /api/devices/label`. The request contains a parsed device id plus the user label; an empty label clears the display label without deleting device evidence.

The controller remains authoritative for scope membership and label validation. It accepts only devices with retained evidence in the current authorized scope, applies the 160-byte trimmed/control-free label contract, and records real changes with the existing transactional audit event. A device that leaves the retained scope before save returns a bounded not-found result rather than being relabeled optimistically.

React validates the same 160 UTF-8 byte limit for immediate feedback, keeps the CSRF value only in the shared in-memory mutation client, renders all label text as ordinary text nodes, and reloads live device data after a successful change. Synthetic demo devices remain read-only.


### Device evidence detail

Live device rows can open a read-only evidence detail view through `GET /api/devices/detail?device_id=...`. The browser supplies only a device ID; the controller resolves the current Device Watch scope and refuses devices without retained evidence in that scope. The response is bounded to the most recent 100 identity-evidence rows and exposes claim/link/source metadata needed for explanation, not raw observation payload JSON.

When a native user correction groups two Device records, detail keeps the
original source Device ID beside affected evidence. It does not change the
original inferred authority or imply a stronger observation. The Devices page
can review and confirm a merge of two listed identities, inspect the active
scope's mappings, and undo a merge. The local web session, exact origin, and
CSRF token authorize each change; the browser never supplies a scope ID.

The Devices page can also review one retained neighbor observation inferred
into the wrong Device, including its MAC/IP claim values, then separate it
into a new or existing scoped Device. The active split remains inspectable and
undoable even if its source disappears from the current list. The browser
submits only the reviewed source, observation, and optional target IDs through
typed session/CSRF-protected endpoints; the controller owns scope validation
and the corrected evidence projection.

Presence (`visible` / `uncertain`) and identity validity are intentionally separate. A retained MAC/IP association can be historical while the device remains listed, and a temporally current identity association is not itself proof of recent presence, trust, or safety. When a source observation has aged out before its longer-lived identity claim, the detail view says the raw source metadata expired instead of reconstructing it.

Device detail reports the controller's original read time. Its presence and identity labels apply to that read, even when the live list refreshes while the detail remains open; reopening the device requests newer evidence.
The resolver-history section is a private, one-shot 24-hour view of retained observations, not a complete browsing history or network coverage. It omits unmatched, ambiguous, expired and incomplete identity associations and labels displayed matches as inferred. The read inspects at most 16 registered external AdGuard sensors and fails closed if that bound is exceeded.

The detail view offers an explicit, local JSON export for that one bounded read. The user reviews the exact versioned JSON before saving. The export serializes only the validated identity-evidence projection, so unexpected response fields and DNS query names cannot enter the file. It may contain household identifiers such as labels, IP/MAC addresses and source IDs; the UI says so before saving. It is limited to 100 retained identity records, carries the original read time and truncation flag, and is not a backup or complete history. It does not upload anything or read the controller again at save time. Full-history export and restore remain #30 work.

## Tools and capability presentation

The Tools page consumes authenticated, parameterless read routes `GET /api/status`, `GET /api/capabilities`, and `GET /api/storage`. The first two are browser-specific projections over existing typed UDS reads. Storage uses a dedicated controller read, `storage.overview`, backed by the controller-owned store; none of these routes grants mutation authority.

The storage section reports live SQLite allocated, used, and reusable page bytes against the database quota. It reports host-volume available space separately, when capacity is supported and available, and displays the four active controller retention durations. Those durations are current expiry defaults, not configurable user settings. Expired evidence is hidden by the query layer even before physical pruning; reclaiming reusable pages need not shrink the database file or free host-volume bytes immediately. Host-volume availability reflects all files on that volume, not just Cozy SOC. A storage read failure leaves the rest of Tools available with an announced unavailable state and a retry action for a fresh local read. Partial device, Activity, and Tools read failures likewise announce their unavailable state without hiding successful coverage.

`GET /api/status` deliberately excludes PID, uptime, controller API internals, and credentials. It exposes only the controller build/version string, start time, configuration schema version, and the fact that management transport is the protected local Unix socket.

`GET /api/capabilities` deliberately does not serialize the full native manifest. The browser receives only the fields needed to explain a capability: display metadata, configured/ownership state, independent desired/process/verification state, declared target support level, privilege descriptions, resource-measurement status/budgets, provenance kind/license/version policy, verification contract, lifecycle action names, and a deep-link count. Native config schemas, dependency/input wiring, manifest evidence paths, provenance source URLs, and any configured values remain outside the browser contract.

The v2 catalog also supplies a bounded data-handling display contract for each capability. Tools shows when collection starts, its declared sources, the categories kept locally, and what that capability does not collect. These statements come from the validated controller manifest, not a second frontend inventory. The frontend requires the v2 catalog contract for this view. Device Watch's collection explanation is scoped to its own passive neighbor-cache behavior and does not imply complete network visibility or define future modules.

The page keeps lifecycle and coverage semantics separate. `verified` means the capability's declared verification signals passed; it is not rendered as a whole-home protection claim. A built-in capability with `process=not-applicable` is shown as **Built into Cozy SOC**, not as a fake running process. `candidate`, `planned`, `limited`, and `tested` target states remain explicit, and an `unmeasured` resource profile is rendered as **Not measured yet** rather than receiving invented CPU/RAM/disk numbers.

Device Watch currently declares zero deep links. Tools therefore links back to Cozy SOC's own Devices, Activity, and Coverage views instead of presenting a broken upstream-engine link. Future external deep links remain separately gated on destination/context validation before the browser is allowed to navigate to them.

## Local diagnostic preview

The same redacted snapshot is available without a browser through `cozysoc diagnostics-preview [--state-dir PATH]`. This is a parameterless authenticated controller read. It prints JSON to stdout so the local user can inspect it or explicitly redirect it to a file; Cozy SOC does not write or upload a bundle automatically.

Tools offers an on-demand **Preview diagnostics** action for a connected local controller. The authenticated, parameterless `GET /api/diagnostics/preview` route reads a versioned `diagnostics.preview` controller result. No diagnostic read happens merely by opening Tools. The user sees the exact JSON snapshot before choosing **Save preview as JSON**; the browser creates that local download, and Cozy SOC does not upload it.

Version 3 contains the controller build/configuration schema, a bounded controller health state and gap count, desired/verification states for the curated Device Watch, AdGuard Home, and OPNsense adapters when present, a bounded Device Watch coverage state and failure category, and separate database-quota and host-volume states. Each adapter build version is Cozy SOC's controller build, not a claim about an external service's installed version. The storage read itself is marked `current` or `unavailable`; a failed read yields `unknown` capacity states without its error. Unsupported host-volume introspection remains distinct from full or available capacity. Unknown or malformed categories are reduced to `unknown` or rejected. The controller and web bridge do not copy storage sizes, capability descriptions, network/sensor/interface/device identifiers, settings, URLs, file paths, credentials, raw logs, database errors, or evidence payloads into the preview. A failed coverage read becomes a `read-failed` category without its raw error. This is a small support snapshot, not a log bundle or proof of complete monitoring; broader #30 export and recovery controls remain separate work.
