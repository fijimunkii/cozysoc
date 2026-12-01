import { loadDeviceActivityFromWeb, type DeviceActivityList } from "./activity/activity";
import { loadCoverageFromWeb, type CoverageBundle } from "./coverage/bundle";
import { loadDevicesFromWeb, type DeviceList } from "./devices/devices";
import { loadControllerPausesFromWeb, type ControllerPauses } from "./pauses/pauses";
import { loadNetworksFromWeb, type NetworkList } from "./setup/setup";
import { loadToolsFromWeb, type ToolsSnapshot } from "./tools/tools";
import { loadStorageOverviewFromWeb, type StorageOverview } from "./tools/storage";

export interface AppData {
  coverage: CoverageBundle;
  devices: DeviceList | null;
  devices_error?: string;
  activity: DeviceActivityList | null;
  activity_error?: string;
  tools: ToolsSnapshot | null;
  tools_error?: string;
  storage?: StorageOverview | null;
  storage_error?: string;
  networks: NetworkList;
  network_error?: string;
  // null when the live pause read failed; absent where no live read applies.
  pauses?: ControllerPauses | null;
}

// How long a pause read that is still pending may delay evidence that is ready.
export const pauseReadGraceMS = 1000;

export async function loadAppDataFromWeb(): Promise<AppData> {
  // Coverage establishes the one-time browser session from the URL fragment.
  // Core evidence reads stay authoritative even when secondary setup/activity/tools
  // projections are temporarily unavailable.
  const coverage = await loadCoverageFromWeb();
  const devicesPromise = loadDevicesFromWeb()
    .then((devices) => ({ devices }))
    .catch(() => ({ devices: null, devices_error: "Device evidence is temporarily unavailable." }));
  const activityPromise = loadDeviceActivityFromWeb()
    .then((activity) => ({ activity }))
    .catch(() => ({
      activity: null,
      activity_error: "Device activity is temporarily unavailable. Retry the read or reopen the authenticated local URL if the session expired.",
    }));
  const toolsPromise = loadToolsFromWeb()
    .then((tools) => ({ tools }))
    .catch(() => ({
      tools: null,
      tools_error: "Tool information is temporarily unavailable. Retry the read or reopen the authenticated local URL if the session expired.",
    }));
  const storagePromise = loadStorageOverviewFromWeb()
    .then((storage) => ({ storage }))
    .catch(() => ({ storage: null, storage_error: "Storage information is temporarily unavailable." }));
  const networksPromise = loadNetworksFromWeb()
    .then((networks) => ({ networks }))
    .catch(() => ({
      networks: { candidates: [], candidates_truncated: false } as NetworkList,
      network_error: "Network setup information is temporarily unavailable. Retry the read or reopen the authenticated local URL if the session expired.",
    }));
  // A failed pause read stays explicit: it must not look like "no pause".
  const pauseAbort = new AbortController();
  const pausesPromise: Promise<{ pauses: ControllerPauses | null }> = loadControllerPausesFromWeb(pauseAbort.signal)
    .then((pauses) => ({ pauses }))
    .catch(() => ({ pauses: null }));
  const [deviceState, activityState, toolsState, storageState, networkState] = await Promise.all([devicesPromise, activityPromise, toolsPromise, storagePromise, networksPromise]);
  // The pause read runs alongside the others and can delay them by at most a
  // short grace: once they are ready it gets that long, then it is aborted and
  // reported as failed. An answer that arrives after that is not used.
  let grace: ReturnType<typeof setTimeout> | undefined;
  const pauseState = await Promise.race([
    pausesPromise,
    new Promise<{ pauses: null }>((resolve) => { grace = setTimeout(() => { pauseAbort.abort(); resolve({ pauses: null }); }, pauseReadGraceMS); }),
  ]);
  clearTimeout(grace);
  return { coverage, ...deviceState, ...activityState, ...toolsState, ...storageState, ...networkState, ...pauseState };
}
