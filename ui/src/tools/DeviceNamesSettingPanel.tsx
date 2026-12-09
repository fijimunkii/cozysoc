import { useEffect, useState } from "react";
import { createDoubt, useAutoRead } from "../auto-read";
import { automaticDoubt, ReviewDetails } from "../quality/AutomaticChecksPanel";
import type { AutomaticControlClient, AutomaticReview } from "../quality/automatic-checks";
import type { DeviceNamesClient, DeviceNamesSettingLoader } from "../quality/device-names";
import { SetupRequestError } from "../setup/setup";

// Raised when a change to the setting ends with an unknown outcome.
export const deviceNamesDoubt = createDoubt();

export interface DeviceNamesSettingPanelProps {
  load: DeviceNamesSettingLoader;
  client: DeviceNamesClient;
  control: AutomaticControlClient;
}

// Device names (ADR 0013) are on unless turned off here. The switch pauses or
// resumes lookups at once. An approval made before device names existed does
// not cover them, so the first time they need its one review.
export function DeviceNamesSettingPanel({ load, client, control }: DeviceNamesSettingPanelProps) {
  const { state, doubted, show, reload, answeredRaise } = useAutoRead(load, { doubt: deviceNamesDoubt });
  useEffect(() => {
    if (!doubted && state.kind === "ready") deviceNamesDoubt.settle(answeredRaise);
  }, [doubted, state, answeredRaise]);
  const [busy, setBusy] = useState(false);
  const [review, setReview] = useState<AutomaticReview | null>(null);
  const [notice, setNotice] = useState<{ text: string; alert: boolean } | null>(null);
  const setting = state.kind === "ready" && !doubted ? state.data : null;

  async function act(run: () => Promise<void>, onError: (error: unknown) => void) {
    if (busy) return;
    setBusy(true); setNotice(null);
    try { await run(); } catch (error) { onError(error); } finally { setBusy(false); }
  }
  const toggle = (enabled: boolean) => act(async () => {
    show(await client.setDeviceNames(enabled));
    setNotice({ text: enabled ? "Device names are on." : "Device names are off. The router is no longer asked.", alert: false });
  }, (error) => {
    if (error instanceof SetupRequestError && (error.notSent || (error.status >= 400 && error.status < 500))) setNotice({ text: `${error.message} Nothing changed.`, alert: true });
    else { deviceNamesDoubt.raise(); setNotice({ text: "The result is unknown: the setting may or may not have changed. It is being read again.", alert: true }); }
  });
  const startReview = () => act(async () => { setReview(await control.reviewAutomatic(true)); },
    (error) => setNotice({ text: error instanceof SetupRequestError ? error.message : "The review is unavailable.", alert: true }));
  const decide = (approve: boolean) => {
    const pending = review; setReview(null);
    if (pending === null) return Promise.resolve();
    return act(async () => {
      const decision = await control.decideAutomatic(pending.review_id, approve);
      if (decision.outcome === "approved" && decision.status?.names_included === true) {
        setNotice({ text: "Device names are included. Each device is looked up about once a day.", alert: false });
        reload();
      } else if (decision.outcome === "approved") {
        // An approval answered with a status that does not include names.
        automaticDoubt.raise(); deviceNamesDoubt.raise();
        setNotice({ text: "The approval was answered, but its status does not include device names. The setting is being read again.", alert: true });
      } else setNotice({ text: "Declined. Nothing changed.", alert: false });
    }, () => {
      // The approval may have been committed: both views read again.
      automaticDoubt.raise(); deviceNamesDoubt.raise();
      setNotice({ text: "The result is unknown: device names may or may not be included now. The setting is being read again.", alert: true });
    });
  };
  const needsReview = setting !== null && setting.enabled && setting.approval_on && !setting.included;

  return <section className="product-card" aria-labelledby="device-names-title">
    <p className="eyebrow">Settings</p>
    <h2 id="device-names-title">Device names</h2>
    {state.kind === "loading" || doubted ? <p role="status">Reading the device-names setting…</p> : null}
    {state.kind === "error" && !doubted ? <><p role="alert">The device-names setting could not be read.</p><button type="button" onClick={reload}>Try again</button></> : null}
    {setting ? <>
      <p><label><input type="checkbox" checked={setting.enabled} disabled={busy} onChange={(event) => { void toggle(event.target.checked); }} /> Ask the router for device names</label></p>
      <p className="card-read-line">{setting.enabled
        ? setting.included ? "On: automatic checks ask your router about each visible device about once a day."
          : setting.approval_on ? "On, but your current automatic-checks approval was made before device names and does not cover them yet."
          : "On: device names are included when you turn on automatic checks on the Network page."
        : "Off: the router is not asked, and new approvals leave device names out."}</p>
      {needsReview && !review ? <button type="button" className="primary-action" disabled={busy} onClick={() => { void startReview(); }}>Review to include device names</button> : null}
    </> : null}
    {review ? <>
      <ReviewDetails review={review} />
      <button type="button" className="primary-action" disabled={busy} onClick={() => { void decide(true); }}>Approve</button>{" "}
      <button type="button" disabled={busy} onClick={() => { void decide(false); }}>Decline</button>
    </> : null}
    {notice ? <p role={notice.alert ? "alert" : "status"}>{notice.text}</p> : null}
    <details className="card-limits">
      <summary>What this does</summary>
      <p>Names are what your router reports for each device's address, usually the name the device gave itself when it joined. They are not verified, are shown as names from your router, and never change which records are the same device. A name you give a device always comes first. Turning this off stops the questions at once; names already learned stay until they expire.</p>
    </details>
  </section>;
}
