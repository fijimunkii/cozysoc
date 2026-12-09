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
- exposes only allowlisted browser routes: the one-time `POST /api/session` bootstrap, authenticated session/CSRF metadata, typed reads for status/capabilities/coverage/devices/activity/networks/network quality, narrow enrollment / Device Watch and selected-target settings mutations, explicitly reviewed one-shot gateway, saved-resolver and saved-HTTPS checks, and a reviewed device deletion;
- exposes authenticated, parameterless `GET /api/adguard/status` for a fresh external AdGuard Home status, which the Tools page reads only when the user asks, never when it is opened or refreshed, including at most 32 reported blocklist and 32 allowlist sources with IDs, names, rule counts and optional update times. The browser receives no configured username, credential, query history, source URL, custom rule text or local controller secret;
- offers separate CSRF-protected `POST /api/adguard/collection/review` and `/run` actions from Tools. The short-lived, one-use review shows the external origin and enrolled interface/prefixes plus the 100-query and 24-hour eligibility bounds. Approval is rechecked against the same connection and scope in the controller before private history is read; responses contain counts only and uncertain outcomes require inspecting saved history before a new approval;
- uses strict Host matching; reads accept a request without an `Origin` header but refuse one whose `Origin` is not the exact local HTTP origin, and every state-changing request requires exactly one `Origin` equal to it (see [Separate browser session](#separate-browser-session));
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

With `--parent-pipe`, `cozysoc web` runs attached to the process that started
it, such as the [menu-bar app](macos-app.md): a `new-bootstrap` line on its
standard input replaces the one-time bootstrap value with a new one and prints a
new ready line, and end of input stops the web process. Only the holder of that
pipe can ask; other input is ignored, and a line over 64 bytes stops the process.
Established browser sessions keep working. Without the flag, standard input is
not read.

On first load, React reads the bootstrap value from the fragment, sends it once to the same-origin `POST /api/session`, and removes the fragment from browser history in a `finally` path. A valid, unused bootstrap is atomically consumed and replaced by an HttpOnly, Path `/`, SameSite=Strict session cookie. Reusing the bootstrap fails. The typed read endpoints require that cookie and otherwise return `401 web_session_required` without contacting the controller.

This browser session is deliberately separate from the controller credential. The controller session secret is loaded only inside the native Go process by the existing local API client. It is never returned by the web API, stored in React/browser storage, placed in a URL, reused as the web cookie, or made available to frontend code. The real-process E2E checks that the controller secret, one-time bootstrap, and web-session cookie are all absent from the coverage response.

The cookie is intentionally scoped to loopback HTTP for this local v0.1 surface, so it cannot use the `Secure` attribute without changing the transport. Remote/headless browser management remains separately gated by SEC-031 and must use authenticated encrypted transport; this local mechanism is not that future remote design.

`cozysoc web` can run while the controller is unavailable. After an authenticated browser session is established, a controller read failure returns a bounded `503 controller_unavailable` response and the UI presents an actionable unavailable state. The web process does **not** spawn, supervise, restart, or stop the controller.

State-changing browser endpoints require an additional mutation guard; the SameSite cookie alone is insufficient CSRF protection. `GET /api/session` requires the HttpOnly web-session cookie and returns only the process-local CSRF value. A mutation is accepted only when all of the following hold:

- the HttpOnly web-session cookie authenticates;
- the request method is `POST`;
- `Origin` appears exactly once and exactly equals the current loopback origin;
- `X-Cozy-CSRF` appears exactly once and matches the independent process-local CSRF value using constant-time comparison; and
- the endpoint-specific body/query/content-type contract validates before native controller access.

A second `Origin` or `X-Cozy-CSRF` header on a mutation is ambiguous and is refused, even when both values match, so a conflicting value is never left unchecked. `POST /api/session` requires exactly one `Origin`, and reads accept a request with no `Origin` but not one with two. Every route that requires the web session refuses a request carrying more than one `cozysoc_session` cookie entry, malformed ones included. A JSON route requires exactly one `Content-Type` that parses as `application/json`, so a list such as `application/json, text/plain` is refused.

The CSRF value is designed for in-memory frontend use only. It is not stored in a URL, localStorage, controller configuration, or the UDS credential file. Cross-origin requests cannot obtain it through a readable response, and unknown `/api/*` routes remain unavailable.

The onboarding mutation routes are `POST /api/networks/enroll`, `POST /api/networks/retire`, `POST /api/device-watch/enable`, and `POST /api/device-watch/disable`; `GET /api/networks` supplies the read-only enrollment state needed by onboarding. They map only to typed controller methods. Browser enrollment requires the reviewed interface index and prefix snapshot alongside its name; the controller compares it with a fresh binding before storage. No arbitrary method name, command, or file path enters the native bridge; the gateway route accepts only one validated private IPv4 target. The setup UI uses these routes for network enrollment, explicit retirement, and Device Watch enable/disable. Retirement requires a reviewed scope ID and a stopped Device Watch runtime; a stale scope cannot retire a replacement.

The [experimental browser gateway check](browser-gateway-check.md) adds two fixed POST routes. Review returns the selected private IPv4 target, route-associated source, enrolled interface/prefixes and fixed request budget without sending traffic. A separate approval consumes a short-lived web review, starts the controller's connection-bound native consent session, and proceeds only if its fresh review exactly matches those details. The native ticket and challenge remain inside the controller/native bridge. This route does not offer scheduling, generic execution, HTTPS or resolver checks.

The [experimental browser resolver check](resolver-consent.md) uses an explicit saved-selection read and fixed review/run POST routes. The selection read is user-triggered and shows private endpoint/question settings only in the authenticated local UI. Review validates the saved selection, current source/interface/prefixes and complete DNS budget without sending traffic. A separate one-use approval invokes the connection-bound native consent session only if the fresh native review matches the displayed selection, DNS question, binding and budget. Native challenge and ticket never enter the browser. An uncertain response after approval is never retried automatically.

The [experimental browser HTTPS check](https-consent.md) likewise uses a user-triggered saved-selection read and fixed review/run routes. The review validates and displays the exact HTTP request bytes, TLS policy, numeric endpoint, source, route freshness, privacy text and all traffic ceilings. A one-use browser approval enters the native consent session only if the fresh review still matches the displayed execution details.

The candidate [OPNsense browser collection](opnsense-readonly.md) uses separate authenticated, CSRF-protected review/run routes. Review shows the saved private router origin and enrolled interface/prefixes without reading neighbor tables. Approval consumes a short-lived one-use review, then the controller revalidates that origin and scope and performs one audited, bounded ARP/NDP read. The browser receives counts only; retained router reports are read separately on demand. This does not establish router support or whole-network coverage.

The browser also has fixed `POST /api/network-quality/{resolver,https}/selections/save` and `/retire` routes backed by the existing native settings methods. Each save requires every supported target field and rejects duplicate, unknown or extra JSON. It stores private settings under the enrolled scope, with random immutable references; it does not inspect routes, send traffic, grant check consent or schedule a run. Retirement takes only a selected saved reference and requires a separate review in the UI. The browser response projects only the saved selection and settings, never scope or other controller internals. After an uncertain write response the UI reads the saved selections again by itself and allows another attempt only once a read that started after the response has succeeded; it never sends the write a second time. The saved-target and check cards read the saved selections without a click, when they appear and with each page refresh: that read is of local settings and sends no traffic. A check still needs its own user-triggered one-shot review and a separate approval, so neither saving settings nor listing them starts a check. There is no generic RPC or arbitrary request builder.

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
- While a live tab is visible, read-only evidence refreshes automatically once per minute; the user can also request an immediate read. Hidden tabs do not refresh on the one-minute timer. The first read of a page opened in a background tab runs while it is hidden, a read already in flight when a tab is hidden still finishes, and when a hide interrupted a read, the one read that replaces it can also run while the tab is hidden. Returning to a tab marks the prior snapshot out of date until a new read succeeds.
- If a later refresh fails, the last successful read time remains visible with an out-of-date warning. Prior device, activity, coverage and tool data are withheld until a live read succeeds again, so old presence is not described as current. Setup, label and network-quality actions are also withheld. Neither a failed refresh nor tab resume starts an active network check.
- If only the device projection fails while a fresh coverage read succeeds, Overview keeps that coverage and other successful views available. Presence becomes explicitly unknown, the Devices page offers a retry, and setup controls pause because the current Device Watch intent cannot be inferred from missing device data. An empty device list is never synthesized from a failed read.

Core browser reads for coverage, devices, activity, device detail, tools, storage, diagnostics and setup accept at most 4 MiB of JSON before decoding and schema validation. Setup error JSON has an 8 KiB limit. The shared reader requires a JSON content type and valid UTF-8 and cancels an oversized stream; individual projections retain their tighter field and collection bounds. Failed live reads show fixed retry/session guidance rather than copying parser or transport diagnostics into the interface. Narrow quality-history and check readers retain their separate smaller limits.

Demo data remains source code only; it is not written into controller storage or mixed with real observations/findings.

## Controller pause notice

When the controller recorded none of its regular health checks for a period, for example because the computer slept, Overview and Coverage say so above their other content in live mode. Related issue: #13.

Authenticated `GET /api/controller/pauses` is parameterless and read-only. It makes one fixed native `health` call and returns `recorded_since` (when the running controller started measuring gaps on its current timeline: at startup, or again after it found its clock reset or not advancing), `gap_count` (every gap since then) and, when at least one gap is recorded, `last_pause` with `started_at`, `ended_at`, `gap_count`, `paused_ms` and `truncated` (present only when true). The fields mean what they do in the [controller guide](controller.md#health-gaps): `last_pause` groups the most recent gap with the gaps shortly before it, and `paused_ms` is the time inside those gaps without any running time between them. The route excludes the health state, the last tick time, the PID and every credential, so a responding controller is never presented as a health or coverage verdict. Like the other read routes it answers `Cache-Control: no-store`, requires the browser session cookie and the exact loopback Host, and takes no CSRF token because it changes nothing. A browser may send this same-origin GET without an `Origin` header; the route does not require one, and rejects the request when one is present and is not the exact local origin.

The web process treats the native response as untrusted input, starting at the socket. For this call it uses the local API client's bounded read instead of the streaming read the other routes use: it reads at most 4,097 bytes from the controller socket, up to the controller closing the connection, and refuses a response of more than 4,096 bytes before decoding any of it. That limit covers the whole response frame, envelope included. A peer that keeps the connection open fails the call when the five-second request deadline passes. The envelope is then read key by key: only `version`, `id`, `result` and `error`, each at most once and none null, either a result or an error, and nothing after the one object. A result must carry the `id` the call sent; an error must carry that `id` or the empty one the controller sends when it failed before reading it. The `health` answer inside it is read the same way: only the exact field names this build knows, each at most once and none null. A key that differs only by case, a repeated key, an unknown key and a missing `gap_count` are all rejected at either level, so an answer from a controller build with a different `health` shape is a failed read. The plain client call that other read routes use is unchanged and has no frame limit of its own.

Within one answer the web process then requires that:

- the native `state` is `ok`;
- `recorded_since` and `last_tick_at` are present and the record does not start after the latest tick;
- the time from `recorded_since` to `last_tick_at`, and every other difference it takes between two times, is one a Go duration represents exactly. Two times the web projections accept can be up to about 584 years apart, beyond the roughly 292 years at which a time difference saturates, and the controller labels times by adding durations, so it cannot report two times further apart than that. A pause from 1680 to 2260 is rejected rather than measured as 292 years;
- `last_pause` and `last_gap_at` are present exactly when `gap_count` is above zero;
- the pause starts before it ends, ends at `last_gap_at` and no later than `last_tick_at`, and does not start before `recorded_since`;
- the pause's `gap_count` is between one and the total, and no more than the 1,024 gaps the controller keeps;
- `truncated` is set exactly when the pause is all 1,024 kept gaps and more than 1,024 were recorded;
- the span from `started_at` to `ended_at` is at least six seconds and one nanosecond for each grouped gap, because every gap is a whole number of nanoseconds strictly longer than three two-second tick intervals and the grouped gaps lie inside the span;
- `paused_ms` is at least 6,000 for each grouped gap and no longer than the span;
- the span less (`paused_ms` plus one millisecond) is strictly under five minutes for each pair of neighbouring gaps, the most running time the controller groups over. For a single gap that makes `paused_ms` the span truncated to a millisecond; and
- when the total exceeds the pause's own count, the time from `recorded_since` to `started_at` holds at least six seconds and one nanosecond for each gap outside the pause, because those gaps lie between the two. When the pause is not `truncated` it holds five minutes and one nanosecond more: the nearest of those gaps is then a kept gap that the controller left out of the pause, which it does only when more than five minutes of running separate the two. When the pause is `truncated` a dropped gap may end at the tick the pause starts from, so nothing is added.

The times in one answer are labels computed from a single clock sample, so the web process takes their differences as the controller's own measurements to the nanosecond, and takes `paused_ms` as the summed time inside the gaps truncated to a millisecond: at least `paused_ms` and under `paused_ms` plus one. The tick interval, the three-interval threshold, the five-minute grouping window and the 1,024-gap bound are the controller's own constants, restated in the web process. A web process and a controller from builds that differ in any of them, or in how the labels are computed, disagree about what a valid pause is: the web process then rejects pauses the controller reports, and the browser shows a failed read until both are the same build.

Any failure answers a generic 503 that carries no native detail. That includes every `degraded` answer. Because the controller records a `health` read as a tick (see the [controller guide](controller.md#health-gaps)), a read taken just after the computer wakes already counts a gap that has ended, if more than six seconds passed since the latest tick, and is `ok` unless the clocks cannot be read or paired. Once the controller is measuring, `degraded` means that it could not read or pair its clocks, or has found its clock not advancing and is waiting for it to advance again, and it then sends a `gap_count` and no times. It also includes an answer with a time outside the range the web projections carry (roughly the years 1678 to 2262), which the controller can emit when the host clock is set that far out. In each case the pause state is unknown, which is not the same as no pauses. The browser reads at most 4 KiB of the projection and checks its shape, its ordering and its counts; it does not repeat the controller-specific limits, and it compares times in whole milliseconds.

The notice has three states:

- **A gap was recorded.** A card states what the record establishes and leaves the cause open. For a single gap it is titled "Cozy SOC recorded none of its regular health checks for about …" and says that the controller records a health check every few seconds and recorded none between the two times. For several grouped gaps it is titled "Cozy SOC recorded N gaps in its regular health checks, about … in all" and says that it recorded N gaps between the two times, about the total inside them in all, and that health checks were recorded between the gaps. It gives the time inside the gaps, never the span between the two times, and does not say how much of that span the gaps cover: two grouped gaps can be back to back with a single check between them. Both forms say that the record does not say why, that a sleeping computer is one cause and that others are the controller being held up or being unable to read its clock, that Cozy SOC may have missed activity in the period, and that this is a record about the controller and not a measurement of the network, during which some evidence may still have been recorded. The card does not say that the computer slept, or that the check stopped or did not run: a gap is also recorded when the controller ran on schedule and could not read its clock. The card then states the limits of the record: it is kept by the running controller since `recorded_since`, it starts again whenever the controller restarts or finds its clock reset or not advancing, so gaps from before that are not in it, and times are shown on this computer's current clock and move if that clock is changed. When the total `gap_count` exceeds the pause's own, it gives the total and how many gaps came before the ones shown. When `truncated` is set it gives the total only, and says that the controller had dropped older gaps, that the period may have started earlier and that some of the other gaps may belong to it; it does not place them before the period. The card is a labelled section, not an alert and not a live region, and offers the existing evidence refresh as the next step.
- **The pause read failed.** A short message says the controller's record of gaps could not be read and that this is not continuous observation. Coverage, devices and the other reads stay available.
- **No gap was recorded.** Nothing is shown. The record starts again with the controller process, so its emptiness is not turned into a continuity claim.

Only the failed-read message is in a live region. It appears inside a `role="status"` region that is on Overview and Coverage in every connection state, empty unless a live pause read failed, and that is the same element across loading, live, out-of-date, unavailable and demo states and across the two pages. A status region is meant to be announced when its contents change after it is already on the page. The message therefore enters a region that was present beforehand when a read fails on first load, on recovery from an out-of-date view, or on a refresh that follows a successful read, and focus does not move (WCAG 4.1.3). A refresh that fails again leaves the same text in place, so nothing changes and no new announcement should be expected. Opening Overview or Coverage from another page while a read has already failed shows the message as ordinary page content. A newly recorded gap is not announced at all: its card appears as a labelled section when a refresh brings it, and a screen-reader user finds it by reading or navigating the page. How any screen reader behaves with either has not been verified.

Durations are approximate and rounded once from `paused_ms`: to seconds below a minute, to minutes below an hour, to hours and minutes below two days, and to days and hours beyond. Every time is shown with its date and time-zone abbreviation in the viewer's locale. Across a daylight-saving change both ends of a gap can share the same clock reading, and the zone is what tells them apart.

The pause read starts alongside the other evidence reads. If it has not answered when coverage, devices and the other reads are ready, the view waits up to one more second for it; then the pause read is aborted and shown as a failed read, and an answer that arrives later is not used. A slow pause read can therefore delay a view by at most that second.

A read is one snapshot only if its parts were taken close together, and a pause record read before the computer slept says nothing about a gap recorded since. A read that is in flight when the page is hidden or shown again is therefore marked, in the visibility handler itself, as not allowed to make the view live. Nothing else starts beside it: the page's own refreshes never run two reads at once, which also keeps the first read's one-time session exchange from being repeated. When the marked read settles its result is discarded, whether it succeeded or failed, and exactly one fresh read replaces it. With no read in flight, a page that becomes visible marks a live view out of date and starts a read, as before. A read the user asks for with a refresh or retry control still starts at once and supersedes one in flight. The page has one visibility handler for its whole life, the same in every connection state. It reads the view as the page last set it, not as last rendered, so a read that has just made the view live is treated as live even before the page has rendered it. Without that, an app opened in a background tab whose first read was in flight across a sleep, and that settled just before the tab was shown, could go live with what it read before the sleep: a handler installed for the loading state would have ignored the return. With it, the return marks that view out of date and starts one fresh read. A sleep the browser reports no visibility change for is not noticed: a read that straddles it can make the view live with a pause record from before the sleep, and the gap then appears at the next refresh, which a visible live page makes within a minute.

Known limits of the loading model: if the controller restarts while a read is in flight, the card can show the previous controller process's record until the next refresh replaces it. A first read whose request stalls has no deadline in the page, so the view can stay in its loading state; the one-second grace bounds only the pause read once the other reads are ready. In development, React Strict Mode runs the read effect twice on mount, so two full reads can start; the shipped production build does not do this.

The notice follows the live view: the card and the failed-read message are withheld with the rest of the live evidence while a view is out of date, and synthetic demo mode never shows either. Only the most recent pause is shown, for as long as the controller's current record lasts: until the process restarts or the controller finds its clock reset or not advancing; there is no pause history view and no rule for ageing the notice out. A gap is counted by the controller's first tick or `health` read after it resumes, whichever comes first, so a read made after wake already includes it. On a platform where the controller's clock does not advance during a host suspend, a suspend is not recorded and no notice appears for it.

Unit tests cover the bounded socket read against a real Unix socket (a frame at the limit, one byte over, a streamed multi-megabyte response that the peer cannot finish writing, a connection kept open) and the exact envelope with its accepted and refused ids, the exact native decoding (case-variant, repeated, unknown, missing and null keys), each contradiction within one answer, a `degraded` answer with or without times answering 503 and the record a read just after wake has closed answering 200, times too far apart for an exact difference, the six-second threshold, the five-minute grouping boundary, the 1,024-gap bound and gaps counted before the pause, the projection, the browser parser, the single-gap and grouped wording, the total count, a truncated record of 1,025 gaps, each notice state, the status region across first load, a failed first connection, recovery from an out-of-date view and a refresh, a daylight-saving change in a fixed time zone and locale, duration rounding, the one-second grace (an answer inside it, an answer after the abort, two overlapping reads), demo isolation and out-of-date withholding. For visibility they cover a read held across the page being hidden and shown again, for a refresh and for a first read; a read that settles in the same turn as the return; repeated hiding and showing with one read held; a first read that fails after the page was hidden; a first read from a background tab that settles just before the tab is shown and before its live view is rendered, which becomes out of date and is read again once, and an unavailable view in the same window, which is not; and the real loader with the session exchange held, which makes one exchange and reaches a live view. A browser journey in a fixed time zone and locale covers a first-load failed read arriving in a region that was present beforehand, the grouped notice on Overview and Coverage, its absence on Devices, the zone-distinguished times, a failed read on refresh, WCAG A/AA checks and reflow at 320 pixels with 200% text. Process E2E stops the real controller process with `SIGSTOP`, waits until the web route answers 503, keeps it stopped for seven more seconds, continues it, and waits for the route to report more gaps than before with at least that much time inside the latest pause, read through the real socket. Every record it reads after the stop must already count a new gap, whether the controller's ticker or a health read recorded it. A read that gets no HTTP answer is retried within the same deadline as a 503, and never taken as the controller being stopped, and the final native health read is retried within the same 30-second bound as the web reads. None of these exercises a real sleep/resume cycle or a screen reader.

## Static asset boundary

Vite build output is not committed. `scripts/build-dev-bundle.sh DESTINATION` creates a relocatable unsigned developer directory with the unified executable, on macOS the ad-hoc signed `Cozy SOC.app` with the [menu-bar app](macos-app.md) and the nested controller app that the [installed service](service.md#local-network-access) runs (built with Xcode), sibling `ui/dist/` assets, source/platform metadata, the first-party license, a CycloneDX inventory of the Go standard library, modules embedded in the executable and browser production packages, their top-level license/notice/patent texts, and a versioned `CHECKSUMS.json` inventory. Build-only npm tools are not shipped. The builder refuses an existing destination and verifies checksums before publishing the directory; `python3 scripts/dev-bundle-checksums.py verify DESTINATION` checks every expected file and rejects changes, omissions, extras, and symlinks other than the standard layout of the `Sparkle.framework` the app embeds, which it records by target. This detects accidental/tampered content against that local manifest, but the unsigned manifest cannot prove publisher identity. `cozysoc web` resolves the executable path (including executable symlinks) and prefers its sibling `ui/dist/` when a sibling `ui/` exists. An incomplete sibling UI fails startup; it does not silently serve an unrelated working-directory copy. Without sibling assets it uses the repository's `ui/dist` developer path. An explicit `--ui-dir` overrides either default. `cozysoc dev` continues to use the repository build path and its temporary-controller lifecycle.

The bundle does not install or supervise a controller, register a service, or establish signed release support. The release installer is the notarized `.dmg` of [ADR 0012](../adr/0012-macos-installer-and-updates.md), whose menu-bar app registers the service ([macOS app](macos-app.md)); update trust and recovery evidence remain #28 and #29 work.

Static serving refuses directory listings and resolves symlinks before serving files so a requested path cannot escape the approved UI root. A regression fixture creates a symlink from the UI tree to an outside file and requires a 404 without serving the target.


## Product navigation and live devices

Current typed device read surfaces:

- **Devices** shows bounded Device Watch presence, scoped user labels, and a per-device evidence view that separates current presence from current/historical identity associations.
- **Activity** shows a bounded 24-hour Device Watch timeline: first observations, proven same-family address changes, and only the latest positive observation per otherwise-stable device. Silence never creates a departure event.
- `GET /api/devices/detail?device_id=...` — bounded current-scope identity evidence and retained source provenance for one device, plus up to 100 recent AdGuard Home DNS observations associated only through unique, time-valid Device Watch IP evidence. Other raw observation payloads are not exposed. DNS names remain out of the identity-evidence JSON export.
- `GET /api/activity` — bounded low-noise Device Watch activity derived from retained normalized evidence; no raw payloads or inferred departures.

Live Activity offers an explicit preview and local JSON download of its current bounded 24-hour view. The versioned file contains only the validated activity projection, including the original window, read time and truncation flag. It can include labels, IP/MAC addresses and source identifiers. It does not include unobserved devices or a complete history, and Cozy SOC neither rereads the controller nor uploads data at save time. Synthetic demo Activity has no export action. Full-history export and browser restore remain #30 work; one device can be deleted from its evidence view (see below).

Activity leads with what changed in the window: devices seen for the first time and addresses that changed. The remaining rows are the most recent sighting of each device where that sighting is not itself a change; there is one per such device however quiet the day was, so they are folded under the changes with their count.

The Findings page reads, when it opens and with each refresh, at most 100 retained informational Device Watch first-arrival findings, newest by controller recording time. Initial and post-gap collections establish a baseline without arrival findings; subsequent newly observed identities during continuous collection appear here. It includes the original observation reference and marks whether that observation still has an unexpired storage reference at read time. The findings route gives the browser no raw finding payload, IP/MAC address, or notification authority. Where a finding's source observation is still retained and is also a first sighting in the 24-hour activity read the page already holds, the entry is shown with that device's name and addresses; otherwise it is shown as a new device with its time only. A finding whose source has expired is never given a device from an older activity read. A local user can mark one retained arrival as reviewed through the authenticated, CSRF-protected route, or mark every unreviewed one in one action, which sends one request each in order and stops at the first whose outcome is not known. Each confirmed review is marked in the list on screen at that moment, and the list is read again when all are confirmed; the acknowledgement and audit event commit together, survive controller restart, and remain idempotent. This is review state only: it does not verify identity, suppress later findings, resolve an incident, or trigger a notification. A first-observed identity can reflect address rotation or a visibility gap; this view is not an incident verdict or complete history. A failed read stays visibly unavailable, and the synthetic demo has no findings.

The gateway, DNS and HTTPS history cards, which read when shown and again with the page's refresh, likewise offer a reviewed, versioned JSON download of their current bounded browser snapshot. Each export revalidates the projected records and retains the original 24-hour window, read time and list/scan truncation flags. Gateway history may include private target/source addresses; DNS and HTTPS history include saved-selection references without private target settings. Preview and save are local read-only actions. A preview outlives the list refreshing: the card then says the list has moved on, the file saved is the preview exactly as reviewed, and reviewing again uses the newer list. Demo mode has no export.

The information architecture exposes **Overview**, **Devices**, **Activity**, **Findings**, **Network**, **Coverage**, and **Tools**. Tools is backed by the real capability catalog rather than an empty navigation placeholder; broader Settings stays deferred until there are additional user-facing configuration choices.

### Reading without clicks

A page shows what the controller has stored as soon as it opens. Every card that only reads local state reads when it appears and again each time the app's own live read succeeds, which is once a minute while the tab is visible and whenever the user presses **Refresh**. One refresh therefore covers everything on screen, and no card has its own "read" button. These are local reads: what the controller has stored, or, for the Local connection card, what this computer's operating system reports about its own interface. They send no network traffic and renew no approval. A read that fails or does not answer in six seconds replaces what the card showed with a short message and **Try again**; an answer the controller no longer confirms is not left on screen as current. The AdGuard Home and OPNsense status cards are the exception, because their read makes the controller contact the external service. Whether a connection is set up comes from the capability list the page already has (connecting a service sets its capability's intent to enabled), so a card with no connection says "Not connected" without any request. A card with a connection asks the service only when the person presses **Check status** or **Check again**: not when Tools opens, and not with the page's refresh. The answer lives only as long as the card is on screen. Nothing is kept between visits to Tools, and the answer is dropped as soon as the capability list says the connection is gone, so an answer never outlives the connection it was about.

When a change ends with an unknown outcome, the controller may or may not have applied it. Every card that shows the affected state then distrusts what it shows: it shows no setting as current and offers no action until a read that began after the outcome has settled, and a read already in flight is abandoned rather than believed. The doubt belongs to the state, not to the card that raised it, so it holds across cards and across leaving a page and coming back. An unconfirmed save or retirement of a check target hides the saved list in the targets card, locks the check card that reads the same list, and makes a review there unapprovable, including one whose answer arrives afterwards; saving stays locked until a list read after the change has succeeded. An unconfirmed retention change withholds the setting in every retention card and closes or discards a preview made from it; the storage card does not repeat the standard period or the change in progress while the setting is on screen, so a storage read from before the change cannot state them. A doubt is settled only by a read that began after its latest raise. Automatic checks and Findings behave the same way, and Overview's network-check card and new-device notice follow the same doubts. An unconfirmed retirement of a DNS target also puts the automatic schedule in doubt, since retiring its target revokes it. The answer to some other action never ends a doubt: only a read does. A notice about what an action did gives way to the state itself at the page's next refresh.

Anything that sends traffic or changes state is still an explicit, reviewed step: a network check, turning automatic checks on, a collection from a connected service, a retention change, a deletion, and a label or identity correction all keep their own review and approval.

Each card states its answer first and keeps the limits of its evidence in one collapsed section at the bottom, **What this shows and what it does not**. The limits are part of the card, not removed from it.

A live view shows one quiet line at the top, "Live · updated" with the read time and **Refresh**. A banner appears only when the view is loading, out of date, unavailable, or the synthetic demo.

### Overview

Overview answers three questions without a click. **Devices** gives the count visible now and the count not seen recently. **Network checks** gives the newest saved check of the address that automatic checks were approved for, named by that address with its reply count, mean time and sample time; the DNS result of the schedule's last cycle when a DNS check is part of the schedule, taken from the saved automatic run at that cycle's time, so an earlier schedule's result is never shown as the current one's; and whether automatic checks are on, paused, stopped or off. A one-off check of another address or DNS target is not reported there. The saved lists cover the last 24 hours and are bounded: when no such check is in the list the card says there is no recent one, or, where the list was cut short, that it is not among the most recent, and never that none is saved. Further, the address is not called the gateway beyond "approved gateway address" because no check verifies that role, and it reads no history while checks are off. **Coverage** gives the coverage state and the number of known limits. None of the three is a score, and the network-check card words a result as what that check found at its time, never as the state of the connection now.

Above them, a completed setup is one line naming the watched interface and its prefixes with **Pause Device Watch**; the guided setup takes that place until coverage is verified. A notice appears only when arrival findings are waiting for review, with their count and a link to Findings; when the findings list was cut to its newest entries the count is given as "at least". Below, the six devices seen most recently are listed by name.

### Network

Network holds everything about network checks, in this order: the automatic-check schedule and its control, the comparison of the latest saved checks, this Mac's interface sample, the three one-off checks, the saved DNS and HTTPS targets, and the gateway, DNS and HTTPS histories. The one-off gateway check offers the gateway that automatic checks were approved for as its address; that only fills the field, and the check still needs its own review and approval.

### Naming devices

A device the user has not named is shown as **Unnamed device** with the addresses it was last seen with, taken from the 24-hour activity read that arrives with the device list: its newest IPv4 address if the window has one, otherwise its newest IPv6 address, and the hardware address from the same observation. A locally administered hardware address is marked **(private address)**, since a phone or laptop that rotates one is the usual reason a known device appears as new. A device with nothing in the activity window shows the last eight characters of its identifier as a reference. The full identifier is shown only in the device's evidence view and in the review step of an identity correction. In the lists an identity correction is chosen from, every device carries its short reference as well, because two records can share an address and a hardware address. `uncertain` presence is worded **Not seen recently**. The list puts devices visible now first, then the rest, each newest first. Grouping duplicates and separating an observation are folded under the list.

Changing sections moves keyboard focus to the new page heading without moving it again on evidence refresh. Device evidence loading, error and detail views take focus at their heading, and returning from detail restores focus to the device-list heading.

An open device detail is tied to the scope and device in the current live list. If a fresh list changes scope or removes that device, the old detail closes and focus returns to the list. A detail response for a different scope is rejected rather than presented under the current live connection banner.

Authenticated `GET /api/devices` is parameterless and read-only. It is backed by the existing controller `devices.list` method and returns only the bounded device-presence read model: configured scope, stable device ID, optional user label, first/last seen timestamps, `visible`/`uncertain` presence, and truncation. It does not expose raw observations, identity claims, database access, controller credentials, or a device mutation surface.

Known limits remain explicit counts rather than a protection percentage. The Devices page does not invent `offline`; absence of recent positive evidence remains `uncertain` as defined by #11.

When no network is authorized, Devices opens the guided setup on Overview directly. A configured scope with no retained device evidence offers a fresh read and a direct Coverage link, while explaining that silence is not an offline or safe verdict. Neither action starts an active network check.

Synthetic demo data spans the same navigation but keeps the persistent synthetic-data banner on every section. Live and synthetic records are never mixed.

## Desktop shell boundary

v0.1 does not include Tauri or Wails; the [roadmap](../roadmap.md#v01-desktop-alpha) scopes the alpha to the local browser UI. ADR 0004 remains Proposed and is evaluated after the alpha. Service registration, UI-close/controller-survival, permission failure, sleep/reboot, resource, upgrade, and uninstall behavior are v0.1 requirements for the installed controller regardless of shell. If Tauri is promoted, it should reuse the same `cozysoc` executable and web/shared-UI contract rather than create another controller or generic native bridge.

## Next steps

The Chromium setup journey checks keyboard focus through authorization and enablement, semantic labels and automated WCAG A/AA rules at choose/review/verified states, and 320-pixel reduced-motion layout at 200% root text size. A separate synthetic-demo journey scans the five primary sections for automated WCAG A/AA violations and verifies focus and 320-pixel reflow at 200% text size. The live device-evidence journey exercises failed-read, retry, current/historical evidence, expanded provenance, Back focus, and 320-pixel reflow. A live observation-split journey checks reviewed claim values, cancel/confirm focus, scoped split and undo requests, CSRF headers, automated accessibility, and 320-pixel reflow at 200% text size. A live device-deletion journey checks the preview, the disabled Delete button until `delete` is typed, the exact preview and confirm requests with CSRF headers, focus on the review and on the progress notice, the status list, automated accessibility and 320-pixel reflow at 200% text size. The live recovery journey checks initial controller unavailability, a later failed refresh, manual recovery, withheld stale evidence, automated accessibility, and 320-pixel reduced-motion layout at 200% text size. These browser tests use fixtures, so real controller authority remains covered by process E2E and human screen-reader/usability validation remains separate.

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

### Device deletion

A live device's evidence view ends with a **Delete this device** card ([device deletion](device-deletion.md#browser)). **Preview deletion** sends only the device ID to `POST /api/devices/delete/preview`; the web process keeps the controller's review ID and gives the browser its own single-use, short-lived review ID. The preview lists what is removed, the saved and automatic checks that keep a current address, and every reason something remains, using text the web process rebuilds from allowlisted codes. A device in a merge or split gets a refusal naming each correction to undo first, and no confirmation. **Delete device** stays disabled until the person types `delete` in the labelled field, then sends only the review and device IDs to `POST /api/devices/delete/confirm`.

Only a 4xx answer, `unavailable`, or a failure before the request was sent (including reading the session token) is treated as "nothing was deleted"; the card then needs a fresh preview. Any other failure is an unknown outcome. After an accepted deletion or an unknown outcome, that device's evidence view closes, the list is read again, and a notice on Devices takes focus and reads `GET /api/devices/deletions` once. Until a list read after the deletion arrives, an accepted device is left out of the shown list and a device with an unknown outcome is marked "Deletion may be in progress". The app keeps the latest outcomes, so one that settles while another page is open is shown when Devices is opened again. Tools has a **Device deletions** card that reads the same status when the page is opened and again with each refresh of the page, showing pending, stuck (with a plain-language reason, never as complete) and complete (with counts) records. The demo has no delete action.

Device detail reports the controller's original read time. Its presence and identity labels apply to that read, even when the live list refreshes while the detail remains open; reopening the device requests newer evidence.
The resolver-history section is a private, one-shot 24-hour view of retained observations, not a complete browsing history or network coverage. It omits unmatched, ambiguous, expired and incomplete identity associations and labels displayed matches as inferred. The read inspects at most 16 registered external AdGuard sensors and fails closed if that bound is exceeded.

The detail view offers an explicit, local JSON export for that one bounded read. The user reviews the exact versioned JSON before saving. The export serializes only the validated identity-evidence projection, so unexpected response fields and DNS query names cannot enter the file. It may contain household identifiers such as labels, IP/MAC addresses and source IDs; the UI says so before saving. It is limited to 100 retained identity records, carries the original read time and truncation flag, and is not a backup or complete history. It does not upload anything or read the controller again at save time. Full-history export and restore remain #30 work.

## Tools and capability presentation

The Tools page consumes authenticated, parameterless read routes `GET /api/status`, `GET /api/capabilities`, and `GET /api/storage`. The first two are browser-specific projections over existing typed UDS reads. Storage uses a dedicated controller read, `storage.overview`, backed by the controller-owned store; none of these routes grants mutation authority. The standard retention setting adds `GET /api/storage/retention` and two mutation routes, `POST /api/storage/retention/preview` and `POST /api/storage/retention/apply`, described in [retention settings](retention-settings.md#browser).

The storage section reports live SQLite allocated, used, and reusable page bytes against the database quota. It reports host-volume available space separately, when capacity is supported and available, and displays the four active controller retention durations. It shows whether a retention change is being applied or is stuck, and whether device deletions are pending or stuck. Once the overview has been read, live Tools also shows the standard [retention setting](retention-settings.md#browser): it reads the setting when shown and again with each refresh of the page (keeping a preset the person has chosen and any open preview), previews a change to a preset with the counts it would expire or the database use it adds, needs an acknowledgement before any change that shortens stored records (a shortening, or a lengthening that replaces a change still being applied), and confirms through the authenticated mutation path with a single-use browser review ID. Only refusals the web process names as definite say nothing changed; any other answer is an unknown outcome, after which the control clears the setting it showed and reads it again Once shown, the control stays even if the overview re-read after a change fails, keeping its notice visible. Either summary can be unavailable on its own without hiding the rest of the section. Expired evidence is hidden by the query layer even before physical pruning; reclaiming reusable pages need not shrink the database file or free host-volume bytes immediately. Host-volume availability reflects all files on that volume, not just Cozy SOC. A storage read failure leaves the rest of Tools available with an announced unavailable state and a retry action for a fresh local read. Partial device, Activity, and Tools read failures likewise announce their unavailable state without hiding successful coverage.

`GET /api/status` deliberately excludes PID, uptime, controller API internals, and credentials. It exposes only the controller build/version string, its build channel, start time, configuration schema version, and the fact that management transport is the protected local Unix socket.

The controller reports `build_channel: "release"` for a build `scripts/release-macos.sh` made for publishing and `"developer"` for every other build, a release dry run included. The web server passes on only `release`, and anything else as `developer`; the UI likewise reads a missing or unknown channel as a developer build. The channel is a label the build reports about itself, not a verified signature: only the app's Developer ID signature and notarization, which macOS checks, show that a build is a maintainer's signed release, and neither shows that it was published. The sidebar shows "Unsigned developer build", or "Release build" when the UI was built with `COZYSOC_BUILD_CHANNEL=release` (the build writes the channel to `build-channel.txt` beside the assets, which the bundle and release scripts check), on every page and in every connection state, and the Tools page shows the controller's channel beside its build version.

`GET /api/capabilities` deliberately does not serialize the full native manifest. The browser receives only the fields needed to explain a capability: display metadata, configured/ownership state, independent desired/process/verification state, declared target support level, privilege descriptions, resource-measurement status/budgets, provenance kind/license/version policy, verification contract, lifecycle action names, and a deep-link count. Native config schemas, dependency/input wiring, manifest evidence paths, provenance source URLs, and any configured values remain outside the browser contract.

The v2 catalog also supplies a bounded data-handling display contract for each capability. Tools shows when collection starts, its declared sources, the categories kept locally, and what that capability does not collect. These statements come from the validated controller manifest, not a second frontend inventory. The frontend requires the v2 catalog contract for this view. Device Watch's collection explanation is scoped to its own passive neighbor-cache behavior and does not imply complete network visibility or define future modules.

The page keeps lifecycle and coverage semantics separate. `verified` means the capability's declared verification signals passed; it is not rendered as a whole-home protection claim. A built-in capability with `process=not-applicable` is shown as **Built into Cozy SOC**, not as a fake running process. `candidate`, `planned`, `limited`, and `tested` target states remain explicit, and an `unmeasured` resource profile is rendered as **Not measured yet** rather than receiving invented CPU/RAM/disk numbers.

Device Watch currently declares zero deep links. Tools therefore links back to Cozy SOC's own Devices, Activity, and Coverage views instead of presenting a broken upstream-engine link. Future external deep links remain separately gated on destination/context validation before the browser is allowed to navigate to them.

## Local diagnostic preview

The same redacted snapshot is available without a browser through `cozysoc diagnostics-preview [--state-dir PATH]`. This is a parameterless authenticated controller read. It prints JSON to stdout so the local user can inspect it or explicitly redirect it to a file; Cozy SOC does not write or upload a bundle automatically.

Tools offers an on-demand **Preview diagnostics** action for a connected local controller. The authenticated, parameterless `GET /api/diagnostics/preview` route reads a versioned `diagnostics.preview` controller result. No diagnostic read happens merely by opening Tools. The user sees the exact JSON snapshot before choosing **Save preview as JSON**; the browser creates that local download, and Cozy SOC does not upload it.

Version 3 contains the controller build/configuration schema, a bounded controller health state and gap count, desired/verification states for the curated Device Watch, AdGuard Home, and OPNsense adapters when present, a bounded Device Watch coverage state and failure category, and separate database-quota and host-volume states. Each adapter build version is Cozy SOC's controller build, not a claim about an external service's installed version. The storage read itself is marked `current` or `unavailable`; a failed read yields `unknown` capacity states without its error. Unsupported host-volume introspection remains distinct from full or available capacity. Unknown or malformed categories are reduced to `unknown` or rejected. The controller and web bridge do not copy storage sizes, capability descriptions, network/sensor/interface/device identifiers, settings, URLs, file paths, credentials, raw logs, database errors, or evidence payloads into the preview. A failed coverage read becomes a `read-failed` category without its raw error. This is a small support snapshot, not a log bundle or proof of complete monitoring; broader #30 export and recovery controls remain separate work.
