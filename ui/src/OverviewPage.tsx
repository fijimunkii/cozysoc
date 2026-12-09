import type { ReactNode } from "react";

import type { AppData } from "./app-data";
import { useAutoRead } from "./auto-read";
import { coverageStatePresentation } from "./coverage/presentation";
import { deviceName, namedByRouter, deviceSubtitle, type AddressHints } from "./devices/display";
import { findingsDoubt } from "./findings/ArrivalFindingsPage";
import { loadArrivalFindings, type ArrivalFindingList } from "./findings/arrivals";
import { shortTime } from "./quality/ConnectionSummary";

type Destination = "devices" | "coverage" | "findings";
const recentDeviceCount = 6;

// The Overview answers three questions without a click: what is on the
// network, what the last checks found, and what Cozy SOC can and cannot see.
// `connection` is the network-check card; the app passes it in because it
// reads for itself.
export function OverviewPage({ data, mode, connection, hints, onNavigate, loadFindings = loadArrivalFindings }: {
  data: AppData;
  hints?: AddressHints;
  mode: "live" | "demo";
  connection: ReactNode;
  onNavigate: (page: Destination) => void;
  loadFindings?: (signal: AbortSignal) => Promise<ArrivalFindingList>;
}) {
  const devices = data.devices;
  const counts = devices === null ? null : {
    visible: devices.devices.filter((device) => device.state === "visible").length,
    known: devices.devices.length,
  };
  const report = data.coverage.reports.find((item) => item.capability_id === "device-watch") ?? data.coverage.reports[0];
  const coverage = report === undefined ? undefined : coverageStatePresentation(report.state);
  const knownLimits = report?.configured
    ? report.observation_points.reduce((total, point) => total + point.gaps.length, 0)
    : undefined;
  const recent = [...(devices?.devices ?? [])]
    .sort((left, right) => Date.parse(right.last_seen) - Date.parse(left.last_seen))
    .slice(0, recentDeviceCount);

  return (
    <section className="overview-page" aria-labelledby="overview-title">
      {mode === "live" && devices?.configured && devices.scope_id !== undefined ? <NewDevicesNotice load={loadFindings} scopeID={devices.scope_id} onReview={() => onNavigate("findings")} /> : null}
      <div className="overview-grid">
        <article className="overview-card" aria-label="Devices">
          <span>Devices</span>
          <strong>{counts === null ? "Unavailable" : devices?.configured ? `${counts.visible} visible now` : "Not watching yet"}</strong>
          <p>{counts === null
            ? "The device read failed, so current presence is unknown."
            : devices?.configured
              ? `${counts.known - counts.visible} not seen recently · ${counts.known} known`
              : "Devices appear here once a home network is authorized and Device Watch is on."}</p>
          <button type="button" onClick={() => onNavigate("devices")}>View devices</button>
        </article>
        {connection}
        <article className="overview-card" aria-label="Coverage">
          <span>Coverage</span>
          <strong>{coverage?.label ?? "No report yet"}</strong>
          <p>{coverage === undefined
            ? "The controller has not returned a coverage report."
            : knownLimits === undefined
              ? coverage.description
              : `${knownLimits} known ${knownLimits === 1 ? "limit" : "limits"} on what this Mac can see. Limits are listed, never turned into a score.`}</p>
          <button type="button" onClick={() => onNavigate("coverage")}>Review coverage</button>
        </article>
      </div>

      <div className="product-card overview-detail">
        <div className="section-heading-row overview-heading-row">
          <h2 id="overview-title">Seen most recently</h2>
          {devices?.configured ? <button type="button" className="quiet-button" onClick={() => onNavigate("devices")}>All devices</button> : null}
        </div>
        {devices === null ? (
          <p className="overview-empty">Device evidence could not be read. No current presence or absence is inferred.</p>
        ) : !devices.configured ? (
          <p className="overview-empty">Nothing yet. Setup above shows whether a network is authorized and whether Device Watch is on.</p>
        ) : recent.length === 0 ? (
          <p className="overview-empty">No device has been seen yet. The first ones usually appear within a minute or two.</p>
        ) : (
          <ul className="recent-device-list">
            {recent.map((device) => (
              <li key={device.id}>
                <div><strong>{deviceName(device)}</strong><span>{namedByRouter(device) ? "Name from your router · " : ""}{deviceSubtitle(device, hints)}</span></div>
                <div><span className={`presence-dot presence-dot--${device.state}`} aria-hidden="true" />{device.state === "visible" ? "Visible now" : `Last seen ${shortTime(device.last_seen)}`}</div>
              </li>
            ))}
          </ul>
        )}
      </div>
    </section>
  );
}

// Arrival findings the user has not marked reviewed. It appears only when
// there is something to review: a failed or empty read shows nothing here, and
// the Findings page reports a failed read itself.
function NewDevicesNotice({ load, scopeID, onReview }: { load: (signal: AbortSignal) => Promise<ArrivalFindingList>; scopeID: string; onReview: () => void }) {
  // An unconfirmed review puts the count in doubt: it is not shown until read again.
  const { state, doubted } = useAutoRead(load, { doubt: findingsDoubt });
  if (state.kind !== "ready" || doubted) return null;
  // Findings are kept for every network that was ever watched. Only the ones
  // from the network being watched now are new devices on it.
  const pending = state.data.items.filter((item) => item.acknowledged_at === undefined && item.scope_id === scopeID);
  if (pending.length === 0) return null;
  const newest = pending.reduce((latest, item) => Date.parse(item.recorded_at) > Date.parse(latest.recorded_at) ? item : latest);
  return (
    <div className="overview-notice" role="status" aria-label="New devices to review">
      <div>
        <strong>{state.data.truncated ? `At least ${pending.length} new ${pending.length === 1 ? "device" : "devices"} to review` : pending.length === 1 ? "1 new device to review" : `${pending.length} new devices to review`}</strong>
        <span>Most recent {shortTime(newest.recorded_at)}. A device that changed its address can also appear as new.</span>
      </div>
      <button type="button" onClick={onReview}>Review</button>
    </div>
  );
}
