import { useEffect, useRef, useState } from "react";
import { loadAutomaticStatusFromWeb, type AutomaticLayer, type AutomaticReason, type AutomaticStatus, type AutomaticStatusLoader } from "./automatic-checks";
import "./local-quality.css";
import "./gateway-history.css";

type View = { kind: "idle" | "loading" | "error" } | { kind: "status"; data: AutomaticStatus };
const reasonCopy: Record<AutomaticReason, string> = {
  unavailable: "This controller cannot run automatic checks. They need the macOS controller.",
  "not-attached": "The controller could not confirm that this Mac is on the approved network, so nothing was sent. It checks again at the next cycle.",
  "clock-unavailable": "The controller could not read its clock, so no cycle ran. It tries again at the next cycle.",
  "storage-unavailable": "The controller could not read or write its database, so no cycle ran. It tries again at the next cycle.",
  "stop-incomplete": "Checks are stopped, but turning them off has not finished. Run cozysoc automatic-checks off again.",
};
const layerCopy: Record<AutomaticLayer, string> = { ran: "Completed", skipped: "Did not complete", disabled: "Disabled in this controller", "not-included": "Not included" };

export function AutomaticChecksPanel({ mode, load = loadAutomaticStatusFromWeb }: { mode: "live" | "demo"; load?: AutomaticStatusLoader }) {
  if (mode === "demo") return <section className="product-card gateway-history" aria-labelledby="automatic-checks-title">
    <p className="eyebrow">Network quality · automatic checks</p><h2 id="automatic-checks-title">Automatic checks</h2>
    <p>Synthetic demo: automatic-check status is not loaded. Return to live data to read this controller's schedule.</p>
  </section>;
  return <LiveAutomaticPanel load={load} />;
}

function LiveAutomaticPanel({ load }: { load: AutomaticStatusLoader }) {
  const [view, setView] = useState<View>({ kind: "idle" });
  const request = useRef<AbortController | null>(null);
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null);
  useEffect(() => {
    setView({ kind: "idle" });
    return () => {
      request.current?.abort(); request.current = null;
      if (timer.current !== null) clearTimeout(timer.current);
      timer.current = null;
    };
  }, [load]);
  async function readStatus() {
    if (request.current !== null) return;
    const controller = new AbortController(); request.current = controller;
    setView({ kind: "loading" });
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
  return <section className="product-card gateway-history" aria-labelledby="automatic-checks-title">
    <p className="eyebrow">Network quality · automatic checks</p><h2 id="automatic-checks-title">Automatic checks</h2>
    <p>See whether the controller runs the gateway check, and optionally one saved DNS check, every 15 minutes under your standing approval. Reading this sends nothing.</p>
    <div aria-busy={view.kind === "loading"}>
      {view.kind === "idle" ? <p>Status has not been read yet. There is no background polling.</p> : null}
      {view.kind === "loading" ? <p role="status">Reading automatic-check status…</p> : null}
      {view.kind === "error" ? <p role="alert">Automatic-check status is unavailable. Retry this read; if the browser session expired, reopen the authenticated local Cozy SOC URL.</p> : null}
      {view.kind === "status" ? <StatusDetails data={view.data} /> : null}
    </div>
    <button type="button" className="primary-action" disabled={view.kind === "loading"} onClick={() => { void readStatus(); }}>
      {view.kind === "error" ? "Retry status read" : view.kind === "status" ? "Refresh status" : "Read automatic-check status"}
    </button>
    <p className="gateway-history-limits">Turn automatic checks on with <code>cozysoc automatic-checks on</code> in Terminal, which shows exactly what would be sent and asks you to type the gateway address, and off with <code>cozysoc automatic-checks off</code>. This status reports the schedule, not network health or monitoring coverage.</p>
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
      <div><dt>Last cycle</dt><dd>{data.last_cycle_at ? <time dateTime={data.last_cycle_at}>{new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "medium" }).format(new Date(data.last_cycle_at))}</time> : "None yet for this approval since the controller started"}</dd></div>
      {data.last_cycle ? <div><dt>Last cycle results</dt><dd>Gateway: {layerCopy[data.last_cycle.gateway]} · DNS: {layerCopy[data.last_cycle.resolver]}</dd></div> : null}
    </dl> : null}
    {data.last_cycle ? <p>"Completed" means the check ran to the end; read the gateway and DNS history for what it measured. "Did not complete" covers a check that was skipped, blocked or failed.</p> : null}
  </>;
}
