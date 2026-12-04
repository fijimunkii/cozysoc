import { useEffect, useRef, useState } from "react";
import { type DiagnosisCycleLayer, loadQualityDiagnosisFromWeb, type QualityDiagnosis, type QualityDiagnosisLoader, type DiagnosisConclusion, type DiagnosisControllerGap, type DiagnosisRun } from "./quality-diagnosis";
import "./local-quality.css";
import "./gateway-history.css";
type View = { kind: "idle" | "loading" | "error" } | { kind: "history"; data: QualityDiagnosis };
const copy: Record<DiagnosisConclusion, { title: string; explanation: string; next: string }> = {
  "not-enrolled": { title: "No network selected", explanation: "No enrolled network was available for this historical read.", next: "Review enrollment. Enrolling a network and enabling monitoring are separate choices; neither approves a check." },
  "history-incomplete": { title: "History is incomplete", explanation: "The bounded history read reached a limit. No comparison is made from this incomplete list.", next: "Inspect individual retained runs. Missing history does not prove that nothing was sent." },
  "insufficient-evidence": { title: "Not enough comparable evidence", explanation: "Samples from at least two of gateway, DNS and HTTPS are not available in a comparable time window. Missing or older evidence stays unknown.", next: "Review the selected runs and original times. Any new check needs a separate one-shot review and approval in the browser or native command." },
  "latest-run-unmeasured": { title: "Latest result cannot be compared", explanation: "At least one latest run has a missing, incomplete or unusable sample. An older success has not been substituted for it.", next: "Inspect the execution outcome and retained history. A missing result does not establish whether traffic was sent or authorize a retry." },
  "observation-context-mismatch": { title: "Checks came from different contexts", explanation: "The selected runs do not share an interface and transport family. IPv4 evidence cannot stand in for IPv6.", next: "Review each check in its original context before comparing results." },
  "observations-too-far-apart": { title: "Checks are too far apart", explanation: "The selected runs fall outside the supported comparison window.", next: "Use the original observation times. Reading again does not make old samples current." },
  "dns-query-issue-with-responses": { title: "DNS query problem alongside other replies", explanation: "The DNS query differed from its recorded expectation or failed, while another selected layer recorded replies nearby in time.", next: "Review the DNS result and original expectation. Resolver policy, filtering or upstream behavior remain possibilities; other replies do not prove the resolver path worked." },
  "icmp-misses-with-responses": { title: "ICMP misses alongside other replies", explanation: "The selected ICMP target missed replies while another selected layer received a response nearby in time. Negative and error DNS replies still count as responses.", next: "Review target and protocol behavior, including ICMP filtering, before inferring a wider problem. The target's gateway role is unverified." },
  "problems-across-selected-layers": { title: "Several selected checks recorded problems", explanation: "Checks in multiple layers recorded problems nearby in time. They may share dependencies; this does not establish an internet outage or a common cause.", next: "Inspect each original result and the observing interface before collecting any separately approved follow-up." },
  "selected-checks-matched": { title: "Selected checks met their expectations", explanation: "The compared samples met their selected expectations during this historical window. An expected negative DNS reply can be a match.", next: "Keep this conclusion limited to these checks and times. It does not prove current connectivity, general internet availability, security or coverage." },
  "external-check-issue-with-responses": { title: "HTTPS problem alongside other replies", explanation: "The selected HTTPS check failed or differed from its expected status while another layer recorded responses nearby in time. HTTP error statuses are still responses.", next: "Review the recorded stage, status and expectation. This does not diagnose an ISP outage or captive portal, and it does not authorize a retry." },
  "controller-continuity-unknown": { title: "Controller continuity is unknown", explanation: "These saved checks cannot show whether the controller recorded a gap in its health checks, restarted or had its clock reset between them, for example because they were saved before the controller stamped its records. Cozy SOC makes no comparison.", next: "Run the checks again so the controller can stamp them. A new check needs a separate one-shot review and approval." },
  "controller-observation-gap": { title: "The controller was not observing throughout these checks", explanation: "The controller recorded a gap in its regular health checks, restarted or had its clock reset while these checks were taken, so they are not comparable. A gap can mean the computer slept, or that the controller was held up or could not read its clock. Missing time is not network loss.", next: "Run the checks again. A gap, restart or clock reset is not a network result, and a new check needs a separate one-shot review and approval." },
  "controller-clock-changed": { title: "Saved times disagree with the controller's clock", explanation: "The saved times of these checks disagree with the controller's own clock by more than a second. The computer's clock may have been changed, or the controller stalled while saving them, so they are not compared. Cozy SOC makes no comparison. This says nothing about the network.", next: "Run the checks again. A new check needs a separate one-shot review and approval." },
  "mixed-or-limited-evidence": { title: "Evidence remains limited", explanation: "The selected checks can be compared, but their results do not support a wider explanation. A DNS reply may be truncated, a referral or unclassified.", next: "Inspect the individual observations before choosing a separately authorized follow-up." },
};
export function QualityDiagnosisPanel({ mode, load = loadQualityDiagnosisFromWeb }: { mode: "live" | "demo"; load?: QualityDiagnosisLoader }) {
  if (mode === "demo") return <section className="product-card gateway-history quality-diagnosis" aria-labelledby="quality-diagnosis-title"><p className="eyebrow">Network quality · historical comparison</p><h2 id="quality-diagnosis-title">What earlier checks suggest</h2><p>Synthetic demo: historical diagnosis is not loaded. Return to live data to read this controller's saved evidence.</p></section>;
  return <LiveDiagnosisPanel load={load} />;
}
function LiveDiagnosisPanel({ load }: { load: QualityDiagnosisLoader }) {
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
  async function readDiagnosis() {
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
      if (!controller.signal.aborted && request.current === controller) setView({ kind: "history", data });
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
  return <section className="product-card gateway-history quality-diagnosis" aria-labelledby="quality-diagnosis-title">
    <p className="eyebrow">Network quality · historical comparison</p><h2 id="quality-diagnosis-title">What earlier checks suggest</h2>
    <p>Compare the latest saved gateway, DNS and HTTPS checks. At least two layers are needed. This read sends no probes and grants no approval to repeat a check.</p>
    <div aria-busy={view.kind === "loading"}>
      {view.kind === "idle" ? <p>No comparison has been read yet. There is no background polling.</p> : null}
      {view.kind === "loading" ? <p role="status">Reading historical comparison…</p> : null}
      {view.kind === "error" ? <p role="alert">Historical comparison is unavailable. Retry the read; if the browser session expired, reopen the authenticated local Cozy SOC URL. The individual history views remain available.</p> : null}
      {view.kind === "history" ? <DiagnosisDetails data={view.data} /> : null}
    </div>
    <button type="button" className="primary-action" disabled={view.kind === "loading"} onClick={() => { void readDiagnosis(); }}>{view.kind === "error" ? "Retry comparison read" : view.kind === "history" ? "Refresh comparison" : "Read historical comparison"}</button>
    <p className="gateway-history-limits">This interpretation describes retained evidence, not current connectivity. Nearby times do not prove the same route or a shared cause. Saved runs do not provide a complete sleep, offline or network-change timeline. No local-link measurement is included. HTTPS describes only its selected endpoint and request, not general internet availability.</p>
  </section>;
}
const cycleLayerCopy: Record<DiagnosisCycleLayer, string> = { ran: "completed", skipped: "did not complete", disabled: "disabled in this controller", unknown: "unknown" };
function DiagnosisDetails({ data }: { data: QualityDiagnosis }) {
  const text = copy[data.conclusion];
  return <>
    <h3>{text.title}</h3><p>{text.explanation}</p>
    {data.controller_gap ? <p role="note">{controllerGapText(data.controller_gap)}</p> : null}
    <p><strong>Next step:</strong> {text.next}</p>
    <dl className="local-quality-facts">
      <div><dt>Confidence</dt><dd>{data.confidence === "limited" ? "Limited to the selected historical checks" : "Unknown — no supported comparison"}</dd></div>
      <div><dt>Compared runs</dt><dd>{data.cycle
        ? <>The automatic cycle that started at <HistoryTime value={data.cycle.started_at} />{data.cycle.finished ? "" : ", which has not finished; its missing checks are unknown"}</>
        : "Each layer's latest check that a person approved. Automatic checks are left out."}</dd></div>
      {data.cycle?.finished ? <div><dt>What the cycle ran</dt><dd>Gateway: {cycleLayerCopy[data.cycle.gateway]} · DNS: {cycleLayerCopy[data.cycle.resolver]}</dd></div> : null}
      <div><dt>History read at</dt><dd><HistoryTime value={data.read_at} /></dd></div>
      {data.assessment_at ? <div><dt>Original comparison time</dt><dd><HistoryTime value={data.assessment_at} /></dd></div> : null}
      {data.evidence_start && data.evidence_end ? <div><dt>Compared evidence window</dt><dd><HistoryTime value={data.evidence_start} /> to <HistoryTime value={data.evidence_end} /></dd></div> : null}
    </dl>
    <p>History window: <HistoryTime value={data.since} /> to <HistoryTime value={data.read_at} />. Each layer's history read is limited to 20 runs and 256 audit records. Samples must remain within the fixed 30-second comparison policy at the original comparison time.</p>
    {data.confidence === "limited" ? <p>The controller recorded no pause, restart or clock reset between the earliest and latest stamped records of the compared checks. Pauses are recorded when more than six seconds pass between the controller's health ticks, so a shorter interruption may not be. Nothing is known about other times.</p> : null}
    {data.truncated || data.scan_truncated ? <p role="note" className="gateway-history-warning">Comparison withheld: {data.truncated ? "a run limit was reached. " : ""}{data.scan_truncated ? "an audit read limit was reached. " : ""}More retained evidence may exist.</p> : null}
    {data.selected.length ? <ul className="gateway-history-list">{data.selected.map((run) => <li key={`${run.kind}-${run.run_id}`}><RunDetails run={run} compared={data.compared.some((ref) => ref.kind === run.kind && ref.run_id === run.run_id)} /></li>)}</ul> : null}
    <p>Refreshing reads stored evidence. It never replaces the original sample times or repeats a query.</p>
  </>;
}
function RunDetails({ run, compared }: { run: DiagnosisRun; compared: boolean }) {
  const httpsLabels = { unknown: "No result recorded", "not-measured": "Not measured", incomplete: "Incomplete exchange", timeout: "Timed out", "connection-failure": "Connection failed", "tls-failure": "TLS exchange failed", "transport-failure": "Transport failed after connecting", "protocol-failure": "No usable final HTTP header", "status-response": "HTTP response", "redirect-response": "Redirect response" };
  const statuses = { "missing-terminal": "Final record missing", "no-measurement": "No usable measurement", incomplete: "Incomplete sample", recorded: "Recorded sample" };
  return <details><summary><strong>{run.kind === "gateway" ? "Selected ICMP check" : run.kind === "resolver" ? "Selected DNS check" : "Selected HTTPS check"} · {statuses[run.sample_status]}</strong><span>{compared ? "Used in this comparison" : "Not compared"} · <HistoryTime value={run.last_audit_at} /></span></summary>
    <dl className="local-quality-facts">
      <div><dt>Historical interface</dt><dd>{run.interface_name} (index {run.interface_index})</dd></div>
      <div><dt>Execution outcome</dt><dd>{run.execution_outcome} · separate from the measured result</dd></div>
      {run.started_at ? <div><dt>Sample started</dt><dd><HistoryTime value={run.started_at} /></dd></div> : null}
      {run.completed_at ? <div><dt>Sample ended</dt><dd><HistoryTime value={run.completed_at} /></dd></div> : null}
      {run.selection ? <><div><dt>Recorded DNS expectation</dt><dd>{run.selection.expect === "answer" ? "Answer" : run.selection.expect === "nxdomain" ? "NXDOMAIN" : "NODATA"}</dd></div><div><dt>DNS query profile</dt><dd>{run.selection.family.toUpperCase()} transport · UDP · {run.selection.query_type} question</dd></div><div><dt>Selection reference</dt><dd>{run.selection.id}</dd></div></> : null}
      {run.https ? <>
        <div><dt>HTTPS request profile</dt><dd>{run.https.selection.method} · {run.https.selection.family.toUpperCase()} transport</dd></div>
        <div><dt>Recorded HTTP expectation</dt><dd>HTTP {run.https.selection.expected_status}</dd></div>
        <div><dt>HTTPS evidence</dt><dd>{run.https.measurement?.status_code !== undefined ? `HTTP ${run.https.measurement.status_code} response · ${run.https.expectation_matched ? "matched" : "differed from"} expectation` : httpsLabels[run.https.evidence]}</dd></div>
        {run.https.measurement ? <><div><dt>Exchange stage</dt><dd>{run.https.measurement.stage || "No stage recorded"} · {run.https.measurement.exchange}</dd></div><div><dt>HTTP request state</dt><dd>{run.https.measurement.request}</dd></div></> : null}
        {run.https.measurement?.response_time_ns !== undefined ? <div><dt>Time to final HTTP header</dt><dd>{run.https.measurement.response_time_ns / 1_000_000} ms</dd></div> : null}
        <div><dt>Retained HTTPS records</dt><dd>Authorization: {run.https.authorization_retained ? "retained" : "missing"} · Admission: {run.https.admission_retained ? "retained" : "missing"} · Final: {run.https.terminal_retained ? "retained" : "missing"}</dd></div>
        <div><dt>Selection reference</dt><dd>{run.https.selection.id}</dd></div>
      </> : null}
      <div><dt>Run reference</dt><dd>{run.run_id}</dd></div>
    </dl>
    {run.https ? <p>An HTTP request marked not-sent does not rule out connection or TLS traffic. The check followed no redirects and read no response body.</p> : null}
    <p>The reference identifies a saved run. It does not approve a retry; missing records do not prove that no traffic was sent.</p>
  </details>;
}
// The counts come from the controller's own record and describe the
// controller, not the network.
function controllerGapText(gap: DiagnosisControllerGap): string {
  if (gap.kind === "restarted") return "The controller restarted, or its clock was reset, between these checks, so they were not observed in one continuous controller run.";
  if (gap.gap_count === 1) return `The controller recorded no health check for about ${pausedDuration(gap.paused_ms)} while these checks were taken.`;
  return `The controller recorded ${gap.gap_count} gaps in its health checks, about ${pausedDuration(gap.paused_ms)} in all, while these checks were taken.`;
}
function pausedDuration(ms: number): string {
  if (ms < 1000) return `${ms} ms`;
  const seconds = Math.round(ms / 1000);
  if (seconds < 60) return `${seconds} s`;
  const minutes = Math.round(seconds / 60);
  if (minutes < 60) return `${minutes} min`;
  const hours = Math.floor(minutes / 60), rest = minutes % 60;
  return rest ? `${hours} h ${rest} min` : `${hours} h`;
}
function HistoryTime({ value }: { value: string }) { return <time dateTime={value}>{new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "medium" }).format(new Date(value))}</time>; }
