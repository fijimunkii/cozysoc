import { useEffect, useRef } from "react";

import { useAutoRead } from "../auto-read";
import { loadOPNsenseNeighborHistory, type OPNsenseNeighborHistory } from "./opnsense-neighbors";

type HistoryLoader = (signal: AbortSignal) => Promise<OPNsenseNeighborHistory>;

export interface OPNsenseNeighborHistoryPanelProps {
  mode: "live" | "demo";
  load?: HistoryLoader;
  /** Changes when a collection may have saved new reports; the saved reports are then read again. */
  collected?: number;
  /** Told whether the saved reports could not be read. */
  onReadFailed?: ((failed: boolean) => void) | undefined;
}

export function OPNsenseNeighborHistoryPanel({ mode, load = loadOPNsenseNeighborHistory, collected = 0, onReadFailed }: OPNsenseNeighborHistoryPanelProps) {
  return <section className="product-card" aria-labelledby="opnsense-neighbors-title">
    <p className="eyebrow">Router evidence</p>
    <h2 id="opnsense-neighbors-title">Recent OPNsense neighbor reports</h2>
    <p>Router ARP/NDP entries saved from collections you approved, from the last 24 hours.</p>
    {mode === "demo" ? <p>Connect to the local controller to inspect retained router reports.</p> : <LiveNeighborHistory load={load} collected={collected} onReadFailed={onReadFailed} />}
    <details className="card-limits">
      <summary>What this shows and what it does not</summary>
      <p>These are locally retained router table entries captured when you approved a collection, not verified device identity, current presence, or monitoring coverage. Reading this list contacts no router.</p>
      <p>ARP/NDP tables can be stale and can omit other networks or local traffic. They do not establish device-level traffic coverage.</p>
    </details>
  </section>;
}

// These reports are already stored on this computer, so the list reads when
// the card appears and again with each refresh of the page.
function LiveNeighborHistory({ load, collected, onReadFailed }: { load: HistoryLoader; collected: number; onReadFailed: ((failed: boolean) => void) | undefined }) {
  const { state, reading, reload } = useAutoRead(load);
  const failed = state.kind === "error";
  useEffect(() => { onReadFailed?.(failed); }, [onReadFailed, failed]);
  const seen = useRef(collected);
  useEffect(() => {
    if (seen.current === collected) return;
    seen.current = collected;
    reload();
  }, [collected, reload]);
  const history = state.kind === "ready" ? state.data : null;
  return <div aria-busy={reading}>
    {state.kind === "loading" ? <p role="status">Reading saved router reports…</p> : null}
    {state.kind === "error" ? <>
      <p role="alert">Saved router reports could not be read. If the browser session expired, reopen Cozy SOC from the menu bar.</p>
      <button type="button" className="secondary-action" onClick={reload}>Try again</button>
    </> : null}
    {history && !history.scope_enrolled ? <p>No network scope is enrolled for router reports.</p> : null}
    {history?.scope_enrolled ? <>
      <p className="card-read-line">Scope <code>{history.scope_id}</code> · read {new Date(history.as_of).toLocaleString()}.</p>
      {history.reports.length === 0 ? <p>No retained router reports were found. Silence does not prove that no devices are present.</p> :
        <ul className="tool-list">{history.reports.map((report) => <li key={report.observation_id}>
          <strong>{report.address} <small>({report.family.toUpperCase()})</small></strong>
          <span>{report.hardware_address} · {report.interface} · captured {new Date(report.captured_at).toLocaleString()} · evidence <code>{report.observation_id}</code></span>
        </li>)}</ul>}
      {history.truncated ? <p>Showing the newest 100 retained reports. Older reports may be omitted.</p> : null}
    </> : null}
  </div>;
}
