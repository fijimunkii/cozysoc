import { useContext, useEffect, useRef, useState, type Dispatch, type SetStateAction } from "react";

import type { DeviceCorrectionClient, DeviceLabelClient, DeviceMergeList, DeviceSplitClient, DeviceSplitList } from "../setup/setup";
import { DeviceLoadError } from "./devices";
import { DeviceCorrectionPanel } from "./DeviceCorrectionPanel";
import { DeviceSplitPanel } from "./DeviceSplitPanel";
import { FixDialog, RowMenu, type RowMenuItem } from "./RowMenu";
import { DeviceDetailPanel } from "./DeviceDetailPanel";
import { DeviceDeletionStatus } from "./DeviceDeletionPanel";
import type { DeviceDeleteResult, DeviceDeletionClient, DeviceDeletionStatusLoader } from "./deletion";
import type { DeviceDetail } from "./detail";
import { SetupRequestError, validateDeviceLabelInput } from "../setup/setup";
import { deviceName, nameSourcePrefix, deviceSubtitle, type AddressHints } from "./display";
import { RefreshTick, TabReturns } from "../auto-read";
import "./devices.css";
import type { DeviceList, DevicePresence, DevicePresenceState } from "./devices";

// `returns`: the count of returns to the tab when the evidence was opened.
// Evidence read before the tab was away is not shown after it.
type DetailView = { deviceID: string; scopeID: string; returns: number; state: "loading" | "ready" | "error"; detail?: DeviceDetail; message?: string };

/** One deletion this page confirmed, or whose outcome is unknown. */
export interface DeviceDeletionOutcome { outcome: DeviceDeleteResult["outcome"] | "unknown"; deviceID: string; at: number; serial: number }
/**
 * Recent deletion outcomes, newest first, and whether the notice for the
 * newest is shown. The app keeps this so an outcome that arrives while
 * another page is open is shown on return.
 */
export interface DeviceDeletionMemory { recent: DeviceDeletionOutcome[]; notice: boolean }
export const emptyDeviceDeletionMemory: DeviceDeletionMemory = { recent: [], notice: false };
// Label changes on their way to the controller and the last label change
// error, by device; see DevicesPage.
export interface DeviceLabelMemory { writes: ReadonlySet<string>; errors: ReadonlyMap<string, string> }
export const emptyDeviceLabelMemory: DeviceLabelMemory = { writes: new Set(), errors: new Map() };
const maxRememberedDeletions = 8;

// A device list read no later than the deletion may still contain the device.
// Until a later list arrives, a confirmed deletion's device is left out and an
// unknown one is marked; a later list is the controller's answer.
function readBefore(devices: DeviceList, outcome: DeviceDeletionOutcome): boolean {
  return Date.parse(devices.as_of) <= outcome.at;
}

export function DevicesPage({ devices: listed, labelClient, correctionClient, loadMerges, splitClient, loadSplits, onChanged, onNavigate, loadDetail, deletionClient, loadDeletions, deletionMemory, setDeletionMemory, labelMemory: labelMemoryProp, setLabelMemory: setLabelMemoryProp, addressHints }: { devices: DeviceList; addressHints?: AddressHints; labelClient?: DeviceLabelClient; correctionClient?: DeviceCorrectionClient; loadMerges?: () => Promise<DeviceMergeList>; splitClient?: DeviceSplitClient; loadSplits?: () => Promise<DeviceSplitList>; onChanged?: () => void; onNavigate?: (page: "overview" | "coverage" | "network") => void; loadDetail?: (deviceID: string) => Promise<DeviceDetail>; deletionClient?: DeviceDeletionClient; loadDeletions?: DeviceDeletionStatusLoader; deletionMemory?: DeviceDeletionMemory; setDeletionMemory?: Dispatch<SetStateAction<DeviceDeletionMemory>>; labelMemory?: DeviceLabelMemory; setLabelMemory?: Dispatch<SetStateAction<DeviceLabelMemory>> }) {
  // A label being edited, an open correction or deletion review, and the
  // correction lists start over when the tab comes back; the list stays.
  const returns = useContext(TabReturns);
  const tick = useContext(RefreshTick);
  const [detailView, setDetailView] = useState<DetailView | null>(null);
  // Which rows the list shows: all, or one presence state; and a search.
  const [show, setShow] = useState<"all" | DevicePresenceState>("all");
  const [query, setQuery] = useState("");
  // Devices with a label change on its way to the controller, and the last
  // label change error for each device. A row is unmounted while evidence
  // is open or after a return to the tab, and the page itself when the user
  // leaves the Devices tab, so the guard and the error are kept by the app
  // when it passes them in, and by the page otherwise.
  const [localLabelMemory, setLocalLabelMemory] = useState<DeviceLabelMemory>(emptyDeviceLabelMemory);
  const labelMemory = labelMemoryProp ?? localLabelMemory;
  const setLabelMemory = setLabelMemoryProp ?? setLocalLabelMemory;
  const labelWrites = labelMemory.writes;
  const labelErrors = labelMemory.errors;
  const markLabelError = (deviceID: string, message: string | null) => setLabelMemory((current) => {
    if ((current.errors.get(deviceID) ?? null) === message) return current;
    const errors = new Map(current.errors);
    if (message === null) errors.delete(deviceID); else errors.set(deviceID, message);
    return { ...current, errors };
  });
  const markLabelWrite = (deviceID: string, writing: boolean) => setLabelMemory((current) => {
    if (current.writes.has(deviceID) === writing) return current;
    const writes = new Set(current.writes);
    if (writing) writes.add(deviceID); else writes.delete(deviceID);
    return { ...current, writes };
  });
  // The record fix open in a dialog, for the tab visit it was opened in.
  const [fix, setFix] = useState<{ kind: "merge" | "split" | "all"; deviceID: string; returns: number; scopeID: string | undefined; applied?: true } | null>(null);
  // Each panel says when it is applying a change; the dialog stays as it is
  // until both are done.
  const [mergeBusy, setMergeBusy] = useState(false);
  const [splitBusy, setSplitBusy] = useState(false);
  const fixBusy = mergeBusy || splitBusy;
  // An open fix is for the tab visit and network it was opened in; once
  // either changes it is dropped, so it cannot come back by itself.
  // Once a change has been applied in it, the dialog stays until it is
  // closed, through returns to the tab, so its outcome stays in view; only
  // a change of network drops it, and not while a change is applied.
  const fixOpen = fix !== null && (fixBusy || (fix.scopeID === listed.scope_id && (fix.applied === true || fix.returns === returns)));
  useEffect(() => {
    if (fix === null) return;
    if (fixBusy && fix.applied !== true) setFix({ ...fix, applied: true });
    else if (!fixOpen && !fixBusy) setFix(null);
  }, [fix, fixOpen, fixBusy, returns]);
  const [localDeletionMemory, setLocalDeletionMemory] = useState<DeviceDeletionMemory>(emptyDeviceDeletionMemory);
  const memory = deletionMemory ?? localDeletionMemory;
  const setMemory = setDeletionMemory ?? setLocalDeletionMemory;
  const latestDeletion = memory.recent[0];
  const deletionNotice = memory.notice && latestDeletion !== undefined ? latestDeletion : null;
  const removed = new Set(memory.recent.filter((item) => item.outcome !== "unknown" && readBefore(listed, item)).map((item) => item.deviceID));
  const uncertainDeletions = new Set(memory.recent.filter((item) => item.outcome === "unknown" && readBefore(listed, item)).map((item) => item.deviceID));
  // Devices visible now come first, then the rest, each newest first: the
  // order a person looks for a device in. The controller's order is by
  // identifier, which means nothing on screen.
  const devices: DeviceList = { ...listed, devices: listed.devices.filter((device) => !removed.has(device.id)).sort((left, right) =>
    left.state !== right.state ? (left.state === "visible" ? -1 : 1) : Date.parse(right.last_seen) - Date.parse(left.last_seen) || left.id.localeCompare(right.id)) };
  const noticeHeading = useRef<HTMLHeadingElement>(null);
  // The detail shown now. A confirmation that settles later only closes the
  // detail of the device it was for.
  const shownDetail = useRef<DetailView | null>(null);
  shownDetail.current = detailView;
  const listHeading = useRef<HTMLHeadingElement>(null);
  const listCard = useRef<HTMLDivElement>(null);
  const searchBox = useRef<HTMLInputElement>(null);
  // The control last focused in the list. When a filter, a search or a
  // refresh removes or hides it, focus would fall to the page body; it goes
  // to the list heading instead. This runs after the rows' own effects, so a
  // row that puts focus back on its own control does that first. Focus the
  // user moved out of the list, or left by clicking elsewhere, is not chased.
  const lastListFocus = useRef<Element | null>(null);
  useEffect(() => {
    const last = lastListFocus.current;
    if (last === null || (last.isConnected && last.closest("tr[hidden]") === null)) return;
    lastListFocus.current = null;
    const active = document.activeElement;
    if (active === null || active === document.body || active === last) listHeading.current?.focus();
  });
  useEffect(() => {
    // A click anywhere forgets it; a control it focuses records itself again.
    // A click on the control that already has focus keeps it.
    const click = (event: Event) => {
      const active = document.activeElement;
      const onFocused = active !== null && active !== document.body && event.target instanceof Node && active.contains(event.target);
      if (!onFocused) lastListFocus.current = null;
    };
    const away = (event: Event) => {
      if (event.target instanceof Node && listCard.current?.contains(event.target) !== true) lastListFocus.current = null;
    };
    document.addEventListener("mousedown", click, true);
    document.addEventListener("focusin", away, true);
    return () => { document.removeEventListener("mousedown", click, true); document.removeEventListener("focusin", away, true); };
  }, []);
  const statusHeading = useRef<HTMLHeadingElement>(null);
  const detailRequest = useRef(0);
  const previousDetailState = useRef<"loading" | "ready" | "error" | null>(null);
  const activeDetailView = detailView !== null && detailView.returns === returns && devices.scope_id !== undefined && detailView.scopeID === devices.scope_id && devices.devices.some((device) => device.id === detailView.deviceID) ? detailView : null;

  useEffect(() => {
    const state = activeDetailView?.state ?? null;
    if (state === "loading" || state === "error") statusHeading.current?.focus();
    if (state === null && previousDetailState.current !== null) listHeading.current?.focus();
    previousDetailState.current = state;
    // Evidence from before the tab was away is simply not shown; it is left
    // alone here, so that opening evidence in the same moment is not undone.
    if (detailView !== null && activeDetailView === null && detailView.returns === returns) {
      detailRequest.current += 1;
      setDetailView(null);
    }
  }, [activeDetailView, detailView, returns]);

  // After a deletion the detail closes and focus moves to the notice, which
  // reads the deletion status once.
  const noticeSerial = deletionNotice?.serial;
  // Focus cannot move into the page while it is inert, as it is while a view
  // refreshes after a return to the tab. The move is tried again with each
  // refresh until it has landed, so a result that arrives then still gets it.
  const focusedNotice = useRef<number | undefined>(undefined);
  useEffect(() => {
    if (noticeSerial === undefined || focusedNotice.current === noticeSerial) return;
    noticeHeading.current?.focus();
    if (document.activeElement === noticeHeading.current) focusedNotice.current = noticeSerial;
  }, [noticeSerial, tick]);

  function finishDeletion(outcome: DeviceDeletionOutcome["outcome"], deviceID: string): void {
    if (shownDetail.current?.deviceID === deviceID) {
      detailRequest.current += 1;
      setDetailView(null);
    }
    setMemory((current) => ({ notice: true, recent: [{ outcome, deviceID, at: Date.now(), serial: (current.recent[0]?.serial ?? 0) + 1 },
      ...current.recent.filter((item) => item.deviceID !== deviceID)].slice(0, maxRememberedDeletions) }));
    onChanged?.();
  }

  async function openDetail(deviceID: string): Promise<void> {
    const scopeID = devices.scope_id;
    if (loadDetail === undefined || scopeID === undefined) return;
    const requestID = ++detailRequest.current;
    setDetailView({ deviceID, scopeID, returns, state: "loading" });
    try {
      const detail = await loadDetail(deviceID);
      if (requestID !== detailRequest.current) return;
      if (detail.scope_id !== scopeID) throw new DeviceLoadError("Device evidence belongs to a different network scope. Refresh the device list and try again.");
      setDetailView({ deviceID, scopeID, returns, state: "ready", detail });
    } catch (error: unknown) {
      if (requestID !== detailRequest.current) return;
      setDetailView({ deviceID, scopeID, returns, state: "error", message: error instanceof DeviceLoadError ? error.message : "Device evidence could not be loaded." });
    }
  }

  if (activeDetailView?.state === "ready" && activeDetailView.detail !== undefined) {
    const deviceID = activeDetailView.deviceID;
    const deletion = deletionClient !== undefined && onChanged !== undefined
      ? { client: deletionClient, onDeleted: (result: DeviceDeleteResult) => finishDeletion(result.outcome, deviceID), onUnknown: () => finishDeletion("unknown", deviceID) }
      : undefined;
    const listedRow = devices.devices.find((device) => device.id === activeDetailView.deviceID);
    return <DeviceDetailPanel key={`detail-${returns}`} detail={activeDetailView.detail} onBack={() => setDetailView(null)} deletion={deletion} listedName={listedRow ? deviceName(listedRow) : undefined} />;
  }
  if (activeDetailView?.state === "loading") return <section className="product-card empty-product-state"><h2 ref={statusHeading} tabIndex={-1}>Reading device evidence</h2><p>Loading retained observations and identity associations from the local controller.</p></section>;
  if (activeDetailView?.state === "error") return <section className="product-card empty-product-state"><h2 ref={statusHeading} tabIndex={-1}>Device evidence is unavailable</h2><p>{activeDetailView.message}</p><div className="device-detail-error-actions"><button type="button" className="secondary-action" onClick={() => void openDetail(activeDetailView.deviceID)}>Retry evidence</button><button type="button" className="quiet-button" onClick={() => setDetailView(null)}>Back to devices</button></div></section>;
  if (!devices.configured) {
    return (
      <section className="product-card empty-product-state" aria-labelledby="devices-title">
        <p className="eyebrow">Devices</p>
        <h2 id="devices-title" ref={listHeading} tabIndex={-1}>Device visibility is not configured</h2>
        <p>Cozy SOC has not been authorized to observe a home network yet. It will not choose or probe a network on its own.</p>
        <p className="quiet-note">Use the guided setup on Overview to authorize a network and enable Device Watch separately.</p>
        {onNavigate ? <button type="button" className="primary-action" onClick={() => onNavigate("overview")}>Open guided setup</button> : null}
      </section>
    );
  }

  const visible = devices.devices.filter((device) => device.state === "visible").length;
  const uncertain = devices.devices.length - visible;
  const words = query.normalize("NFC").trim().toLowerCase().replaceAll("ς", "σ").split(/\s+/).filter((word) => word !== "");
  const matches = (device: DevicePresence) => (show === "all" || device.state === show) && words.every((word) => searchText(device, addressHints).includes(word));
  const shown = devices.devices.filter(matches);
  const filtering = show !== "all" || words.length > 0;
  const canEditLabels = labelClient !== undefined && onChanged !== undefined;
  const canViewEvidence = loadDetail !== undefined;
  const canMerge = devices.scope_id !== undefined && onChanged !== undefined && correctionClient !== undefined && loadMerges !== undefined;
  const canSplit = devices.scope_id !== undefined && onChanged !== undefined && splitClient !== undefined && loadSplits !== undefined && loadDetail !== undefined;
  return (
    <section className="devices-page" aria-labelledby="devices-title">
      {deletionNotice !== null ? <section key={deletionNotice.serial} className="product-card device-deletion-notice" aria-labelledby="device-deletion-notice-title">
        <h2 id="device-deletion-notice-title" ref={noticeHeading} tabIndex={-1}>{deletionNotice.outcome === "unknown" ? "Deletion result unknown" : "Deletion in progress"}</h2>
        {deletionNotice.outcome === "unknown"
          ? <p role="alert">The answer to the confirmed deletion of <code>{deletionNotice.deviceID}</code> was lost or unreadable, so whether it was deleted is unknown. Until the device list is read again it is marked “deletion may be in progress”. Read the deletion status below before trying again.</p>
          : <p role="status">{deletionNotice.outcome === "accepted" ? "Deletion accepted." : "This device already had a deletion in progress."} The controller now hides device <code>{deletionNotice.deviceID}</code> from every view, and it is left out of this list. Its evidence is removed in the background in steps; until that completes, the deletion record keeps its hardware addresses. If Device Watch is on and the device is still on the network, it can come back as a new, unlabeled device.</p>}
        <DeviceDeletionStatus key={`deletion-status-${returns}`} load={loadDeletions} readOnMount />
        <button type="button" className="quiet-button" onClick={() => { setMemory((current) => ({ ...current, notice: false })); listHeading.current?.focus(); }}>Dismiss</button>
      </section> : null}
      {/* The counts are also the list's filters: a tile shows its rows. */}
      <div className="device-summary-grid" role="group" aria-label="Show devices">
        <FilterTile label="All devices" value={devices.devices.length} pressed={show === "all"} onSelect={() => setShow("all")} />
        <FilterTile label="Visible now" value={visible} pressed={show === "visible"} onSelect={() => setShow("visible")} />
        <FilterTile label="Not seen recently" value={uncertain} pressed={show === "uncertain"} onSelect={() => setShow("uncertain")} />
      </div>

      <div className="product-card device-list-card" ref={listCard} onFocus={(event) => { lastListFocus.current = event.target; }}>
        <header className="section-header">
          <div>
            <h2 id="devices-title" ref={listHeading} tabIndex={-1}>Devices on your network</h2>
            <p>A device that has not been seen recently is not treated as offline: this Mac may simply not have heard from it.</p>
          </div>
          <span className="as-of-label">Updated {formatTimestamp(devices.as_of)}</span>
        </header>

        {devices.truncated ? <div className="inline-notice" role="status">This is a bounded subset of the known device list.</div> : null}
        {onNavigate && devices.devices.length > 0 && devices.devices.every((device) => device.user_label === undefined && device.router_name === undefined && device.announced_name === undefined && !device.this_mac) ? <p className="quiet-note">
          No device has a name yet. Your router usually knows them: <button type="button" className="quiet-button" onClick={() => onNavigate("network")}>ask it from Automatic checks</button>, or name a device yourself.
        </p> : null}

        {devices.devices.length > 0 || filtering ? <div className="device-list-tools">
          <label className="device-search">
            <span className="visually-hidden">Search devices</span>
            <input ref={searchBox} type="search" value={query} placeholder="Search by name or address" onChange={(event) => setQuery(event.target.value)} />
          </label>
          {filtering ? <button type="button" className="quiet-button" onClick={() => { setShow("all"); setQuery(""); (devices.devices.length > 0 ? searchBox : listHeading).current?.focus(); }}>Clear filters</button> : null}
          <span className={filtering ? "device-list-count" : "device-list-count visually-hidden"} role="status">{filtering ? `Showing ${shown.length} of ${devices.devices.length}` : `Showing all ${devices.devices.length} devices`}</span>
        </div> : null}

        {devices.devices.length === 0 ? (
          <div className="empty-list-state">
            <strong>No devices are visible yet</strong>
            <p>A quiet neighbor cache can be valid. Cozy SOC will wait for positive evidence rather than invent an offline or safe state.</p>
            {onNavigate || onChanged ? <div className="device-empty-actions">
              {onNavigate ? <button type="button" className="secondary-action" onClick={() => onNavigate("coverage")}>Review coverage</button> : null}
              {onChanged ? <button type="button" className="quiet-button" onClick={onChanged}>Refresh device evidence</button> : null}
            </div> : null}
          </div>
        ) : (
          <div className="device-table-wrap" role="region" aria-label="Device table" tabIndex={0}>
            {canViewEvidence && shown.length > 0 ? <span id="device-open-hint" className="visually-hidden">Opens this device's evidence.</span> : null}
            <table className="device-table">
              <thead>
                <tr><th>Device</th><th>Presence</th><th>Last seen</th><th>First seen</th>{canViewEvidence || canEditLabels || canMerge || canSplit ? <th><span className="visually-hidden">Actions</span></th> : null}</tr>
              </thead>
              <tbody>
                {/* Rows a filter leaves out stay mounted, hidden, so a label
                    change in progress keeps its state and its guard. */}
                {devices.devices.map((device) => <DeviceRow key={`${device.id}-${returns}`} hidden={!matches(device)} labelWriting={labelWrites.has(device.id)} onLabelWriting={(writing) => markLabelWrite(device.id, writing)} labelError={labelErrors.get(device.id)} onLabelError={(message) => markLabelError(device.id, message)} device={device} hints={addressHints} deletionUncertain={uncertainDeletions.has(device.id)} labelClient={canEditLabels ? labelClient : undefined} onChanged={canEditLabels ? onChanged : undefined} onViewEvidence={canViewEvidence ? () => void openDetail(device.id) : undefined}
                  listVersion={devices.as_of} onMerge={canMerge ? () => setFix({ kind: "merge", deviceID: device.id, returns, scopeID: devices.scope_id }) : undefined} onSplit={canSplit ? () => setFix({ kind: "split", deviceID: device.id, returns, scopeID: devices.scope_id }) : undefined} />)}
              </tbody>
            </table>
          </div>
        )}
        {/* Outside the table's sideways scroller, so it is never scrolled away. */}
        {devices.devices.length > 0 && shown.length === 0 ? <div className="empty-list-state">
          <strong>No devices match</strong>
          <p>{show === "all" ? "Nothing listed matches that search." : `No device ${show === "visible" ? "visible now" : "not seen recently"} matches${words.length > 0 ? " that search" : ""}.`}</p>
          <button type="button" className="quiet-button" onClick={() => { setShow("all"); setQuery(""); searchBox.current?.focus(); }}>Show all devices</button>
        </div> : null}
      </div>
      {/* Fixing a record is rare: it opens from that record's menu. The
          corrections in effect, with their undo, can be reviewed here even
          when no device is listed. */}
      {canMerge || canSplit ? <p className="device-corrections-link">
        <button type="button" className="quiet-button" onClick={() => setFix({ kind: "all", deviceID: "", returns, scopeID: devices.scope_id })}>Review corrections</button>
      </p> : null}
      {/* An open fix is for the tab visit and the network it was opened in. */}
      {fixOpen && fix !== null && fix.scopeID !== undefined && onChanged !== undefined ? (
        <FixDialog labelledBy={fix.kind === "split" || (fix.kind === "all" && !canMerge) ? "device-split-title" : "device-correction-title"} onClose={() => setFix(null)} fallback={listHeading} busy={fixBusy}>
          {(fix.kind === "merge" || fix.kind === "all") && correctionClient !== undefined && loadMerges !== undefined
            ? <DeviceCorrectionPanel key={`merge-${fix.scopeID}`} scopeID={fix.scopeID} devices={devices.devices} hints={addressHints} client={correctionClient} loadMerges={loadMerges} onChanged={onChanged} initialSourceID={fix.deviceID} onBusy={setMergeBusy} />
            : null}
          {(fix.kind === "split" || fix.kind === "all") && splitClient !== undefined && loadSplits !== undefined && loadDetail !== undefined
            ? <DeviceSplitPanel key={`split-${fix.scopeID}`} scopeID={fix.scopeID} devices={devices.devices} hints={addressHints} client={splitClient} loadSplits={loadSplits} loadDetail={loadDetail} onChanged={onChanged} initialSourceID={fix.deviceID} onBusy={setSplitBusy} />
            : null}
        </FixDialog>
      ) : null}
    </section>
  );
}

function DeviceRow({ hidden = false, labelWriting = false, onLabelWriting, labelError, onLabelError, device, hints, deletionUncertain = false, labelClient, onChanged, onViewEvidence, onMerge, onSplit, listVersion }: { hidden?: boolean; labelWriting?: boolean; onLabelWriting?: (writing: boolean) => void; labelError?: string | undefined; onLabelError?: (message: string | null) => void; listVersion?: string; device: DevicePresence; hints?: AddressHints | undefined; deletionUncertain?: boolean; labelClient?: DeviceLabelClient | undefined; onChanged?: (() => void) | undefined; onViewEvidence?: (() => void) | undefined; onMerge?: (() => void) | undefined; onSplit?: (() => void) | undefined }) {
  const [menuOpen, setMenuOpen] = useState(false);
  const menuButtonRef = useRef<HTMLButtonElement>(null);
  // A new list can move this row: an open menu closes rather than stay
  // beside another record.
  useEffect(() => {
    // Keyboard focus in the closing menu goes back to its button.
    if (menuButtonRef.current?.parentElement?.contains(document.activeElement) && document.activeElement !== menuButtonRef.current) menuButtonRef.current.focus();
    setMenuOpen(false);
  }, [listVersion]);
  // A row a filter hides closes its menu.
  useEffect(() => { if (hidden) setMenuOpen(false); }, [hidden]);
  const [editing, setEditing] = useState(false);
  const [draft, setDraft] = useState(device.user_label ?? "");
  const [saving, setSaving] = useState(false);
  // A write this row started, or one started before it was last mounted.
  const pending = saving || labelWriting;
  // The page keeps the error when it gives one; a row on its own keeps it here.
  const [localError, setLocalError] = useState<string | null>(null);
  const error = onLabelError !== undefined ? labelError ?? null : localError;
  const setError = onLabelError ?? setLocalError;
  const [reviewedClearLabel, setReviewedClearLabel] = useState<string | null>(null);
  const clearReviewRef = useRef<HTMLDivElement>(null);
  const labelActionsRef = useRef<HTMLTableCellElement>(null);
  const returnToClearButton = useRef(false);
  const canEdit = labelClient !== undefined && onChanged !== undefined;
  const current = device.user_label ?? "";
  const validation = validateDeviceLabelInput(draft);
  const subtitle = deviceSubtitle(device, hints);
  // What a screen reader hears for this row's controls: the user's name for
  // the device, or the addresses or reference that tell it from the others.
  const labelName = device.user_label ?? (device.this_mac ? `This Mac, ${subtitle}` : device.announced_name ? `${device.announced_name.name} (name from the device), ${subtitle}` : device.router_name ? `${device.router_name.name} (name from your router), ${subtitle}` : `device ${subtitle}`);
  const bytes = new TextEncoder().encode(draft).length;

  // Naming starts in the field and ends back on the row's menu button.
  const labelInput = useRef<HTMLInputElement>(null);
  const rowRef = useRef<HTMLTableRowElement>(null);
  // A label change that settles after the user moved on leaves focus alone.
  const movedAway = useRef(false);
  const labelChangeOpen = editing || reviewedClearLabel !== null || pending;
  useEffect(() => {
    if (!labelChangeOpen) return;
    const away = (event: Event) => { if (event.target instanceof Node) movedAway.current = rowRef.current?.contains(event.target) !== true; };
    document.addEventListener("mousedown", away, true);
    document.addEventListener("focusin", away, true);
    return () => { document.removeEventListener("mousedown", away, true); document.removeEventListener("focusin", away, true); };
  }, [labelChangeOpen]);
  const focusIsHereOrNowhere = () => !movedAway.current && (document.activeElement === null || document.activeElement === document.body || rowRef.current?.contains(document.activeElement) === true);
  const wasEditing = useRef(false);
  useEffect(() => {
    if (editing) { movedAway.current = false; labelInput.current?.focus(); }
    else if (wasEditing.current && focusIsHereOrNowhere()) menuButtonRef.current?.focus();
    wasEditing.current = editing;
  }, [editing]);

  useEffect(() => {
    if (reviewedClearLabel !== null) { movedAway.current = false; clearReviewRef.current?.focus(); }
    else if (returnToClearButton.current) {
      menuButtonRef.current?.focus();
      returnToClearButton.current = false;
    }
  }, [reviewedClearLabel]);

  async function applyLabel(label: string): Promise<void> {
    if (!canEdit) return;
    if (pending) return;
    setSaving(true);
    onLabelWriting?.(true);
    setError(null);
    try {
      await labelClient.labelDevice(device.id, label);
    } catch (caught: unknown) {
      setError(deviceLabelErrorMessage(caught));
      setSaving(false);
      onLabelWriting?.(false);
      return;
    }
    // The write is done before the editor closes and the list reloads, so
    // the row's menu is back when focus returns to it.
    setSaving(false);
    onLabelWriting?.(false);
    if (reviewedClearLabel !== null && focusIsHereOrNowhere()) labelActionsRef.current?.focus();
    setEditing(false);
    setReviewedClearLabel(null);
    onChanged();
  }

  const menuItems: RowMenuItem[] = [
    ...(onViewEvidence ? [{ label: "View evidence", onSelect: onViewEvidence }] : []),
    ...(canEdit && !pending ? [{ label: current === "" ? "Name…" : "Rename…", onSelect: () => { setDraft(current); setError(null); setEditing(true); } }] : []),
    ...(canEdit && !pending && current !== "" ? [{ label: "Clear label", onSelect: () => { setError(null); setReviewedClearLabel(current); } }] : []),
    ...(onMerge ? [{ label: "Group with another record…", onSelect: onMerge }] : []),
    ...(onSplit ? [{ label: "Separate an observation…", onSelect: onSplit }] : []),
  ];
  const showMenu = menuItems.length > 0 && !editing && reviewedClearLabel === null;

  return (
    <tr ref={rowRef} hidden={hidden} onContextMenu={(event) => { if (showMenu) { event.preventDefault(); setMenuOpen(true); } }}>
      <td>
        {editing ? (
          <form className="device-label-form" onSubmit={(event) => { event.preventDefault(); void applyLabel(draft); }}>
            <label htmlFor={`device-label-${device.id}`}>Device label</label>
            <input
              ref={labelInput}
              id={`device-label-${device.id}`}
              aria-label={`Device label for ${labelName}`}
              value={draft}
              disabled={pending}
              aria-invalid={validation === undefined ? undefined : "true"}
              onChange={(event) => setDraft(event.target.value)}
            />
            <div className="device-label-meta"><span>{bytes}/160 UTF-8 bytes</span>{validation ? <span className="device-label-validation">{validation}</span> : null}</div>
            <div className="device-label-form-actions">
              <button type="button" className="quiet-button" disabled={pending} onClick={() => { setDraft(current); setError(null); setEditing(false); }}>Cancel</button>
              <button type="submit" className="primary-action" disabled={pending || validation !== undefined || draft === current}>{pending ? "Saving…" : "Save label"}</button>
            </div>
          </form>
        ) : (
          <>{onViewEvidence && reviewedClearLabel === null && !pending
            ? <button type="button" className="device-name-button" aria-describedby="device-open-hint" onClick={onViewEvidence}><strong>{deviceName(device)}</strong><span className="device-subtitle">{nameSourcePrefix(device)}{subtitle}</span></button>
            : <><strong>{deviceName(device)}</strong><span className="device-subtitle">{nameSourcePrefix(device)}{subtitle}</span></>}
          {deletionUncertain ? <span className="device-deletion-mark">Deletion may be in progress</span> : null}
          {pending && reviewedClearLabel === null ? <span className="device-label-saving" role="status">Saving a label change…</span> : null}</>
        )}
        {error ? <div className="device-label-error" role="alert">{error}</div> : null}
      </td>
      <td><span className={`presence-pill presence-pill--${device.state}`}>{presenceLabel(device.state)}</span></td>
      <td className="device-time"><ColumnTime value={device.last_seen} withTime /></td>
      <td className="device-time device-time--day"><ColumnTime value={device.first_seen} withTime={false} /></td>
      {canEdit || menuItems.length > 0 ? (
        <td className="device-label-actions" ref={labelActionsRef} tabIndex={-1}>
          {showMenu ? <RowMenu label={`More actions for ${labelName}`} items={menuItems} open={menuOpen} setOpen={setMenuOpen} trigger={menuButtonRef} /> : null}
          {reviewedClearLabel !== null ? <div className="device-label-clear-review" role="group" aria-label="Clear label review" ref={clearReviewRef} tabIndex={-1}>
            <p>Clear “{reviewedClearLabel}” from this device? This leaves its identity evidence unchanged. A redacted change audit remains until audit retention ends; older audit entries may still contain past label text. Saved JSON files are unchanged.</p>
            <div className="device-label-form-actions">
              <button type="button" className="quiet-button" disabled={pending} onClick={() => { returnToClearButton.current = true; setReviewedClearLabel(null); setError(null); }}>Keep label</button>
              <button type="button" className="primary-action" disabled={pending} onClick={() => {
                if (current !== reviewedClearLabel) { returnToClearButton.current = true; setReviewedClearLabel(null); setError("The label changed. Review the current label before clearing it."); return; }
                void applyLabel("");
              }}>{pending ? "Clearing…" : "Confirm clear label"}</button>
            </div>
          </div> : null}
        </td>
      ) : null}
    </tr>
  );
}

function deviceLabelErrorMessage(error: unknown): string {
  if (!(error instanceof SetupRequestError)) return "The label change failed. Existing device evidence and label state are unchanged.";
  if (error.code === "not_found") return "This device is no longer available in the current authorized scope. Refresh the device list and try again.";
  if (error.code === "invalid_request") return "That label is not valid. Use a trimmed label no larger than 160 UTF-8 bytes.";
  if (error.code === "web_session_required") return "The local web session expired. Reopen the authenticated Cozy SOC URL and try again.";
  if (error.code === "csrf_required" || error.code === "origin_required") return "The local session could not authorize this label change. Reload the authenticated Cozy SOC page and try again.";
  if (error.code === "controller_unavailable") return "The local controller could not update this label. Retry when the controller is available.";
  return error.message;
}

function FilterTile({ label, value, pressed, onSelect }: { label: string; value: number; pressed: boolean; onSelect: () => void }) {
  return <button type="button" className="summary-tile summary-filter" aria-pressed={pressed} onClick={onSelect}><span>{label}</span><strong>{value}</strong></button>;
}

// Everything a search can match for a device: its names, its shown subtitle,
// and every address the list carries.
function searchText(device: DevicePresence, hints?: AddressHints): string {
  return [deviceName(device), device.user_label, device.router_name?.name, device.announced_name?.name, nameSourcePrefix(device) + deviceSubtitle(device, hints),
    ...(device.ip_addresses ?? []), ...(device.hardware_addresses ?? [])].filter((part) => part !== undefined).join(" ").normalize("NFC").toLowerCase().replaceAll("ς", "σ");
}

// A short date for a column: the time for today, otherwise the day, with
// the year only when it is not this year. The full time is read out.
export function compactTime(value: string, withTime: boolean, now: Date = new Date()): string {
  const at = new Date(value);
  if (Number.isNaN(at.getTime())) return value;
  const sameDay = at.getFullYear() === now.getFullYear() && at.getMonth() === now.getMonth() && at.getDate() === now.getDate();
  if (sameDay) return new Intl.DateTimeFormat(undefined, { timeStyle: "short" }).format(at);
  const year = (date: Date) => new Intl.DateTimeFormat(undefined, { year: "numeric" }).format(date);
  const day: Intl.DateTimeFormatOptions = year(at) === year(now) ? { month: "short", day: "numeric" } : { month: "short", day: "numeric", year: "numeric" };
  return new Intl.DateTimeFormat(undefined, withTime ? { ...day, hour: "numeric", minute: "2-digit" } : day).format(at);
}

function ColumnTime({ value, withTime }: { value: string; withTime: boolean }) {
  // With the time zone, so the two times an hour repeats at are told apart.
  const full = Number.isNaN(Date.parse(value)) ? value : new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "long" }).format(new Date(value));
  return <time dateTime={value} title={full}><span aria-hidden="true">{compactTime(value, withTime)}</span><span className="visually-hidden">{full}</span></time>;
}

function presenceLabel(state: DevicePresenceState): string {
  return state === "visible" ? "Visible now" : "Not seen recently";
}

function formatTimestamp(value: string): string {
  return new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "short" }).format(new Date(value));
}
