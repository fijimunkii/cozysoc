import { useMemo } from "react";

import { Sparkline } from "../charts/Sparkline";
import { fullTime } from "../charts/scale";
import { TimeSeriesChart, type SeriesPoint } from "../charts/TimeSeriesChart";
import type { GatewayHistory, HistoryEvidence, HistoryRun } from "./gateway-history";
import type { HTTPSEvidence, HTTPSHistory, HTTPSHistoryRun } from "./https-history";
import type { ResolverEvidence, ResolverHistory, ResolverHistoryRun } from "./resolver-history";

// Charts of saved check runs. They picture the same runs the lists below
// them describe; like the lists, they show what was recorded, never the
// network's state now or its health.

const gatewayWords: Record<HistoryEvidence, string> = {
  "all-replied": "All three requests answered", "some-replies": "Some requests answered", "no-replies": "No requests answered",
  incomplete: "Incomplete sample", "no-measurement": "No usable measurement", "execution-only": "Execution record only", "missing-terminal": "Outcome unknown",
};

export function gatewayPoints(runs: readonly HistoryRun[]): SeriesPoint[] {
  return runs.map((run) => {
    const m = run.measurement;
    const value = m?.complete && m.mean_rtt_ns !== undefined ? m.mean_rtt_ns / 1e6 : undefined;
    return { at: Date.parse(m?.started_at ?? run.last_audit_at), value, mark: value !== undefined && run.evidence === "some-replies" ? "attention" : undefined,
      detail: `${gatewayWords[run.evidence]}${m?.complete ? ` · ${m.replies} of ${m.accepted_requests} replies` : ""}${run.approval === "automatic" ? " · automatic" : ""}` };
  });
}

// A run that did not complete says how it ended, whatever its evidence.
const outcomeWords = { unknown: "Outcome unknown", completed: "Completed", blocked: "Blocked before execution", canceled: "Canceled", failed: "Failed", indeterminate: "Indeterminate" } as const;
function ended(run: { terminal_retained: boolean; outcome: keyof typeof outcomeWords }, completed: string): string {
  if (!run.terminal_retained) return "Outcome unknown";
  return run.outcome === "completed" ? completed : `${outcomeWords[run.outcome]}${completed === outcomeWords.unknown ? "" : ` · ${completed}`}`;
}

const resolverWords: Record<ResolverEvidence, string> = {
  answer: "Answer", nxdomain: "Name does not exist", "no-data": "No data for this name", timeout: "No reply in time", "transport-failure": "Could not be sent or received",
  incomplete: "Incomplete sample", "not-measured": "Not measured", unknown: "Outcome unknown", refused: "Refused", "server-failure": "Server failure",
  "format-error": "Format error", "not-implemented": "Not implemented", "other-response-error": "Error reply", referral: "Referral", truncated: "Truncated reply", "unclassified-response": "Unclassified reply",
};
// Replies that are an answer of some kind; any other reply needs a look even
// when no expectation applies to it.
const resolverAnswers: readonly ResolverEvidence[] = ["answer", "nxdomain", "no-data"];

export function resolverPoints(runs: readonly ResolverHistoryRun[]): SeriesPoint[] {
  return runs.map((run) => {
    const m = run.measurement;
    const value = run.terminal_retained && m?.exchange === "response-received" && m.response_time_ns !== undefined ? m.response_time_ns / 1e6 : undefined;
    const expected = run.expectation_matched === undefined ? "" : run.expectation_matched ? " · as expected" : " · not the expected reply";
    const attention = run.expectation_matched === false || !resolverAnswers.includes(run.evidence);
    return { at: Date.parse(m?.started_at ?? run.last_audit_at), value, mark: value !== undefined && attention ? "attention" : undefined,
      detail: `${ended(run, resolverWords[run.evidence])}${expected}` };
  });
}

const httpsWords: Record<HTTPSEvidence, string> = {
  "status-response": "Response", "redirect-response": "Redirect", timeout: "Timed out", "connection-failure": "Could not connect", "transport-failure": "Transport failure",
  "tls-failure": "TLS failure", "protocol-failure": "Protocol failure", incomplete: "Incomplete sample", "not-measured": "Not measured", unknown: "Outcome unknown",
};

export function httpsPoints(runs: readonly HTTPSHistoryRun[]): SeriesPoint[] {
  return runs.map((run) => {
    const m = run.measurement;
    const value = run.terminal_retained && m?.exchange === "response-received" && m.response_time_ns !== undefined ? m.response_time_ns / 1e6 : undefined;
    const expected = run.expectation_matched === undefined ? "" : run.expectation_matched ? " · as expected" : " · not the expected status";
    return { at: Date.parse(m?.started_at ?? run.last_audit_at), value, mark: value !== undefined && run.expectation_matched === false ? "attention" : undefined,
      detail: `${ended(run, m?.status_code !== undefined ? `HTTP ${m.status_code}` : run.evidence === "timeout" && m?.stage ? `Timed out during ${m.stage === "tls" ? "TLS" : m.stage}` : httpsWords[run.evidence])}${expected}` };
  });
}

// A history chart spans its runs: from the oldest listed to the read's own
// time. The list beside it states the period that was read.
function chartWindow(history: { as_of: string; truncated: boolean; scan_truncated: boolean }, points: readonly SeriesPoint[], noun: string): { from: number; to: number; label: string } {
  const from = Math.min(...points.map((p) => p.at)), to = Date.parse(history.as_of);
  const bounded = history.truncated || history.scan_truncated;
  return { from, to, label: `${bounded ? "the newest" : "all"} ${points.length} saved ${points.length === 1 ? noun.replace(/s$/, "") : noun} since ${fullTime(from)}` };
}

// Gateway checks can include one-off checks of other addresses. The chart
// follows the address automatic checks use, if any are listed, otherwise
// that of the newest run, and says when others are left out. Automatic
// checks run only while macOS reports their address as this network's
// router, so that address is called the router; the address itself is kept
// in the smaller line.
// Points are built once per read, so a chart's selection lasts until the
// runs change.
export function GatewayChart({ data }: { data: GatewayHistory }) {
  const automatic = data.runs.find((run) => run.approval === "automatic");
  const target = (automatic ?? data.runs[0])?.target;
  const runs = useMemo(() => data.runs.filter((run) => run.target === target), [data.runs, target]);
  const points = useMemo(() => gatewayPoints(runs), [runs]);
  if (target === undefined) return null;
  const w = chartWindow(data, points, "checks");
  const others = data.runs.length - runs.length;
  return <TimeSeriesChart title={automatic !== undefined ? "Round-trip time to your router" : `Round-trip time to ${target}`} valueLabel="Mean round-trip time" missingLabel="No time"
    attentionLabel="Some requests unanswered" points={points} from={w.from} to={w.to}
    windowLabel={`${automatic !== undefined ? `${target} · ` : ""}${w.label}${others ? ` · ${others} ${others === 1 ? "check" : "checks"} of other addresses not shown` : ""}`} />;
}

export function ResolverChart({ data }: { data: ResolverHistory }) {
  const points = useMemo(() => resolverPoints(data.runs), [data.runs]);
  if (data.runs.length === 0) return null;
  const w = chartWindow(data, points, "checks");
  return <TimeSeriesChart title="DNS response time" valueLabel="Response time" missingLabel="No time" attentionLabel="Error or unexpected reply" points={points} from={w.from} to={w.to} windowLabel={w.label} />;
}

export function HTTPSChart({ data }: { data: HTTPSHistory }) {
  const points = useMemo(() => httpsPoints(data.runs), [data.runs]);
  if (data.runs.length === 0) return null;
  const w = chartWindow(data, points, "checks");
  return <TimeSeriesChart title="HTTPS response time" valueLabel="Response time" missingLabel="No time" attentionLabel="Not the expected status" points={points} from={w.from} to={w.to} windowLabel={w.label} />;
}

// The Overview card's line: the approved address's recent checks.
export function GatewaySparkline({ runs }: { runs: readonly HistoryRun[] }) {
  return <Sparkline points={gatewayPoints(runs)} label={`Your router's last ${runs.length} checks`} valueLabel="Mean round-trip time" missingLabel="No time measured" attentionLabel="Some requests unanswered" />;
}
