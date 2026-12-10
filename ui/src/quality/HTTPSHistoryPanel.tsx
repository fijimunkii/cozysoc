import { useAutoRead } from "../auto-read";
import { HTTPSChart } from "./CheckCharts";
import { loadHTTPSHistoryFromWeb, type HTTPSHistory, type HTTPSHistoryLoader, type HTTPSHistoryRun, type HTTPSEvidence, type HTTPSOutcome } from "./https-history";
import { HistoryExport } from "./HistoryExport";
import { httpsHistoryExportJSON } from "./history-export";
import "./local-quality.css";
import "./gateway-history.css";
import "./https-history.css";
const titles: Record<HTTPSEvidence, string> = {
 unknown: "No usable measurement", "not-measured": "Not measured", incomplete: "Incomplete exchange", timeout: "Phase timed out",
 "connection-failure": "Connection failed", "transport-failure": "Transport failed", "tls-failure": "TLS verification or handshake failed",
 "protocol-failure": "HTTP protocol failed", "status-response": "HTTP status received", "redirect-response": "HTTP redirect received",
};
const outcomeCopy: Record<HTTPSOutcome, string> = { unknown: "Unknown", completed: "Completed", blocked: "Blocked before execution", canceled: "Canceled", failed: "Failed", indeterminate: "Indeterminate" };
export function HTTPSHistoryPanel({ mode, load = loadHTTPSHistoryFromWeb }: { mode: "live" | "demo"; load?: HTTPSHistoryLoader }) {
  if (mode === "demo") return <section className="product-card gateway-history https-history" aria-labelledby="https-history-title">
    <p className="eyebrow">Network checks · history</p><h2 id="https-history-title">Recent HTTPS checks</h2>
    <p>Synthetic demo: retained HTTPS history is not loaded. Return to live data to read this controller's stored checks.</p>
  </section>;
  return <LiveHistoryPanel load={load} />;
}

function LiveHistoryPanel({ load }: { load: HTTPSHistoryLoader }) {
  const { state, reading, reload } = useAutoRead(load);
  return <section className="product-card gateway-history https-history" aria-labelledby="https-history-title">
    <p className="eyebrow">Network checks · history</p><h2 id="https-history-title">Recent HTTPS checks</h2>
    <p>Saved results of the HTTPS checks sent to your saved targets, newest first.</p>
    <div aria-busy={reading}>
      {state.kind === "loading" ? <p role="status">Reading saved HTTPS checks…</p> : null}
      {state.kind === "error" ? <>
        <p role="alert">Saved HTTPS checks could not be read. If the browser session expired, reopen Cozy SOC from the menu bar.</p>
        <button type="button" className="primary-action" onClick={reload}>Try again</button>
      </> : null}
      {state.kind === "ready" ? <HistoryDetails data={state.data} busy={reading} /> : null}
    </div>
    <details className="card-limits">
      <summary>What this shows and what it does not</summary>
      <p>These records describe one selected HTTPS endpoint and request at the original time. HTTP errors and redirects are responses, not packet loss. A single result does not establish current internet availability, a captive portal, security, or monitoring coverage.</p>
      <p>This list reads stored results. It never repeats a check and does not renew approval to run one: a new check needs the experimental controller opt-in and its own one-shot approval.</p>
      <p>Expired or missing records are not reconstructed. Older retained runs can be inspected with their run reference using the native history command; a reference grants no execution authority.</p>
    </details>
  </section>;
}
function HistoryDetails({ data, busy }: { data: HTTPSHistory; busy: boolean }) {
  return <>
    <p role="status" className="card-read-line">Saved results from <HistoryTime value={data.since} /> to <HistoryTime value={data.as_of} /> · up to 20 shown.</p>
    {!data.enrolled ? <p>No network was enrolled at this read. History is selected only for the enrolled scope; enrollment and monitoring enablement are separate choices.</p> : data.runs.length === 0 && !data.scan_truncated ? <p>No HTTPS checks are saved for this period. This does not prove no traffic was sent or that the network is healthy.</p> : null}
    {data.scan_truncated ? <p role="note" className="gateway-history-warning">This list may be missing checks: the record read limit was reached{data.truncated ? ", and so was the 20-run limit" : ""}. More retained checks may exist.</p>
      : data.truncated ? <p role="note" className="card-read-line">Only the 20 most recent are listed: the 20-run limit was reached. More retained checks may exist.</p> : null}
    <HTTPSChart data={data} />
    {data.runs.length > 0 ? <ul className="gateway-history-list">{data.runs.map((run) => <li key={run.run_id}><RunDetails run={run} /></li>)}</ul> : null}
    <HistoryExport busy={busy} data={data} label="HTTPS" filename="cozysoc-https-history.json" serialize={httpsHistoryExportJSON} privacy="The file includes interface and saved selection references. Private endpoint addresses, TLS names, paths and response content are not in this browser snapshot." />
  </>;
}
function RunDetails({ run }: { run: HTTPSHistoryRun }) {
 const m = run.measurement;
 const title = !run.terminal_retained ? "Outcome unknown" : m?.status_code !== undefined ? `HTTP ${m.status_code} response` : titles[run.evidence];
 return <details>
  <summary><strong>{run.selection.method} · {title}</strong><span>{m ? "Sample started" : "Last audit"}: <HistoryTime value={m?.started_at ?? run.last_audit_at} />{summaryResult(run)}</span></summary>
  {!run.terminal_retained ? <p>No final record is retained. Missing records do not prove nothing was sent and do not authorize a retry.</p> : !m ? <p>A final execution record is retained without a usable HTTPS measurement.</p> : null}
  {run.evidence === "timeout" ? <p>The recorded phase reached its deadline. This does not prove packet loss or an internet outage.</p> : null}
  {run.evidence === "tls-failure" ? <p>TLS verification or negotiation failed. This alone does not establish interception or a security finding.</p> : null}
  {run.evidence === "redirect-response" ? <p>This is a 3xx response. The check did not follow redirects or read a response body.</p> : null}
  <dl className="local-quality-facts">
   <div><dt>Observation point</dt><dd>{run.interface_name} (index {run.interface_index}) · {run.selection.family.toUpperCase()}</dd></div>
   <div><dt>Expected HTTP status</dt><dd>{run.selection.expected_status}</dd></div>
   <div><dt>Status expectation</dt><dd>{run.expectation_matched === undefined ? "Unknown" : run.expectation_matched ? "Matched the recorded expectation" : "Differed from the recorded expectation"}</dd></div>
   <div><dt>Execution outcome</dt><dd>{outcomeCopy[run.outcome]} · separate from HTTP status</dd></div>
   <div><dt>Assessment confidence</dt><dd>{run.confidence === "limited" ? "Limited to this historical sample" : "Unknown"}</dd></div>
   <div><dt>Last retained record</dt><dd><HistoryTime value={run.last_audit_at} /></dd></div>
   <div><dt>Retained records</dt><dd>Approval: {run.authorization_retained ? "retained" : "missing"}; run start: {run.admission_retained ? "retained" : "missing"}; result: {run.terminal_retained ? "retained" : "missing"}</dd></div>
   {m ? <>
    <div><dt>Sample started</dt><dd><HistoryTime value={m.started_at} /></dd></div>
    <div><dt>Sample ended</dt><dd><HistoryTime value={m.completed_at} /></dd></div>
    <div><dt>Last phase</dt><dd>{{ "": "Not measured", connect: "Connection", tls: "TLS handshake", request: "HTTP request" }[m.stage]}</dd></div>
    <div><dt>HTTP request submission</dt><dd>{m.request === "accepted" ? "Accepted by the socket" : m.request === "not-sent" ? "HTTP request not sent; connection or TLS traffic may have occurred" : "Uncertain"}</dd></div>
    {m.status_code !== undefined ? <div><dt>Received HTTP status</dt><dd>{m.status_code}</dd></div> : null}
    <div><dt>Time to final response header</dt><dd>{m.response_time_ns === undefined ? "Unknown" : `${(m.response_time_ns / 1000000).toFixed(3)} ms`} · includes connection/TLS work, not pure network RTT</dd></div>
   </> : null}
   <div><dt>Selection reference</dt><dd>{run.selection.id}</dd></div>
   <div><dt>Endpoint reference</dt><dd>{run.selection.endpoint_id}</dd></div>
   <div><dt>Request reference</dt><dd>{run.selection.request_id}</dd></div>
   <div><dt>Run reference</dt><dd>{run.run_id}</dd></div>
  </dl>
  <p>A matching status does not prove body correctness. Compare evidence from the same time; any new check needs a separate one-shot review and approval in the browser or native command.</p>
  <p>Private endpoint addresses, TLS names, request paths and response content are not loaded here. The historical interface may differ from the controller's current network.</p>
 </details>;
}
// The measured result for the summary line, only where a final HTTP status
// was received: whether it met the recorded expectation and how long the
// final response header took.
function summaryResult(run: HTTPSHistoryRun): string {
  const m = run.measurement;
  if (!run.terminal_retained || m?.status_code === undefined) return "";
  const expectation = run.expectation_matched === undefined ? "" : run.expectation_matched ? " · as expected" : " · not the expected status";
  return `${expectation}${m.response_time_ns === undefined ? "" : ` · ${(m.response_time_ns / 1000000).toFixed(1)} ms to header`}`;
}
function HistoryTime({ value }: { value: string }) {
  return <time dateTime={value}>{new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "medium" }).format(new Date(value))}</time>;
}
