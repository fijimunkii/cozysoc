# Experimental HTTPS consent protocol

Related issues: #14 and #29. A macOS controller started explicitly with
`cozysoc serve --experimental-https-checks`, or with the HTTPS check's stored
[opt-in](service.md#check-opt-ins), exposes the typed HTTPS session.
Ordinary controllers return unavailable before preparing a review. Unsupported
platforms reject this opt-in before creating state. There is no generic browser execution
route or scheduler. Starting the controller does not itself authorize traffic.

The native isolated lab runs the actual controller and `https-check` command,
with real pseudo-terminals, production route/TCP/TLS handling, an owned HTTPS
server and persisted SQLite audits. This is experimental feth/Terminal evidence;
physical NICs, packaged permission recovery, VPNs and sleep/resume remain unproven.

## Review, decision and result

The session requires verified OS peer identity, the controller session secret,
matching API version and one opaque saved selection ID. Exact, unique JSON keys
reject caller-supplied targets, scope, budgets and approval in the initial request.
The server keeps the coordinator ticket locally. A separate random challenge
correlates one decision on that connection and cannot authorize another session.

The review discloses immutable selection/endpoint/request references, numeric
destination, TLS name, exact request target and bytes, selected source/interface,
route observation/expiry, original review expiry, expected status, every phase and
traffic budget, TLS/HTTP policy and privacy text. The client reconstructs the fixed
plan and compares the entire disclosure before invoking its local confirmation
callback. It rejects altered request bytes, omitted privacy text, relaxed TLS or
traffic limits, noncanonical settings and extended route/review deadlines.
Structural validation alone is not consent or proof of actual socket binding.

The confirmation callback must present the disclosure, default to decline and
honor its deadline. It receives an owned copy and returns only a boolean. The
wire decision requires the exact challenge and an explicit boolean; null, absent,
duplicate, case-varied and extra fields are rejected. Decline or abandonment
discards the review without audit or execution. A consumed approval invokes the
controller's one-shot run coordinator with its original deadline and cooldown.
No failure retries automatically.

After approval, disconnect, half-close or further input cancels execution. The
connection monitor is closed and joined before the handler exits. Cancellation
still permits bounded terminal audit cleanup. Results echo the exact reviewed
disclosure and preserve stage, request state, status and timing. A 503 is a received
response, not expected-status success. A phase timeout differs from cancellation
of the enclosing run. Late incomplete cleanup may survive; a completed response
or timeout beyond the original review expiry is rejected. Uncertain audit results
are suppressed and errors contain normalized codes rather than private diagnostics.

## Bounds and evidence

Incoming requests and decisions retain the 8 KiB frame bound. HTTPS review/result
responses have a separate 64 KiB bound because a 1,024-byte request target appears
both in settings and exact request bytes and can expand under JSON escaping.
Reads use bounded buffers; frames without a newline or beyond the limit fail.
The operation and connection deadlines remain bounded independently of frame size.
These wire disclosures are private local output, not audit payloads.

Tests exercise real Unix authentication, wrong secrets/UIDs/unverified peers,
strict request and decision grammar, approval, decline, abandoned reviews,
cross-connection replay, immutable callback inputs, cooldown, disconnect/server
cancellation and unconfirmed terminal audits. Pure contract tests cover changed
policy/request/privacy, maximum escaped targets, HTTP status semantics and expiry.
The real controller settings process test verifies ordinary controllers leave the
session unavailable and never invoke its callback. Synthetic executor tests do
not prove physical networking; the isolated native session below supplies separate
controller/TCP/TLS/terminal evidence.

## Foreground terminal client

`cozysoc https-check [--state-dir PATH] SELECTION_ID` requires one saved HTTPS
selection reference and a normal-user foreground macOS terminal for both input
and output. It reuses the existing checked `/dev/tty` adapter. Noninteractive,
redirected or unsupported terminal use fails before loading credentials or opening
the controller connection. There is no `--yes`, approval flag or unattended mode.
The command requires a macOS controller with the HTTPS check opted in, by the
opt-in stored for its state directory (`cozysoc controller checks set https on`)
or by the experimental flag, an enrolled scope and an active saved HTTPS
selection.

The client prints the entire validated disclosure, quoting exact request bytes so
CRLF is visible as data. It flushes type-ahead only after disclosure, then asks for
exactly `check SELECTION_ID` followed by a newline. Empty, partial, altered or extra
input declines. Expiration, cancellation and output/input/flush failures prevent
approval. Writing the pre-approval acknowledgement must succeed before the client
returns an approving decision. Failure after approval reports unknown outcome and
consumed approval, never automatic retry.

Result text distinguishes execution outcome from HTTP status expectation, retains
measured zero timing and describes response timing as elapsed connect/TLS/header
time rather than pure network RTT. Missing measurements remain unknown; results
are historical evidence, not current internet availability or security findings.

Synthetic terminal tests exercise exact approval, default decline, ordering of
review/flush/prompt, failures before consent, interruption after approval, every
disclosed budget/policy field, escaped request bytes, status mismatch and zero
timing. CLI tests reject unattended flags/nonterminal use without touching state.
The required native session checks redirected input/output, default decline,
preloaded approval, overlong input, EOF, Ctrl-C and the real review expiry before
its sole approved HEAD/204 response. It verifies terminal modes are restored,
response timing is present, subsequent admission hits cooldown, and exactly three
HTTPS audit phases survive controller shutdown. It checks the full real startup
quiet interval and confirms no observations or coverage samples were created.
The owned fixture uses normal system trust and verifies revocation afterward.
These cases do not certify in-flight cancellation on physical networks.

## Local browser review and approval

The authenticated local browser reads the saved HTTPS selections by itself, when
the check card appears and with each page refresh, through
`GET /api/network-quality/https/selections`; that read sends no traffic. It projects only the opaque selection
reference and private target settings for local display. `POST /api/network-quality/https/review`
previews one saved selection without sending traffic and displays the exact HTTP
request bytes, numeric endpoint, TLS identity, expected status, source/interface,
route observation/freshness, fixed policy and all byte/call/time limits and privacy
notes. A separate `POST /api/network-quality/https/run` decision consumes that
short-lived web review before entering the connection-bound native session.
Approval proceeds only if the controller's fresh native review still matches the
selected settings, source/interface/prefixes, request bytes, TLS policy, privacy
notes and traffic budget. Route evidence may refresh, but must remain fresh and
consistent with the displayed binding. Native credentials, ticket and challenge
never enter the browser. After an uncertain response to approval, inspect saved
history; the browser does not retry. It cannot save or retire HTTPS settings or
schedule checks.
