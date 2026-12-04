import { useEffect, useId, useRef, useState } from "react";

import { SetupRequestError } from "../setup/setup";
import "../setup/setup.css";
import "./devices.css";
import { deletionErrorClassText, deviceDeletionConfirmationWord, loadDeviceDeletionsFromWeb, type DeviceDeleteResult, type DeviceDeletionClient, type DeviceDeletionList,
  type DeviceDeletionPreview, type DeviceDeletionReady, type DeviceDeletionRecord, type DeviceDeletionStatusLoader } from "./deletion";

type View =
  | { kind: "idle" }
  | { kind: "loading" }
  | { kind: "error"; message: string }
  | { kind: "preview"; preview: DeviceDeletionPreview }
  | { kind: "used"; message: string };

// Only these answers mean the confirmation certainly deleted nothing: a failure
// before the request was sent (including reading the session token), a 4xx
// answer, or the web process reporting the controller's "unavailable" answer. Anything else, such as a lost
// connection, a timeout or an unreadable answer, leaves the outcome unknown.
export function deviceDeletionErrorIsDefinite(error: unknown): error is SetupRequestError {
  return error instanceof SetupRequestError && (error.notSent ||
    (error.status >= 400 && error.status < 500) || (error.status === 503 && error.code === "unavailable") || (error.status === 0 && error.code === "invalid_request"));
}

function confirmErrorMessage(error: SetupRequestError): string {
  if (error.notSent && error.code === "controller_unavailable") return "The local Cozy SOC web service could not be reached, so the deletion was not sent. Nothing was deleted.";
  switch (error.code) {
    case "review_expired": return "The review expired or was already used. Nothing was deleted. Preview the deletion again.";
    case "review_changed": return "The device, or what its deletion would leave, changed since the preview. Nothing was deleted. Preview the deletion again.";
    case "refused": return "The controller refused this deletion. Nothing was deleted. Preview the deletion again to see why.";
    case "not_found": return "This device is no longer in the current device view. Nothing was deleted. Refresh the device list.";
    case "web_session_required": return "The local web session expired. Nothing was deleted. Reopen the authenticated Cozy SOC URL and try again.";
    case "csrf_required": case "origin_required": return "The local session could not authorize this deletion. Nothing was deleted. Reload the authenticated Cozy SOC page and try again.";
    case "unavailable": return "The controller could not accept the deletion. Nothing was deleted. Try again when it is available.";
    default: return "The deletion request was refused. Nothing was deleted. Preview the deletion again.";
  }
}

function previewErrorMessage(error: unknown): string {
  if (error instanceof SetupRequestError) {
    if (error.code === "not_found") return "This device is no longer in the current device view of the enrolled network. Refresh the device list.";
    if (error.code === "web_session_required") return "The local web session expired. Reopen the authenticated Cozy SOC URL and try again.";
    if (error.code === "csrf_required" || error.code === "origin_required") return "The local session could not authorize this preview. Reload the authenticated Cozy SOC page and try again.";
  }
  return "The deletion preview is unavailable. Nothing was changed. Try again when the controller is available.";
}

export function DeviceDeletionPanel({ deviceID, client, onDeleted, onUnknown }: {
  deviceID: string;
  client: DeviceDeletionClient;
  onDeleted: (result: DeviceDeleteResult) => void;
  onUnknown: () => void;
}) {
  const [view, setView] = useState<View>({ kind: "idle" });
  const [typed, setTyped] = useState("");
  const [busy, setBusy] = useState(false);
  const reviewHeading = useRef<HTMLHeadingElement>(null);
  const startButton = useRef<HTMLButtonElement>(null);
  const returnToStart = useRef(false);
  const inputID = useId();
  const hintID = useId();

  useEffect(() => {
    if (view.kind === "preview" || view.kind === "used") reviewHeading.current?.focus();
    if (view.kind === "idle" && returnToStart.current) { startButton.current?.focus(); returnToStart.current = false; }
  }, [view]);

  async function preview(): Promise<void> {
    if (busy) return;
    setBusy(true); setTyped(""); setView({ kind: "loading" });
    try {
      setView({ kind: "preview", preview: await client.previewDeviceDeletion(deviceID) });
    } catch (error: unknown) {
      setView({ kind: "error", message: previewErrorMessage(error) });
    } finally {
      setBusy(false);
    }
  }

  async function confirm(ready: DeviceDeletionReady): Promise<void> {
    if (busy || typed !== deviceDeletionConfirmationWord) return;
    setBusy(true);
    try {
      const result = await client.confirmDeviceDeletion(ready.review_id, deviceID);
      onDeleted(result);
    } catch (error: unknown) {
      if (deviceDeletionErrorIsDefinite(error)) {
        // The review is spent either way; a new preview is needed.
        setTyped("");
        setView({ kind: "used", message: confirmErrorMessage(error) });
      } else {
        onUnknown();
      }
    } finally {
      setBusy(false);
    }
  }

  const cancel = () => { returnToStart.current = true; setTyped(""); setView({ kind: "idle" }); };

  return (
    <div className="product-card device-deletion-card">
      <h3>Delete this device</h3>
      <p>Deleting removes the device record, its label and the evidence that identifies it from this controller. Preview first: nothing changes until you confirm.</p>
      {view.kind === "idle" || view.kind === "error" ? <>
        {view.kind === "error" ? <p role="alert">{view.message}</p> : null}
        <button type="button" ref={startButton} className="secondary-action" disabled={busy} onClick={() => void preview()}>{view.kind === "error" ? "Retry deletion preview" : "Preview deletion"}</button>
      </> : null}
      {view.kind === "loading" ? <p role="status">Reading what the deletion would remove…</p> : null}
      {view.kind === "used" ? <div className="device-deletion-review" role="group" aria-labelledby={`${inputID}-used`}>
        <h4 id={`${inputID}-used`} ref={reviewHeading} tabIndex={-1}>Nothing was deleted</h4>
        <p role="alert">{view.message}</p>
        <div className="device-deletion-actions">
          <button type="button" className="secondary-action" disabled={busy} onClick={cancel}>Close</button>
          <button type="button" className="secondary-action" disabled={busy} onClick={() => void preview()}>Preview again</button>
        </div>
      </div> : null}
      {view.kind === "preview" ? <div className="device-deletion-review" role="group" aria-labelledby={`${inputID}-title`}>
        {view.preview.state === "ready" ? <>
          <h4 id={`${inputID}-title`} ref={reviewHeading} tabIndex={-1}>Review device deletion</h4>
          <DeletionPreviewDetails preview={view.preview} />
          <form className="device-deletion-confirm" onSubmit={(event) => { event.preventDefault(); if (view.preview.state === "ready") void confirm(view.preview); }}>
            <label htmlFor={inputID}>Type “{deviceDeletionConfirmationWord}” to delete this device</label>
            <p id={hintID} className="device-deletion-hint">This cannot be undone from Cozy SOC. Anything else, or no answer before the review expires, deletes nothing.</p>
            <input id={inputID} value={typed} disabled={busy} autoComplete="off" autoCapitalize="none" spellCheck={false} aria-describedby={hintID} onChange={(event) => setTyped(event.target.value)} />
            <div className="device-deletion-actions">
              <button type="button" className="secondary-action" disabled={busy} onClick={cancel}>Cancel</button>
              <button type="submit" className="danger-action" disabled={busy || typed !== deviceDeletionConfirmationWord}>{busy ? "Deleting…" : "Delete device"}</button>
            </div>
          </form>
        </> : null}
        {view.preview.state === "refused" ? <>
          <h4 id={`${inputID}-title`} ref={reviewHeading} tabIndex={-1}>This device cannot be deleted yet</h4>
          <p role="alert">{view.preview.refusal.message}</p>
          {view.preview.refusal.corrections.length > 0 ? <ul className="device-deletion-list">{view.preview.refusal.corrections.map((c) => c.kind === "merge"
            ? <li key={`merge-${c.source_device_id}`}>Merge of <code>{c.source_device_id}</code> into <code>{c.target_device_id}</code>. Undo it under “Group duplicate devices” on the Devices page, or with <code>cozysoc device-unmerge {c.source_device_id}</code>.</li>
            : <li key={`split-${c.observation_id ?? ""}`}>Split of observation <code>{c.observation_id}</code> from <code>{c.source_device_id}</code> to <code>{c.target_device_id}</code>. Undo it under “Separate an observation” on the Devices page, or with <code>cozysoc device-unsplit {c.observation_id}</code>.</li>)}</ul> : null}
          <p>Nothing was changed.</p>
          <div className="device-deletion-actions"><button type="button" className="secondary-action" onClick={cancel}>Close</button></div>
        </> : null}
        {view.preview.state === "pending" ? <>
          <h4 id={`${inputID}-title`} ref={reviewHeading} tabIndex={-1}>This device already has a deletion in progress</h4>
          <p>{deletionRecordText(view.preview.pending)}</p>
          <p>Nothing more needs to be confirmed. Its progress is shown under Device deletions on the Tools page.</p>
          <div className="device-deletion-actions"><button type="button" className="secondary-action" onClick={cancel}>Close</button></div>
        </> : null}
      </div> : null}
    </div>
  );
}

function DeletionPreviewDetails({ preview }: { preview: DeviceDeletionReady }) {
  return <>
    <dl className="device-deletion-facts">
      <div><dt>Device</dt><dd><code>{preview.device_id}</code></dd></div>
      <div><dt>Label</dt><dd>{preview.label !== undefined ? preview.label : "None"}</dd></div>
      {preview.created_at ? <div><dt>First recorded</dt><dd><time dateTime={preview.created_at}>{formatTimestamp(preview.created_at)}</time></dd></div> : null}
      <div><dt>Hardware addresses</dt><dd>{preview.hardware_addresses.length > 0 ? preview.hardware_addresses.map((value) => <code key={value}>{value}</code>) : "None"}</dd></div>
      <div><dt>Current IP addresses</dt><dd>{preview.current_addresses.length > 0 ? preview.current_addresses.map((value) => <code key={value}>{value}</code>) : "None"}</dd></div>
    </dl>
    <h5>Deleting it removes</h5>
    <ul className="device-deletion-list">{preview.removes.text.map((line) => <li key={line}>{line}</li>)}</ul>
    {preview.settings.length > 0 ? <>
      <h5>Saved settings that target its current addresses, and are kept</h5>
      <ul className="device-deletion-list">{preview.settings.map((setting) => <li key={`${setting.kind}-${setting.id}`}>{setting.text}</li>)}</ul>
    </> : null}
    <h5>Deleting it does not remove</h5>
    <ul className="device-deletion-list">{preview.remains.map((item) => <li key={item.code}>{item.text}</li>)}</ul>
    <p>This review expires at <time dateTime={preview.expires_at}>{formatTimestamp(preview.expires_at)}</time>.</p>
  </>;
}

export function deletionRecordText(record: DeviceDeletionRecord): string {
  const kept = `Until it completes, the deletion record keeps ${record.hardware_addresses_kept} hardware address${record.hardware_addresses_kept === 1 ? "" : "es"}.`;
  if (record.state === "pending") return `In progress: requested ${formatTimestamp(record.requested_at)}. Its evidence is being removed in the background. ${kept}`;
  if (record.state === "stuck") {
    const reason = record.error_class ? deletionErrorClassText[record.error_class] : "a step stopped";
    const attempts = record.attempts !== undefined ? ` after ${record.attempts} failed attempt${record.attempts === 1 ? "" : "s"}` : "";
    const next = record.next_attempt_at ? ` It retries at ${formatTimestamp(record.next_attempt_at)}.` : " The next retry time is unknown.";
    return `Stuck, not complete: ${reason}${attempts}. Requested ${formatTimestamp(record.requested_at)}.${next} ${kept}`;
  }
  if (record.removed === undefined || record.completed_at === undefined) return "Complete.";
  const r = record.removed;
  return `Complete at ${formatTimestamp(record.completed_at)}: removed ${r.observations} observation${r.observations === 1 ? "" : "s"}, ${r.claims} identity claim${r.claims === 1 ? "" : "s"}, ${r.links} link${r.links === 1 ? "" : "s"} and ${r.findings} finding${r.findings === 1 ? "" : "s"}. The hardware addresses are cleared.`;
}

type StatusView = { kind: "idle" | "loading" | "error" } | { kind: "ready"; list: DeviceDeletionList };

/** On-demand status of device deletions. There is no background polling. */
export function DeviceDeletionStatus({ load = loadDeviceDeletionsFromWeb, readOnMount = false, headingLevel = 3, className = "device-deletion-status" }: { load?: DeviceDeletionStatusLoader | undefined; readOnMount?: boolean; headingLevel?: 2 | 3; className?: string }) {
  const [view, setView] = useState<StatusView>({ kind: "idle" });
  const request = useRef<AbortController | null>(null);
  const titleID = useId();

  async function read(): Promise<void> {
    if (request.current !== null) return;
    const controller = new AbortController();
    request.current = controller;
    setView({ kind: "loading" });
    try {
      const list = await load(controller.signal);
      if (!controller.signal.aborted) setView({ kind: "ready", list });
    } catch {
      if (!controller.signal.aborted) setView({ kind: "error" });
    } finally {
      if (request.current === controller) request.current = null;
    }
  }

  useEffect(() => {
    if (readOnMount) void read();
    return () => { request.current?.abort(); request.current = null; };
  }, [load, readOnMount]);

  const Heading = headingLevel === 2 ? "h2" : "h3";
  return (
    <section className={className} aria-labelledby={titleID}>
      {headingLevel === 2 ? <p className="eyebrow">Local data</p> : null}
      <Heading id={titleID}>Device deletions</Heading>
      <p>Each deletion is pending while its evidence is removed in the background, stuck if a step stopped (it retries and is never reported as complete), or complete with what it removed.</p>
      <div aria-busy={view.kind === "loading"}>
        {view.kind === "idle" ? <p>Status has not been read yet. There is no background polling.</p> : null}
        {view.kind === "loading" ? <p role="status">Reading device deletion status…</p> : null}
        {view.kind === "error" ? <p role="alert">Device deletion status is unavailable. Retry this read; if the browser session expired, reopen the authenticated local Cozy SOC URL.</p> : null}
        {view.kind === "ready" ? <DeletionList list={view.list} /> : null}
      </div>
      <button type="button" className="secondary-action" disabled={view.kind === "loading"} onClick={() => void read()}>
        {view.kind === "error" ? "Retry deletion status" : view.kind === "ready" ? "Refresh deletion status" : "Read deletion status"}
      </button>
    </section>
  );
}

function DeletionList({ list }: { list: DeviceDeletionList }) {
  if (list.deletions.length === 0) return <p role="status">No device deletions are pending, stuck or recently completed.</p>;
  return <>
    <ul className="device-deletion-list" aria-label="Device deletion records">
      {list.deletions.map((record) => <li key={record.device_id}><code>{record.device_id}</code> <span>{deletionRecordText(record)}</span></li>)}
    </ul>
    {list.truncated ? <p>More deletions exist than are listed.</p> : null}
  </>;
}

function formatTimestamp(value: string): string {
  return new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "short" }).format(new Date(value));
}
