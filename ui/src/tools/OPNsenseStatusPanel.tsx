import { useState } from "react";

import { RefreshTick, usePacedRead } from "../auto-read";
import { shortTime } from "../quality/ConnectionSummary";
import { adminLinkSharesWebCookieHost } from "./adguard-status";
import { createWebOPNsenseCollectionClient, type OPNsenseCollectionClient, type OPNsenseCollectionReview, type OPNsenseCollectionResult } from "./opnsense-collection";
import { loadOPNsenseStatus, type OPNsenseStatus } from "./opnsense-status";

// How long an answer from the external service is shown again before the card
// asks the service by itself. "Check again" always asks.
const externalStatusIntervalMS = 5 * 60_000;
const isConnected = (status: { connected: boolean }) => status.connected;

const defaultCollectionClient = createWebOPNsenseCollectionClient();
type StatusLoader = (signal: AbortSignal) => Promise<OPNsenseStatus>;

export interface OPNsenseStatusPanelProps {
  mode: "live" | "demo";
  load?: StatusLoader;
  collection?: OPNsenseCollectionClient;
  webHostname?: string;
  /** Called after an approved collection answers, so saved router reports can be read again. */
  onCollected?: (() => void) | undefined;
}

export function OPNsenseStatusPanel({ mode, load = loadOPNsenseStatus, collection = defaultCollectionClient, webHostname = window.location.hostname, onCollected }: OPNsenseStatusPanelProps) {
  return <section className="product-card" aria-labelledby="opnsense-status-title">
    <p className="eyebrow">External router</p>
    <h2 id="opnsense-status-title">OPNsense</h2>
    {mode === "demo" ? <p>Connect to the local controller to read a real OPNsense connection.</p> :
      // A status read makes the controller ask the router, so the card does
      // not follow the page's refresh. It asks when it appears, unless it asked
      // within the last five minutes, and whenever it is told to.
      <RefreshTick.Provider value={0}><LiveOPNsenseStatus load={load} collection={collection} webHostname={webHostname} onCollected={onCollected} /></RefreshTick.Provider>}
    <details className="card-limits">
      <summary>What this shows and what it does not</summary>
      <p>This asks the saved router connection for its API version. A version response confirms this API read only; it does not prove network coverage or device presence.</p>
      <p>Router neighbor reads require a separate review and one-use approval. This candidate still needs an owned-router compatibility and permission lab.</p>
      <p>The admin link opens the router’s own page in a new tab. Cozy SOC passes no saved API credential in the link.</p>
    </details>
  </section>;
}

function LiveOPNsenseStatus({ load, collection, webHostname, onCollected }: { load: StatusLoader; collection: OPNsenseCollectionClient; webHostname: string; onCollected: (() => void) | undefined }) {
  const { state, reading, reload, readAt } = usePacedRead(load, externalStatusIntervalMS, isConnected);
  const [review, setReview] = useState<OPNsenseCollectionReview | null>(null);
  const [collectionResult, setCollectionResult] = useState<OPNsenseCollectionResult | null>(null);
  const [collectionState, setCollectionState] = useState<"idle" | "loading" | "error">("idle");
  const status = state.kind === "ready" ? state.data : null;

  const prepareCollection = async () => {
    setCollectionState("loading");
    setCollectionResult(null);
    try { setReview(await collection.review()); setCollectionState("idle"); }
    catch { setCollectionState("error"); }
  };

  const decideCollection = async (approve: boolean) => {
    if (!review) return;
    setCollectionState("loading");
    const pending = review;
    setReview(null);
    try {
      const result = await collection.decide(pending, approve);
      setCollectionResult(result);
      setCollectionState("idle");
      if (approve) onCollected?.();
    } catch {
      setCollectionState("error");
      // The read may have saved reports before the answer was lost.
      if (approve) onCollected?.();
    }
  };

  return <div aria-busy={reading}>
    {state.kind === "loading" ? <p role="status">Checking OPNsense…</p> : null}
    {state.kind === "error" ? <>
      <p role="alert">OPNsense status could not be read. Check the router and its protected credential.</p>
      <button type="button" className="secondary-action" onClick={reload}>Try again</button>
    </> : null}
    {status && !status.connected ? <p>Not connected. Connect a router you own with <code>cozysoc opnsense-connect</code> in Terminal.</p> : null}
    {status?.connected && status.endpoint ? <>
      <dl className="tools-facts">
        <div><dt>Approved router</dt><dd><code>{status.endpoint}</code></dd></div>
        <div><dt>API version</dt><dd>{status.version}</dd></div>
      </dl>
      <div className="tools-actions">
        <button type="button" className="secondary-action" onClick={reload} disabled={reading || review !== null}>{reading ? "Checking OPNsense…" : "Check again"}</button>
        {readAt !== null ? <span className="tools-checked-at">Checked <time dateTime={new Date(readAt).toISOString()}>{shortTime(new Date(readAt).toISOString())}</time></span> : null}
        {!review ? <button type="button" className="secondary-action" disabled={collectionState === "loading"} onClick={() => void prepareCollection()}>Review one router neighbor collection</button> : null}
        {!adminLinkSharesWebCookieHost(status.endpoint, webHostname) ? <a className="secondary-action" href={status.endpoint} target="_blank" rel="noopener noreferrer">Open OPNsense admin UI</a> : null}
      </div>
      {review ? <div className="tools-collection-review">
        <h3>Review one router neighbor read</h3>
        <p>Cozy SOC will request the ARP and NDP tables once from <code>{review.endpoint}</code>, with a 2 MiB cap per response, and consider up to {review.max_rows_per_family} rows from each. In-scope IP and hardware addresses become local, short-lived router-reported evidence. No router or network settings change.</p>
        <dl className="tools-facts">
          <div><dt>Enrolled scope</dt><dd><code>{review.scope_id}</code></dd></div>
          <div><dt>Interface</dt><dd>{review.interface.interface_name} (index {review.interface.interface_index})</dd></div>
          <div><dt>Prefixes</dt><dd>{review.interface.prefixes.join(", ")}</dd></div>
          <div><dt>Approval expires</dt><dd>{new Date(review.expires_at).toLocaleString()}</dd></div>
        </dl>
        <p>Router tables can be stale, omit other networks, and cannot establish current device presence, identity, local traffic, or complete coverage.</p>
        <button type="button" className="primary-action" disabled={collectionState === "loading"} onClick={() => void decideCollection(true)}>Approve one read</button>{" "}
        <button type="button" className="secondary-action" disabled={collectionState === "loading"} onClick={() => void decideCollection(false)}>Decline</button>
      </div> : null}
      {collectionState === "loading" ? <p>Working with OPNsense…</p> : null}
      {collectionState === "error" ? <p role="alert">Collection could not be confirmed. Check the current connection and saved router reports before choosing another one-shot read.</p> : null}
      {collectionResult?.outcome === "declined" ? <p>No router neighbor read was approved.</p> : null}
      {collectionResult?.result ? <p>Read {collectionResult.result.read} router rows; saved {collectionResult.result.inserted}, deduplicated {collectionResult.result.deduplicated}, skipped {collectionResult.result.skipped_outside_scope} outside the scope and {collectionResult.result.skipped_duplicate} duplicate rows.{collectionResult.result.ipv4_truncated || collectionResult.result.ipv6_truncated ? " A per-family row limit was reached; earlier rows may be missing." : ""} This is not a coverage measurement.</p> : null}
      {adminLinkSharesWebCookieHost(status.endpoint, webHostname) ?
        <p>The router shares this browser session’s host. Open its admin page in a separate browser profile; Cozy SOC withholds the direct link so its local session cookie is not sent to the router.</p> : null}
    </> : null}
  </div>;
}
