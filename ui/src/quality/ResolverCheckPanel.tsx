import { useEffect, useLayoutEffect, useId, useRef, useState } from "react";
import { resolverTargetsDoubt } from "./target-doubts";
import { useAutoRead } from "../auto-read";
import { SetupRequestError, loadResolverSelectionsFromWeb } from "../setup/setup";
import { type CheckUnavailable, CheckUnavailableNotice, checkUnavailable } from "./check-unavailable";
import { type CheckOutcome, type KeepCheckOutcome, outcomeID, useCheckOutcome, useOutcomeAnnouncement } from "./check-outcome";
import { type ResolverCheckClient, type ResolverCheckResult, type ResolverReview, type ResolverSelection } from "./resolver-check";
import "./local-quality.css";

// The card's own state, or the outcome of the decision it sent, which the
// app keeps (see CheckOutcome) and which is shown in its place.
type Phase = { kind: "idle" | "reviewing" } | { kind: "unavailable"; reason: CheckUnavailable; id?: undefined } |
  { kind: "review"; review: ResolverReview } | CheckOutcome<ResolverCheckResult>;
interface Props {
  mode: "live" | "demo"; client: ResolverCheckClient; loadSelections?: () => Promise<ResolverSelection[]>;
  // Called when an approved check has an outcome, known or not, so the page
  // can refresh the cards that show saved results.
  onChanged?: () => void;
  // The outcome of the last decision this card sent, kept by the app.
  outcome?: CheckOutcome<ResolverCheckResult> | null;
  keepOutcome?: KeepCheckOutcome<ResolverCheckResult>;
}

export function ResolverCheckPanel({ mode, client, loadSelections = loadResolverSelectionsFromWeb, onChanged, outcome, keepOutcome }: Props) {
  const titleID = useId();
  if (mode === "demo") return <section className="product-card local-quality gateway-check" aria-labelledby={titleID}>
    <p className="eyebrow">Network checks · run a check</p><h2 id={titleID}>Check a selected DNS resolver</h2>
    <p>Synthetic demo: resolver checks are unavailable. Return to live data to review one.</p>
  </section>;
  return <LiveResolverCheckPanel titleID={titleID} client={client} loadSelections={loadSelections} onChanged={onChanged} outcome={outcome} keepOutcome={keepOutcome} />;
}

function LiveResolverCheckPanel({ titleID, client, loadSelections, onChanged, outcome, keepOutcome }: { titleID: string; client: ResolverCheckClient; loadSelections: () => Promise<ResolverSelection[]>; onChanged: (() => void) | undefined; outcome: CheckOutcome<ResolverCheckResult> | null | undefined; keepOutcome: KeepCheckOutcome<ResolverCheckResult> | undefined }) {
  const selectID = useId();
  // Reading the saved targets reads local settings and sends no query, so it
  // needs no click. A review, and the approval after it, still do.
  const { state, reading, doubted, reload } = useAutoRead(loadSelections, { doubt: resolverTargetsDoubt });
  const [selected, setSelected] = useState("");
  const [local, setPhase] = useState<Phase>({ kind: "idle" });
  const [kept, keep] = useCheckOutcome(outcome, keepOutcome);
  const phase: Phase = kept ?? local;
  const card = useRef<HTMLElement>(null);
  const announce = useOutcomeAnnouncement(kept, card);
  const outcomeNotice = kept === null || kept.kind === "running" ? null
    : kept.kind === "unknown" ? <p data-network-event={kept.id}>The result could not be confirmed after approval. DNS traffic may have been sent. Inspect Recent DNS checks; do not automatically retry.</p>
    : kept.kind === "result" ? <p data-network-event={kept.id}>{kept.result.outcome === "declined" ? "Check declined. No DNS question was approved." : <>Check outcome: {kept.result.outcome}. Run reference: {kept.result.run_id}. Recent DNS checks has the measurement and audit context. Another check requires a new review and approval.</>}</p>
    : <CheckUnavailableNotice reason={kept.reason} check="resolver" event={kept.id} live={false} />;
  const [invalid, setInvalid] = useState(false);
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
    const timer = window.setTimeout(invalidate, Math.max(0, Date.parse(phase.review.expires_at) - Date.now()));
    window.addEventListener("blur", invalidate); window.addEventListener("pagehide", invalidate); document.addEventListener("visibilitychange", invalidate);
    return () => { window.clearTimeout(timer); window.removeEventListener("blur", invalidate); window.removeEventListener("pagehide", invalidate); document.removeEventListener("visibilitychange", invalidate); };
  }, [phase]);
  async function review() {
    if (busy.current || kept?.kind === "running" || chosen === "") return;
    busy.current = true; keep(null); setPhase({ kind: "reviewing" });
    // The saved list may come into doubt while the review is being made.
    const raisedBefore = resolverTargetsDoubt.count();
    try {
      const next = await client.reviewResolver(chosen);
      if (mounted.current) { setInvalid(Date.now() >= Date.parse(next.expires_at) || resolverTargetsDoubt.count() !== raisedBefore || resolverTargetsDoubt.pending()); setPhase({ kind: "review", review: next }); }
    } catch (error) {
      const reason = checkUnavailable(error, "review");
      if (mounted.current) { setPhase({ kind: "unavailable", reason }); if (reason === "selection-gone") reload(); }
    } finally { busy.current = false; }
  }
  async function decide(approve: boolean) {
    if (phase.kind !== "review" || busy.current) return;
    if (approve && (invalid || doubted || Date.now() >= Date.parse(phase.review.expires_at))) { setInvalid(true); return; }
    const id = phase.review.review_id;
    busy.current = true; const decidedFor = `${phase.review.settings.endpoint} · ${phase.review.settings.query_type} ${phase.review.settings.name}`;
    setPhase({ kind: "idle" }); keep({ id: outcomeID(), target: decidedFor, kind: "running", approve });
    try {
      const result = await client.decideResolver(id, approve);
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
    <p className="eyebrow">Network checks · run a check</p><h2 id={titleID}>Check a selected DNS resolver</h2>
    <p>Send one DNS question to a saved target, after you review and approve it.</p>
    <div aria-busy={reading}>
      {state.kind === "loading" || (state.kind === "ready" && doubted) ? <p role="status">Reading saved DNS targets…</p> : null}
      {state.kind === "error" ? <>
        <p role="alert">Saved DNS targets could not be read, so there is nothing to choose from. No network may be enrolled, or the controller did not answer.</p>
        <button type="button" onClick={reload}>Try again</button>
      </> : null}
      {items?.length === 0 ? <p>No DNS target is saved for the enrolled network. Add one under “DNS check targets” first.</p> : null}
      {items && items.length > 0 ? <form onSubmit={(event) => { event.preventDefault(); void review(); }}>
        <label htmlFor={selectID}>Saved DNS target</label>{" "}
        <select id={selectID} value={chosen} disabled={locked} onChange={(event) => setSelected(event.target.value)}>
          {items.map((item) => <option key={item.selection_id} value={item.selection_id}>{item.settings.endpoint} · {item.settings.query_type} {item.settings.name}</option>)}
        </select>{" "}
        <button type="submit" className="primary-action" disabled={locked}>Review one-shot DNS check</button>
      </form> : null}
    </div>
    {phase.kind === "reviewing" ? <p role="status">Checking current resolver binding without sending a DNS question…</p> : null}
    {phase.kind === "unavailable" && kept === null ? <CheckUnavailableNotice reason={phase.reason} check="resolver" /> : null}
    {phase.kind === "review" ? <div role="group" aria-label="DNS resolver check review">
      <p><strong>Review before sending:</strong> this is one selected resolver and one exact DNS question. The controller will recheck the selection and source before sending.</p>
      <dl className="local-quality-facts">
        <div><dt>Resolver endpoint</dt><dd>{phase.review.settings.endpoint}</dd></div>
        <div><dt>Exact question</dt><dd>{phase.review.settings.query_type} {phase.review.settings.name}; expected {phase.review.settings.expect}</dd></div>
        <div><dt>Destination policy</dt><dd>{phase.review.settings.destination_scope}{phase.review.outside_enrolled_prefixes ? " · endpoint outside enrolled prefixes" : " · endpoint inside enrolled prefixes"}</dd></div>
        <div><dt>Source</dt><dd>{phase.review.source} via {phase.review.interface_name} (index {phase.review.interface_index})</dd></div>
        <div><dt>Enrolled prefixes</dt><dd>{phase.review.prefixes.join(", ")}</dd></div>
        <div><dt>Traffic ceiling</dt><dd>At most {phase.review.budget.max_send_calls} UDP DNS question, {phase.review.budget.max_request_bytes} DNS request bytes, {phase.review.budget.max_reply_bytes} reply bytes, {phase.review.budget.max_received_datagrams} received datagrams and {phase.review.budget.max_receive_calls} receive calls</dd></div>
        <div><dt>Time limits</dt><dd>{phase.review.budget.exchange_timeout_ms} ms exchange, {phase.review.budget.total_timeout_ms} ms total, {phase.review.budget.max_concurrent_runs} run at a time, at least {phase.review.budget.min_run_interval_ms / 1000} seconds between runs</dd></div>
        <div><dt>Review expires</dt><dd><time dateTime={phase.review.expires_at}>{new Date(phase.review.expires_at).toLocaleTimeString()}</time></dd></div>
      </dl>
      <p>The selected resolver may forward this exact query upstream, even when it is inside your enrolled network. DNS byte ceilings exclude IP/link overhead and all server-side traffic. This check is locally audited and does not enable ongoing monitoring.</p>
      {invalid ? <p role="alert" data-network-event>This review is no longer current: it expired, the page lost focus, or the saved targets may have changed. Approval is disabled. Decline it before starting a fresh review.</p> : null}
      <button type="button" className="primary-action" disabled={invalid || doubted} onClick={() => { void decide(true); }}>Approve one DNS check</button>{" "}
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
      <p>One resolver reply or timeout does not prove internet health, security, or full network coverage. This is an experimental one-shot check of only the selected question and endpoint.</p>
      <p>DNS checks start turned off for a controller. <code>cozysoc controller checks set resolver on</code> in Terminal turns them on, and <code>cozysoc controller restart</code> applies it. This card cannot see that setting before a check is approved.</p>
      <p>Choosing from the saved targets reads private DNS settings on this device. It sends no query.</p>
    </details>
  </section>;
}
