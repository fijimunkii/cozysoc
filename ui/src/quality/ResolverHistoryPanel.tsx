import { useAutoRead } from "../auto-read";
import { loadResolverHistoryFromWeb, type ResolverHistory, type ResolverHistoryLoader, type ResolverHistoryRun, type ResolverEvidence, type ResolverOutcome } from "./resolver-history";
import { HistoryExport } from "./HistoryExport";
import { ResolverChart } from "./CheckCharts";
import { HistoryRuns } from "./HistoryRuns";
import { resolverHistoryExportJSON } from "./history-export";
import "./local-quality.css";
import "./gateway-history.css";
const titles: Record<ResolverEvidence, string> = {
  unknown: "No usable measurement", "not-measured": "Not measured", incomplete: "Incomplete exchange", timeout: "No matched reply before timeout",
  "transport-failure": "Transport failure", answer: "Answer returned", nxdomain: "Name does not exist (NXDOMAIN)", "no-data": "No data of this type (NODATA)",
  refused: "Query refused (REFUSED)", "server-failure": "Resolver reported failure (SERVFAIL)", "format-error": "Query format error (FORMERR)",
  "not-implemented": "Operation unsupported (NOTIMP)", "other-response-error": "Other DNS error reply", referral: "Referral returned",
  truncated: "Truncated reply", "unclassified-response": "Unclassified reply",
};
const outcomeCopy: Record<ResolverOutcome, string> = { unknown: "Unknown", completed: "Completed", blocked: "Blocked before execution", canceled: "Canceled", failed: "Failed", indeterminate: "Indeterminate" };
export function ResolverHistoryPanel({ mode, load = loadResolverHistoryFromWeb }: { mode: "live" | "demo"; load?: ResolverHistoryLoader }) {
  if (mode === "demo") return <section className="product-card gateway-history" aria-labelledby="resolver-history-title">
    <p className="eyebrow">Network checks · history</p><h2 id="resolver-history-title">Recent DNS checks</h2>
    <p>Synthetic demo: retained resolver history is not loaded. Return to live data to read this controller's stored checks.</p>
  </section>;
  return <LiveHistoryPanel load={load} />;
}

function LiveHistoryPanel({ load }: { load: ResolverHistoryLoader }) {
  const { state, reading, reload } = useAutoRead(load);
  return <section className="product-card gateway-history" aria-labelledby="resolver-history-title">
    <p className="eyebrow">Network checks · history</p><h2 id="resolver-history-title">Recent DNS checks</h2>
    <p>Saved results of the DNS checks sent to your saved resolver, newest first.</p>
    <div aria-busy={reading}>
      {state.kind === "loading" ? <p role="status">Reading saved DNS checks…</p> : null}
      {state.kind === "error" ? <>
        <p role="alert">Saved DNS checks could not be read. If the browser session expired, reopen Cozy SOC from the menu bar.</p>
        <button type="button" className="primary-action" onClick={reload}>Try again</button>
      </> : null}
      {state.kind === "ready" ? <HistoryDetails data={state.data} busy={reading} /> : null}
    </div>
    <details className="card-limits">
      <summary>What this shows and what it does not</summary>
      <p>These records describe one selected resolver and question at the original sample time. A DNS error reply is a response, not packet loss. A timeout or one resolver failure does not prove an internet outage, current DNS health, security, or monitoring coverage.</p>
      <p>This list reads stored results. It never repeats a check and does not renew approval to run one: a new check needs the experimental controller opt-in and its own one-shot approval, unless automatic checks are on under their own standing approval (<code>cozysoc automatic-checks</code>).</p>
      <p>Expired or missing records are not reconstructed. Older retained runs can be inspected with their run reference using the native history command; a reference grants no execution authority.</p>
    </details>
  </section>;
}
function HistoryDetails({ data, busy }: { data: ResolverHistory; busy: boolean }) {
  return <>
    <p role="status" className="card-read-line">Saved results from <HistoryTime value={data.since} /> to <HistoryTime value={data.as_of} /> · up to 20 shown.</p>
    {!data.enrolled ? <p>No network was enrolled at this read. History is selected only for the enrolled scope; enrollment and monitoring enablement are separate choices.</p> : data.runs.length === 0 && !data.scan_truncated ? <p>No DNS checks are saved for this period. This does not prove no traffic was sent or that the network is healthy.</p> : null}
    {data.scan_truncated ? <p role="note" className="gateway-history-warning">This list may be missing checks: the record read limit was reached{data.truncated ? ", and so was the 20-run limit" : ""}. More retained checks may exist.</p>
      : data.truncated ? <p role="note" className="card-read-line">Only the 20 most recent are listed: the 20-run limit was reached. More retained checks may exist.</p> : null}
    <ResolverChart data={data} />
    <HistoryRuns runs={data.runs} kind="check" usualLabel="returned the expected reply" usual={(run) => run.outcome === "completed" && run.terminal_retained && run.expectation_matched === true}
      millis={(run) => run.measurement?.exchange === "response-received" ? (run.measurement.response_time_ns === undefined ? undefined : run.measurement.response_time_ns / 1000000) : undefined}
      startedAt={(run) => run.measurement?.started_at ?? run.last_audit_at} render={(run) => <RunDetails run={run} />} />
    <HistoryExport busy={busy} data={data} label="DNS" filename="cozysoc-dns-history.json" serialize={resolverHistoryExportJSON} privacy="The file includes interface and saved selection references. Private query names, resolver addresses and raw answers are not in this browser snapshot." />
  </>;
}
function RunDetails({ run }: { run: ResolverHistoryRun }) {
  const m = run.measurement, title = run.terminal_retained ? titles[run.evidence] : "Outcome unknown";
  return <details>
    <summary><strong>{run.selection.query_type} · {title}</strong><span>{m ? "Sample started" : "Last audit"}: <HistoryTime value={m?.started_at ?? run.last_audit_at} />{summaryResult(run)}{run.approval === "automatic" ? " · Automatic" : ""}</span></summary>
    {!run.terminal_retained ? <p>No final record is retained. This may reflect interruption, an in-flight check, or retention. Missing records do not prove nothing was sent and do not authorize a retry.</p> : !m ? <p>A final execution record is retained without a usable DNS measurement.</p> : null}
    {run.evidence === "timeout" ? <p>The request was accepted, but no matching reply arrived before the bounded timeout. Filtering, resolver behavior, or the path may explain it; this alone cannot establish an internet outage.</p> : null}
    {m?.exchange === "response-received" ? <p>The selected resolver sent a matching DNS reply during this sample. A negative or error reply is still a response; it does not measure packet loss or prove answer correctness.</p> : null}
    {run.evidence === "incomplete" || run.evidence === "transport-failure" ? <p>The exchange did not produce a complete response or timeout sample. Unsent or uncertain requests are not counted as packet loss.</p> : null}
    <dl className="local-quality-facts">
      <div><dt>Historical observer</dt><dd>This controller · {run.interface_name} (index {run.interface_index})</dd></div>
      <div><dt>Query profile</dt><dd>{run.selection.family.toUpperCase()} transport · UDP · {run.selection.query_type} question</dd></div>
      <div><dt>Recorded expectation</dt><dd>{run.selection.expect === "answer" ? "Answer" : run.selection.expect === "nxdomain" ? "NXDOMAIN" : "NODATA"}</dd></div>
      <div><dt>Expectation match at sample time</dt><dd>{run.expectation_matched === undefined ? "Unknown" : run.expectation_matched ? "Matched the recorded expectation" : "Differed from the recorded expectation"}</dd></div>
      <div><dt>Execution outcome</dt><dd>{outcomeCopy[run.outcome]} · separate from DNS result</dd></div>
      <div><dt>Assessment confidence</dt><dd>{run.confidence === "limited" ? "Limited to this historical query sample" : "Unknown"}</dd></div>
      <div><dt>Last retained record</dt><dd><HistoryTime value={run.last_audit_at} /></dd></div>
      <div><dt>Approval</dt><dd>{run.approval === "automatic" ? "Automatic check, under your standing approval of automatic checks" : "One-shot check, approved by a person in Terminal or the browser"}</dd></div>
      <div><dt>Retained records</dt><dd>Authorization: {run.authorization_retained ? "retained" : "missing"}; run start: {run.admission_retained ? "retained" : "missing"}; result: {run.terminal_retained ? "retained" : "missing"}</dd></div>
      {m ? <>
        <div><dt>Sample started</dt><dd><HistoryTime value={m.started_at} /></dd></div>
        <div><dt>Sample ended</dt><dd><HistoryTime value={m.completed_at} /></dd></div>
        <div><dt>Request submission</dt><dd>{m.request === "accepted" ? "Accepted by the socket" : m.request === "not-sent" ? "Not sent in this sample" : "Uncertain"}</dd></div>
        {m.rcode !== undefined ? <div><dt>DNS response code</dt><dd>{m.rcode}</dd></div> : null}
        <div><dt>Matched response time</dt><dd>{m.response_time_ns === undefined ? "Unknown" : `${(m.response_time_ns / 1000000).toFixed(3)} ms`}</dd></div>
      </> : null}
      <div><dt>Selection reference</dt><dd>{run.selection.id}</dd></div>
      <div><dt>Resolver reference</dt><dd>{run.selection.resolver_id}</dd></div>
      <div><dt>Query reference</dt><dd>{run.selection.query_id}</dd></div>
      <div><dt>Run reference</dt><dd>{run.run_id}</dd></div>
    </dl>
    <p><strong>Next step:</strong> Compare evidence from the same time and review the original query expectation and resolver policy. A differing reply alone does not prove a broken resolver. Any new check needs a separate one-shot review and approval in the browser or native command.</p>
    <p>References identify the original saved selection. Private query names, resolver addresses, and raw answers are not loaded here. The historical interface may differ from the controller's current network.</p>
  </details>;
}
// The measured result for the summary line, only where a matching reply was
// received: whether it met the recorded expectation and how long it took.
function summaryResult(run: ResolverHistoryRun): string {
  const m = run.measurement;
  if (!run.terminal_retained || m?.exchange !== "response-received") return "";
  const expectation = run.expectation_matched === undefined ? "" : run.expectation_matched ? " · as expected" : " · not the expected reply";
  return `${expectation}${m.response_time_ns === undefined ? "" : ` · ${(m.response_time_ns / 1000000).toFixed(1)} ms`}`;
}
function HistoryTime({ value }: { value: string }) {
  return <time dateTime={value}>{new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "medium" }).format(new Date(value))}</time>;
}
