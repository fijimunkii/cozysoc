import { useCallback } from "react";

import { useAutoRead } from "../auto-read";
import { automaticDoubt } from "./AutomaticChecksPanel";
import { GatewaySparkline } from "./CheckCharts";
import { loadAutomaticStatusFromWeb, type AutomaticStatus, type AutomaticStatusLoader } from "./automatic-checks";
import { loadGatewayHistoryFromWeb, type GatewayHistoryLoader, type HistoryRun } from "./gateway-history";
import { loadResolverHistoryFromWeb, type ResolverEvidence, type ResolverHistoryLoader, type ResolverHistoryRun } from "./resolver-history";

interface Summary {
  status: AutomaticStatus;
  // The saved runs, newest first. undefined: not read, because nothing is
  // scheduled that would save one. null: the read failed.
  gateway?: { runs: HistoryRun[]; partial: boolean } | null;
  resolver?: { runs: ResolverHistoryRun[]; partial: boolean } | null;
}

// A cycle's DNS run is taken within seconds of the cycle's own time.
const lastCycleSlackMS = 120_000;
const resolverCopy: Partial<Record<ResolverEvidence, string>> = {
  answer: "answer returned", nxdomain: "name does not exist", "no-data": "no data for this name", refused: "refused",
  "server-failure": "server failure", timeout: "no answer in time", "transport-failure": "could not be sent or received",
};

// The Overview's one-card answer to "what did the last check find?". It reads
// what the controller has saved: the automatic-check schedule, then the newest
// saved check of the address that schedule was approved for and, when a DNS
// check is part of the schedule, the newest saved automatic DNS run. A one-off
// check of some other address or DNS target is not what this card is about.
// It reports those checks, their target and their times: never the state of
// the connection now, and never that the address is in fact the gateway, which
// no check here verifies.
export function ConnectionSummary({ mode, loadStatus = loadAutomaticStatusFromWeb, loadGateway = loadGatewayHistoryFromWeb, loadResolver = loadResolverHistoryFromWeb, onOpen }: {
  mode: "live" | "demo";
  loadStatus?: AutomaticStatusLoader;
  loadGateway?: GatewayHistoryLoader;
  loadResolver?: ResolverHistoryLoader;
  onOpen: () => void;
}) {
  if (mode === "demo") return <article className="overview-card" aria-label="Network checks">
    <span>Network checks</span><strong>Not in the demo</strong>
    <p>The synthetic demo runs no checks and shows no saved results.</p>
  </article>;
  return <LiveSummary loadStatus={loadStatus} loadGateway={loadGateway} loadResolver={loadResolver} onOpen={onOpen} />;
}

function LiveSummary({ loadStatus, loadGateway, loadResolver, onOpen }: { loadStatus: AutomaticStatusLoader; loadGateway: GatewayHistoryLoader; loadResolver: ResolverHistoryLoader; onOpen: () => void }) {
  const load = useCallback(async (signal: AbortSignal): Promise<Summary> => {
    const status = await loadStatus(signal);
    if (status.state === "off") return { status };
    const [gateway, resolver] = await Promise.all([
      loadGateway(signal).then((history) => ({ runs: history.runs, partial: history.truncated || history.scan_truncated }), () => null),
      status.resolver_included ? loadResolver(signal).then((history) => ({ runs: history.runs, partial: history.truncated || history.scan_truncated }), () => null) : undefined,
    ]);
    return resolver === undefined ? { status, gateway } : { status, gateway, resolver };
  }, [loadStatus, loadGateway, loadResolver]);
  // An unconfirmed change to the schedule puts this summary in doubt too.
  const { state: read, reading, doubted } = useAutoRead(load, { doubt: automaticDoubt });
  const state = read.kind === "ready" && doubted ? { kind: "loading" as const } : read;

  const copy = state.kind === "ready" ? describe(state.data) : state.kind === "loading"
    ? { headline: "Reading…", lines: ["Reading the saved results of the latest checks."] }
    : { headline: "Checks unavailable", lines: ["The saved check results could not be read. They are read again with the next refresh."] };
  // The approved address's saved checks, for the card's line of recent times.
  const routerRuns = state.kind === "ready" && state.data.status.state !== "off" && state.data.gateway ? state.data.gateway.runs.filter((run) => run.target === state.data.status.gateway) : [];
  return <article className="overview-card" aria-label="Network checks" aria-busy={reading}>
    <span>Network checks</span>
    <strong role="status">{copy.headline}</strong>
    {routerRuns.length > 1 ? <GatewaySparkline runs={routerRuns} /> : null}
    {copy.lines.map((line) => <p key={line}>{line}</p>)}
    <button type="button" onClick={onOpen}>{state.kind === "ready" && state.data.status.state === "off" && !state.data.status.reason ? "Set up automatic checks" : "View network checks"}</button>
  </article>;
}

function describe({ status, gateway: gatewayRuns, resolver: resolverRuns }: Summary): { headline: string; lines: string[] } {
  if (status.state === "off") {
    return status.reason === "unavailable"
      ? { headline: "Not available", lines: ["This controller cannot run automatic checks."] }
      : { headline: "Off", lines: ["No check runs by itself. Turn on automatic checks to check your router every 15 minutes."] };
  }
  const lines: string[] = [];
  // The saved list holds every gateway check, including one-off checks of
  // other addresses; only the approved address's own runs answer this card.
  // Automatic checks run only while macOS reports that address as this
  // network's router, so the card calls it the router rather than showing
  // an address; the Network page has the address.
  const gateway = gatewayRuns?.runs.find((run) => run.target === status.gateway);
  let headline: string;
  if (gatewayRuns === null || gatewayRuns === undefined) {
    headline = "Result unavailable";
    lines.push("The saved gateway checks could not be read.");
  } else if (gateway === undefined && gatewayRuns.partial) {
    // The saved list is bounded. Other checks can fill it, so a check of the
    // approved address may be saved and simply not be among those read.
    headline = "Not in the recent list";
    lines.push("No check of your router is among the most recent saved checks. Older ones may be saved.");
  } else if (gateway === undefined) {
    // The saved list covers the last 24 hours, not everything retained.
    headline = "No recent check";
    lines.push("No check of your router is saved from the last 24 hours.");
  } else {
    headline = gateway.evidence === "all-replied" ? "Your router answered"
      : gateway.evidence === "some-replies" ? "Your router answered some requests"
      : gateway.evidence === "no-replies" ? "Your router did not answer"
      : "Last check has no result";
    const m = gateway.measurement;
    const counted = m?.complete ? `${m.replies} of ${m.accepted_requests} replies${m.mean_rtt_ns !== undefined ? ` · ${(m.mean_rtt_ns / 1_000_000).toFixed(1)} ms` : ""} · ` : "";
    lines.push(`Router: ${counted}${shortTime(m?.started_at ?? gateway.last_audit_at)}`);
  }
  if (resolverRuns === null) lines.push("DNS: the saved checks could not be read.");
  else if (resolverRuns !== undefined) {
    // The saved list holds automatic DNS runs of earlier schedules too, which
    // may have asked another resolver another question. Only a run from the
    // current schedule's last cycle is this schedule's result; the list does
    // not say which target a run used, so the cycle's own time decides.
    const cycleAt = status.last_cycle_at === undefined ? undefined : Date.parse(status.last_cycle_at);
    const resolver = cycleAt === undefined ? undefined : resolverRuns.runs.find((run) =>
      run.approval === "automatic" && Math.abs(Date.parse(run.measurement?.started_at ?? run.last_audit_at) - cycleAt) <= lastCycleSlackMS);
    // The controller reports the last cycle of the current approval, and
    // keeps it in memory. There is none after a new approval, and none after
    // the controller restarts, until the next cycle runs.
    if (cycleAt === undefined) lines.push("DNS: no cycle has run yet for this approval since the controller started.");
    else if (status.last_cycle?.resolver !== "ran") lines.push("DNS: the check did not complete in the last cycle.");
    else if (resolver === undefined) lines.push(resolverRuns.partial ? "DNS: the last cycle's check is not among the most recent saved checks." : "DNS: the last cycle's check is not in the saved list.");
    else {
      const result = resolverCopy[resolver.evidence] ?? "no usable result";
      const expected = resolver.expectation_matched === false ? ", not what you expected" : "";
      lines.push(`DNS: ${result}${expected} · ${shortTime(resolver.measurement?.started_at ?? resolver.last_audit_at)}`);
    }
  }
  if (status.state === "paused") lines.push(status.reason === "not-attached" ? "Paused: the controller could not confirm this Mac is on the approved network." : "Paused: the last cycle did not run.");
  else if (status.state === "stopped") lines.push("Stopped: turning checks off has not finished.");
  else lines.push("Runs every 15 minutes on the approved network.");
  return { headline, lines };
}

// A time today reads as a time; any other day carries its date.
export function shortTime(value: string, now: Date = new Date()): string {
  const at = new Date(value);
  const sameDay = at.getFullYear() === now.getFullYear() && at.getMonth() === now.getMonth() && at.getDate() === now.getDate();
  return new Intl.DateTimeFormat(undefined, sameDay ? { timeStyle: "short" } : { dateStyle: "medium", timeStyle: "short" }).format(at);
}
