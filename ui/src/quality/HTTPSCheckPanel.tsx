import { useEffect, useLayoutEffect, useId, useRef, useState } from "react";
import { httpsTargetsDoubt } from "./target-doubts";
import { useAutoRead } from "../auto-read";
import { SetupRequestError, loadHTTPSSelectionsFromWeb } from "../setup/setup";
import { type CheckUnavailable, CheckUnavailableNotice, checkUnavailable } from "./check-unavailable";
import { type CheckOutcome, type KeepCheckOutcome, outcomeID, useCheckOutcome, useOutcomeAnnouncement } from "./check-outcome";
import { type HTTPSCheckClient, type HTTPSCheckResult, type HTTPSCheckReview, type HTTPSSelection } from "./https-check";
import "./local-quality.css";

// The card's own state, or the outcome of the decision it sent, which the
// app keeps (see CheckOutcome) and which is shown in its place.
type Phase = { kind: "idle" | "reviewing" } | { kind: "unavailable"; reason: CheckUnavailable; id?: undefined } |
  { kind: "review"; review: HTTPSCheckReview } | CheckOutcome<HTTPSCheckResult>;
interface Props {
  mode: "live" | "demo"; client: HTTPSCheckClient; loadSelections?: () => Promise<HTTPSSelection[]>;
  // Called when an approved check has an outcome, known or not, so the page
  // can refresh the cards that show saved results.
  onChanged?: () => void;
  // The outcome of the last decision this card sent, kept by the app.
  outcome?: CheckOutcome<HTTPSCheckResult> | null;
  keepOutcome?: KeepCheckOutcome<HTTPSCheckResult>;
}
function approvalDeadline(review: HTTPSCheckReview): number { return Math.min(Date.parse(review.expires_at), Date.parse(review.route_fresh_until)); }

export function HTTPSCheckPanel({ mode, client, loadSelections = loadHTTPSSelectionsFromWeb, onChanged, outcome, keepOutcome }: Props) {
  const titleID = useId();
  if (mode === "demo") return <section className="product-card local-quality gateway-check" aria-labelledby={titleID}>
    <p className="eyebrow">Network checks · run a check</p><h2 id={titleID}>Check a selected HTTPS target</h2><p>Synthetic demo: HTTPS checks are unavailable. Return to live data to review one.</p>
  </section>;
  return <LiveHTTPSCheckPanel titleID={titleID} client={client} loadSelections={loadSelections} onChanged={onChanged} outcome={outcome} keepOutcome={keepOutcome} />;
}

function LiveHTTPSCheckPanel({ titleID, client, loadSelections, onChanged, outcome, keepOutcome }: { titleID: string; client: HTTPSCheckClient; loadSelections: () => Promise<HTTPSSelection[]>; onChanged: (() => void) | undefined; outcome: CheckOutcome<HTTPSCheckResult> | null | undefined; keepOutcome: KeepCheckOutcome<HTTPSCheckResult> | undefined }) {
  const selectID = useId();
  // Reading the saved targets reads local settings and sends no request, so it
  // needs no click. A review, and the approval after it, still do.
  const { state, reading, doubted, reload } = useAutoRead(loadSelections, { doubt: httpsTargetsDoubt });
  const [selected, setSelected] = useState(""), [local, setPhase] = useState<Phase>({ kind: "idle" }), [invalid, setInvalid] = useState(false);
  const [kept, keep] = useCheckOutcome(outcome, keepOutcome);
  const phase: Phase = kept ?? local;
  const card = useRef<HTMLElement>(null);
  const announce = useOutcomeAnnouncement(kept, card);
  const outcomeNotice = kept === null || kept.kind === "running" ? null
    : kept.kind === "unknown" ? <p data-network-event={kept.id}>The result could not be confirmed after approval. HTTPS traffic may have been sent. Inspect Recent HTTPS checks; do not automatically retry.</p>
    : kept.kind === "result" ? <p data-network-event={kept.id}>{kept.result.outcome === "declined" ? "Check declined. No HTTPS request was approved." : <>Check outcome: {kept.result.outcome}. Run reference: {kept.result.run_id}. Recent HTTPS checks has the response and audit context. Another check requires a new review and approval.</>}</p>
    : <CheckUnavailableNotice reason={kept.reason} check="https" event={kept.id} live={false} />;
  const busy = useRef(false), mounted = useRef(true);
  // While the saved list is in doubt nothing from it is shown.
  const items = state.kind === "ready" && !doubted ? state.data : null;
  const chosen = items?.some((item) => item.selection_id === selected) ? selected : items?.[0]?.selection_id ?? "";
  // Cleared as the card is taken down, in the same commit, so a decision
  // settling just after it was replaced does not act for it.
  useLayoutEffect(() => { mounted.current = true; return () => { mounted.current = false; }; }, []);
  useEffect(() => {
    if (phase.kind !== "review") return;
    const invalidate = () => setInvalid(true);
    const timer = window.setTimeout(invalidate, Math.max(0, approvalDeadline(phase.review) - Date.now()));
    window.addEventListener("blur", invalidate); window.addEventListener("pagehide", invalidate); document.addEventListener("visibilitychange", invalidate);
    return () => { window.clearTimeout(timer); window.removeEventListener("blur", invalidate); window.removeEventListener("pagehide", invalidate); document.removeEventListener("visibilitychange", invalidate); };
  }, [phase]);
  async function review() {
    if (busy.current || kept?.kind === "running" || chosen === "") return;
    busy.current = true; keep(null); setPhase({ kind: "reviewing" });
    // The saved list may come into doubt while the review is being made.
    const raisedBefore = httpsTargetsDoubt.count();
    try {
      const next = await client.reviewHTTPS(chosen);
      if (mounted.current) { setInvalid(Date.now() >= approvalDeadline(next) || httpsTargetsDoubt.count() !== raisedBefore || httpsTargetsDoubt.pending()); setPhase({ kind: "review", review: next }); }
    } catch (error) {
      const reason = checkUnavailable(error, "review");
      if (mounted.current) { setPhase({ kind: "unavailable", reason }); if (reason === "selection-gone") reload(); }
    } finally { busy.current = false; }
  }
  async function decide(approve: boolean) {
    if (phase.kind !== "review" || busy.current) return;
    if (approve && (invalid || doubted || Date.now() >= approvalDeadline(phase.review))) { setInvalid(true); return; }
    const id = phase.review.review_id; busy.current = true; const decidedFor = `${phase.review.settings.method} ${phase.review.settings.server_name}${phase.review.settings.request_target} via ${phase.review.settings.endpoint}`;
    setPhase({ kind: "idle" }); keep({ id: outcomeID(), target: decidedFor, kind: "running", approve });
    try {
      const result = await client.decideHTTPS(id, approve);
      keep({ id: outcomeID(), target: decidedFor, kind: "result", result }); if (mounted.current && result.outcome !== "declined") onChanged?.();
    } catch (error) {
      const noApproval = error instanceof SetupRequestError && ["review_changed", "review_expired", "cooldown", "busy", "precondition_failed", "check_unavailable"].includes(error.code);
      // The outcome is kept even if this card was taken down meanwhile.
      if (!approve) keep(null);
      else if (noApproval) keep({ id: outcomeID(), target: decidedFor, kind: "unavailable", reason: checkUnavailable(error, "run") });
      else { keep({ id: outcomeID(), target: decidedFor, kind: "unknown" }); if (mounted.current) onChanged?.(); }
    } finally { busy.current = false; }
  }
  // The saved list may have changed under an unconfirmed save or retirement:
  // nothing is offered from it, and a review already open cannot be approved.
  useEffect(() => { if (doubted) setInvalid(true); }, [doubted]);
  // No new review while a decision is on its way, even from a card put back.
  const locked = busy.current || phase.kind === "review" || phase.kind === "running" || doubted;
  return <section ref={card} className="product-card local-quality gateway-check" aria-labelledby={titleID}>
    <p className="eyebrow">Network checks · run a check</p><h2 id={titleID}>Check a selected HTTPS target</h2>
    <p>Send one HTTPS request to a saved target, after you review and approve it.</p>
    <div aria-busy={reading}>
      {state.kind === "loading" || (state.kind === "ready" && doubted) ? <p role="status">Reading saved HTTPS targets…</p> : null}
      {state.kind === "error" ? <>
        <p role="alert">Saved HTTPS targets could not be read, so there is nothing to choose from. No network may be enrolled, or the controller did not answer.</p>
        <button type="button" onClick={reload}>Try again</button>
      </> : null}
      {items?.length === 0 ? <p>No HTTPS target is saved for the enrolled network. Add one under “HTTPS check targets” first.</p> : null}
      {items && items.length > 0 ? <form onSubmit={(event) => { event.preventDefault(); void review(); }}>
        <label htmlFor={selectID}>Saved HTTPS target</label>{" "}
        <select id={selectID} value={chosen} disabled={locked} onChange={(event) => setSelected(event.target.value)}>
          {items.map((item) => <option key={item.selection_id} value={item.selection_id}>{item.settings.method} {item.settings.server_name}{item.settings.request_target} via {item.settings.endpoint}</option>)}
        </select>{" "}<button type="submit" className="primary-action" disabled={locked}>Review one-shot HTTPS check</button>
      </form> : null}
    </div>
    {phase.kind === "reviewing" ? <p role="status">Checking current route and source without sending an HTTPS request…</p> : null}
    {phase.kind === "unavailable" && kept === null ? <CheckUnavailableNotice reason={phase.reason} check="https" /> : null}
    {phase.kind === "review" ? <div role="group" aria-label="HTTPS check review">
      <p><strong>Review before sending:</strong> this is one selected numeric endpoint with an explicit TLS identity and exact HTTP request. The controller will recheck the route, source and settings before sending.</p>
      <dl className="local-quality-facts">
        <div><dt>Endpoint</dt><dd>{phase.review.settings.endpoint}</dd></div>
        <div><dt>TLS identity and Host</dt><dd>{phase.review.settings.server_name}</dd></div>
        <div><dt>Expected response</dt><dd>HTTP {phase.review.settings.expected_status} for {phase.review.settings.method} {phase.review.settings.request_target}</dd></div>
        <div><dt>Destination policy</dt><dd>{phase.review.settings.destination_policy}{phase.review.outside_enrolled_prefixes ? " · endpoint outside enrolled prefixes" : " · endpoint inside enrolled prefixes"}</dd></div>
        <div><dt>Source</dt><dd>{phase.review.source} via {phase.review.interface_name} (index {phase.review.interface_index})</dd></div>
        <div><dt>Enrolled prefixes</dt><dd>{phase.review.prefixes.join(", ")}</dd></div>
        <div><dt>Route evidence</dt><dd>Observed <time dateTime={phase.review.route_observed_at}>{new Date(phase.review.route_observed_at).toLocaleTimeString()}</time>; fresh until <time dateTime={phase.review.route_fresh_until}>{new Date(phase.review.route_fresh_until).toLocaleTimeString()}</time></dd></div>
        <div><dt>TLS and HTTP policy</dt><dd>{phase.review.policy.min_tls_version}–{phase.review.policy.max_tls_version}; {phase.review.policy.trust_store} trust and server identity verification; {phase.review.policy.alpn} ALPN; {phase.review.policy.http_version}; fresh connection; no client authentication, session resumption, early data, proxy, name resolution, redirects or response body read</dd></div>
        <div><dt>Traffic ceiling</dt><dd>{phase.review.budget.max_connections} connection, {phase.review.budget.max_requests} request, {phase.review.budget.max_retries} retries; {phase.review.budget.max_request_bytes} request bytes; {phase.review.budget.max_response_header_bytes} response-header bytes; {phase.review.budget.max_transport_read_bytes} transport read bytes and {phase.review.budget.max_transport_write_bytes} transport write bytes; {phase.review.budget.max_transport_read_calls} reads and {phase.review.budget.max_transport_write_calls} writes</dd></div>
        <div><dt>Time limits</dt><dd>{phase.review.budget.connect_timeout_ms} ms connect, {phase.review.budget.tls_handshake_timeout_ms} ms TLS, {phase.review.budget.response_header_timeout_ms} ms response headers, {phase.review.budget.total_timeout_ms} ms total; {phase.review.budget.max_concurrent_runs} run at a time and at least {phase.review.budget.min_run_interval_ms / 1000} seconds between runs</dd></div>
        <div><dt>Review expires</dt><dd><time dateTime={phase.review.expires_at}>{new Date(phase.review.expires_at).toLocaleTimeString()}</time></dd></div>
      </dl>
      <p><strong>Exact HTTP request bytes (escaped, including CRLF):</strong></p><pre className="https-check-request"><code>{JSON.stringify(phase.review.request_bytes)}</code></pre>
      <p><strong>Privacy and data-use limits:</strong></p><ul>{phase.review.privacy.map((note) => <li key={note}>{note}</li>)}</ul>
      <p>The destination can observe this check; TLS and transport byte limits are not a billing estimate. This one sample does not enable ongoing monitoring.</p>
      {invalid ? <p role="alert" data-network-event>This review is no longer current: it or its route evidence expired, the page lost focus, or the saved targets may have changed. Approval is disabled. Decline it before starting a fresh review.</p> : null}
      <button type="button" className="primary-action" disabled={invalid || doubted} onClick={() => { void decide(true); }}>Approve one HTTPS check</button>{" "}
      <button type="button" onClick={() => { void decide(false); }}>Decline check</button>
    </div> : null}
    {kept !== null ? <p className="check-outcome-target">Last decision sent for {kept.target}.</p> : null}
    {phase.kind === "running" ? <p role="status">{phase.approve ? "Submitting this one approval and waiting for the audited result…" : "Submitting this decline…"}</p> : null}
    {/* Live regions that are there from the start, so an outcome that
        arrives while this card is up is a change to them, and read out. One
        the card was put back with, or that was read out elsewhere, is shown
        outside them. */}
    <div aria-live="assertive">{announce && outcomeNotice !== null && kept?.kind !== "result" ? outcomeNotice : null}</div>
    <div aria-live="polite">{announce && kept?.kind === "result" ? outcomeNotice : null}</div>
    {!announce ? outcomeNotice : null}
    <details className="card-limits">
      <summary>What this shows and what it does not</summary>
      <p>A single response or timeout does not prove internet health, security or full network coverage. An unexpected HTTP status is still a received response, not packet loss.</p>
      <p>HTTPS checks start turned off for a controller. <code>cozysoc controller checks set https on</code> in Terminal turns them on, and <code>cozysoc controller restart</code> applies it. This card cannot see that setting before a check is approved.</p>
      <p>Choosing from the saved targets reads private HTTPS settings on this device. It sends no request.</p>
    </details>
  </section>;
}
