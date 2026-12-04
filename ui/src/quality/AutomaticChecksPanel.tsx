import { useEffect, useRef, useState } from "react";
import { loadAutomaticStatusFromWeb, type AutomaticControlClient, type AutomaticLayer, type AutomaticReason, type AutomaticReview, type AutomaticStatus, type AutomaticStatusLoader } from "./automatic-checks";
import { SetupRequestError } from "../setup/setup";
import "./local-quality.css";
import "./gateway-history.css";

type View = { kind: "idle" | "loading" | "error" } | { kind: "status"; data: AutomaticStatus };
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
const unknownOutcome = "The result is unknown: automatic checks may or may not have changed. Read the status before trying again.";
const when = (value: string) => new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "medium" }).format(new Date(value));

export function AutomaticChecksPanel({ mode, load = loadAutomaticStatusFromWeb, control }: { mode: "live" | "demo"; load?: AutomaticStatusLoader; control?: AutomaticControlClient }) {
  if (mode === "demo") return <section className="product-card gateway-history" aria-labelledby="automatic-checks-title">
    <p className="eyebrow">Network quality · automatic checks</p><h2 id="automatic-checks-title">Automatic checks</h2>
    <p>Synthetic demo: automatic-check status is not loaded. Return to live data to read this controller's schedule.</p>
  </section>;
  return <LiveAutomaticPanel load={load} control={control} />;
}

function LiveAutomaticPanel({ load, control }: { load: AutomaticStatusLoader; control: AutomaticControlClient | undefined }) {
  const [view, setView] = useState<View>({ kind: "idle" });
  const [review, setReview] = useState<AutomaticReview | null>(null);
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState<{ text: string; alert: boolean } | null>(null);
  const request = useRef<AbortController | null>(null);
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null);
  useEffect(() => {
    setView({ kind: "idle" }); setReview(null); setNotice(null);
    return () => {
      request.current?.abort(); request.current = null;
      if (timer.current !== null) clearTimeout(timer.current);
      timer.current = null;
    };
  }, [load]);
  async function readStatus() {
    if (request.current !== null) return;
    const controller = new AbortController(); request.current = controller;
    setView({ kind: "loading" }); setNotice(null);
    timer.current = setTimeout(() => {
      if (request.current !== controller) return;
      controller.abort(); request.current = null; timer.current = null;
      setView({ kind: "error" });
    }, 6000);
    try {
      const data = await load(controller.signal);
      if (!controller.signal.aborted && request.current === controller) setView({ kind: "status", data });
    } catch {
      if (!controller.signal.aborted && request.current === controller) setView({ kind: "error" });
    } finally {
      if (request.current === controller) {
        request.current = null;
        if (timer.current !== null) clearTimeout(timer.current);
        timer.current = null;
      }
    }
  }
  async function act(run: () => Promise<void>, onError: (error: unknown) => void) {
    if (busy || control === undefined) return;
    setBusy(true); setNotice(null);
    try { await run(); } catch (error) { onError(error); } finally { setBusy(false); }
  }
  // An unknown outcome clears the status shown, so the card never offers an
  // action based on a state that may no longer hold.
  const unknown = () => { setView({ kind: "idle" }); setNotice({ text: unknownOutcome, alert: true }); };
  const startReview = () => act(async () => { setReview(await control!.reviewAutomatic()); },
    (error) => setNotice({ text: error instanceof SetupRequestError ? error.message : "The automatic-check review is unavailable.", alert: true }));
  const decide = (approve: boolean) => {
    const pending = review; setReview(null);
    if (pending === null) return Promise.resolve();
    return act(async () => {
      const decision = await control!.decideAutomatic(pending.review_id, approve);
      if (decision.status) setView({ kind: "status", data: decision.status });
      setNotice({ text: decision.outcome === "approved" ? "Automatic checks are on. The first cycle runs in about a minute." : "Declined. Nothing changed.", alert: false });
    }, (error) => {
      // The server says checks are already on: the status shown is stale.
      if (error instanceof SetupRequestError && error.code === "not_approved") { setView({ kind: "idle" }); setNotice({ text: `${error.message} Read the status to see the current approval.`, alert: true }); }
      else if (definite(error, ["unsupported", "unavailable"])) setNotice({ text: /not turned on/.test(error.message) ? error.message : `${error.message} Automatic checks were not turned on.`, alert: true });
      else if (!approve) setNotice({ text: "The decline could not be confirmed. The review was not used to turn checks on.", alert: true });
      else unknown();
    });
  };
  const turnOff = () => act(async () => {
    const status = await control!.turnOffAutomatic(); setReview(null);
    setView({ kind: "status", data: status });
    setNotice({ text: "Automatic checks are off. Each check needs its own approval again.", alert: false });
  }, (error) => {
    if (error instanceof SetupRequestError && error.code === "not_on") { setView({ kind: "idle" }); setNotice({ text: `${error.message}. Read the status to see the current state.`, alert: true }); }
    else if (definite(error, ["unsupported"])) setNotice({ text: error.message, alert: true });
    else if (error instanceof SetupRequestError && error.code === "stop_incomplete") { setView({ kind: "idle" }); setNotice({ text: error.message, alert: true }); }
    else unknown();
  });
  const status = view.kind === "status" ? view.data : null;
  return <section className="product-card gateway-history" aria-labelledby="automatic-checks-title">
    <p className="eyebrow">Network quality · automatic checks</p><h2 id="automatic-checks-title">Automatic checks</h2>
    <p>See whether the controller runs the gateway check, and optionally one saved DNS check, every 15 minutes under your standing approval. Reading this sends nothing.</p>
    <div aria-busy={view.kind === "loading"}>
      {view.kind === "idle" ? <p>Status has not been read yet. There is no background polling.</p> : null}
      {view.kind === "loading" ? <p role="status">Reading automatic-check status…</p> : null}
      {view.kind === "error" ? <p role="alert">Automatic-check status is unavailable. Retry this read; if the browser session expired, reopen the authenticated local Cozy SOC URL.</p> : null}
      {status ? <StatusDetails data={status} /> : null}
      {review ? <ReviewDetails review={review} /> : null}
      {notice ? <p role={notice.alert ? "alert" : "status"}>{notice.text}</p> : null}
    </div>
    {control && status && !review && status.state === "off" && !status.reason ? <button type="button" className="primary-action" disabled={busy} onClick={() => { void startReview(); }}>Review automatic checks</button> : null}
    {control && review ? <div>
      <button type="button" className="primary-action" disabled={busy} onClick={() => { void decide(true); }}>Turn on automatic checks</button>{" "}
      <button type="button" disabled={busy} onClick={() => { void decide(false); }}>Decline</button>
    </div> : null}
    {control && status && !review && status.state !== "off" ? <button type="button" disabled={busy} onClick={() => { void turnOff(); }}>Turn off automatic checks</button> : null}
    <button type="button" className={status ? undefined : "primary-action"} disabled={view.kind === "loading" || busy} onClick={() => { void readStatus(); }}>
      {view.kind === "error" ? "Retry status read" : view.kind === "status" ? "Refresh status" : "Read automatic-check status"}
    </button>
    <p className="gateway-history-limits">You can also use <code>cozysoc automatic-checks on</code> and <code>off</code> in Terminal; add <code>--resolver</code> to include a saved DNS check, which this card does not offer. This status reports the schedule, not network health or monitoring coverage.</p>
  </section>;
}

function StatusDetails({ data }: { data: AutomaticStatus }) {
  const title = data.state === "on" ? "On" : data.state === "paused" ? "Paused" : data.state === "stopped" ? "Stopped" : "Off";
  return <>
    <p role="status"><strong>{title}</strong>{data.state === "on" ? " · checks run every 15 minutes while this Mac is on the approved network" : ""}</p>
    {data.reason ? <p>{reasonCopy[data.reason]}</p> : null}
    {data.state === "off" && !data.reason ? <p>No standing approval is active. Each check needs its own approval.</p> : null}
    {data.gateway ? <dl className="local-quality-facts">
      <div><dt>Approved gateway</dt><dd>{data.gateway}</dd></div>
      <div><dt>DNS check</dt><dd>{data.resolver_included ? "One saved DNS check runs after the gateway check" : "Not included"}</dd></div>
      <div><dt>Last cycle</dt><dd>{data.last_cycle_at ? <time dateTime={data.last_cycle_at}>{when(data.last_cycle_at)}</time> : "None yet for this approval since the controller started"}</dd></div>
      {data.last_cycle ? <div><dt>Last cycle results</dt><dd>Gateway: {layerCopy[data.last_cycle.gateway]} · DNS: {layerCopy[data.last_cycle.resolver]}</dd></div> : null}
    </dl> : null}
    {data.last_cycle ? <p>"Completed" means the check ran to the end; read the gateway and DNS history for what it measured. "Did not complete" covers a check that was skipped, blocked or failed.</p> : null}
  </>;
}

function ReviewDetails({ review }: { review: AutomaticReview }) {
  return <div role="group" aria-label="Automatic-check review">
    <p><strong>Review before turning on.</strong> Every {review.interval_minutes} minutes, while macOS reports this network's router ({review.gateway}, with its hardware address) on {review.interface_name} ({review.prefixes.join(", ")}), Cozy SOC sends at most 3 ICMP echo requests (40 bytes each), 1 second apart, to the gateway {review.gateway}. The kernel also sends ARP for these addresses. Each run uses the same limits and audits as a check you approve yourself.</p>
    <p>The network match is best effort: if this Mac joins another network that reuses this router's address, macOS can keep reporting the old router, so checks can go to that network until macOS notices, and their results are recorded as this network's.</p>
    <p>Checks stop when this Mac is not on this network. You can turn them off here at any time. This review expires at <time dateTime={review.expires_at}>{when(review.expires_at)}</time>.</p>
  </div>;
}
