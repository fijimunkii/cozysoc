import { useMemo, useState } from "react";

import type { DeviceActivityItem, DeviceActivityList } from "../activity/activity";
import { useAutoRead } from "../auto-read";
import { isPrivateHardwareAddress } from "../devices/display";
import { shortTime } from "../quality/ConnectionSummary";
import { acknowledgeArrivalFinding, loadArrivalFindings, type ArrivalFindingItem, type ArrivalFindingList } from "./arrivals";
import "./arrivals.css";

// What went wrong with a review, if anything. "unknown" means a request may
// have been recorded: nothing more is sent until the list has been read again.
type ReviewProblem = null | "unknown";

export function ArrivalFindingsPage({ mode, onNavigate, activity, load = loadArrivalFindings, acknowledge = acknowledgeArrivalFinding }: {
  mode: "live" | "demo";
  onNavigate: (page: "devices" | "activity") => void;
  // The current activity window. A finding whose source observation is still
  // in it can be shown with the device's name and addresses.
  activity?: DeviceActivityList | null;
  load?: (signal: AbortSignal) => Promise<ArrivalFindingList>;
  acknowledge?: (findingID: string) => Promise<string>;
}) {
  if (mode === "demo") return <section className="product-card empty-product-state"><h2>Arrival findings are live evidence only</h2><p>The synthetic demo has no findings. Connect to a local controller to read retained Device Watch arrivals.</p></section>;
  return <LiveFindings onNavigate={onNavigate} activity={activity ?? null} load={load} acknowledge={acknowledge} />;
}

function LiveFindings({ onNavigate, activity, load, acknowledge }: {
  onNavigate: (page: "devices" | "activity") => void;
  activity: DeviceActivityList | null;
  load: (signal: AbortSignal) => Promise<ArrivalFindingList>;
  acknowledge: (findingID: string) => Promise<string>;
}) {
  const { state, reading, reload } = useAutoRead(load);
  // Reviews the controller confirmed during this visit, by finding. A list
  // read before one of them committed can arrive afterwards; the confirmed
  // review still shows.
  const [confirmed, setConfirmed] = useState<ReadonlyMap<string, string>>(new Map());
  const [pendingID, setPendingID] = useState<string | null>(null);
  const [problem, setProblem] = useState<ReviewProblem>(null);
  // Each first-seen observation in the activity window, by its observation.
  const seen = useMemo(() => new Map((activity?.items ?? []).filter((item) => item.kind === "first-observed").map((item) => [item.source.observation_id, item])), [activity]);
  const data = useMemo(() => state.kind !== "ready" ? null : { ...state.data, items: state.data.items.map((item) => {
    const at = item.acknowledged_at ?? confirmed.get(item.id);
    return at === undefined ? item : { ...item, acknowledged_at: at };
  }) }, [state, confirmed]);
  const unreviewed = data?.items.filter((item) => item.acknowledged_at === undefined) ?? [];
  const busy = pendingID !== null || problem !== null || reading;

  // Marks the given findings reviewed, one request each, in order. It stops
  // at the first request whose outcome is not known and leaves the list to be
  // read again instead of guessing which were recorded. When all are confirmed
  // the list is read again, so what stays on screen is the controller's record.
  async function review(items: ArrivalFindingItem[]): Promise<void> {
    if (busy || data === null) return;
    for (const item of items) {
      setPendingID(item.id);
      try {
        const at = await acknowledge(item.id);
        setConfirmed((current) => new Map(current).set(item.id, at));
      } catch {
        setPendingID(null);
        setProblem("unknown");
        return;
      }
    }
    setPendingID(null);
    reload();
  }

  return <div className="arrival-findings-page">
    <section className="product-card arrival-findings-card" aria-labelledby="arrival-findings-title">
      <header className="arrival-findings-header">
        <div>
          <h2 id="arrival-findings-title">New devices</h2>
          <p>Each entry is a device this Mac saw on your network for the first time. A device you know can also appear here after it changes its address. These are not security verdicts or desktop notifications.</p>
        </div>
        {unreviewed.length > 1 ? <button type="button" className="secondary-action" disabled={busy} onClick={() => void review(unreviewed)}>{pendingID !== null ? "Saving…" : `Mark all ${unreviewed.length} as reviewed`}</button> : null}
      </header>
      <div aria-busy={reading}>
        {state.kind === "loading" ? <p role="status">Reading retained findings…</p> : null}
        {state.kind === "error" ? <div role="alert"><h3>Findings are temporarily unavailable</h3><p>Other local evidence remains available.</p><button type="button" className="primary-action" onClick={reload}>Retry findings</button></div> : null}
        {problem !== null ? <div role="alert"><p>The acknowledgement could not be confirmed. Refresh findings to check its current state before trying again.</p><button type="button" className="secondary-action" onClick={() => { setProblem(null); reload(); }}>Refresh findings</button></div> : null}
        {data !== null ? <>
          {data.truncated ? <p role="status">Older arrival findings are outside this bounded view.</p> : null}
          {data.items.length === 0 ? <p>No retained arrival findings. This does not prove that no devices joined or that the network is fully observed.</p> :
            <ol className="arrival-findings-list">{data.items.map((item) => <FindingRow key={item.id} item={item} device={item.evidence_retained ? seen.get(item.evidence_observation_id) : undefined} pending={pendingID === item.id} disabled={busy} onReview={() => void review([item])} />)}</ol>}
        </> : null}
      </div>
      <div className="arrival-findings-actions"><button type="button" className="quiet-button" onClick={() => onNavigate("devices")}>Review devices</button><button type="button" className="quiet-button" onClick={() => onNavigate("activity")}>Review activity</button></div>
      <details className="card-limits">
        <summary>What this shows and what it does not</summary>
        <p>Entries come from Device Watch's passive neighbor cache. A returning device with a changed address, an observation gap, or incomplete visibility can look new.</p>
        <p>Marking an entry reviewed records review only; it does not verify identity or suppress later findings. An arrival alone calls for no network action: confirm identity from context you trust before changing a label.</p>
        <p>Only the newest 100 retained Device Watch arrivals can appear here. Source observations may expire independently, and a device's name and addresses are shown only when its first sighting is in the 24-hour activity read this page already has.</p>
      </details>
    </section>
  </div>;
}

function FindingRow({ item, device, pending, disabled, onReview }: { item: ArrivalFindingItem; device: DeviceActivityItem | undefined; pending: boolean; disabled: boolean; onReview: () => void }) {
  const title = device === undefined ? "New device" : `${device.user_label ?? "Unnamed device"} · ${device.address}`;
  return <li>
    <div className="arrival-finding-main">
      <h3>{title}</h3>
      <p>First seen <time dateTime={item.observed_at}>{shortTime(item.observed_at)}</time>{device ? <> · <code>{device.hardware_address}</code>{isPrivateHardwareAddress(device.hardware_address) ? " (private address)" : ""}</> : null}</p>
      {device === undefined ? <p className="arrival-finding-note">{item.evidence_retained ? "Its first sighting is not in the activity this page has read, so its addresses are not shown here." : "The source observation has expired or is unavailable; this finding remains historical."}</p> : null}
      <details className="arrival-finding-reference">
        <summary>Reference</summary>
        <dl><div><dt>Finding</dt><dd><code>{item.id}</code></dd></div><div><dt>Network scope</dt><dd><code>{item.scope_id}</code></dd></div><div><dt>Source observation</dt><dd><code>{item.evidence_observation_id}</code></dd></div><div><dt>Recorded</dt><dd><time dateTime={item.recorded_at}>{shortTime(item.recorded_at)}</time></dd></div></dl>
      </details>
    </div>
    {item.acknowledged_at
      ? <p className="arrival-finding-reviewed">Reviewed <time dateTime={item.acknowledged_at}>{shortTime(item.acknowledged_at)}</time></p>
      : <button type="button" className="secondary-action" disabled={disabled} aria-label={`Mark as reviewed: ${title}, first seen ${shortTime(item.observed_at)}`} onClick={onReview}>{pending ? "Saving…" : "Mark as reviewed"}</button>}
  </li>;
}
