import { useContext, useEffect, useState } from "react";
import { RefreshTick, createDoubt, useAutoRead } from "../auto-read";
import { loadAutomaticStatusFromWeb, type AutomaticControlClient, type AutomaticLayer, type AutomaticReason, type AutomaticReview, type AutomaticStatus, type AutomaticStatusLoader } from "./automatic-checks";
import { SetupRequestError } from "../setup/setup";
import "./local-quality.css";
import "./gateway-history.css";

const reasonCopy: Record<AutomaticReason, string> = {
  unavailable: "This controller cannot run automatic checks. They need the macOS controller.",
  "not-attached": "The controller could not confirm that this Mac is on the approved network, so nothing was sent. It checks again at the next cycle.",
  "clock-unavailable": "The controller could not read its clock, so no cycle ran. It tries again at the next cycle.",
  "storage-unavailable": "The controller could not read or write its database, so no cycle ran. It tries again at the next cycle.",
  "stop-incomplete": "Checks are stopped, but turning them off has not finished. Turn them off again.",
};
const layerCopy: Record<AutomaticLayer, string> = { ran: "Completed", skipped: "Did not complete", disabled: "Disabled in this controller", "not-included": "Not included" };

// Only these answers mean the request certainly changed nothing (or, for
// stop_incomplete, exactly what it says). A request that was never sent, such
// as when the session token could not be read, changed nothing either.
// Anything else, such as a lost connection or an unreadable answer, leaves the
// outcome unknown.
const definite = (error: unknown, codes: string[]): error is SetupRequestError =>
  error instanceof SetupRequestError && (error.notSent || codes.includes(error.code) || (error.status >= 400 && error.status < 500));
const readAgain = "The status below is read again.";
// Raised when turning automatic checks on or off ends with an unknown outcome.
export const automaticDoubt = createDoubt();
const unknownOutcome = `The result is unknown: automatic checks may or may not have changed. ${readAgain}`;
const when = (value: string) => new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "medium" }).format(new Date(value));

export function AutomaticChecksPanel({ mode, load = loadAutomaticStatusFromWeb, control }: { mode: "live" | "demo"; load?: AutomaticStatusLoader; control?: AutomaticControlClient }) {
  if (mode === "demo") return <section className="product-card gateway-history" aria-labelledby="automatic-checks-title">
    <p className="eyebrow">Network checks · automatic</p><h2 id="automatic-checks-title">Automatic checks</h2>
    <p>Synthetic demo: automatic-check status is not loaded. Return to live data to read this controller's schedule.</p>
  </section>;
  return <LiveAutomaticPanel load={load} control={control} />;
}

function LiveAutomaticPanel({ load, control }: { load: AutomaticStatusLoader; control: AutomaticControlClient | undefined }) {
  const { state, reading, doubted, reload, show, answeredRaise } = useAutoRead(load, { doubt: automaticDoubt });
  useEffect(() => {
    if (!doubted && state.kind === "ready") automaticDoubt.settle(answeredRaise);
  }, [doubted, state, answeredRaise]);
  const [review, setReview] = useState<AutomaticReview | null>(null);
  const [busy, setBusy] = useState(false);
  // Router names (ADR 0013) are offered with the first approval, already
  // chosen: the review shows exactly what they send before anything starts.
  const [includeNames, setIncludeNames] = useState(true);
  const [notice, setNotice] = useState<{ text: string; alert: boolean } | null>(null);
  useEffect(() => { setReview(null); setNotice(null); }, [load]);
  async function act(run: () => Promise<void>, onError: (error: unknown) => void) {
    if (busy || control === undefined) return;
    setBusy(true); setNotice(null);
    try { await run(); } catch (error) { onError(error); } finally { setBusy(false); }
  }
  // The status on screen may no longer hold: stop showing it and read again.
  // It is not shown and offers no action until a read that began after this
  // has settled. The doubt is shared by every mount of this card, so one that
  // appeared after the change was sent distrusts its status too.
  const doubt = automaticDoubt.raise;
  // What an action said about the state is true of that moment. The page's
  // next refresh reads the state itself, and the notice gives way to it.
  const tick = useContext(RefreshTick);
  // An alert about an outcome stays until the next action: it is about a
  // change, not about the state.
  useEffect(() => { setNotice((current) => current?.alert ? current : null); }, [tick]);
  // A review was made against a status that is now in doubt.
  useEffect(() => { if (doubted) setReview(null); }, [doubted]);
  const startReview = (routerNames?: boolean) => act(async () => {
    const raisedBefore = automaticDoubt.count();
    const next = await control!.reviewAutomatic(routerNames);
    // The status it was made against came into doubt meanwhile.
    if (automaticDoubt.count() === raisedBefore) setReview(next);
  },
    (error) => setNotice({ text: error instanceof SetupRequestError ? error.message : "The automatic-check review is unavailable.", alert: true }));
  const decide = (approve: boolean) => {
    const pending = review; setReview(null);
    // Nothing is turned on from a review of a status that is in doubt.
    if (pending === null || (approve && automaticDoubt.pending())) return Promise.resolve();
    return act(async () => {
      const decision = await control!.decideAutomatic(pending.review_id, approve);
      if (decision.status) show(decision.status);
      // An approval answered without a status: the one shown predates it.
      else if (decision.outcome === "approved") doubt();
      const approved = pending.replaces
        ? pending.router_names ? "Device names are included. The router is asked from the next cycle, in about a minute." : "Device names are no longer looked up. The other checks keep running."
        : pending.router_names ? "Automatic checks are on, with device names. The first cycle runs in about a minute." : "Automatic checks are on. The first cycle runs in about a minute.";
      setNotice({ text: decision.outcome === "approved" ? approved : "Declined. Nothing changed.", alert: false });
    }, (error) => {
      // The server says checks are already on: the status shown is stale.
      if (error instanceof SetupRequestError && error.code === "not_approved") { doubt(); setNotice({ text: `${error.message}. ${readAgain}`, alert: true }); }
      else if (definite(error, ["unsupported", "unavailable"])) setNotice({ text: /not turned on/.test(error.message) ? error.message : `${error.message} Automatic checks were not turned on.`, alert: true });
      else if (!approve) setNotice({ text: "The decline could not be confirmed. The review was not used to turn checks on.", alert: true });
      else { doubt(); setNotice({ text: unknownOutcome, alert: true }); }
    });
  };
  const turnOff = () => act(async () => {
    const status = await control!.turnOffAutomatic(); setReview(null);
    show(status);
    setNotice({ text: "Automatic checks are off. Each check needs its own approval again.", alert: false });
  }, (error) => {
    if (error instanceof SetupRequestError && error.code === "not_on") { doubt(); setNotice({ text: `${error.message}. ${readAgain}`, alert: true }); }
    else if (definite(error, ["unsupported"])) setNotice({ text: error.message, alert: true });
    else if (error instanceof SetupRequestError && error.code === "stop_incomplete") { doubt(); setNotice({ text: `${error.message} ${readAgain}`, alert: true }); }
    else { doubt(); setNotice({ text: unknownOutcome, alert: true }); }
  });
  const inDoubt = doubted;
  const status = state.kind === "ready" && !inDoubt ? state.data : null;
  return <section className="product-card gateway-history" aria-labelledby="automatic-checks-title">
    <p className="eyebrow">Network checks · automatic</p><h2 id="automatic-checks-title">Automatic checks</h2>
    <p>Under a standing approval, Cozy SOC checks your gateway, and optionally one saved DNS target, every 15 minutes. It can also ask your router for the names of the devices on your network.</p>
    <div aria-busy={reading}>
      {state.kind === "loading" || inDoubt ? <p role="status">Reading automatic-check status…</p> : null}
      {state.kind === "error" && !inDoubt ? <>
        <p role="alert">Automatic-check status could not be read. If the browser session expired, reopen Cozy SOC from the menu bar.</p>
        <button type="button" className="primary-action" onClick={reload}>Try again</button>
      </> : null}
      {status ? <StatusDetails data={status} /> : null}
      {review ? <ReviewDetails review={review} /> : null}
      {notice ? <p role={notice.alert ? "alert" : "status"}>{notice.text}</p> : null}
    </div>
    {control && status && !review && status.state === "off" && !status.reason ? <div>
      <p><label><input type="checkbox" checked={includeNames} disabled={busy} onChange={(event) => setIncludeNames(event.target.checked)} /> Also ask the router for device names</label></p>
      <button type="button" className="primary-action" disabled={busy} onClick={() => { void startReview(includeNames ? true : undefined); }}>Review automatic checks</button>
    </div> : null}
    {control && status && !review && (status.state === "on" || status.state === "paused") ? <p>
      {status.names_included
        ? <button type="button" disabled={busy} onClick={() => { void startReview(false); }}>Stop asking for device names</button>
        : <button type="button" className="primary-action" disabled={busy} onClick={() => { void startReview(true); }}>Also ask the router for device names</button>}
    </p> : null}
    {control && review ? <div>
      <button type="button" className="primary-action" disabled={busy || inDoubt} onClick={() => { void decide(true); }}>{review.replaces ? "Approve" : "Turn on automatic checks"}</button>{" "}
      <button type="button" disabled={busy} onClick={() => { void decide(false); }}>Decline</button>
    </div> : null}
    {control && status && !review && status.state !== "off" ? <button type="button" disabled={busy} onClick={() => { void turnOff(); }}>Turn off automatic checks</button> : null}
    <details className="card-limits">
      <summary>What this shows and what it does not</summary>
      <p>This status reports the schedule, not network health or monitoring coverage. "Completed" means a check ran to the end; the gateway and DNS history show what it measured. "Did not complete" covers a check that was skipped, blocked or failed.</p>
      <p>Reading this status sends nothing. You can also use <code>cozysoc automatic-checks on</code> and <code>off</code> in Terminal; add <code>--resolver</code> to include a saved DNS check, which this card does not offer, and <code>--names</code> for device names.</p>
      <p>Device names are what your router reports for each address, usually the name a device gave itself when it joined. They are not verified: a device can choose any name. A name you give a device always takes precedence.</p>
    </details>
  </section>;
}

function StatusDetails({ data }: { data: AutomaticStatus }) {
  const title = data.state === "on" ? "On" : data.state === "paused" ? "Paused" : data.state === "stopped" ? "Stopped" : "Off";
  return <>
    <p role="status"><strong>{title}</strong>{data.state === "on" ? " · every 15 minutes while this Mac is on the approved network" : ""}</p>
    {data.gateway ? <p className="card-read-line">{data.last_cycle_at
      ? <>Last cycle <time dateTime={data.last_cycle_at}>{when(data.last_cycle_at)}</time>{data.last_cycle ? <> · <span>Gateway: {layerCopy[data.last_cycle.gateway]} · DNS: {layerCopy[data.last_cycle.resolver]}{data.last_cycle.names ? <> · Names: {namesCycleCopy(data.last_cycle.names)}</> : null}</span></> : null}</>
      : "No cycle yet for this approval since the controller started."}</p> : null}
    {data.reason ? <p>{reasonCopy[data.reason]}</p> : null}
    {data.state === "off" && !data.reason ? <p>No standing approval is active. Each check needs its own approval.</p> : null}
    {data.gateway ? <dl className="local-quality-facts">
      <div><dt>Approved gateway</dt><dd>{data.gateway}</dd></div>
      <div><dt>DNS check</dt><dd>{data.resolver_included ? "One saved DNS check runs after the gateway check" : "Not included"}</dd></div>
      <div><dt>Device names</dt><dd>{data.names_included ? "Asked from the router, about once a day for each device" : "Not included"}</dd></div>
    </dl> : null}
  </>;
}

// A cycle's router-names result in a few words: what was asked and named.
function namesCycleCopy(n: NonNullable<NonNullable<AutomaticStatus["last_cycle"]>["names"]>): string {
  if (n.asked === undefined) return layerCopy[n.result];
  if (n.asked === 0) return n.result === "ran" ? "No device was due" : layerCopy[n.result];
  const asked = `asked about ${n.asked} device${n.asked === 1 ? "" : "s"}, ${n.named} named`;
  return n.result === "ran" ? asked : `${asked}, then stopped`;
}

function ReviewDetails({ review }: { review: AutomaticReview }) {
  return <div role="group" aria-label="Automatic-check review">
    <p><strong>{review.replaces ? "Review the new approval." : "Review before turning on."}</strong> Every {review.interval_minutes} minutes, while macOS reports this network's router ({review.gateway}, with its hardware address) on {review.interface_name} ({review.prefixes.join(", ")}), Cozy SOC sends at most 3 ICMP echo requests (40 bytes each), 1 second apart, to the gateway {review.gateway}.{review.resolver ? <> It also sends one DNS question ({review.resolver.query_type} {review.resolver.name}) to {review.resolver.endpoint}, {review.resolver.outside_enrolled_prefixes ? "outside the enrolled network, through the router" : "inside the enrolled network"}{review.resolver.may_forward_upstream ? "; the resolver may forward it upstream" : ""}.</> : null} The kernel also sends ARP for these addresses. Each run uses the same limits and audits as a check you approve yourself.</p>
    {review.router_names ? <p><strong>Device names.</strong> After the gateway check, Cozy SOC also sends up to 8 DNS questions to the router {review.gateway}, each asking for the name of one device it has seen on this network by that device's local IPv4 address. Each device is asked about once a day. The router may forward a question it cannot answer to its own upstream resolver. Names are what the router reports and are not verified; they are shown as names from your router.</p> : null}
    {review.replaces ? <p>Approving replaces the automatic checks that are on now{review.router_names ? "" : ", without device names"}. Until then they keep running as they are.</p> : null}
    <p>The network match is best effort: if this Mac joins another network that reuses this router's address, macOS can keep reporting the old router, so checks can go to that network until macOS notices, and their results are recorded as this network's.</p>
    <p>Checks stop when the controller sees that this Mac is not on this network, which has the limit described above. You can turn them off here at any time. This review expires at <time dateTime={review.expires_at}>{when(review.expires_at)}</time>.</p>
  </div>;
}
