import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { useAutoRead } from "../auto-read";
import { type CheckUnavailable, CheckUnavailableNotice, checkUnavailable } from "./check-unavailable";
import { type CheckOutcome, type KeepCheckOutcome, outcomeID, useCheckOutcome, useOutcomeAnnouncement } from "./check-outcome";
import { type GatewayCheckClient, type GatewayCheckResult, type GatewayCheckReview } from "./gateway-check";
import { SetupRequestError } from "../setup/setup";
import "./local-quality.css";

// The card's own state, or the outcome of the decision it sent, which the
// app keeps (see CheckOutcome) and which is shown in its place.
type Phase = { kind: "idle" | "reviewing" } | { kind: "unavailable"; reason: CheckUnavailable; id?: undefined } |
  { kind: "review"; review: GatewayCheckReview } | CheckOutcome<GatewayCheckResult>;
// Reads an address to offer in the form, such as the gateway that automatic
// checks already use. It reads local state and sends nothing.
export type GatewayTargetSuggestion = (signal: AbortSignal) => Promise<string | undefined>;
interface Props {
  mode: "live" | "demo"; client: GatewayCheckClient;
  suggestTarget?: GatewayTargetSuggestion;
  // Called when an approved check has an outcome, known or not, so the page
  // can refresh the cards that show saved results.
  onChanged?: () => void;
  // The outcome of the last decision this card sent, kept by the app.
  outcome?: CheckOutcome<GatewayCheckResult> | null;
  keepOutcome?: KeepCheckOutcome<GatewayCheckResult>;
}
const noSuggestion: GatewayTargetSuggestion = async () => undefined;
const dottedIPv4 = /^(?:0|[1-9]\d{0,2})(?:\.(?:0|[1-9]\d{0,2})){3}$/;

export function GatewayCheckPanel({ mode, client, suggestTarget = noSuggestion, onChanged, outcome, keepOutcome }: Props) {
  if (mode === "demo") return <section className="product-card local-quality gateway-check" aria-labelledby="gateway-check-title">
    <p className="eyebrow">Network checks · run a check</p><h2 id="gateway-check-title">Check a selected gateway</h2>
    <p>Synthetic demo: gateway checks are unavailable. Return to live data to review a one-shot check.</p>
  </section>;
  return <LiveGatewayCheckPanel client={client} suggestTarget={suggestTarget} onChanged={onChanged} outcome={outcome} keepOutcome={keepOutcome} />;
}

function LiveGatewayCheckPanel({ client, suggestTarget, onChanged, outcome, keepOutcome }: { client: GatewayCheckClient; suggestTarget: GatewayTargetSuggestion; onChanged: (() => void) | undefined; outcome: CheckOutcome<GatewayCheckResult> | null | undefined; keepOutcome: KeepCheckOutcome<GatewayCheckResult> | undefined }) {
  // What the person typed, or null while the field is still untouched. An
  // untouched field shows the suggested address, which only fills the form:
  // nothing is reviewed or sent until the person asks for a review.
  const [typed, setTyped] = useState<string | null>(null);
  const suggestion = useAutoRead(suggestTarget);
  const suggested = suggestion.state.kind === "ready" && suggestion.state.data !== undefined && dottedIPv4.test(suggestion.state.data) ? suggestion.state.data : "";
  const target = typed ?? suggested;
  const [local, setPhase] = useState<Phase>({ kind: "idle" });
  const [kept, keep] = useCheckOutcome(outcome, keepOutcome);
  const phase: Phase = kept ?? local;
  const card = useRef<HTMLElement>(null);
  const announce = useOutcomeAnnouncement(kept, card);
  const outcomeNotice = kept === null || kept.kind === "running" ? null
    : kept.kind === "unknown" ? <p data-network-event={kept.id}>The result could not be confirmed after approval. Traffic may have been sent. Inspect Recent gateway checks; do not automatically retry.</p>
    : kept.kind === "result" ? <ResultDetails result={kept.result} event={kept.id} />
    : <CheckUnavailableNotice reason={kept.reason} check="gateway" event={kept.id} live={false} />;
  const [reviewInvalid, setReviewInvalid] = useState(false);
  const busy = useRef(false);
  const mounted = useRef(true);

  // Cleared as the card is taken down, in the same commit, so a decision
  // settling just after it was replaced does not act for it.
  useLayoutEffect(() => { mounted.current = true; return () => { mounted.current = false; }; }, []);
  useEffect(() => {
    if (phase.kind !== "review") return;
    const invalidate = () => setReviewInvalid(true);
    const delay = Math.max(0, Date.parse(phase.review.expires_at) - Date.now());
    const timer = window.setTimeout(invalidate, delay);
    window.addEventListener("blur", invalidate);
    window.addEventListener("pagehide", invalidate);
    document.addEventListener("visibilitychange", invalidate);
    return () => {
      window.clearTimeout(timer);
      window.removeEventListener("blur", invalidate);
      window.removeEventListener("pagehide", invalidate);
      document.removeEventListener("visibilitychange", invalidate);
    };
  }, [phase]);

  async function review() {
    if (busy.current || kept?.kind === "running" || !dottedIPv4.test(target)) return;
    busy.current = true;
    keep(null); setPhase({ kind: "reviewing" });
    try {
      const value = await client.reviewGateway(target);
      if (mounted.current) {
        setReviewInvalid(Date.now() >= Date.parse(value.expires_at));
        setPhase({ kind: "review", review: value });
      }
    } catch (error) {
      if (mounted.current) setPhase({ kind: "unavailable", reason: checkUnavailable(error, "review") });
    } finally { busy.current = false; }
  }

  async function decide(approve: boolean) {
    if (phase.kind !== "review" || busy.current) return;
    if (approve && (reviewInvalid || Date.now() >= Date.parse(phase.review.expires_at))) {
      setReviewInvalid(true); return;
    }
    busy.current = true;
    const id = phase.review.review_id;
    const decidedFor = phase.review.target;
    setPhase({ kind: "idle" }); keep({ id: outcomeID(), target: decidedFor, kind: "running", approve });
    try {
      const result = await client.decideGateway(id, approve);
      keep({ id: outcomeID(), target: decidedFor, kind: "result", result }); if (mounted.current && result.outcome !== "declined") onChanged?.();
    } catch (error) {
      // A request can fail after approval and after packets were sent. Never retry it automatically.
      const noApproval = error instanceof SetupRequestError && ["review_changed", "review_expired", "cooldown", "busy", "precondition_failed", "check_unavailable"].includes(error.code);
      // The outcome is kept even if this card was taken down meanwhile.
      if (!approve) keep(null);
      else if (noApproval) keep({ id: outcomeID(), target: decidedFor, kind: "unavailable", reason: checkUnavailable(error, "run") });
      else { keep({ id: outcomeID(), target: decidedFor, kind: "unknown" }); if (mounted.current) onChanged?.(); }
    } finally { busy.current = false; }
  }

  return <section ref={card} className="product-card local-quality gateway-check" aria-labelledby="gateway-check-title">
    <p className="eyebrow">Network checks · run a check</p><h2 id="gateway-check-title">Check a selected gateway</h2>
    <p>Send up to three ICMP echo requests to one private IPv4 address on your enrolled network, after you review and approve it.</p>
    <form onSubmit={(event) => { event.preventDefault(); void review(); }}>
      <label htmlFor="gateway-target">Selected gateway address</label>{" "}
      <input id="gateway-target" type="text" inputMode="decimal" autoComplete="off" spellCheck={false} maxLength={15} value={target}
        disabled={busy.current || phase.kind === "review" || phase.kind === "running"} onChange={(event) => setTyped(event.target.value)} />{" "}
      <button type="submit" className="primary-action" disabled={busy.current || phase.kind === "review" || phase.kind === "running"}>Review one-shot check</button>
    </form>
    {typed === null && suggested !== "" ? <p className="gateway-target-suggestion">Filled in with the gateway your automatic checks use. Change it to check another address.</p> : null}
    {phase.kind === "reviewing" ? <p role="status">Checking local route and source without sending a probe…</p> : null}
    {phase.kind === "unavailable" && kept === null ? <CheckUnavailableNotice reason={phase.reason} check="gateway" /> : null}
    {phase.kind === "review" ? <div role="group" aria-label="Gateway check review">
      <p><strong>Review before sending:</strong> the controller selected these details at one point in time. The destination has not been verified as your gateway.</p>
      <dl className="local-quality-facts">
        <div><dt>Destination</dt><dd>{phase.review.target}</dd></div>
        <div><dt>Source</dt><dd>{phase.review.source} via {phase.review.interface_name} (index {phase.review.interface_index})</dd></div>
        <div><dt>Enrolled prefixes</dt><dd>{phase.review.prefixes.join(", ")}</dd></div>
        <div><dt>Traffic ceiling</dt><dd>Up to {phase.review.budget.max_attempts} ICMP echo requests, {phase.review.budget.payload_bytes} payload bytes each, up to {phase.review.budget.max_icmp_request_bytes} request bytes each excluding IP and link overhead; at least {phase.review.budget.min_interval_ms} ms apart</dd></div>
        <div><dt>Time limits</dt><dd>{phase.review.budget.attempt_timeout_ms} ms per attempt; {phase.review.budget.total_timeout_ms} ms total; one run at a time and at least {phase.review.budget.min_run_interval_ms / 1000} seconds between runs</dd></div>
        <div><dt>Review expires</dt><dd><time dateTime={phase.review.expires_at}>{new Date(phase.review.expires_at).toLocaleTimeString()}</time></dd></div>
      </dl>
      <p>This active check may be visible to the destination and network infrastructure. The controller keeps an audit and measurement history locally. It does not enable ongoing monitoring. Route and source are rechecked before sending; a changed review is rejected.</p>
      {reviewInvalid ? <p role="alert" data-network-event>This review expired or the page lost focus. Approval is disabled. Start a fresh review after declining this one.</p> : null}
      <button type="button" className="primary-action" disabled={reviewInvalid} onClick={() => { void decide(true); }}>Approve one check to {phase.review.target}</button>{" "}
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
      <p>A reply measures only this selected target during this check. Missing replies alone do not prove a gateway, DNS, internet or security failure. This check does not expand monitoring coverage.</p>
      <p>Gateway checks start turned off for a controller. <code>cozysoc controller checks set gateway on</code> in Terminal turns them on, and <code>cozysoc controller restart</code> applies it. This card cannot see that setting before a check is approved.</p>
    </details>
  </section>;
}

function ResultDetails({ result, event }: { result: GatewayCheckResult; event: string }) {
  if (result.outcome === "declined") return <p data-network-event={event}>Check declined. No active check was approved.</p>;
  const m = result.measurement;
  return <div data-network-event={event}>
    <p><strong>Check outcome:</strong> {result.outcome}. This is execution state, not an internet or security verdict.</p>
    {m ? <p>{m.complete ? "Complete sample" : "Partial sample"}: {m.accepted_requests} accepted requests, {m.replies} replies, {m.timeouts} timeouts. {m.mean_rtt_ns === undefined ? "Mean round-trip time unknown." : `Mean round-trip time ${(m.mean_rtt_ns / 1000000).toFixed(3)} ms.`}</p> : <p>No usable connectivity measurement was returned.</p>}
    <p>Run reference: {result.run_id}. Recent gateway checks has the audit context. Another check requires a separate review and approval.</p>
  </div>;
}
