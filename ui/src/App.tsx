import { useCallback, useEffect, useMemo, useRef, useState } from "react";

import "./connection.css";
import { ActivityPage } from "./activity/ActivityPage";
import { parseDeviceActivity } from "./activity/activity";
import "./app-shell.css";
import { RefreshTick, TabReturns } from "./auto-read";
import { type AppData, loadAppDataFromWeb } from "./app-data";
import { CoveragePanel } from "./coverage/CoveragePanel";
import { parseCoverageReport } from "./coverage/parse";
import { DevicesPage, emptyDeviceDeletionMemory, emptyDeviceLabelMemory, type DeviceDeletionMemory, type DeviceLabelMemory } from "./devices/DevicesPage";
import { loadDeviceDetailFromWeb } from "./devices/detail";
import { addressHints, devicesByID } from "./devices/display";
import { loadDeviceDeletionsFromWeb, type DeviceDeletionClient, type DeviceDeletionStatusLoader } from "./devices/deletion";
import { parseDeviceList } from "./devices/devices";
import { demoCoverageRaw } from "./demo/coverage";
import { demoActivityRaw } from "./demo/activity";
import { demoDevicesRaw } from "./demo/devices";
import { demoCapabilitiesRaw, demoStatusRaw } from "./demo/tools";
import { OverviewPage } from "./OverviewPage";
import { ConnectionSummary } from "./quality/ConnectionSummary";
import { ObservationPauseNotice } from "./pauses/ObservationPauseNotice";
import { ArrivalFindingsPage } from "./findings/ArrivalFindingsPage";
import { loadArrivalFindings, type ArrivalFindingList } from "./findings/arrivals";
import { QualityDiagnosisPanel } from "./quality/QualityDiagnosisPanel";
import { loadQualityDiagnosisFromWeb, type QualityDiagnosisLoader } from "./quality/quality-diagnosis";
import { HTTPSHistoryPanel } from "./quality/HTTPSHistoryPanel";
import { loadHTTPSHistoryFromWeb, type HTTPSHistoryLoader } from "./quality/https-history";
import { ResolverHistoryPanel } from "./quality/ResolverHistoryPanel";
import { loadResolverHistoryFromWeb, type ResolverHistoryLoader } from "./quality/resolver-history";
import { GatewayHistoryPanel } from "./quality/GatewayHistoryPanel";
import { GatewayCheckPanel } from "./quality/GatewayCheckPanel";
import { ResolverCheckPanel } from "./quality/ResolverCheckPanel";
import { ResolverSettingsPanel } from "./quality/ResolverSettingsPanel";
import { type ResolverCheckClient, type ResolverCheckResult } from "./quality/resolver-check";
import { HTTPSCheckPanel } from "./quality/HTTPSCheckPanel";
import { HTTPSSettingsPanel } from "./quality/HTTPSSettingsPanel";
import { type HTTPSCheckClient, type HTTPSCheckResult } from "./quality/https-check";
import { type GatewayCheckClient, type GatewayCheckResult } from "./quality/gateway-check";
import type { CheckOutcome } from "./quality/check-outcome";
import { loadGatewayHistoryFromWeb, type GatewayHistoryLoader } from "./quality/gateway-history";
import { AutomaticChecksPanel } from "./quality/AutomaticChecksPanel";
import { loadAutomaticStatusFromWeb, type AutomaticControlClient, type AutomaticStatusLoader } from "./quality/automatic-checks";
import { DeviceNamesSettingPanel } from "./tools/DeviceNamesSettingPanel";
import { loadDeviceNamesSettingFromWeb, type DeviceNamesClient, type DeviceNamesSettingLoader } from "./quality/device-names";
import { LocalConnectionPanel } from "./quality/LocalConnectionPanel";
import { NetworkCharts, NetworkPage, type NetworkView } from "./quality/NetworkPage";
import { loadLocalQualityFromWeb, type LocalQualityLoader } from "./quality/local-quality";
import { SetupPanel } from "./setup/SetupPanel";
import { createWebSetupClient, loadDeviceMergesFromWeb, loadDeviceSplitsFromWeb, parseNetworkList, type DeviceCorrectionClient, type DeviceLabelClient, type DeviceMergeList, type DeviceSplitClient, type DeviceSplitList, type SetupClient, type ResolverSettingsClient, type HTTPSSettingsClient } from "./setup/setup";
import { ToolsPage } from "./tools/ToolsPage";
import { loadRetentionSettingsFromWeb, type RetentionSettingsClient, type RetentionSettingsLoader } from "./tools/retention";
import { parseToolsSnapshot } from "./tools/tools";
import { sidebarBuildLabel, uiBuildChannel } from "./build-channel";

type Page = "overview" | "devices" | "activity" | "findings" | "network" | "coverage" | "tools";
type DataView =
  | { mode: "loading" }
  | { mode: "live"; data: AppData }
  // The tab was away and a read is replacing what it showed. That view stays
  // on screen, marked and inert, so the page does not blank and lose its
  // place for the moment the read takes. If the read fails it becomes stale.
  | { mode: "refreshing"; data: AppData; lastReadAt: number }
  | { mode: "stale"; lastReadAt: number; message: string }
  | { mode: "unavailable"; message: string }
  | { mode: "demo"; data: AppData };

const liveRefreshIntervalMS = 60_000;
const delayedRefreshMS = 90_000;
// How long a view may stay on screen, inert, waiting for the read after a
// return to the tab.
const refreshingLimitMS = 10_000;

const demoData: AppData = {
  coverage: { as_of: "2026-09-09T23:21:00Z", reports: [parseCoverageReport(demoCoverageRaw)] },
  devices: parseDeviceList(demoDevicesRaw),
  activity: parseDeviceActivity(demoActivityRaw),
  tools: parseToolsSnapshot(demoStatusRaw, demoCapabilitiesRaw),
  storage: null,
  storage_error: "Live storage information requires a connected local controller.",
  networks: parseNetworkList({
    candidates: [],
    candidates_truncated: false,
    enrolled: {
      scope_id: "scope.demo",
      enrolled_at: "2026-09-09T22:30:00Z",
      interface: {
        interface_name: "demo0",
        interface_index: 1,
        prefixes: ["192.0.2.0/24"],
      },
    },
  }),
};

export interface AppProps {
  loadData?: () => Promise<AppData>;
  setupClient?: SetupClient;
  deviceLabelClient?: DeviceLabelClient;
  deviceCorrectionClient?: DeviceCorrectionClient;
  loadDeviceMerges?: () => Promise<DeviceMergeList>;
  deviceSplitClient?: DeviceSplitClient;
  loadDeviceSplits?: () => Promise<DeviceSplitList>;
  deviceDeletionClient?: DeviceDeletionClient;
  loadDeviceDeletions?: DeviceDeletionStatusLoader;
  gatewayCheckClient?: GatewayCheckClient;
  resolverCheckClient?: ResolverCheckClient;
  httpsCheckClient?: HTTPSCheckClient;
  resolverSettingsClient?: ResolverSettingsClient;
  httpsSettingsClient?: HTTPSSettingsClient;
  loadLocalQuality?: LocalQualityLoader;
  loadGatewayHistory?: GatewayHistoryLoader;
  loadAutomaticStatus?: AutomaticStatusLoader;
  automaticControlClient?: AutomaticControlClient;
  retentionClient?: RetentionSettingsClient;
  loadRetention?: RetentionSettingsLoader;
  deviceNamesClient?: DeviceNamesClient;
  loadDeviceNames?: DeviceNamesSettingLoader;
  loadHTTPSHistory?: HTTPSHistoryLoader;
  loadResolverHistory?: ResolverHistoryLoader;
  loadQualityDiagnosis?: QualityDiagnosisLoader;
  loadArrivalFindings?: (signal: AbortSignal) => Promise<ArrivalFindingList>;
}

const pageCopy: Record<Page, { eyebrow: string; title: string; detail: string }> = {
  overview: { eyebrow: "Overview", title: "Your home at a glance", detail: "What is on your network, what the last checks found, and what Cozy SOC can and cannot see." },
  devices: { eyebrow: "Devices", title: "What Cozy SOC has actually seen", detail: "Every device this Mac has seen on your network, and when." },
  activity: { eyebrow: "Activity", title: "What changed on your visible network", detail: "New devices and address changes from the last 24 hours. Silence is never turned into a departure." },
  findings: { eyebrow: "Findings", title: "What Cozy SOC has recorded", detail: "Devices seen for the first time. Informational, not a security verdict." },
  network: { eyebrow: "Network", title: "How your connection is checking out", detail: "Saved results of checks of the addresses and the DNS and HTTPS targets you approved." },
  coverage: { eyebrow: "Coverage", title: "Know what is visible. Know what is not.", detail: "Where Cozy SOC observes from, what that reaches, and what it cannot see." },
  tools: { eyebrow: "Tools", title: "What Cozy SOC can run", detail: "The controller, its stored data, connected services, and what each capability needs." },
};

export function App({ loadData = loadAppDataFromWeb, setupClient, deviceLabelClient, deviceCorrectionClient, loadDeviceMerges = loadDeviceMergesFromWeb, deviceSplitClient, loadDeviceSplits = loadDeviceSplitsFromWeb, deviceDeletionClient, loadDeviceDeletions = loadDeviceDeletionsFromWeb, gatewayCheckClient, resolverCheckClient, httpsCheckClient, resolverSettingsClient, httpsSettingsClient, loadLocalQuality = loadLocalQualityFromWeb, loadGatewayHistory = loadGatewayHistoryFromWeb, loadResolverHistory = loadResolverHistoryFromWeb, loadHTTPSHistory = loadHTTPSHistoryFromWeb, loadQualityDiagnosis = loadQualityDiagnosisFromWeb, loadAutomaticStatus = loadAutomaticStatusFromWeb, automaticControlClient, retentionClient, loadRetention = loadRetentionSettingsFromWeb, deviceNamesClient, loadDeviceNames = loadDeviceNamesSettingFromWeb, loadArrivalFindings: loadFindings = loadArrivalFindings }: AppProps) {
  const [attempt, setAttempt] = useState(0);
  const [page, setPage] = useState<Page>("overview");
  // The Network view lasts across pages, so coming back finds the same view.
  const [networkView, setNetworkView] = useState<NetworkView>("status");
  // A link from another page into Network is about what Status shows (the
  // automatic checks and the latest results), so it opens Status; the
  // sidebar returns to whichever view was left.
  const openPage = useCallback((target: Page) => {
    if (target === "network") setNetworkView("status");
    setPage(target);
  }, []);
  const [view, setRenderedView] = useState<DataView>({ mode: "loading" });
  // Raised with every live read that succeeds, so the panels that read for
  // themselves read again with the page.
  const [refreshTick, setRefreshTick] = useState(0);
  // Raised when a view that was kept on screen across a return to the tab
  // goes live again. Cards that offer actions are keyed by it and start over
  // then, after the fresh read, which is when they used to be put back on
  // screen; see TabReturns. Until then they are the old cards, inert.
  const [tabReturns, setTabReturns] = useState(0);
  // The tab came back and the cards keyed by tabReturns have not started over yet.
  const returnPending = useRef(false);
  const isReturning = useCallback(() => returnPending.current, []);
  // The view as last set, ahead of rendering. Every change goes through
  // setView, which updates this at once, so the page's own handlers read the
  // view a read has just published even before it is rendered.
  const currentView = useRef<DataView>(view);
  const setView = useCallback((next: DataView | ((current: DataView) => DataView)) => {
    const value = typeof next === "function" ? next(currentView.current) : next;
    currentView.current = value;
    setRenderedView(value);
  }, []);
  // Device deletion outcomes outlive the Devices page, so one that settles
  // while another page is open is shown on return.
  const [deviceDeletions, setDeviceDeletions] = useState<DeviceDeletionMemory>(emptyDeviceDeletionMemory);
  // Label changes still being saved, and their errors, outlive the Devices
  // page, so leaving it mid-save cannot open a second change to that label.
  const [deviceLabels, setDeviceLabels] = useState<DeviceLabelMemory>(emptyDeviceLabelMemory);
  // The outcome of the last decision sent from each check card outlives the
  // card, which starts over on a return to the tab and is taken down with
  // its page, so a warning that traffic may have been sent is never lost.
  const [gatewayOutcome, setGatewayOutcome] = useState<CheckOutcome<GatewayCheckResult> | null>(null);
  const [resolverOutcome, setResolverOutcome] = useState<CheckOutcome<ResolverCheckResult> | null>(null);
  const [httpsOutcome, setHTTPSOutcome] = useState<CheckOutcome<HTTPSCheckResult> | null>(null);
  const pageHeading = useRef<HTMLHeadingElement>(null);
  const previousPage = useRef<Page>(page);
  // The read in flight, if any. interrupted means the page was hidden or shown
  // while it ran: its result is then discarded and it is read again.
  const loadInFlight = useRef<{ interrupted: boolean } | null>(null);
  // A read has been asked for and has not started yet. The page does not ask
  // for another meanwhile, so its own refreshes never run two reads at once.
  const loadQueued = useRef(false);
  const lastSuccessfulRead = useRef<number | null>(null);
  const defaultMutationClient = useMemo(() => createWebSetupClient(), []);
  const liveSetupClient = setupClient ?? defaultMutationClient;
  const liveDeviceLabelClient = deviceLabelClient ?? defaultMutationClient;
  const liveDeviceCorrectionClient = deviceCorrectionClient ?? defaultMutationClient;
  const liveDeviceSplitClient = deviceSplitClient ?? defaultMutationClient;
  const liveDeviceDeletionClient = deviceDeletionClient ?? defaultMutationClient;
  const liveGatewayCheckClient = gatewayCheckClient ?? defaultMutationClient;
  const liveAutomaticControlClient = automaticControlClient ?? defaultMutationClient;
  const liveRetentionClient = retentionClient ?? defaultMutationClient;
  const liveDeviceNamesClient = deviceNamesClient ?? defaultMutationClient;
  const liveResolverCheckClient = resolverCheckClient ?? defaultMutationClient;
  const liveHTTPSCheckClient = httpsCheckClient ?? defaultMutationClient;
  const liveResolverSettingsClient = resolverSettingsClient ?? defaultMutationClient;
  const liveHTTPSSettingsClient = httpsSettingsClient ?? defaultMutationClient;

  useEffect(() => {
    if (previousPage.current !== page) {
      previousPage.current = page;
      pageHeading.current?.focus();
    }
  }, [page]);

  useEffect(() => {
    let cancelled = false;
    const load = { interrupted: false };
    loadInFlight.current = load;
    loadQueued.current = false;
    setView((current) => current.mode === "live" || current.mode === "stale" || current.mode === "refreshing" ? current : { mode: "loading" });
    void Promise.resolve().then(loadData)
      .then((data) => {
        if (cancelled || load.interrupted) return;
        lastSuccessfulRead.current = Date.now();
        // Owed since the return, whatever the view was asked to become since:
        // a view marked out of date in the same moment this answer arrives
        // may never have been taken down.
        if (returnPending.current) { returnPending.current = false; setTabReturns((value) => value + 1); }
        setView({ mode: "live", data });
        setRefreshTick((value) => value + 1);
      })
      .catch(() => {
        if (cancelled || load.interrupted) return;
        const message = "Live Cozy SOC data is unavailable. Retry the read or reopen the authenticated local URL if the session expired.";
        setView((current) => current.mode === "live" || current.mode === "refreshing"
          ? { mode: "stale", lastReadAt: lastSuccessfulRead.current ?? Date.now(), message }
          : current.mode === "stale"
            ? { ...current, message }
            : { mode: "unavailable", message });
      })
      .finally(() => {
        if (cancelled) return;
        loadInFlight.current = null;
        // An interrupted read published nothing. Now that it has settled,
        // exactly one fresh read replaces it; the two never run together.
        if (load.interrupted) {
          loadQueued.current = true;
          setAttempt((value) => value + 1);
        }
      });
    return () => { cancelled = true; };
  }, [attempt, loadData]);

  // The page's own refreshes start a read only when none is in flight or
  // already asked for, so they never run two reads at once.
  const refreshIfIdle = useCallback(() => {
    if (loadInFlight.current !== null || loadQueued.current) return;
    loadQueued.current = true;
    setAttempt((value) => value + 1);
  }, []);

  useEffect(() => {
    if (view.mode !== "live" && view.mode !== "stale" && view.mode !== "refreshing") return;
    const timer = window.setInterval(() => {
      if (document.visibilityState !== "visible") return;
      if (lastSuccessfulRead.current !== null && Date.now() - lastSuccessfulRead.current > delayedRefreshMS) {
        // A view kept on screen while it refreshes is withheld too once the
        // refresh has taken this long.
        setView((current) => current.mode === "live" || current.mode === "refreshing"
          ? { mode: "stale", lastReadAt: lastSuccessfulRead.current ?? Date.now(), message: "This view has not been refreshed recently." }
          : current);
      }
      refreshIfIdle();
    }, liveRefreshIntervalMS);
    return () => window.clearInterval(timer);
  }, [view.mode, refreshIfIdle, setView]);

  // A view kept on screen while it refreshes is only kept briefly. A read
  // normally answers within a second; one that has not by this limit leaves
  // the page as any view that is out of date, with its content withheld.
  useEffect(() => {
    if (view.mode !== "refreshing") return;
    const timer = window.setTimeout(() => {
      setView((current) => current.mode === "refreshing"
        ? { mode: "stale", lastReadAt: lastSuccessfulRead.current ?? Date.now(), message: "This view has not been refreshed recently." }
        : current);
    }, refreshingLimitMS);
    return () => window.clearTimeout(timer);
  }, [view.mode, setView]);

  // One visibility handler for the life of the page, the same in every mode.
  // It reads the view as last set, not as last rendered: a read that has just
  // published a live view, before the page has rendered it, is handled like
  // any live view. A handler installed per mode would miss that window, and a
  // first read made in a background tab across a sleep could then go live
  // with what it read before the sleep.
  useEffect(() => {
    const onVisibilityChange = () => {
      // A read in flight while the page is hidden or shown again may hold parts
      // taken before the computer slept, such as a pause record with no gap in
      // it. It is marked here, in the handler itself, so that it cannot make
      // the view live however soon it settles. No second read starts beside
      // it: on first load that would spend the one-time session token twice.
      const load = loadInFlight.current;
      if (load !== null) load.interrupted = true;
      const mode = currentView.current.mode;
      if (document.visibilityState !== "visible" || (mode !== "live" && mode !== "stale" && mode !== "refreshing")) return;
      // What the tab showed is no longer known to be current. It stays on
      // screen, marked as refreshing and inert, until the read that replaces
      // it settles: it is never shown as live, and a failed read withholds it.
      if (mode === "live") returnPending.current = true;
      setView((current) => current.mode === "live"
        ? { mode: "refreshing", data: current.data, lastReadAt: lastSuccessfulRead.current ?? Date.now() }
        : current);
      refreshIfIdle();
    };
    document.addEventListener("visibilitychange", onVisibilityChange);
    return () => document.removeEventListener("visibilitychange", onVisibilityChange);
  }, [refreshIfIdle, setView]);

  // A read the user asks for starts at once and supersedes one in flight.
  const retryLive = () => {
    loadQueued.current = true;
    setAttempt((value) => value + 1);
  };
  const activeData = view.mode === "live" || view.mode === "demo" || view.mode === "refreshing" ? view.data : undefined;
  // A view being refreshed keeps its live cards mounted, so they neither
  // blank nor read twice; `inert` below keeps every control in it unusable.
  const live = view.mode === "live" || view.mode === "refreshing";
  const refreshing = view.mode === "refreshing";
  const quality = live ? "live" : "demo";
  // The addresses each device was last seen with, from the same read as the
  // device list, so rows can show an address where there is no name.
  const hints = useMemo(() => addressHints(activeData?.activity), [activeData?.activity]);
  const deviceMap = useMemo(() => devicesByID(activeData?.devices?.devices), [activeData?.devices]);
  const copy = pageCopy[page];
  // The gateway the automatic checks were approved for is the address a
  // person would otherwise type into the one-off check. It only fills the
  // field; a check still needs its own review and approval.
  const suggestGateway = useCallback(async (signal: AbortSignal) => (await loadAutomaticStatus(signal)).gateway, [loadAutomaticStatus]);

  return (
    <RefreshTick.Provider value={refreshTick}>
    <TabReturns.Provider value={tabReturns}>
    <div className="product-shell">
      <aside className="app-sidebar">
        <div className="brand-lockup">
          <strong>Cozy SOC</strong><span>Local home security</span>
          <span className="build-channel">{sidebarBuildLabel(uiBuildChannel)}</span>
        </div>
        <nav className="primary-nav" aria-label="Primary">
          <NavButton page="overview" current={page} onNavigate={setPage}>Overview</NavButton>
          <NavButton page="devices" current={page} onNavigate={setPage}>Devices</NavButton>
          <NavButton page="activity" current={page} onNavigate={setPage}>Activity</NavButton>
          <NavButton page="findings" current={page} onNavigate={setPage}>Findings</NavButton>
          <NavButton page="network" current={page} onNavigate={setPage}>Network</NavButton>
          <NavButton page="coverage" current={page} onNavigate={setPage}>Coverage</NavButton>
          <NavButton page="tools" current={page} onNavigate={setPage}>Tools</NavButton>
        </nav>
        <p className="sidebar-note">Local-first. Evidence and limitations stay on this machine unless you explicitly add another integration.</p>
      </aside>

      <main className="app-main">
        <ConnectionState view={view} retryLive={retryLive} useDemo={() => setView({ mode: "demo", data: demoData })} />
        <header className="app-header">
          <p className="eyebrow">{copy.eyebrow}</p>
          <h1 ref={pageHeading} tabIndex={-1}>{copy.title}</h1>
          <p className="lede">{copy.detail}</p>
        </header>

        {view.mode === "loading" ? <section className="product-card empty-product-state"><h2>Reading local evidence</h2><p>Cozy SOC is connecting to the local controller.</p></section> : null}
        {view.mode === "unavailable" ? <section className="product-card empty-product-state"><h2>Live data is unavailable</h2><p>Retry the local connection or explicitly enter the synthetic demo. Demo data is never substituted automatically.</p></section> : null}
        {view.mode === "stale" ? <section className="product-card empty-product-state"><h2>Waiting for fresh evidence</h2><p>Current presence and coverage are hidden until the local controller responds. Retry the live read above.</p></section> : null}

        <div className={refreshing ? "app-content app-content--refreshing" : "app-content"} inert={refreshing} aria-busy={refreshing}>
        {/* Mounted on these pages in every mode, so its status region is already
            present when a live pause read fails on first load or on recovery.
            Only a live view passes it a pause record. */}
        {page === "overview" || page === "coverage" ? <ObservationPauseNotice pauses={view.mode === "live" ? view.data.pauses : undefined} /> : null}
        {activeData && page === "overview" ? (
          <>
            {live ? <SetupPanel key={`setup-${tabReturns}`} data={activeData} client={liveSetupClient} onChanged={retryLive} onReviewCoverage={() => setPage("coverage")} /> : null}
            <OverviewPage data={activeData} mode={quality} hints={hints} onNavigate={openPage} loadFindings={loadFindings}
              connection={<ConnectionSummary key={`summary-${quality}`} mode={quality} loadStatus={loadAutomaticStatus} loadGateway={loadGatewayHistory} loadResolver={loadResolverHistory} onOpen={() => openPage("network")} />} />
          </>
        ) : null}
        {/* Every card here reads what the controller has saved as soon as it is
            shown. Sending a check is still a separate, reviewed step in the
            cards that offer one. */}
        {activeData && page === "network" ? (
          <NetworkPage live={live} returning={isReturning} view={networkView} onView={setNetworkView}
            status={<>
              <AutomaticChecksPanel key={`automatic-${quality}-${tabReturns}`} mode={quality} load={loadAutomaticStatus} control={liveAutomaticControlClient} />
              <NetworkCharts key={`charts-${quality}`} mode={quality} loadGateway={loadGatewayHistory} loadResolver={loadResolverHistory} loadHTTPS={loadHTTPSHistory} />
              <div className="network-grid">
                <QualityDiagnosisPanel key={`diagnosis-${quality}`} mode={quality} load={loadQualityDiagnosis} />
                <LocalConnectionPanel key={quality} mode={quality} load={loadLocalQuality} />
              </div>
            </>}
            run={<div className="network-grid">
              <GatewayCheckPanel key={`gateway-check-${quality}-${tabReturns}`} mode={quality} client={liveGatewayCheckClient} onChanged={retryLive} suggestTarget={suggestGateway} outcome={gatewayOutcome} keepOutcome={setGatewayOutcome} />
              <ResolverCheckPanel key={`resolver-check-${quality}-${tabReturns}`} mode={quality} client={liveResolverCheckClient} onChanged={retryLive} outcome={resolverOutcome} keepOutcome={setResolverOutcome} />
              <HTTPSCheckPanel key={`https-check-${quality}-${tabReturns}`} mode={quality} client={liveHTTPSCheckClient} onChanged={retryLive} outcome={httpsOutcome} keepOutcome={setHTTPSOutcome} />
            </div>}
            targets={live ? <div className="network-grid">
              <ResolverSettingsPanel key={`resolver-targets-${tabReturns}`} client={liveResolverSettingsClient} onChanged={retryLive} />
              <HTTPSSettingsPanel key={`https-targets-${tabReturns}`} client={liveHTTPSSettingsClient} onChanged={retryLive} />
            </div> : null}
            history={<>
              <GatewayHistoryPanel key={`history-${quality}`} mode={quality} load={loadGatewayHistory} />
              <ResolverHistoryPanel key={`resolver-history-${quality}`} mode={quality} load={loadResolverHistory} />
              <HTTPSHistoryPanel key={`https-history-${quality}`} mode={quality} load={loadHTTPSHistory} />
            </>} />
        ) : null}
        {activeData && page === "devices" ? (
          activeData.devices === null
            ? <section className="product-card empty-product-state device-read-unavailable" aria-labelledby="devices-unavailable-title"><h2 id="devices-unavailable-title">Device evidence is temporarily unavailable</h2><p role="alert">Current presence is unknown. Coverage and other local evidence can still be read.</p>{live ? <button type="button" className="primary-action" onClick={retryLive}>Retry device evidence</button> : null}</section>
            : live
            ? <DevicesPage devices={activeData.devices} addressHints={hints} labelClient={liveDeviceLabelClient} correctionClient={liveDeviceCorrectionClient} loadMerges={loadDeviceMerges} splitClient={liveDeviceSplitClient} loadSplits={loadDeviceSplits} onChanged={retryLive} onNavigate={openPage} loadDetail={loadDeviceDetailFromWeb} deletionClient={liveDeviceDeletionClient} loadDeletions={loadDeviceDeletions} deletionMemory={deviceDeletions} setDeletionMemory={setDeviceDeletions} labelMemory={deviceLabels} setLabelMemory={setDeviceLabels} />
            : <DevicesPage devices={activeData.devices} addressHints={hints} />
        ) : null}
        {activeData && page === "activity" ? (
          activeData.activity === null
            ? <section className="product-card empty-product-state" aria-labelledby="activity-unavailable-title"><h2 id="activity-unavailable-title">Activity is temporarily unavailable</h2><p role="alert">{activeData.activity_error ?? "The local activity projection could not be read. Existing device and coverage evidence remains available."}</p>{live ? <button type="button" className="primary-action" onClick={retryLive}>Retry activity</button> : null}</section>
            : <ActivityPage activity={activeData.activity} mode={quality} devices={deviceMap} />
        ) : null}
        {activeData && page === "findings" ? <ArrivalFindingsPage key={`findings-${tabReturns}`} mode={quality} onNavigate={openPage} activity={activeData.activity} devices={deviceMap} devicesScope={activeData.devices?.scope_id} load={loadFindings} /> : null}
        {activeData && page === "coverage" && activeData.coverage.reports.length === 0 ? (
          <section className="product-card empty-product-state"><h2>No coverage reports yet</h2><p>The controller is reachable, but no capability has reported a coverage contract.</p></section>
        ) : null}
        {activeData && page === "coverage" ? activeData.coverage.reports.map((report) => <CoveragePanel key={report.capability_id} report={report} />) : null}
        {activeData && page === "tools" ? (
          activeData.tools === null
            ? <><section className="product-card empty-product-state" aria-labelledby="tools-unavailable-title"><h2 id="tools-unavailable-title">Tool information is temporarily unavailable</h2><p role="alert">{activeData.tools_error ?? "The local capability catalog could not be read. Device, activity, and coverage evidence remains available."}</p>{live ? <button type="button" className="primary-action" onClick={retryLive}>Retry tools</button> : null}</section>{live ? <DeviceNamesSettingPanel load={loadDeviceNames} client={liveDeviceNamesClient} control={liveAutomaticControlClient} /> : null}</>
            : <ToolsPage tools={activeData.tools} storage={activeData.storage} storageError={activeData.storage_error} mode={quality} onRetryStorage={retryLive} onNavigate={openPage} loadDeletions={live ? loadDeviceDeletions : undefined} retentionClient={live ? liveRetentionClient : undefined} loadRetention={loadRetention}
              deviceNames={live ? { load: loadDeviceNames, client: liveDeviceNamesClient, control: liveAutomaticControlClient } : undefined} />
        ) : null}
        </div>
      </main>
    </div>
    </TabReturns.Provider>
    </RefreshTick.Provider>
  );
}

function NavButton({ page, current, onNavigate, children }: { page: Page; current: Page; onNavigate: (page: Page) => void; children: string }) {
  return <button type="button" aria-current={current === page ? "page" : undefined} onClick={() => onNavigate(page)}>{children}</button>;
}

function ConnectionState({ view, retryLive, useDemo }: { view: DataView; retryLive: () => void; useDemo: () => void }) {
  if (view.mode === "loading") return <div className="connection-banner" role="status" aria-label="Live data connection status"><strong>Connecting</strong><span>Reading local Cozy SOC data.</span></div>;
  // A live view needs no banner: one quiet line says when it was read. The
  // page refreshes itself every minute; the button is for "right now".
  if (view.mode === "live") return <div className="connection-line" role="status" aria-label="Live controller data"><span className="connection-line-dot" aria-hidden="true" /><span>Live · updated {formatTimestamp(view.data.coverage.as_of)}</span><button type="button" onClick={retryLive}>Refresh</button></div>;
  if (view.mode === "refreshing") return <div className="connection-line" role="status" aria-label="Refreshing live evidence"><span>Refreshing… last read {formatTimestamp(view.lastReadAt)}</span><button type="button" onClick={retryLive}>Retry</button></div>;
  if (view.mode === "stale") return <div className="connection-banner connection-banner--stale" role="alert" aria-label="Live evidence out of date"><div><strong>Live evidence may be out of date</strong><span>{view.message} Last successful read: {formatTimestamp(view.lastReadAt)}.</span></div><button type="button" onClick={retryLive}>Retry live read</button></div>;
  if (view.mode === "unavailable") return (
    <div className="connection-banner connection-banner--unavailable" role="alert" aria-label="Live monitoring unavailable">
      <div><strong>Live monitoring unavailable</strong><span>{view.message} Synthetic data will never replace live data automatically.</span></div>
      <div className="connection-actions"><button type="button" onClick={retryLive}>Retry live connection</button><button type="button" onClick={useDemo}>Use synthetic demo</button></div>
    </div>
  );
  return (
    <div className="connection-banner connection-banner--demo" role="status" aria-label="Synthetic demo data">
      <div><strong>Synthetic demo</strong><span>This screen is not connected to live monitoring.</span></div>
      <button type="button" onClick={retryLive}>Return to live data</button>
    </div>
  );
}

function formatTimestamp(value: string | number): string {
  return new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "medium" }).format(new Date(value));
}
