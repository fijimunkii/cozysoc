import { useEffect, useState } from "react";
import { createDoubt, useAutoRead } from "../auto-read";
import { automaticDoubt, ReviewDetails } from "../quality/AutomaticChecksPanel";
import type { AutomaticControlClient, AutomaticReview } from "../quality/automatic-checks";
import type { DeviceNamesClient, DeviceNamesSetting, DeviceNamesSettingLoader } from "../quality/device-names";
import { SetupRequestError } from "../setup/setup";

// Raised when a change to the setting ends with an unknown outcome.
export const deviceNamesDoubt = createDoubt();

export interface DeviceNamesSettingPanelProps {
  load: DeviceNamesSettingLoader;
  client: DeviceNamesClient;
  control: AutomaticControlClient;
  // Told what this panel shows of the setting: its value, or null while it is
  // being read, is doubted, or could not be read ("error").
  onShown?: ((shown: DeviceNamesSetting | null | "error") => void) | undefined;
}

// Device names (ADR 0013) are on unless turned off here. The switch pauses or
// resumes lookups at once. An approval made before device names existed does
// not cover them, so the first time they need its one review.
export function DeviceNamesSettingPanel({ load, client, control, onShown }: DeviceNamesSettingPanelProps) {
  const { state, doubted, show, reload, answeredRaise } = useAutoRead(load, { doubt: deviceNamesDoubt });
  useEffect(() => {
    if (!doubted && state.kind === "ready") deviceNamesDoubt.settle(answeredRaise);
  }, [doubted, state, answeredRaise]);
  const [busy, setBusy] = useState(false);
  const [review, setReview] = useState<AutomaticReview | null>(null);
  const [notice, setNotice] = useState<{ text: string; alert: boolean } | null>(null);
  const setting = state.kind === "ready" && !doubted ? state.data : null;
  const shown = setting ?? (state.kind === "error" && !doubted ? "error" : null);
  useEffect(() => { onShown?.(shown); }, [onShown, shown]);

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
      <p><label><input type="checkbox" checked={setting.enabled} disabled={busy} onChange={(event) => { void toggle(event.target.checked); }} /> Find device names automatically</label></p>
      <p className="card-read-line">{setting.enabled
        ? setting.included ? "On: Cozy SOC asks each device on your network for its name about once a day, and automatic checks ask your router too."
          : setting.approval_on ? "On: Cozy SOC asks each device on your network for its name about once a day. Your automatic-checks approval was made before device names, so the router is not asked yet."
          : "On: Cozy SOC asks each device on your network for its name about once a day. The router is asked too once you turn on automatic checks on the Network page."
        : "Off: Cozy SOC does not ask devices or the router for names, and new approvals leave device names out."}</p>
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
      <p>Names come from two places. Most devices give their own name over Bonjour: Cozy SOC listens for the names they announce, and about once a day sends each device it can see on your network one short question asking for the name of its own address. A name is kept only from the device it names. Your router also knows names, usually a shorter one a device gave when it joined, and automatic checks can ask it.</p>
      <p>Neither is verified. Each is shown as the device's own or the router's, and never changes which records are the same device. A name you give a device always comes first, then the device's own, then the router's. Turning this off stops all of it at once; names already learned stay until they expire.</p>
    </details>
  </section>;
}
