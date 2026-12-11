import { useEffect, useState } from "react";

import { useAskedRead, type ExternalConnection } from "../auto-read";
import { shortTime } from "../quality/ConnectionSummary";
import { adminLinkSharesWebCookieHost, loadAdGuardStatus, type AdGuardStatus } from "./adguard-status";
import { createWebAdGuardCollectionClient, type AdGuardCollectionClient, type AdGuardCollectionReview, type AdGuardCollectionResult } from "./adguard-collection";


const defaultCollectionClient = createWebAdGuardCollectionClient();
type StatusLoader = (signal: AbortSignal) => Promise<AdGuardStatus>;

// Told what the latest status check found: connected or not, "checking" while
// one is under way, "failed", or
// null before a check.
export type ServiceCheck = { connected: boolean } | "checking" | "failed" | null;

export function AdGuardStatusPanel({ mode, connection = "unknown", load = loadAdGuardStatus, collection = defaultCollectionClient, webHostname = window.location.hostname, onChecked }: { mode: "live" | "demo"; connection?: ExternalConnection; load?: StatusLoader; collection?: AdGuardCollectionClient; webHostname?: string; onChecked?: ((check: ServiceCheck) => void) | undefined }) {
  return <section className="product-card" aria-labelledby="adguard-status-title">
    <p className="eyebrow">External resolver</p>
    <h2 id="adguard-status-title">AdGuard Home</h2>
    {mode === "demo" ? <p>Connect to the local controller to read a real AdGuard Home connection.</p> :
      <LiveAdGuardStatus connection={connection} load={load} collection={collection} webHostname={webHostname} onChecked={onChecked} />}
    <details className="card-limits">
      <summary>What this shows and what it does not</summary>
      <p>This asks the connected instance for its service state. It does not read DNS query history, change its settings, or prove any client is using it.</p>
      <p>These settings describe the resolver, not household coverage. Clients using another resolver or encrypted DNS may be unobserved. Filter list metadata does not prove any client used filtering.</p>
      <p>Source URLs and custom rule text stay out of this view. The reported update time is not a verified source version.</p>
      <p>The admin link opens the external owner’s page in a new tab. Cozy SOC does not pass its local session or saved credentials to that page.</p>
    </details>
  </section>;
}

function LiveAdGuardStatus({ connection, load, collection, webHostname, onChecked }: { connection: ExternalConnection; load: StatusLoader; collection: AdGuardCollectionClient; webHostname: string; onChecked: ((check: ServiceCheck) => void) | undefined }) {
  const { state, reading, ask: reload } = useAskedRead(load, connection !== "not-connected");
  const checked = state.kind === "loading" || reading ? "checking" : state.kind === "error" ? "failed" : state.kind === "ready" ? state.data.connected : null;
  useEffect(() => { onChecked?.(typeof checked === "boolean" ? { connected: checked } : checked); }, [onChecked, checked]);
  const [review, setReview] = useState<AdGuardCollectionReview | null>(null);
  const [collectionResult, setCollectionResult] = useState<AdGuardCollectionResult | null>(null);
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
    try { setCollectionResult(await collection.decide(pending, approve)); setCollectionState("idle"); }
    catch { setCollectionState("error"); }
  };

  // A connection removed since the last check: whatever was remembered about
  // it is not shown, and nothing can be asked of a service that is not there.
  if (connection === "not-connected") return <div><p>Not connected. Connect an existing instance with <code>cozysoc adguard-connect</code> in Terminal.</p></div>;
  return <div aria-busy={reading}>
    {/* Whether a connection is set up comes from the capability list the page
        already has, so "not connected" needs no request at all. A status read
        makes the controller ask the AdGuard Home instance, so it happens only on a click. */}
    {state.kind === "idle" ? <>
      <p>{connection === "connected" ? "Connected. " : ""}Cozy SOC asks the AdGuard Home instance for its status only when you check.</p>
      <button type="button" className="secondary-action" onClick={reload}>Check AdGuard Home status</button>
    </> : null}
    {state.kind === "loading" ? <p role="status">Checking AdGuard Home…</p> : null}
    {state.kind === "error" ? <>
      <p role="alert">AdGuard Home status could not be read. Check the instance and its local credential.</p>
      <button type="button" className="secondary-action" onClick={reload}>Try again</button>
    </> : null}
    {status && !status.connected ? <>
      <p>Not connected. Connect an existing instance with <code>cozysoc adguard-connect</code> in Terminal.</p>
      <button type="button" className="secondary-action" onClick={reload} disabled={reading}>Check again</button>
    </> : null}
    {status?.connected ? <>
      <dl className="tools-facts">
        <div><dt>Instance</dt><dd><code>{status.endpoint}</code></dd></div>
        <div><dt>Version</dt><dd>{status.version}</dd></div>
        <div><dt>Service</dt><dd>{status.running ? "Running" : "Not running"}</dd></div>
        <div><dt>Protection setting</dt><dd>{status.protection_enabled ? "Enabled" : "Disabled"}</dd></div>
        <div><dt>Filtering setting</dt><dd>{status.filtering_enabled ? "Enabled" : "Disabled"}</dd></div>
        <div><dt>Query log setting</dt><dd>{status.query_log_enabled ? "Enabled" : "Disabled"}</dd></div>
        <div><dt>Client IP anonymization</dt><dd>{status.anonymized_clients ? "Enabled" : "Disabled"}</dd></div>
      </dl>
      <details className="adguard-filter-sources">
        <summary>Filter lists reported by AdGuard Home{status.filter_inventory ? ` · ${status.filter_inventory.blocklist_total} blocklists, ${status.filter_inventory.allowlist_total} allowlists` : ""}</summary>
        {status.filter_inventory ? <>
          {status.filter_inventory.truncated ? <p>Showing up to 32 of each kind.</p> : null}
          {status.filter_inventory.sources.length > 0 ? <ul className="tool-list">{status.filter_inventory.sources.map((source) => <li key={`${source.kind}-${source.id}`}>
            <strong>{source.name}</strong>
            <span>{source.kind === "blocklist" ? "Blocklist" : "Allowlist"} #{source.id} · {source.enabled ? "Enabled" : "Disabled"} · {source.rules_count} rules{source.last_updated ? ` · Updated ${new Date(source.last_updated).toLocaleString()} (resolver reported)` : " · Update time unavailable"}</span>
          </li>)}</ul> : <p>No filter lists were reported.</p>}
        </> : <p>Filter list details are unavailable from this status read. The filtering setting above does not identify active list sources.</p>}
      </details>
      <div className="tools-actions">
        <button type="button" className="secondary-action" onClick={reload} disabled={reading || review !== null}>{reading ? "Checking AdGuard Home…" : "Check again"}</button>
        {state.kind === "ready" ? <span className="tools-checked-at">Checked <time dateTime={new Date(state.readAt).toISOString()}>{shortTime(new Date(state.readAt).toISOString())}</time></span> : null}
        {status.running && status.query_log_enabled && !review ? <button type="button" className="secondary-action" disabled={collectionState === "loading"} onClick={() => void prepareCollection()}>Review one DNS history collection</button> : null}
        {status.endpoint && !adminLinkSharesWebCookieHost(status.endpoint, webHostname) ? <a className="secondary-action" href={status.endpoint} target="_blank" rel="noopener noreferrer">Open AdGuard Home admin UI</a> : null}
      </div>
      {review ? <div className="tools-collection-review">
        <h3>Review one private DNS history read</h3>
        <p>Cozy SOC will read up to {review.max_queries} queries from the last {review.max_query_age_hours} hours from <code>{review.endpoint}</code> and keep only visible client IPs in the enrolled scope. Saved observations follow local ephemeral retention. No DNS or network settings change.</p>
        <dl className="tools-facts">
          <div><dt>Enrolled scope</dt><dd><code>{review.scope_id}</code></dd></div>
          <div><dt>Interface</dt><dd>{review.interface.interface_name} (index {review.interface.interface_index})</dd></div>
          <div><dt>Prefixes</dt><dd>{review.interface.prefixes.join(", ")}</dd></div>
          <div><dt>Approval expires</dt><dd>{new Date(review.expires_at).toLocaleString()}</dd></div>
        </dl>
        <p>Only queries that reached this resolver can appear. Results do not establish DNS coverage or a device identity.</p>
        <button type="button" className="primary-action" disabled={collectionState === "loading"} onClick={() => void decideCollection(true)}>Approve one read</button>{" "}
        <button type="button" className="secondary-action" disabled={collectionState === "loading"} onClick={() => void decideCollection(false)}>Decline</button>
      </div> : null}
      {collectionState === "loading" ? <p>Working with AdGuard Home…</p> : null}
      {collectionState === "error" ? <p role="alert">Collection could not be confirmed. Check the current connection and saved device history before choosing another one-shot read.</p> : null}
      {collectionResult?.outcome === "declined" ? <p>No DNS history read was approved.</p> : null}
      {collectionResult?.result ? <p>Read {collectionResult.result.read} recent queries; saved {collectionResult.result.inserted}, deduplicated {collectionResult.result.deduplicated}, skipped {collectionResult.result.skipped_outside_scope} outside the scope, {collectionResult.result.skipped_without_client_ip} without a visible client IP, and {collectionResult.result.skipped_outside_window} outside the retention window.{collectionResult.result.limit_reached ? " The 100-query limit was reached; earlier history may be missing." : ""} This is not a coverage measurement.</p> : null}
      {status.endpoint && adminLinkSharesWebCookieHost(status.endpoint, webHostname) ?
        <p>The admin page shares this browser session’s host. Open it in a separate browser profile; Cozy SOC withholds the direct link so its local session cookie is not sent to the other service.</p> : null}
    </> : null}
  </div>;
}
