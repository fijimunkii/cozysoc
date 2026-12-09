import { useContext, useState } from "react";
import { TabReturns, useAutoRead, type ExternalConnection } from "../auto-read";
import type { ToolCapability, ToolsSnapshot } from "./tools";
import type { StorageOverview } from "./storage";
import { DiagnosticsPanel } from "./DiagnosticsPanel";
import { AdGuardStatusPanel } from "./AdGuardStatusPanel";
import { OPNsenseStatusPanel } from "./OPNsenseStatusPanel";
import { OPNsenseNeighborHistoryPanel } from "./OPNsenseNeighborHistoryPanel";
import { RetentionSettingsPanel } from "./RetentionSettingsPanel";
import { DeviceNamesSettingPanel } from "./DeviceNamesSettingPanel";
import type { DeviceNamesClient, DeviceNamesSettingLoader } from "../quality/device-names";
import type { AutomaticControlClient } from "../quality/automatic-checks";
import type { RetentionSettingsClient, RetentionSettingsLoader } from "./retention";
import { deletionRecordText } from "../devices/DeviceDeletionPanel";
import { loadDeviceDeletionsFromWeb, type DeviceDeletionStatusLoader } from "../devices/deletion";
import { controllerBuildLabel } from "../build-channel";
import "./tools.css";

export interface ToolsPageProps {
  tools: ToolsSnapshot;
  storage?: StorageOverview | null | undefined;
  storageError?: string | undefined;
  mode?: "live" | "demo";
  onRetryStorage?: () => void;
  onNavigate: (page: "devices" | "activity" | "coverage") => void;
  loadDeletions?: DeviceDeletionStatusLoader | undefined;
  retentionClient?: RetentionSettingsClient | undefined;
  loadRetention?: RetentionSettingsLoader | undefined;
  deviceNames?: { load: DeviceNamesSettingLoader; client: DeviceNamesClient; control: AutomaticControlClient } | undefined;
}

export function ToolsPage({ tools, storage, storageError, mode = "demo", onRetryStorage, onNavigate, loadDeletions, retentionClient, loadRetention, deviceNames }: ToolsPageProps) {
  // Cards that offer an action or hold an answer about another service start
  // over when the tab comes back; the rest of the page stays as it is.
  const returns = useContext(TabReturns);
  // The retention control first appears with the storage overview. Once shown
  // it stays, so a failed overview re-read after a change does not take its
  // result or unknown-outcome notice with it.
  // That holds within one return to the tab: after the tab was away the
  // storage overview has to be read successfully again first.
  const [retentionShownAt, setRetentionShownAt] = useState<number | null>(null);
  const retentionShown = retentionShownAt === returns;
  const showRetention = mode === "live" && retentionClient !== undefined && loadRetention !== undefined && (storage != null || retentionShown);
  if (showRetention && !retentionShown) setRetentionShownAt(returns);
  // Raised when an approved router collection answers, so the saved router
  // reports below are read again without waiting for the page's refresh.
  const [routerCollections, setRouterCollections] = useState(0);
  return (
    <div className="tools-stack">
      <section className="product-card tools-controller" aria-labelledby="controller-title">
        <div>
          <p className="eyebrow">Controller</p>
          <h2 id="controller-title">Local Cozy SOC controller</h2>
          <details className="card-limits">
            <summary>What is left out here</summary>
            <p>Runtime identity is intentionally minimized here. Process IDs and controller credentials never enter the browser.</p>
          </details>
        </div>
        <dl className="tools-facts">
          <Fact label="Build" value={`${tools.status.controller_version} · ${controllerBuildLabel(tools.status.build_channel)}`} />
          <Fact label="Started" value={formatTimestamp(tools.status.started_at)} />
          <Fact label="Config schema" value={`v${tools.status.config_schema_version}`} />
          <Fact label="Management transport" value="Protected local Unix socket" />
        </dl>
      </section>

      {mode === "live" && deviceNames ? <DeviceNamesSettingPanel key={`device-names-${returns}`} load={deviceNames.load} client={deviceNames.client} control={deviceNames.control} /> : null}
      <section className="product-card tools-storage" aria-labelledby="storage-title">
        <p className="eyebrow">Local data</p>
        <h2 id="storage-title">Storage and retention</h2>
        {storage ? <StorageFacts storage={storage} settingShown={showRetention} /> : <>
          <p role={mode === "live" ? "alert" : undefined}>{storageError ?? "Live storage information is unavailable in this view."}</p>
          {mode === "live" && onRetryStorage ? <button type="button" className="primary-action" onClick={onRetryStorage}>Retry storage read</button> : null}
        </>}
        {showRetention ? <RetentionSettingsPanel key={`retention-${returns}`} client={retentionClient} load={loadRetention} onChanged={onRetryStorage} /> : null}
      </section>

      {mode === "live" ? <DeviceDeletionsCard load={loadDeletions ?? loadDeviceDeletionsFromWeb} /> : null}

      <AdGuardStatusPanel key={`adguard-${returns}`} mode={mode} connection={externalConnection(tools, "adguard-home")} />
      <OPNsenseStatusPanel key={`opnsense-${returns}`} mode={mode} connection={externalConnection(tools, "opnsense")} onCollected={() => setRouterCollections((value) => value + 1)} />
      <OPNsenseNeighborHistoryPanel mode={mode} collected={routerCollections} />
      <DiagnosticsPanel key={`diagnostics-${returns}`} mode={mode} />

      {tools.capabilities.length === 0 ? (
        <section className="product-card empty-product-state">
          <h2>No capabilities are registered</h2>
          <p>The controller is reachable, but its validated capability catalog is empty.</p>
        </section>
      ) : tools.capabilities.map((capability) => (
        <CapabilityCard key={capability.id} capability={capability} onNavigate={onNavigate} />
      ))}
    </div>
  );
}

// Deletions are stored on this computer, so their status reads when the card
// appears and again with each refresh of the page.
function DeviceDeletionsCard({ load }: { load: DeviceDeletionStatusLoader }) {
  const { state, reading, reload } = useAutoRead(load);
  return <section className="product-card" aria-labelledby="device-deletions-title">
    <p className="eyebrow">Local data</p>
    <h2 id="device-deletions-title">Device deletions</h2>
    <div aria-busy={reading}>
      {state.kind === "loading" ? <p role="status">Reading device deletions…</p> : null}
      {state.kind === "error" ? <>
        <p role="alert">Device deletion status could not be read. If the browser session expired, reopen Cozy SOC from the menu bar.</p>
        <button type="button" className="secondary-action" onClick={reload}>Try again</button>
      </> : null}
      {state.kind === "ready" ? state.data.deletions.length === 0
        ? <p>No device deletions are pending, stuck or recently completed.</p>
        : <>
          <ul className="device-deletion-list" aria-label="Device deletion records">
            {state.data.deletions.map((record) => <li key={record.device_id}><code>{record.device_id}</code> <span>{deletionRecordText(record)}</span></li>)}
          </ul>
          {state.data.truncated ? <p>More deletions exist than are listed.</p> : null}
        </> : null}
    </div>
    <details className="card-limits">
      <summary>What the states mean</summary>
      <p>Each deletion is pending while its evidence is removed in the background, stuck if a step stopped (it retries and is never reported as complete), or complete with what it removed. To delete a device, open its evidence on Devices.</p>
    </details>
  </section>;
}

// `settingShown`: the retention setting is on screen below this, with the
// standard period and any change being applied. It reads that for itself and
// withholds it after a change of unknown outcome, so this storage read, which
// may predate such a change, does not state the same figures a second time.
function StorageFacts({ storage, settingShown }: { storage: StorageOverview; settingShown: boolean }) {
  const standard = storage.retention.find((item) => item.class === "standard");
  return <>
    <dl className="tools-facts">
      <Fact label="Database in use" value={formatBytes(storage.used_bytes)} />
      <Fact label="Database quota" value={`${formatBytes(storage.max_bytes)} · ${quotaLabel(storage.quota_state)}`} />
      <Fact label="Host volume" value={storage.filesystem_supported && storage.filesystem_state !== "unavailable" ? `${formatBytes(storage.filesystem_available_bytes)} available · ${volumeLabel(storage.filesystem_state)}` : "Capacity unavailable"} />
      {standard && !settingShown ? <Fact label="Device evidence kept for" value={formatDuration(standard.duration_seconds)} /> : null}
      <Fact label="Device deletions" value={deletionSummary(storage.device_deletions)} />
      {settingShown ? null : <Fact label="Retention change" value={retentionApplySummary(storage.retention_apply)} />}
    </dl>
    <p className="card-read-line">Read {formatTimestamp(storage.as_of)}.</p>
    <details className="tools-more">
      <summary>Evidence expiry and stored records</summary>
      <h3>Current evidence expiry</h3>
      <ul className="tool-list">{storage.retention.filter((item) => !(settingShown && item.class === "standard")).map((item) => <li key={item.class}><strong>{retentionLabel(item.class)}</strong><span>{formatDuration(item.duration_seconds)}</span></li>)}</ul>
      <h3>Stored data inventory</h3>
      <dl className="tools-facts">
        <Fact label="Device Watch evidence records" value={storage.inventory.batch_evidence_records.toLocaleString()} />
        <Fact label="Other observations" value={storage.inventory.other_observations.toLocaleString()} />
        <Fact label="Separate identity claims" value={storage.inventory.identity_claims.toLocaleString()} />
        <Fact label="Coverage samples" value={storage.inventory.coverage_samples.toLocaleString()} />
        <Fact label="Findings" value={storage.inventory.findings.toLocaleString()} />
        <Fact label="Audit events" value={storage.inventory.audit_events.toLocaleString()} />
        <Fact label="Saved check records, including retired" value={storage.inventory.saved_check_selections.toLocaleString()} />
        <Fact label="Labeled device rows" value={storage.inventory.labeled_devices.toLocaleString()} />
      </dl>
      <h3>Database pages</h3>
      <dl className="tools-facts">
        <Fact label="Reusable database pages" value={formatBytes(storage.reusable_bytes)} />
        <Fact label="Allocated database pages" value={formatBytes(storage.database_bytes)} />
      </dl>
    </details>
    <details className="card-limits">
      <summary>What these numbers cover</summary>
      <p>Usage is based on SQLite pages, not a count of household events, and includes indexes and other SQLite overhead. Database quota and host-volume space are separate limits. Volume availability includes space used by other applications; the database figures do not.</p>
      <p>The expiry durations are the controller's current class durations. Individual evidence is hidden when its expiry ends, even if cleanup has not reclaimed its pages yet.</p>
      <p>The inventory counts stored records, including evidence awaiting expiry cleanup. They are not a byte breakdown or a count of visible devices. Device Watch batches can retain identity claims after an observation expires. Counts do not include controller settings, Keychain secrets, user-saved exports, transient files or data held by connected services.</p>
      <p>Device Watch uses short-lived retention for coverage samples and standard retention for neighbor observations and their IP/MAC identity claims. Its current collector does not use the ephemeral class. Enrollment, label and identity-correction actions, and network checks you approved one at a time, use audit retention; automatic checks use standard retention.</p>
      <p>These evidence deadlines do not delete saved network enrollment, sensor registrations, device labels, identity corrections, check settings, or controller configuration. A JSON file you choose to save is outside Cozy SOC's retention cleanup. To delete one device and the evidence that identifies it, open its evidence on Devices; other deletion controls are still in development.</p>
    </details>
  </>;
}

function deletionSummary(value: StorageOverview["device_deletions"]): string {
  if (value.unavailable) return "Status unavailable";
  const parts: string[] = [];
  if (value.stuck > 0) {
    const since = value.oldest_stuck_requested_at === null ? "" : `, oldest requested ${formatTimestamp(value.oldest_stuck_requested_at)}`;
    const reasons = value.stuck_error_classes.map(deletionErrorLabel).join(", ");
    parts.push(`${value.stuck.toLocaleString()} stuck, not complete${since}${reasons ? ` (${reasons})` : ""}`);
  }
  if (value.pending > 0) parts.push(`${value.pending.toLocaleString()} in progress`);
  return parts.length === 0 ? "None in progress" : parts.join(" · ");
}

function retentionApplySummary(value: StorageOverview["retention_apply"]): string {
  switch (value.state) {
    case "unavailable": return "Status unavailable";
    case "idle": return "None in progress";
    case "applying": return "Applying a shorter retention to stored evidence";
    case "stuck": return `Stopped, not complete (${deletionErrorLabel(value.error_class)}); retrying ${formatTimestamp(value.next_attempt_at)}`;
  }
}

function deletionErrorLabel(value: StorageOverview["device_deletions"]["stuck_error_classes"][number]): string {
  return { "corrupt-evidence": "corrupt evidence", "work-budget": "work budget exhausted", storage: "storage error" }[value];
}

function formatBytes(value: number): string {
  return `${(value / (1024 * 1024)).toLocaleString(undefined, { maximumFractionDigits: 1 })} MiB`;
}

function formatDuration(seconds: number): string {
  const days = seconds / 86400;
  return Number.isInteger(days) ? `${days} ${days === 1 ? "day" : "days"}` : `${seconds / 3600} hours`;
}

function retentionLabel(value: StorageOverview["retention"][number]["class"]): string {
  return { ephemeral: "Ephemeral evidence", short: "Short-lived evidence", standard: "Standard evidence", audit: "Audit records" }[value];
}

function quotaLabel(value: StorageOverview["quota_state"]): string {
  return { current: "Within quota", pressure: "Approaching quota", "at-quota": "At quota" }[value];
}

function volumeLabel(value: string): string {
  return { current: "Space available", pressure: "Low space", full: "Volume full" }[value] ?? "Capacity unavailable";
}

function CapabilityCard({ capability, onNavigate }: { capability: ToolCapability; onNavigate: ToolsPageProps["onNavigate"] }) {
  return (
    <section className="product-card capability-card" aria-labelledby={`capability-${capability.id}`}>
      <header className="capability-card__header">
        <div>
          <p className="eyebrow">{ownershipLabel(capability.ownership)} · {capability.release}</p>
          <h2 id={`capability-${capability.id}`}>{capability.display_name}</h2>
          <p>{capability.summary}</p>
        </div>
        <span className={`status-pill status-pill--${capability.state.verification}`}>{verificationLabel(capability.state.verification)}</span>
      </header>

      <div className="capability-state-grid" aria-label={`${capability.display_name} operating state`}>
        <StateFact label="Monitoring intent" value={capability.state.desired === "enabled" ? "Enabled" : "Disabled"} detail={capability.configured ? "Saved configuration exists." : "Using the capability's disabled default."} />
        <StateFact label="Runtime" value={processLabel(capability)} detail={capability.health.process_required ? "Process state is separate from evidence verification." : "This capability has no independently managed engine process."} />
        <StateFact label="Verification" value={verificationLabel(capability.state.verification)} detail={capability.health.coverage_requires_verification ? "Coverage is still evaluated separately from this lifecycle state." : "This capability does not require coverage verification."} />
      </div>

      <details className="tools-more capability-more">
        <summary>Platform support, resources and permissions</summary>
        <div className="capability-sections">
          <section aria-labelledby={`${capability.id}-support`}>
            <h3 id={`${capability.id}-support`}>Platform support</h3>
            {capability.targets.length === 0 ? <p>No target platforms are declared.</p> : (
              <ul className="tool-list">
                {capability.targets.map((target, index) => (
                  <li key={`${target.os}-${target.arch}-${index}`}>
                    <strong>{targetLabel(target.os, target.arch, target.min_version)}</strong>
                    <span>{supportLabel(target.support)}</span>
                  </li>
                ))}
              </ul>
            )}
          </section>

          <section aria-labelledby={`${capability.id}-resources`}>
            <h3 id={`${capability.id}-resources`}>Resource evidence</h3>
            <p className="resource-status"><strong>{capability.resources.measurement === "measured" ? "Measured" : "Not measured yet"}</strong> · {capability.resources.profile}</p>
            {capability.resources.measurement === "measured" ? <MeasuredResources capability={capability} /> : null}
            {capability.resources.evidence ? <p>{capability.resources.evidence}</p> : null}
          </section>

          <section aria-labelledby={`${capability.id}-permissions`}>
            <h3 id={`${capability.id}-permissions`}>Permissions</h3>
            {capability.privileges.length === 0 ? <p>No additional privilege requirements are declared.</p> : (
              <ul className="tool-list">
                {capability.privileges.map((privilege) => (
                  <li key={privilege.id}><strong>{requirementLabel(privilege.requirement)}</strong><span>{privilege.description}</span></li>
                ))}
              </ul>
            )}
          </section>
        </div>
      </details>

      <section className="capability-data-handling" aria-labelledby={`${capability.id}-data-handling`}>
        <h3 id={`${capability.id}-data-handling`}>What this capability collects</h3>
        <p>{capability.data_handling.activation}</p>
        <div className="capability-data-handling__grid">
          <DataClaims title="Reads from" claims={capability.data_handling.sources} />
          <DataClaims title="Keeps locally" claims={capability.data_handling.stored} />
          <DataClaims title="Does not collect" claims={capability.data_handling.excluded} />
        </div>
      </section>

      {capability.id === "device-watch" ? (
        <section className="capability-evidence-links" aria-labelledby={`${capability.id}-evidence`}>
          <div>
            <h3 id={`${capability.id}-evidence`}>Evidence lives in Cozy SOC</h3>
            <p>{capability.deep_link_count === 0 ? "Device Watch has no separate engine UI, so there is no broken external link to open." : "Declared external deep links are not exposed until their destinations and context rules are validated."}</p>
          </div>
          <div className="capability-actions">
            <button type="button" onClick={() => onNavigate("devices")}>View devices</button>
            <button type="button" onClick={() => onNavigate("activity")}>View activity</button>
            <button type="button" onClick={() => onNavigate("coverage")}>View coverage</button>
          </div>
        </section>
      ) : null}

      <details className="technical-details">
        <summary>Technical details</summary>
        <dl className="technical-grid">
          <Fact label="Capability ID" value={capability.id} />
          <Fact label="Ownership" value={capability.ownership} />
          <Fact label="Provenance" value={`${capability.provenance.kind} · ${capability.provenance.license}`} />
          <Fact label="Version policy" value={capability.provenance.version_policy} />
          <Fact label="Lifecycle actions" value={capability.lifecycle.length ? capability.lifecycle.join(", ") : "None declared"} />
          <Fact label="Verification signals" value={capability.health.verification_signals.length ? capability.health.verification_signals.join(", ") : "None declared"} />
        </dl>
      </details>
    </section>
  );
}

function DataClaims({ title, claims }: { title: string; claims: string[] }) {
  return <div><h4>{title}</h4><ul>{claims.map((claim) => <li key={claim}>{claim}</li>)}</ul></div>;
}

function Fact({ label, value }: { label: string; value: string }) {
  return <div><dt>{label}</dt><dd>{value}</dd></div>;
}

function StateFact({ label, value, detail }: { label: string; value: string; detail: string }) {
  return <div className="capability-state"><span>{label}</span><strong>{value}</strong><p>{detail}</p></div>;
}

function MeasuredResources({ capability }: { capability: ToolCapability }) {
  const values: string[] = [];
  if (capability.resources.max_ram_mib !== undefined) values.push(`${capability.resources.max_ram_mib} MiB RAM budget`);
  if (capability.resources.max_disk_mib !== undefined) values.push(`${capability.resources.max_disk_mib} MiB disk budget`);
  if (capability.resources.max_cpu_percent !== undefined) values.push(`${capability.resources.max_cpu_percent}% CPU budget`);
  return <p>{values.length ? values.join(" · ") : "Measured status is declared, but no numeric presentation budgets are available."}</p>;
}

function processLabel(capability: ToolCapability): string {
  if (!capability.health.process_required && capability.state.process === "not-applicable") return "Built into Cozy SOC";
  switch (capability.state.process) {
    case "stopped": return "Stopped";
    case "starting": return "Starting";
    case "running": return "Running";
    case "failed": return "Failed";
    default: return "Not applicable";
  }
}

function verificationLabel(value: ToolCapability["state"]["verification"]): string {
  switch (value) {
    case "verified": return "Verification passed";
    case "verifying": return "Checking";
    case "degraded": return "Needs attention";
    case "stale": return "Stale";
    default: return "Not yet verified";
  }
}

function ownershipLabel(value: ToolCapability["ownership"]): string {
  switch (value) {
    case "builtin": return "Built in";
    case "external": return "Externally owned";
    case "managed-local": return "Managed locally";
    case "managed-remote": return "Managed remotely";
  }
}

function supportLabel(value: ToolCapability["targets"][number]["support"]): string {
  switch (value) {
    case "tested": return "Tested on this declared target.";
    case "limited": return "Limited support; known constraints remain.";
    case "planned": return "Planned; not currently supported.";
    case "candidate": return "Candidate; release validation is still pending.";
  }
}

function requirementLabel(value: ToolCapability["privileges"][number]["requirement"]): string {
  switch (value) {
    case "required": return "Required";
    case "conditional": return "May be required";
    case "none": return "Not required";
  }
}

function targetLabel(os: string, arch: string, minVersion?: string): string {
  const osLabel = os === "darwin" ? "macOS" : os === "linux" ? "Linux" : os === "windows" ? "Windows" : os;
  const archLabel = arch === "arm64" && os === "darwin" ? "Apple silicon" : arch;
  return `${osLabel}${minVersion ? ` ${minVersion}+` : ""} · ${archLabel}`;
}

function formatTimestamp(value: string): string {
  return new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "medium" }).format(new Date(value));
}

// Connecting a service sets its capability's intent to enabled and
// disconnecting sets it back, so the capability list already says whether
// there is a connection to ask about.
function externalConnection(tools: ToolsSnapshot, id: string): ExternalConnection {
  const capability = tools.capabilities.find((item) => item.id === id);
  return capability === undefined ? "unknown" : capability.state.desired === "enabled" ? "connected" : "not-connected";
}
