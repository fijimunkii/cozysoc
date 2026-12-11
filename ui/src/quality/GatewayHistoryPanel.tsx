import { useAutoRead } from "../auto-read";
import { loadGatewayHistoryFromWeb, type GatewayHistory, type GatewayHistoryLoader, type HistoryEvidence, type HistoryOutcome, type HistoryRun } from "./gateway-history";
import { HistoryExport } from "./HistoryExport";
import { GatewayChart } from "./CheckCharts";
import { HistoryRuns } from "./HistoryRuns";
import { gatewayHistoryExportJSON } from "./history-export";
import "./local-quality.css";
import "./gateway-history.css";

const evidenceCopy: Record<HistoryEvidence, { title: string; explanation: string; next: string }> = {
  "missing-terminal": { title: "Outcome unknown", explanation: "No final record is retained. The check may have been interrupted, still running at the read, or affected by retention.", next: "Read history again later. A missing record does not prove that nothing was sent and does not authorize a retry." },
  "execution-only": { title: "Execution record only", explanation: "This legacy record contains no connectivity measurement.", next: "Do not interpret execution completion as a reply or successful connectivity." },
  "no-measurement": { title: "No usable measurement", explanation: "A final record is retained, but no usable connectivity sample is attached.", next: "Review the recorded execution outcome. Missing evidence cannot establish connectivity or an outage." },
  incomplete: { title: "Incomplete sample", explanation: "Only partial request counts are available. Unsent requests are not timeouts; partial counts do not establish reply loss or latency.", next: "Review the execution outcome before considering a separately authorized check." },
  "all-replied": { title: "All three requests answered", explanation: "The selected target answered all requests during this recorded sample.", next: "Compare evidence from the same time. Replies do not prove current connectivity, gateway identity, or security." },
  "some-replies": { title: "Some requests answered", explanation: "The selected target answered some requests during this recorded sample.", next: "Compare evidence from the same time. This ICMP sample alone cannot diagnose an internet or DNS problem." },
  "no-replies": { title: "No requests answered", explanation: "The selected target did not answer this recorded sample. ICMP filtering or target behavior may explain it.", next: "Check other evidence from the same time before drawing a conclusion. One target's silence does not prove an internet outage." },
};
const outcomeCopy: Record<HistoryOutcome, string> = { unknown: "Unknown", completed: "Completed", blocked: "Blocked before execution", canceled: "Canceled", failed: "Failed", indeterminate: "Indeterminate" };

export function GatewayHistoryPanel({ mode, load = loadGatewayHistoryFromWeb }: { mode: "live" | "demo"; load?: GatewayHistoryLoader }) {
  if (mode === "demo") return <section className="product-card gateway-history" aria-labelledby="gateway-history-title">
    <p className="eyebrow">Network checks · history</p><h2 id="gateway-history-title">Recent gateway checks</h2>
    <p>Synthetic demo: retained gateway history is not loaded. Return to live data to read this controller's stored checks.</p>
  </section>;
  return <LiveHistoryPanel load={load} />;
}

function LiveHistoryPanel({ load }: { load: GatewayHistoryLoader }) {
  const { state, reading, reload } = useAutoRead(load);
  return <section className="product-card gateway-history" aria-labelledby="gateway-history-title">
    <p className="eyebrow">Network checks · history</p><h2 id="gateway-history-title">Recent gateway checks</h2>
    <p>Saved results of ICMP checks of private addresses on your network, newest first.</p>
    <div aria-busy={reading}>
      {state.kind === "loading" ? <p role="status">Reading saved gateway checks…</p> : null}
      {state.kind === "error" ? <>
        <p role="alert">Saved gateway checks could not be read. If the browser session expired, reopen Cozy SOC from the menu bar.</p>
        <button type="button" className="primary-action" onClick={reload}>Try again</button>
      </> : null}
      {state.kind === "ready" ? <HistoryDetails data={state.data} busy={reading} /> : null}
    </div>
    <details className="card-limits">
      <summary>What this shows and what it does not</summary>
      <p>These are saved ICMP checks of one private IPv4 address, whose gateway role is unverified. They do not measure current connectivity, DNS, whole-network quality, security, or monitoring coverage.</p>
      <p>This list reads stored results. It never repeats a check and does not renew approval to run one: a new check needs its own review and approval, unless automatic checks are on under their own standing approval.</p>
      <p>Expired or missing records are not reconstructed. Older retained runs can be inspected with their run reference using the native history command; a reference grants no execution authority.</p>
    </details>
  </section>;
}
function HistoryDetails({ data, busy }: { data: GatewayHistory; busy: boolean }) {
  return <>
    <p role="status" className="card-read-line">Saved results from <HistoryTime value={data.since} /> to <HistoryTime value={data.as_of} /> · up to 20 shown.</p>
    {!data.enrolled ? <p>No network was enrolled at this read. History is selected only for the enrolled scope; enrollment and monitoring enablement are separate choices.</p> : data.runs.length === 0 && !data.scan_truncated ? <p>No gateway checks are saved for this period. This does not prove no traffic was sent or that the network is healthy.</p> : null}
    {/* More than 20 saved checks is the normal case with automatic checks on,
        so it is a plain line. A read that stopped at its record limit may have
        missed runs inside the list's own period, which is worth a warning. */}
    {data.scan_truncated ? <p role="note" className="gateway-history-warning">This list may be missing checks: the record read limit was reached{data.truncated ? ", and so was the 20-run limit" : ""}. More retained checks may exist.</p>
      : data.truncated ? <p role="note" className="card-read-line">Only the 20 most recent are listed: the 20-run limit was reached. More retained checks may exist.</p> : null}
    <GatewayChart data={data} />
    <HistoryRuns runs={data.runs} kind="check" usualLabel="answered all three requests" usual={(run) => run.outcome === "completed" && run.evidence === "all-replied"}
      millis={(run) => run.measurement?.complete && run.measurement.mean_rtt_ns !== undefined ? run.measurement.mean_rtt_ns / 1000000 : undefined}
      startedAt={(run) => run.measurement?.started_at ?? run.last_audit_at} render={(run) => <RunDetails run={run} />} />
    <HistoryExport busy={busy} data={data} label="gateway" filename="cozysoc-gateway-history.json" serialize={gatewayHistoryExportJSON} privacy="The file can include private target and source IP addresses, interface details and run references." />
  </>;
}
function RunDetails({ run }: { run: HistoryRun }) {
  const copy = evidenceCopy[run.evidence], m = run.measurement;
  return <details>
    <summary><strong>{run.target} · {copy.title}</strong><span>{m ? "Sample started" : "Last audit"}: <HistoryTime value={m?.started_at ?? run.last_audit_at} />{m?.complete && m.mean_rtt_ns !== undefined ? ` · ${(m.mean_rtt_ns / 1000000).toFixed(1)} ms mean` : ""}{run.approval === "automatic" ? " · Automatic" : ""}</span></summary>
    <p>{copy.explanation}</p>
    <dl className="local-quality-facts">
      <div><dt>Historical source</dt><dd>This controller · {run.source} via {run.interface_name} (index {run.interface_index})</dd></div>
      <div><dt>Execution outcome</dt><dd>{outcomeCopy[run.outcome]} · separate from connectivity</dd></div>
      <div><dt>Assessment confidence</dt><dd>{run.confidence === "limited" ? "Limited to this historical target sample" : "Unknown — no complete measurement"}</dd></div>
      <div><dt>Last retained record</dt><dd><HistoryTime value={run.last_audit_at} /></dd></div>
      <div><dt>Approval</dt><dd>{run.approval === "automatic" ? "Automatic check, under your standing approval of automatic checks" : "One-shot check, approved by a person in Terminal or the browser"}</dd></div>
      <div><dt>Retained records</dt><dd>Authorization: {run.authorization_retained ? "retained" : "missing"}; run start: {run.admission_retained ? "retained" : "missing"}; result: {run.terminal_retained ? "retained" : "missing"}</dd></div>
      {m ? <>
        <div><dt>Sample completeness</dt><dd>{m.complete ? "Complete" : "Incomplete"}</dd></div>
        <div><dt>Sample started</dt><dd><HistoryTime value={m.started_at} /></dd></div>
        <div><dt>Sample completed</dt><dd>{m.completed_at ? <HistoryTime value={m.completed_at} /> : "Not recorded"}</dd></div>
        <div><dt>Request counts{m.complete ? "" : " (partial)"}</dt><dd>{m.send_calls} send calls · {m.accepted_requests} accepted · {m.replies} replies · {m.timeouts} timeouts</dd></div>
        {m.complete ? <div><dt>ICMP reply loss at sample time</dt><dd>{(100 * m.timeouts / m.accepted_requests).toFixed(1)}% · only this target and request window</dd></div> : null}
        <div><dt>Mean round-trip time</dt><dd>{m.mean_rtt_ns === undefined ? "Unknown" : `${(m.mean_rtt_ns / 1000000).toFixed(3)} ms`}</dd></div>
      </> : null}
      <div><dt>Run reference</dt><dd>{run.run_id}</dd></div>
    </dl>
    <p><strong>Next step:</strong> {copy.next}</p>
    <p>The source and interface describe the original check, not the controller's current network.</p>
  </details>;
}
function HistoryTime({ value }: { value: string }) {
  return <time dateTime={value}>{new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "medium" }).format(new Date(value))}</time>;
}
