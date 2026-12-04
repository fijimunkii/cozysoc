import { useCallback, useEffect, useRef, useState } from "react";
import { SetupRequestError } from "../setup/setup";
import { formatRetentionSeconds, type FixedRetentionClass, type RetentionPreview, type RetentionSettings, type RetentionSettingsClient, type RetentionSettingsLoader } from "./retention";
import type { StorageRetentionApply } from "./storage";

// ADR 0011 section 1: why the other classes stay fixed in this version.
const fixedReason: Record<FixedRetentionClass, string> = {
  ephemeral: "It is already the shortest class, and the router neighbor and DNS query views that read it cover exactly 24 hours.",
  short: "Coverage reads the newest Device Watch sample and says “no collection yet” once it has expired, so a shorter setting would turn a weekend asleep into a false claim. A coverage marker that never expires has to come first.",
  audit: "It records approvals, revocations and identity corrections, and the automatic-check authorization schema derives revocation-audit expiry from it.",
};
const fixedLabel: Record<FixedRetentionClass, string> = { ephemeral: "Ephemeral evidence", short: "Short-lived evidence", audit: "Audit records" };
const clampedNote = "Records already clamped to an earlier, shorter setting keep that shorter expiry.";
const errorClassLabel = { "corrupt-evidence": "corrupt evidence", "work-budget": "work budget exhausted", storage: "storage error" } as const;

// Only these answers, and other refusals (4xx), mean the confirmation
// certainly changed nothing. Anything else, such as status_unknown, a lost
// connection or an unreadable answer, leaves the outcome unknown.
const definiteCodes = ["review_expired", "review_changed", "invalid_duration", "unavailable"];
const definite = (error: unknown): error is SetupRequestError =>
  error instanceof SetupRequestError && (definiteCodes.includes(error.code) || (error.status >= 400 && error.status < 500));
const unknownOutcome = "The result is unknown: the retention setting may or may not have changed. The setting is being read again; check it before trying again.";
const when = (value: string) => new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "medium" }).format(new Date(value));
const mib = (bytes: number) => `${(bytes / (1024 * 1024)).toLocaleString(undefined, { maximumFractionDigits: 1 })} MiB`;

type View = { kind: "loading" | "error" } | { kind: "ready"; data: RetentionSettings };

export interface RetentionSettingsPanelProps {
  client: RetentionSettingsClient;
  load: RetentionSettingsLoader;
  /** Called after a change, or an unknown outcome, so the storage overview is read again. */
  onChanged?: (() => void) | undefined;
}

export function RetentionSettingsPanel({ client, load, onChanged }: RetentionSettingsPanelProps) {
  const [view, setView] = useState<View>({ kind: "loading" });
  const [selected, setSelected] = useState<number | null>(null);
  const [preview, setPreview] = useState<Exclude<RetentionPreview, { direction: "same" }> | null>(null);
  const [acknowledged, setAcknowledged] = useState(false);
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState<{ text: string; alert: boolean } | null>(null);
  const request = useRef<AbortController | null>(null);
  const mounted = useRef(true);

  const read = useCallback(async () => {
    request.current?.abort();
    const controller = new AbortController();
    request.current = controller;
    setView({ kind: "loading" });
    try {
      const data = await load(controller.signal);
      if (request.current !== controller) return;
      setView({ kind: "ready", data });
      setSelected(data.standard_seconds % 86400 === 0 && data.preset_days.includes(data.standard_seconds / 86400) ? data.standard_seconds / 86400 : null);
    } catch {
      if (request.current === controller && !controller.signal.aborted) setView({ kind: "error" });
    } finally {
      if (request.current === controller) request.current = null;
    }
  }, [load]);

  useEffect(() => {
    mounted.current = true;
    void read();
    return () => { mounted.current = false; request.current?.abort(); request.current = null; };
  }, [read]);

  const settings = view.kind === "ready" ? view.data : null;
  const currentDays = settings && settings.standard_seconds % 86400 === 0 ? settings.standard_seconds / 86400 : null;

  async function startPreview() {
    if (busy || selected === null) return;
    setBusy(true); setNotice(null); setPreview(null); setAcknowledged(false);
    try {
      const result = await client.previewRetention(selected);
      if (!mounted.current) return;
      if (result.direction === "same") setNotice({ text: `Standard retention is already ${formatRetentionSeconds(result.current_seconds)}. Nothing to change.`, alert: false });
      else setPreview(result);
    } catch (error) {
      if (!mounted.current) return;
      setNotice({ text: error instanceof SetupRequestError && error.code !== "invalid_response" ? error.message : "The retention preview is unavailable. Nothing was changed.", alert: true });
    } finally {
      if (mounted.current) setBusy(false);
    }
  }

  async function confirm() {
    const pending = preview;
    if (busy || pending === null) return;
    setBusy(true); setNotice(null); setPreview(null); setAcknowledged(false);
    try {
      const result = await client.applyRetention(pending.review_id, pending.target_days);
      if (!mounted.current) return;
      setView({ kind: "ready", data: result.settings });
      setNotice({ text: applyResultText(result.outcome, result.standard_seconds, result.previous_seconds, result.shortened, result.replaced, result.clamping), alert: false });
      onChanged?.();
    } catch (error) {
      if (!mounted.current) return;
      if (definite(error)) {
        setNotice({ text: /nothing was changed/i.test(error.message) ? error.message : `${error.message} Nothing was changed.`, alert: true });
        if (error.code === "review_changed" || error.code === "review_expired") void read();
      } else {
        // The change may have committed: show no setting that may no longer
        // hold, and read it again.
        setNotice({ text: unknownOutcome, alert: true });
        void read();
        onChanged?.();
      }
    } finally {
      if (mounted.current) setBusy(false);
    }
  }

  return <section className="retention-setting" aria-labelledby="retention-setting-title">
    <h3 id="retention-setting-title">Standard retention setting</h3>
    <p>Standard retention covers Device Watch neighbor observations, IP and hardware-address identity claims, arrival findings, and automatic-check runs and cycles. Shortening it applies to records already stored. Lengthening it applies only to records written afterwards. {clampedNote}</p>
    <div aria-busy={view.kind === "loading"}>
      {view.kind === "loading" ? <p role="status">Reading the retention setting…</p> : null}
      {view.kind === "error" ? <p role="alert">The retention setting is unavailable. Retry the read; if the browser session expired, reopen the authenticated local Cozy SOC URL.</p> : null}
      {settings ? <>
        <p><strong>Standard evidence is kept for {formatRetentionSeconds(settings.standard_seconds)}</strong>{settings.saved
          ? settings.changed_at ? <>, set <time dateTime={settings.changed_at}>{when(settings.changed_at)}</time>{settings.previous_seconds ? `; previously ${formatRetentionSeconds(settings.previous_seconds)}` : ""}.</> : "."
          : ` (the default).`}</p>
        <ApplyState apply={settings.apply} />
        <h4>Fixed in this version</h4>
        <ul className="tool-list">{settings.fixed.map((item) => <li key={item.class}><strong>{fixedLabel[item.class]} · {formatRetentionSeconds(item.duration_seconds)}</strong><span>{fixedReason[item.class]}</span></li>)}</ul>
        <fieldset className="retention-presets" disabled={busy || preview !== null}>
          <legend>Keep standard evidence for</legend>
          {settings.preset_days.map((days) => <label key={days}>
            <input type="radio" name="standard-retention" value={days} checked={selected === days} onChange={() => { setSelected(days); setNotice(null); }} />
            {` ${days} days${days === currentDays ? " (current)" : ""}${days === settings.default_days ? " (default)" : ""}`}
          </label>)}
        </fieldset>
        {preview === null ? <button type="button" className="primary-action" disabled={busy || selected === null || selected === currentDays} onClick={() => { void startPreview(); }}>Preview change</button> : null}
      </> : null}
      {preview ? <PreviewDetails preview={preview} acknowledged={acknowledged} onAcknowledge={setAcknowledged} /> : null}
      {preview ? <div className="retention-actions">
        <button type="button" className="primary-action" disabled={busy || (needsAcknowledgement(preview) && !acknowledged)} onClick={() => { void confirm(); }}>Set standard retention to {preview.target_days} days</button>{" "}
        <button type="button" disabled={busy} onClick={() => { setPreview(null); setAcknowledged(false); setNotice({ text: "Cancelled. Nothing was changed.", alert: false }); }}>Cancel</button>
      </div> : null}
      {notice ? <p role={notice.alert ? "alert" : "status"}>{notice.text}</p> : null}
    </div>
    {view.kind !== "loading" ? <button type="button" disabled={busy} onClick={() => { setNotice(null); void read(); }}>{view.kind === "error" ? "Retry retention read" : "Refresh retention setting"}</button> : null}
    <p className="retention-hint">You can also use <code>cozysoc storage retention</code> in Terminal.</p>
  </section>;
}

function ApplyState({ apply }: { apply: StorageRetentionApply }) {
  switch (apply.state) {
    case "unavailable": return <p>Whether a change is being applied is unavailable.</p>;
    case "idle": return <p>No change is being applied.</p>;
    case "applying": return <p role="status"><strong>Applying…</strong> Stored records are being brought within the setting in bounded steps. Records past it disappear from views as each step commits.</p>;
    case "stuck": return <p role="alert"><strong>Stopped, not complete</strong> ({errorClassLabel[apply.error_class]}). The setting is in force for new records; applying it to stored records retries at <time dateTime={apply.next_attempt_at}>{when(apply.next_attempt_at)}</time>.</p>;
  }
}

function PreviewDetails({ preview, acknowledged, onAcknowledge }: { preview: Exclude<RetentionPreview, { direction: "same" }>; acknowledged: boolean; onAcknowledge: (value: boolean) => void }) {
  const target = formatRetentionSeconds(preview.target_days * 86400);
  return <div role="group" aria-label="Retention change preview" className="retention-preview">
    <p><strong>Review before changing.</strong> Standard retention: {formatRetentionSeconds(preview.current_seconds)} → {target} ({preview.direction}). Nothing has been changed yet; this review expires at <time dateTime={preview.expires_at}>{when(preview.expires_at)}</time>.</p>
    {preview.direction === "shorter" ? <>
      <p>A shorter duration applies to records already stored. Each standard record will expire at the earlier of its current expiry and its own time plus {target}. These visible records are already past that and would expire now:</p>
      <ExpiringCounts preview={preview} />
      <p>They disappear from views as the change is applied in steps, and retention cleanup removes them afterwards. Lengthening the setting later does not bring them back.</p>
    </> : <>
      {preview.replaces_applying
        ? <p>A longer duration applies to records written from now on. An earlier, shorter change is still being applied, and this change replaces it: stored standard records it has not reached yet will expire at the earlier of their current expiry and their own time plus {target}, so they are still shortened, to the new duration. Records already stored are never given a later expiry, and nothing already expired or removed comes back.</p>
        : <p>A longer duration applies only to records written from now on. Records already stored are never given a later expiry, and nothing already expired or removed comes back.</p>}
      <p>Longer retention uses more of the database: {mib(preview.database.used_bytes)} used of the {mib(preview.database.max_bytes)} limit ({{ current: "within quota", pressure: "approaching quota", "at-quota": "at quota" }[preview.database.quota_state]}).</p>
    </>}
    {preview.replaces_applying && preview.direction === "shorter" ? <p>An earlier change is still being applied to stored records. This change replaces it, and the clamp starts again with the new duration.</p> : null}
    <p>{clampedNote} Only the standard class changes; the classes above stay fixed.</p>
    {needsAcknowledgement(preview) ? <label className="retention-acknowledge">
      <input type="checkbox" checked={acknowledged} onChange={(event) => onAcknowledge(event.currentTarget.checked)} />
      {" "}I understand that stored records past {target} expire and cannot be brought back.
    </label> : null}
  </div>;
}

// Any change that shortens stored records needs an acknowledgement: a
// shortening, and a lengthening that replaces a change still being applied.
function needsAcknowledgement(preview: Exclude<RetentionPreview, { direction: "same" }>): boolean {
  return preview.direction === "shorter" || preview.replaces_applying;
}

function ExpiringCounts({ preview }: { preview: Extract<RetentionPreview, { direction: "shorter" }> }) {
  const e = preview.expiring;
  const atLeast = e.batch_counts_at_least ? "at least " : "";
  return <dl className="tools-facts">
    <div><dt>Device Watch observations</dt><dd>{atLeast}{e.batch_observations.toLocaleString()}</dd></div>
    <div><dt>Device Watch identity claims</dt><dd>{atLeast}{e.batch_claims.toLocaleString()}</dd></div>
    <div><dt>Other observations</dt><dd>{e.observations.toLocaleString()}</dd></div>
    <div><dt>Other identity claims</dt><dd>{e.identity_claims.toLocaleString()}</dd></div>
    <div><dt>Findings</dt><dd>{e.findings.toLocaleString()}</dd></div>
    <div><dt>Standard audit events</dt><dd>{e.audit_events.toLocaleString()}</dd></div>
    <div><dt>Automatic-check cycles</dt><dd>{e.automatic_check_cycles.toLocaleString()}</dd></div>
  </dl>;
}

function applyResultText(outcome: "changed" | "unchanged", standard: number, previous: number, shortened: boolean, replaced: boolean, clamping: boolean): string {
  if (outcome === "unchanged") return `Standard retention was already ${formatRetentionSeconds(standard)}. Nothing was changed.`;
  const parts = [`Standard retention is now ${formatRetentionSeconds(standard)} (was ${formatRetentionSeconds(previous)}).`];
  parts.push(shortened
    ? "Records written from now on use it. Stored standard records are being clamped to it in bounded steps."
    : clamping
      ? "Records written from now on use it. It replaced a shorter change still being applied, so stored standard records not yet reached are being brought within the new duration in bounded steps. Records already stored are never given a later expiry."
      : "It applies to records written from now on. Records already stored are never given a later expiry.");
  if (replaced) parts.push(`It replaced a change that was still being applied; the clamp of stored records starts again with the new duration. ${clampedNote}`);
  return parts.join(" ");
}
