import { useContext, useMemo, useState } from "react";

import { TabReturns } from "../auto-read";
import { bucketEvents, StackedTimeBars } from "../charts/StackedTimeBars";
import { activityHistoryExportJSON, type DeviceActivityItem, type DeviceActivityList } from "./activity";
import { deviceName, isPrivateHardwareAddress, nameSourcePrefix } from "../devices/display";
import type { DevicePresence } from "../devices/devices";
import { shortTime } from "../quality/ConnectionSummary";
import "./activity.css";

export function ActivityPage({ activity, mode, devices }: { activity: DeviceActivityList; mode: "live" | "demo"; devices?: ReadonlyMap<string, DevicePresence> }) {
  // A preview belongs to the activity read and the return to the tab it was
  // made in; it is not offered for another.
  const returns = useContext(TabReturns);
  const [preview, setPreview] = useState<{ json: string; of: DeviceActivityList; returns: number } | null>(null);
  const exportJSON = preview !== null && preview.of === activity && preview.returns === returns && mode === "live" ? preview.json : null;
  const setExportJSON = (json: string | null) => setPreview(json === null ? null : { json, of: activity, returns });
  const saveExport = () => {
    if (exportJSON === null || mode !== "live") return;
    const url = URL.createObjectURL(new Blob([exportJSON], { type: "application/json" }));
    const anchor = document.createElement("a");
    anchor.href = url;
    anchor.download = "cozysoc-device-activity.json";
    anchor.click();
    window.setTimeout(() => URL.revokeObjectURL(url), 0);
  };
  if (!activity.configured) {
    return <section className="product-card empty-product-state" aria-labelledby="activity-title"><p className="eyebrow">Activity</p><h2 id="activity-title">Device activity is not configured</h2><p>Authorize a home network and enable Device Watch to build a local evidence timeline.</p><p className="quiet-note">Cozy SOC does not create departure events from silence. Missing recent evidence appears as uncertainty on Devices.</p></section>;
  }
  // What changed is the timeline. Each device's latest sighting is one row per
  // device however quiet the day was, so it is folded away under the changes.
  const changes = activity.items.filter((item) => item.kind !== "observed");
  const sightings = activity.items.filter((item) => item.kind === "observed");
  return (
    <section className="activity-page" aria-labelledby="activity-title">
      <div className="product-card activity-list-card">
        <header className="section-header">
          <div>
            <h2 id="activity-title">Changes in the last 24 hours</h2>
          </div>
          <span className="as-of-label">Through {formatTimestamp(activity.as_of)}</span>
        </header>
        {activity.truncated ? <div className="inline-notice" role="status">Only the most recent 100 meaningful activity items are shown.</div> : null}
        {activity.items.length > 0 ? <ChangesChart activity={activity} /> : null}
        {activity.items.length === 0 ? <div className="empty-list-state"><strong>No positive device activity in this window</strong><p>This can be normal for a quiet neighbor cache. It does not mean the network is empty, safe, or fully observed.</p></div>
          : changes.length === 0 ? <div className="empty-list-state">{activity.truncated
            ? <><strong>No new devices or address changes among the items shown</strong><p>Only the most recent 100 items of this window are here. An earlier change in the window may not be among them.</p></>
            : <><strong>No new devices or address changes</strong><p>Devices were seen in this window, but none for the first time and none with a changed address.</p></>}</div>
          : <ol className="activity-list">{changes.map((item) => <ActivityItemView key={item.id} item={item} device={devices?.get(item.device_id)} />)}</ol>}
      </div>
      {sightings.length > 0 ? <details className="product-card activity-fold">
        <summary>Other recent sightings ({sightings.length})</summary>
        <p className="activity-fold-note">The most recent sighting of each device, where that sighting is not already listed above as a change.</p>
        <ol className="activity-list">{sightings.map((item) => <ActivityItemView key={item.id} item={item} device={devices?.get(item.device_id)} />)}</ol>
      </details> : null}
      {mode === "live" ? <details className="product-card activity-fold activity-export">
        <summary>Save this activity window as a file</summary>
        <p>This is the bounded 24-hour view shown above, with at most 100 positive events. It can include device labels, IP/MAC addresses and source identifiers. It does not include unobserved devices or a complete history. Cozy SOC does not upload it; choose a safe place to save it.</p>
        <button type="button" className="secondary-action" onClick={() => setExportJSON(activityHistoryExportJSON(activity))}>Review JSON before saving</button>
        {exportJSON !== null ? <>
          <pre className="activity-export-preview" aria-label="Activity history export preview" tabIndex={0}>{exportJSON}</pre>
          <button type="button" className="secondary-action" onClick={saveExport}>Save reviewed JSON</button>
        </> : null}
      </details> : null}
    </section>
  );
}

// New devices and address changes per hour over the page's 24 hours. When
// the list stopped at its limit, the hours before its oldest item are shaded
// as not in the list rather than drawn as quiet.
const hourMS = 3_600_000;
const changeSeries = [{ key: "first-observed", label: "First seen", slot: 1 }, { key: "address-changed", label: "Address changed", slot: 2 }] as const;
function ChangesChart({ activity }: { activity: DeviceActivityList }) {
  const buckets = useMemo(() => {
    const to = Date.parse(activity.as_of);
    const events = activity.items.flatMap((item) => item.kind === "observed" ? [] : [{ at: Date.parse(item.at), series: item.kind }]);
    return bucketEvents(events, to - 24 * hourMS, to, 24);
  }, [activity]);
  const oldest = activity.items.length ? Math.min(...activity.items.map((item) => Date.parse(item.at))) : undefined;
  return <StackedTimeBars title="Changes per hour" windowLabel="last 24 hours"
    series={changeSeries} buckets={buckets} unknownBefore={activity.truncated ? oldest : undefined} />;
}

// A device the device list has is named as it names it: the user's label,
// This Mac, or the router's name; otherwise the label the activity carries.
function ActivityItemView({ item, device }: { item: DeviceActivityItem; device: DevicePresence | undefined }) {
  const name = device ? deviceName(device) : item.user_label ?? "Unnamed device";
  return <li className={`activity-item activity-item--${item.kind}`}>
    <div className="activity-marker" aria-hidden="true" />
    <div className="activity-content">
      <div className="activity-heading"><div><span className="activity-kind">{kindLabel(item.kind)}</span><h3>{name}</h3></div><time dateTime={item.at}>{shortTime(item.at)}</time></div>
      <p>{eventCopy(item)}</p>
      <p className="activity-meta">{device && nameSourcePrefix(device)}<code>{item.hardware_address}</code>{isPrivateHardwareAddress(item.hardware_address) ? " (private address)" : ""} · {sourceLabel(item)}</p>
    </div>
  </li>;
}

function kindLabel(kind: DeviceActivityItem["kind"]): string {
  if (kind === "first-observed") return "First seen";
  if (kind === "address-changed") return "Address changed";
  return "Seen";
}
function eventCopy(item: DeviceActivityItem): string {
  if (item.kind === "first-observed") return `Seen for the first time, at ${item.address}.`;
  if (item.kind === "address-changed") return `${item.address_family === "ipv4" ? "IPv4" : "IPv6"} address changed from ${item.previous_address} to ${item.address}.`;
  return `Last seen at ${item.address}.`;
}
function sourceLabel(item: DeviceActivityItem): string {
  return item.source.attribution === "device-watch:arp-cache" ? "ARP neighbor cache" : "IPv6 neighbor cache (NDP)";
}
function formatTimestamp(value: string): string {
  return new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "short" }).format(new Date(value));
}
