import { useEffect, useMemo, useRef, useState } from "react";

import type { DeviceActivityItem, DeviceActivityList } from "../activity/activity";
import { createDoubt, useAutoRead, useDoubtPending } from "../auto-read";
import { deviceName, deviceSubtitle, isPrivateHardwareAddress, nameSourcePrefix } from "../devices/display";
import type { DevicePresence } from "../devices/devices";
import { shortTime } from "../quality/ConnectionSummary";
import { acknowledgeArrivalFinding, loadArrivalFindings, type ArrivalFindingItem, type ArrivalFindingList } from "./arrivals";
import "./arrivals.css";

// Raised when a review's outcome is unknown: the request may have been
// recorded. Nothing more is sent until a read that began afterwards has
// succeeded. It is kept here, not in the page, so leaving Findings while a
// review is pending and coming back does not lift it.
export const findingsDoubt = createDoubt();

export function ArrivalFindingsPage({ mode, onNavigate, activity, devices, devicesScope, load = loadArrivalFindings, acknowledge = acknowledgeArrivalFinding }: {
  mode: "live" | "demo";
  // The device list, by ID: a finding whose device it lists is named and
  // addressed as the device list does.
  devices?: ReadonlyMap<string, DevicePresence>;
  // The scope the device list was read for; a finding of another scope is
  // never named from it.
  devicesScope?: string | undefined;
  onNavigate: (page: "devices" | "activity") => void;
  // The current activity window. A finding whose source observation is still
  // in it can be shown with the device's name and addresses.
  activity?: DeviceActivityList | null;
  load?: (signal: AbortSignal) => Promise<ArrivalFindingList>;
  acknowledge?: (findingID: string) => Promise<string>;
}) {
  if (mode === "demo") return <section className="product-card empty-product-state"><h2>Arrival findings are live evidence only</h2><p>The synthetic demo has no findings. Connect to a local controller to read retained Device Watch arrivals.</p></section>;
  return <LiveFindings onNavigate={onNavigate} activity={activity ?? null} devices={devices} devicesScope={devicesScope} load={load} acknowledge={acknowledge} />;
}

function LiveFindings({ onNavigate, activity, devices, devicesScope, load, acknowledge }: {
  onNavigate: (page: "devices" | "activity") => void;
  activity: DeviceActivityList | null;
  devices: ReadonlyMap<string, DevicePresence> | undefined;
  devicesScope: string | undefined;
  load: (signal: AbortSignal) => Promise<ArrivalFindingList>;
  acknowledge: (findingID: string) => Promise<string>;
}) {
  const { state, reading, doubted, reload, answeredRaise } = useAutoRead(load, { doubt: findingsDoubt });
  const unconfirmed = useDoubtPending(findingsDoubt);
  const [rereadAfterDoubt, setRereadAfterDoubt] = useState(false);
  // Reviews the controller confirmed during this visit, by finding. A list
  // read before one of them committed can arrive afterwards; the confirmed
  // review still shows.
  const [confirmed, setConfirmed] = useState<ReadonlyMap<string, string>>(new Map());
  const [pendingID, setPendingID] = useState<string | null>(null);
  // Each first-seen observation in the activity window, by its observation.
  const seen = useMemo(() => new Map((activity?.items ?? []).filter((item) => item.kind === "first-observed").map((item) => [item.source.observation_id, item])), [activity]);
  const data = useMemo(() => state.kind !== "ready" || doubted ? null : { ...state.data, items: state.data.items.map((item) => {
    const at = item.acknowledged_at ?? confirmed.get(item.id);
    return at === undefined ? item : { ...item, acknowledged_at: at };
  }) }, [state, confirmed, doubted]);
  const unreviewed = data?.items.filter((item) => item.acknowledged_at === undefined) ?? [];
  const busy = pendingID !== null || unconfirmed || doubted || reading;
  // Each finding stays in the group it was first shown in for this visit:
  // one reviewed now is marked where it is rather than moved, so a row being
  // read or used is never taken away from under focus.
  // Only an entry that is no longer reviewed (the controller can drop a
  // review time that lies in the future after a clock step) moves, back to
  // To review. The groups are computed here and kept once committed.
  const committedGroups = useRef<ReadonlyMap<string, "to-review" | "reviewed">>(new Map());
  const groupOf = useMemo(() => {
    const groups = new Map(committedGroups.current);
    for (const item of data?.items ?? []) {
      if (!groups.has(item.id) || item.acknowledged_at === undefined) groups.set(item.id, item.acknowledged_at === undefined ? "to-review" : "reviewed");
    }
    return groups;
  }, [data]);
  useEffect(() => { committedGroups.current = groupOf; }, [groupOf]);
  // Where focus goes once a review run ends, when the button that started it
  // has gone and focus has fallen to the page: the entry's review time, or for
  // several entries the To review heading. It waits while the list is not on
  // screen, and falls back to the card's heading when the target is not
  // there once the list is. Focus the person has put elsewhere is left alone.
  const [restoreFocus, setRestoreFocus] = useState<string | null>(null);
  useEffect(() => {
    if (restoreFocus === null) return;
    const active = document.activeElement;
    if (active !== null && active !== document.body) { setRestoreFocus(null); return; }
    if (data === null) return;
    (document.getElementById(restoreFocus) ?? document.getElementById("arrival-findings-title"))?.focus();
    setRestoreFocus(null);
  }, [restoreFocus, data]);
  useEffect(() => {
    if (!unconfirmed || doubted || state.kind !== "ready") return;
    findingsDoubt.settle(answeredRaise);
    if (!findingsDoubt.pending()) setRereadAfterDoubt(true);
  }, [unconfirmed, doubted, state, answeredRaise]);

  // Marks the given findings reviewed, one request each, in order. It stops
  // at the first request whose outcome is not known and leaves the list to be
  // read again instead of guessing which were recorded. When all are confirmed
  // the list is read again, so what stays on screen is the controller's record.
  async function review(items: ArrivalFindingItem[]): Promise<void> {
    if (busy || data === null) return;
    setRereadAfterDoubt(false);
    for (const item of items) {
      // A review elsewhere may have become uncertain since this run began.
      if (findingsDoubt.pending()) break;
      setPendingID(item.id);
      try {
        const at = await acknowledge(item.id);
        setConfirmed((current) => new Map(current).set(item.id, at));
      } catch {
        setPendingID(null);
        setRestoreFocus("arrival-findings-title");
        findingsDoubt.raise();
        return;
      }
    }
    setPendingID(null);
    setRestoreFocus(items.length === 1 ? reviewedTimeID(items[0]!.id) : "arrival-findings-to-review");
    reload();
  }

  return <div className="arrival-findings-page">
    <section className="product-card arrival-findings-card" aria-labelledby="arrival-findings-title">
      <header className="arrival-findings-header">
        <div>
          <h2 id="arrival-findings-title" tabIndex={-1}>New devices</h2>
          <p>Each entry is a device this Mac saw on your network for the first time. A device you know can also appear here after it changes its address. These are not security verdicts or desktop notifications.</p>
        </div>
        {unreviewed.length > 1 ? <button type="button" className="secondary-action" disabled={busy} onClick={() => void review(unreviewed)}>{pendingID !== null ? "Saving…" : `Mark all ${unreviewed.length} as reviewed`}</button> : null}
      </header>
      <div aria-busy={reading}>
        {state.kind === "loading" || (state.kind === "ready" && doubted) ? <p role="status">Reading retained findings…</p> : null}
        {state.kind === "error" ? <div role="alert"><h3>Findings are temporarily unavailable</h3><p>Other local evidence remains available.</p><button type="button" className="primary-action" onClick={reload}>Retry findings</button></div> : null}
        {unconfirmed ? <p role="alert">The acknowledgement could not be confirmed. Findings are being read again, and nothing more is sent until they have been.</p> : null}
        {rereadAfterDoubt && !unconfirmed ? <p role="status">The last review could not be confirmed, so findings were read again. Check the list below before trying again.</p> : null}
        {data !== null ? <>
          {data.truncated ? <p role="status">Older arrival findings are outside this bounded view.</p> : null}
          {data.items.length === 0 ? <p>No retained arrival findings. This does not prove that no devices joined or that the network is fully observed.</p> : <>
            {/* What still needed a look when this visit first showed it comes
                first; entries already reviewed by then follow, quieter. The
                controller's order is kept within each group. */}
            {([["to-review", "To review"], ["reviewed", "Already reviewed"]] as const).map(([key, label]) => {
              const items = data.items.filter((item) => groupOf.get(item.id) === key);
              return items.length === 0 ? null :
              <section key={key} className={`arrival-findings-group arrival-findings-group--${key}`} aria-labelledby={`arrival-findings-${key}`}>
                <h3 className="arrival-findings-group__label" id={`arrival-findings-${key}`} tabIndex={-1}>{label} <span>{key === "to-review" ? items.filter((item) => item.acknowledged_at === undefined).length : items.length}</span></h3>
                <ol className="arrival-findings-list">{items.map((item) => <FindingRow key={item.id} item={item}
                  listed={item.device_id === undefined || devicesScope !== item.scope_id ? undefined : devices?.get(item.device_id)}
                  device={item.evidence_retained && activity?.scope_id === item.scope_id ? seen.get(item.evidence_observation_id) : undefined} pending={pendingID === item.id} disabled={busy} onReview={() => void review([item])} />)}</ol>
              </section>;
            })}
          </>}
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

function FindingRow({ item, listed, device, pending, disabled, onReview }: { item: ArrivalFindingItem; listed: DevicePresence | undefined; device: DeviceActivityItem | undefined; pending: boolean; disabled: boolean; onReview: () => void }) {
  // The device list names the device as it is now, and says where it is now;
  // its first sighting in the activity window, if read, says where it was
  // first seen. The two are never mixed.
  const title = listed !== undefined ? deviceName(listed) : device === undefined ? "New device" : `${device.user_label ?? "Unnamed device"} · ${device.address}`;
  return <li className={item.acknowledged_at ? "arrival-finding arrival-finding--reviewed" : "arrival-finding"}>
    <div className="arrival-finding-main">
      <h4>{title}</h4>
      <p className="arrival-finding-meta">
        <span>First seen <time dateTime={item.observed_at}>{shortTime(item.observed_at)}</time>{device ? <> at {device.address} · <code>{device.hardware_address}</code>{isPrivateHardwareAddress(device.hardware_address) ? " (private address)" : ""}</> : null}</span>
        {listed ? <span>Now: {nameSourcePrefix(listed)}{deviceSubtitle(listed)}</span> : null}
      </p>
      {device === undefined && listed === undefined ? <p className="arrival-finding-note">{item.evidence_retained ? "Its first sighting is not in the activity this page has read, so its addresses are not shown here." : "The source observation has expired or is unavailable; this finding remains historical."}</p> : null}
      <details className="arrival-finding-reference">
        <summary>Reference</summary>
        <dl><div><dt>Finding</dt><dd><code>{item.id}</code></dd></div><div><dt>Network scope</dt><dd><code>{item.scope_id}</code></dd></div><div><dt>Source observation</dt><dd><code>{item.evidence_observation_id}</code></dd></div><div><dt>Recorded</dt><dd><time dateTime={item.recorded_at}>{shortTime(item.recorded_at)}</time></dd></div></dl>
      </details>
    </div>
    {item.acknowledged_at
      ? <p className="arrival-finding-reviewed" id={reviewedTimeID(item.id)} tabIndex={-1}>Reviewed <time dateTime={item.acknowledged_at}>{shortTime(item.acknowledged_at)}</time></p>
      : <button type="button" className="secondary-action" disabled={disabled} aria-label={`Mark as reviewed: ${title}, first seen ${shortTime(item.observed_at)}`} onClick={onReview}>{pending ? "Saving…" : "Mark as reviewed"}</button>}
  </li>;
}

function reviewedTimeID(findingID: string): string {
  return `arrival-finding-reviewed-${findingID}`;
}
