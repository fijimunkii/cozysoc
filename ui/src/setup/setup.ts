import { parseDeviceNamesSetting, type DeviceNamesClient } from "../quality/device-names";
import { parseGatewayCheckResult, parseGatewayCheckReview, type GatewayCheckClient } from "../quality/gateway-check";
import { parseResolverSelections, parseResolverReview, parseResolverResult, type ResolverCheckClient, type ResolverSelection, type ResolverSettings } from "../quality/resolver-check";
import { parseHTTPSSelections, parseHTTPSReview, parseHTTPSResult, type HTTPSCheckClient, type HTTPSSelection, type HTTPSSettings } from "../quality/https-check";
import { automaticReviewIDPattern, parseAutomaticDecision, parseAutomaticReview, parseAutomaticStatus, type AutomaticControlClient } from "../quality/automatic-checks";
import { parseRetentionApplyResult, parseRetentionPreview, retentionReviewIDPattern, type RetentionSettingsClient } from "../tools/retention";
import { deviceDeletionReviewIDPattern, parseDeviceDeleteResult, parseDeviceDeletionPreview, type DeviceDeletionClient } from "../devices/deletion";
import { maxWebErrorJSONBytes, readBoundedWebJSON } from "../web-json";

const maxCandidates = 64;
const maxPrefixes = 64;
const maxInterfaceNameLength = 64;
const maxPrefixLength = 128;
const maxTimestampLength = 64;
const idPattern = /^[a-z][a-z0-9._:-]{0,127}$/;
const csrfPattern = /^[A-Za-z0-9_-]{43}$/;
const controlCharacters = /[\u0000-\u001f\u007f]/;

export interface NetworkInterface {
  interface_name: string;
  interface_index: number;
  prefixes: string[];
}

export interface EnrolledNetwork {
  scope_id: string;
  enrolled_at: string;
  interface: NetworkInterface;
}

export interface NetworkList {
  candidates: NetworkInterface[];
  candidates_truncated: boolean;
  enrolled?: EnrolledNetwork;
}

export interface NetworkEnrollResult extends EnrolledNetwork {
  changed: boolean;
}

export interface NetworkRetireResult {
  scope_id: string;
  changed: boolean;
}

export interface DeviceWatchControlResult {
  scope_id?: string;
  changed: boolean;
  active: boolean;
  state: {
    desired: "disabled" | "enabled";
    process: "not-applicable" | "stopped" | "starting" | "running" | "failed";
    verification: "unverified" | "verifying" | "verified" | "degraded" | "stale";
  };
}

export interface SetupClient {
  enrollNetwork(reviewed: NetworkInterface): Promise<NetworkEnrollResult>;
  retireNetwork(scopeID: string): Promise<NetworkRetireResult>;
  enableDeviceWatch(): Promise<DeviceWatchControlResult>;
  disableDeviceWatch(): Promise<DeviceWatchControlResult>;
}

export interface ResolverSettingsClient {
  saveResolverSettings(settings: ResolverSettings): Promise<ResolverSelection>;
  retireResolverSettings(selectionID: string): Promise<void>;
}

export interface HTTPSSettingsClient {
  saveHTTPSSettings(settings: HTTPSSettings): Promise<HTTPSSelection>;
  retireHTTPSSettings(selectionID: string): Promise<void>;
}

export interface DeviceLabelResult {
  device_id: string;
  user_label: string;
  changed: boolean;
}

export interface DeviceLabelClient {
  labelDevice(deviceID: string, label: string): Promise<DeviceLabelResult>;
}

export interface DeviceMerge {
  source_device_id: string;
  target_device_id: string;
  created_at: string;
}

export interface DeviceMergeList {
  configured: boolean;
  scope_id?: string;
  merges: DeviceMerge[];
}

export interface DeviceCorrectionResult {
  source_device_id: string;
  target_device_id?: string;
  changed: boolean;
}

export interface DeviceCorrectionClient {
  mergeDevices(sourceID: string, targetID: string): Promise<DeviceCorrectionResult>;
  unmergeDevice(sourceID: string): Promise<DeviceCorrectionResult>;
}

export interface DeviceSplit {
  observation_id: string;
  source_device_id: string;
  target_device_id: string;
  created_at: string;
}

export interface DeviceSplitList {
  configured: boolean;
  scope_id?: string;
  splits: DeviceSplit[];
}

export interface DeviceSplitResult {
  observation_id: string;
  source_device_id?: string;
  target_device_id?: string;
  changed: boolean;
}

export interface DeviceSplitClient {
  splitObservation(sourceID: string, observationID: string, targetID?: string): Promise<DeviceSplitResult>;
  unsplitObservation(observationID: string): Promise<DeviceSplitResult>;
}

export class SetupRequestError extends Error {
  readonly code: string;
  readonly status: number;
  /** True when the change itself was never sent, so nothing was changed. */
  readonly notSent: boolean;

  constructor(code: string, message: string, status = 0, notSent = false) {
    super(message);
    this.name = "SetupRequestError";
    this.code = code;
    this.status = status;
    this.notSent = notSent;
  }
}

export function parseNetworkList(input: unknown): NetworkList {
  const value = objectValue(input, "network response");
  if (!Array.isArray(value.candidates) || value.candidates.length > maxCandidates) {
    throw new SetupRequestError("invalid_response", "Network response has an invalid candidate collection.");
  }
  if (typeof value.candidates_truncated !== "boolean") {
    throw new SetupRequestError("invalid_response", "Network response has an invalid truncation flag.");
  }
  const candidates = value.candidates.map((item) => parseNetworkInterface(item));
  const seen = new Set<string>();
  for (const candidate of candidates) {
    if (seen.has(candidate.interface_name)) {
      throw new SetupRequestError("invalid_response", `Network response repeats interface ${candidate.interface_name}.`);
    }
    seen.add(candidate.interface_name);
  }

  const result: NetworkList = {
    candidates,
    candidates_truncated: value.candidates_truncated,
  };
  if (value.enrolled !== undefined) result.enrolled = parseEnrolledNetwork(value.enrolled);
  return result;
}

export async function loadNetworksFromWeb(): Promise<NetworkList> {
  const response = await request("/api/networks", { method: "GET" });
  return parseNetworkList(await readJSON(response, "Live network response"));
}

export async function loadResolverSelectionsFromWeb(): Promise<ResolverSelection[]> {
  const response = await request("/api/network-quality/resolver/selections", { method: "GET" });
  return parseResolverSelections(await readJSON(response, "Saved resolver selections"));
}

export async function loadHTTPSSelectionsFromWeb(): Promise<HTTPSSelection[]> {
  const response = await request("/api/network-quality/https/selections", { method: "GET" });
  return parseHTTPSSelections(await readJSON(response, "Saved HTTPS selections"));
}

export async function loadDeviceMergesFromWeb(): Promise<DeviceMergeList> {
  const response = await request("/api/devices/merges", { method: "GET" });
  return parseDeviceMergeList(await readJSON(response, "Device correction response"));
}

export async function loadDeviceSplitsFromWeb(): Promise<DeviceSplitList> {
  const response = await request("/api/devices/splits", { method: "GET" });
  return parseDeviceSplitList(await readJSON(response, "Device split response"));
}

export function createWebSetupClient(): SetupClient & DeviceLabelClient & DeviceCorrectionClient & DeviceSplitClient & GatewayCheckClient & ResolverCheckClient & HTTPSCheckClient & ResolverSettingsClient & HTTPSSettingsClient & AutomaticControlClient & DeviceDeletionClient & RetentionSettingsClient & DeviceNamesClient {
  let csrfToken: string | undefined;

  async function csrf(): Promise<string> {
    if (csrfToken !== undefined) return csrfToken;
    const response = await request("/api/session", { method: "GET" });
    const payload = objectValue(await readJSON(response, "Web session response"), "web session response");
    if (typeof payload.csrf_token !== "string" || !csrfPattern.test(payload.csrf_token)) {
      throw new SetupRequestError("invalid_response", "The local web session returned an invalid setup token.");
    }
    csrfToken = payload.csrf_token;
    return csrfToken;
  }

  async function mutate(path: string, body?: unknown): Promise<unknown> {
    let token: string;
    try {
      token = await csrf();
    } catch (error: unknown) {
      // The change is sent only after the session token is read, so a failure
      // here, even a lost connection, changed nothing.
      if (!(error instanceof SetupRequestError)) throw error;
      const message = error.code === "controller_unavailable" ? "Unable to reach the local Cozy SOC web service; nothing was sent." : error.message;
      throw new SetupRequestError(error.code, message, error.status, true);
    }
    const headers: Record<string, string> = {
      Accept: "application/json",
      "X-Cozy-CSRF": token,
    };
    const init: RequestInit = { method: "POST", headers };
    if (body !== undefined) {
      headers["Content-Type"] = "application/json";
      init.body = JSON.stringify(body);
    }
    const response = await request(path, init);
    return readJSON(response, "Setup response");
  }

  return {
    async enrollNetwork(reviewed: NetworkInterface) {
      let expected: NetworkInterface;
      try {
        expected = parseNetworkInterface(reviewed);
      } catch {
        throw new SetupRequestError("invalid_request", "Review a valid local network interface before authorizing it.");
      }
      return parseNetworkEnrollResult(await mutate("/api/networks/enroll", { interface_name: expected.interface_name, expected }));
    },
    async retireNetwork(scopeID: string) {
      if (!idPattern.test(scopeID)) throw new SetupRequestError("invalid_request", "Review the current network authorization before retiring it.");
      const value = objectValue(await mutate("/api/networks/retire", { scope_id: scopeID }), "network retirement response");
      if (value.scope_id !== scopeID || typeof value.changed !== "boolean") throw new SetupRequestError("invalid_response", "Network retirement response did not match the reviewed scope.");
      return { scope_id: scopeID, changed: value.changed };
    },
    async enableDeviceWatch() {
      return parseDeviceWatchControl(await mutate("/api/device-watch/enable"));
    },
    async disableDeviceWatch() {
      return parseDeviceWatchControl(await mutate("/api/device-watch/disable"));
    },
    async labelDevice(deviceID: string, label: string) {
      if (!idPattern.test(deviceID)) {
        throw new SetupRequestError("invalid_request", "Device id is invalid. Refresh the device list and try again.");
      }
      const problem = validateDeviceLabelInput(label);
      if (problem !== undefined) throw new SetupRequestError("invalid_request", problem);
      const result = parseDeviceLabelResult(await mutate("/api/devices/label", { device_id: deviceID, label }));
      if (result.device_id !== deviceID || result.user_label !== label) {
        throw new SetupRequestError("invalid_response", "Device label response did not match the requested change.");
      }
      return result;
    },
    async mergeDevices(sourceID: string, targetID: string) {
      if (!idPattern.test(sourceID) || !idPattern.test(targetID) || sourceID === targetID) throw new SetupRequestError("invalid_request", "Select two different devices from the current list.");
      const result = parseDeviceCorrectionResult(await mutate("/api/devices/merge", { source_device_id: sourceID, target_device_id: targetID }));
      if (result.source_device_id !== sourceID || result.target_device_id !== targetID) throw new SetupRequestError("invalid_response", "Device merge response did not match the reviewed devices.");
      return result;
    },
    async unmergeDevice(sourceID: string) {
      if (!idPattern.test(sourceID)) throw new SetupRequestError("invalid_request", "Device correction source is invalid.");
      const result = parseDeviceCorrectionResult(await mutate("/api/devices/unmerge", { source_device_id: sourceID }));
      if (result.source_device_id !== sourceID || result.target_device_id !== undefined) throw new SetupRequestError("invalid_response", "Device undo response did not match the reviewed correction.");
      return result;
    },
    async splitObservation(sourceID: string, observationID: string, targetID?: string) {
      if (!idPattern.test(sourceID) || !idPattern.test(observationID) || targetID !== undefined && (!idPattern.test(targetID) || targetID === sourceID)) throw new SetupRequestError("invalid_request", "Select a valid observation and a different device target.");
      const body: { source_device_id: string; observation_id: string; target_device_id?: string } = { source_device_id: sourceID, observation_id: observationID };
      if (targetID !== undefined) body.target_device_id = targetID;
      const result = parseDeviceSplitResult(await mutate("/api/devices/split", body));
      if (result.source_device_id !== sourceID || result.observation_id !== observationID || result.target_device_id === undefined || targetID !== undefined && result.target_device_id !== targetID) throw new SetupRequestError("invalid_response", "Device split response did not match the reviewed observation.");
      return result;
    },
    async unsplitObservation(observationID: string) {
      if (!idPattern.test(observationID)) throw new SetupRequestError("invalid_request", "Device split observation is invalid.");
      const result = parseDeviceSplitResult(await mutate("/api/devices/unsplit", { observation_id: observationID }));
      if (result.observation_id !== observationID || result.source_device_id !== undefined || result.target_device_id !== undefined) throw new SetupRequestError("invalid_response", "Device split undo did not match the reviewed correction.");
      return result;
    },
    async previewDeviceDeletion(deviceID: string) {
      if (!idPattern.test(deviceID)) throw new SetupRequestError("invalid_request", "Device id is invalid. Refresh the device list and try again.");
      const raw = await mutate("/api/devices/delete/preview", { device_id: deviceID });
      try {
        return parseDeviceDeletionPreview(raw, deviceID);
      } catch {
        throw new SetupRequestError("invalid_response", "The deletion preview was invalid. Nothing was deleted.");
      }
    },
    async confirmDeviceDeletion(reviewID: string, deviceID: string) {
      if (!deviceDeletionReviewIDPattern.test(reviewID) || !idPattern.test(deviceID)) throw new SetupRequestError("invalid_request", "The deletion review is invalid. Preview the deletion again; nothing was deleted.");
      // A malformed answer after confirmation leaves the outcome unknown.
      const raw = await mutate("/api/devices/delete/confirm", { review_id: reviewID, device_id: deviceID });
      try {
        return parseDeviceDeleteResult(raw, deviceID);
      } catch {
        throw new SetupRequestError("invalid_response", "The deletion answer was unreadable.");
      }
    },
    async reviewAutomatic(routerNames?: boolean) {
      const review = parseAutomaticReview(await mutate("/api/network-quality/automatic/review", routerNames === undefined ? {} : { router_names: routerNames }));
      // A review that does not cover what was asked is never shown. Without a
      // choice, the review follows the device-names setting.
      if ((routerNames !== undefined && review.router_names !== routerNames) || (routerNames === undefined && review.replaces)) {
        throw new SetupRequestError("invalid_response", "The automatic-check review did not match the request. Nothing changed.");
      }
      return review;
    },
    async setDeviceNames(enabled: boolean) {
      // A malformed answer after the change leaves its outcome unknown.
      const raw = await mutate("/api/settings/device-names", { enabled });
      let setting;
      try {
        setting = parseDeviceNamesSetting(raw);
      } catch {
        throw new SetupRequestError("invalid_response", "The device-names answer was unreadable.");
      }
      // An answer that contradicts the request leaves the outcome unknown.
      if (setting.enabled !== enabled) throw new SetupRequestError("invalid_response", "The device-names answer did not match the request.");
      return setting;
    },
    async decideAutomatic(reviewID: string, approve: boolean) {
      if (!automaticReviewIDPattern.test(reviewID)) throw new SetupRequestError("invalid_request", "Automatic-check review is invalid or expired.");
      return parseAutomaticDecision(await mutate("/api/network-quality/automatic/confirm", { review_id: reviewID, approve }));
    },
    async turnOffAutomatic() {
      return parseAutomaticStatus(await mutate("/api/network-quality/automatic/off", {}));
    },
    async previewRetention(days: number) {
      if (!Number.isSafeInteger(days) || days < 1 || days > 3650) throw new SetupRequestError("invalid_request", "Choose one of the standard retention presets.");
      const raw = await mutate("/api/storage/retention/preview", { standard_days: days });
      try {
        return parseRetentionPreview(raw, days);
      } catch {
        throw new SetupRequestError("invalid_response", "The retention preview was invalid. Nothing was changed.");
      }
    },
    async applyRetention(reviewID: string, days: number) {
      if (!retentionReviewIDPattern.test(reviewID)) throw new SetupRequestError("invalid_request", "The retention review is invalid. Preview the change again; nothing was changed.");
      // A malformed answer after confirmation leaves the outcome unknown.
      const raw = await mutate("/api/storage/retention/apply", { review_id: reviewID });
      try {
        return parseRetentionApplyResult(raw, days);
      } catch {
        throw new SetupRequestError("invalid_response", "The answer to the retention change was unreadable.");
      }
    },
    async reviewGateway(target: string) {
      return parseGatewayCheckReview(await mutate("/api/network-quality/gateway/review", { target }));
    },
    async decideGateway(reviewID: string, approve: boolean) {
      if (!csrfPattern.test(reviewID)) throw new SetupRequestError("invalid_request", "Gateway review is invalid or expired.");
      return parseGatewayCheckResult(await mutate("/api/network-quality/gateway/run", { review_id: reviewID, approve }));
    },
    async reviewResolver(selectionID: string) {
      if (!/^selection\.[0-9a-f]{32}$/.test(selectionID)) throw new SetupRequestError("invalid_request", "Choose a saved resolver selection.");
      const review = parseResolverReview(await mutate("/api/network-quality/resolver/review", { selection_id: selectionID }));
      if (review.selection_id !== selectionID) throw new SetupRequestError("invalid_response", "Resolver review changed selection.");
      return review;
    },
    async decideResolver(reviewID: string, approve: boolean) {
      if (!csrfPattern.test(reviewID)) throw new SetupRequestError("invalid_request", "Resolver review is invalid or expired.");
      return parseResolverResult(await mutate("/api/network-quality/resolver/run", { review_id: reviewID, approve }));
    },
    async saveResolverSettings(settings: ResolverSettings) {
      const [saved] = parseResolverSelections({ items: [await mutate("/api/network-quality/resolver/selections/save", settings)] });
      if (!saved || saved.settings.endpoint !== settings.endpoint || saved.settings.name !== settings.name.toLowerCase() || saved.settings.family !== settings.family || saved.settings.transport !== settings.transport || saved.settings.query_type !== settings.query_type || saved.settings.expect !== settings.expect || saved.settings.destination_scope !== settings.destination_scope) {
        throw new SetupRequestError("invalid_response", "Saved DNS target did not match the requested settings.");
      }
      return saved;
    },
    async retireResolverSettings(selectionID: string) {
      if (!/^selection\.[0-9a-f]{32}$/.test(selectionID)) throw new SetupRequestError("invalid_request", "Choose a saved DNS target.");
      const value = objectValue(await mutate("/api/network-quality/resolver/selections/retire", { selection_id: selectionID }), "DNS retirement response");
      if (Object.keys(value).length !== 3 || value.schema_version !== 1 || value.selection_id !== selectionID || value.state !== "retired") throw new SetupRequestError("invalid_response", "DNS retirement response did not match the reviewed target.");
    },
    async saveHTTPSSettings(settings: HTTPSSettings) {
      const [saved] = parseHTTPSSelections({ items: [await mutate("/api/network-quality/https/selections/save", settings)] });
      if (!saved || saved.settings.endpoint !== settings.endpoint || saved.settings.server_name !== settings.server_name.toLowerCase() || saved.settings.request_target !== settings.request_target || saved.settings.family !== settings.family || saved.settings.method !== settings.method || saved.settings.expected_status !== settings.expected_status || saved.settings.destination_policy !== settings.destination_policy) {
        throw new SetupRequestError("invalid_response", "Saved HTTPS target did not match the requested settings.");
      }
      return saved;
    },
    async retireHTTPSSettings(selectionID: string) {
      if (!/^https-selection\.[0-9a-f]{32}$/.test(selectionID)) throw new SetupRequestError("invalid_request", "Choose a saved HTTPS target.");
      const value = objectValue(await mutate("/api/network-quality/https/selections/retire", { selection_id: selectionID }), "HTTPS retirement response");
      if (Object.keys(value).length !== 3 || value.schema_version !== 1 || value.selection_id !== selectionID || value.state !== "retired") throw new SetupRequestError("invalid_response", "HTTPS retirement response did not match the reviewed target.");
    },
    async reviewHTTPS(selectionID: string) {
      if (!/^https-selection\.[0-9a-f]{32}$/.test(selectionID)) throw new SetupRequestError("invalid_request", "Choose a saved HTTPS selection.");
      const review = parseHTTPSReview(await mutate("/api/network-quality/https/review", { selection_id: selectionID }));
      if (review.selection_id !== selectionID) throw new SetupRequestError("invalid_response", "HTTPS review changed selection.");
      return review;
    },
    async decideHTTPS(reviewID: string, approve: boolean) {
      if (!csrfPattern.test(reviewID)) throw new SetupRequestError("invalid_request", "HTTPS review is invalid or expired.");
      return parseHTTPSResult(await mutate("/api/network-quality/https/run", { review_id: reviewID, approve }));
    },
  };
}

function parseDeviceCorrectionResult(input: unknown): DeviceCorrectionResult {
  const value = objectValue(input, "device correction response");
  if (typeof value.source_device_id !== "string" || !idPattern.test(value.source_device_id) || typeof value.changed !== "boolean") throw new SetupRequestError("invalid_response", "Device correction response is invalid.");
  if (value.target_device_id !== undefined && (typeof value.target_device_id !== "string" || !idPattern.test(value.target_device_id) || value.target_device_id === value.source_device_id)) throw new SetupRequestError("invalid_response", "Device correction target is invalid.");
  const result: DeviceCorrectionResult = { source_device_id: value.source_device_id, changed: value.changed };
  if (typeof value.target_device_id === "string") result.target_device_id = value.target_device_id;
  return result;
}

export function parseDeviceMergeList(input: unknown): DeviceMergeList {
  const value = objectValue(input, "device corrections");
  if (typeof value.configured !== "boolean" || !Array.isArray(value.merges) || value.merges.length > 64) throw new SetupRequestError("invalid_response", "Device correction list is invalid.");
  const scopeID = value.scope_id;
  if (value.configured ? typeof scopeID !== "string" || !idPattern.test(scopeID) : scopeID !== undefined || value.merges.length !== 0) throw new SetupRequestError("invalid_response", "Device correction scope is invalid.");
  const merges: DeviceMerge[] = value.merges.map((item) => {
    const entry = objectValue(item, "device correction");
    if (typeof entry.source_device_id !== "string" || !idPattern.test(entry.source_device_id) || typeof entry.target_device_id !== "string" || !idPattern.test(entry.target_device_id) || entry.source_device_id === entry.target_device_id) throw new SetupRequestError("invalid_response", "Device correction mapping is invalid.");
    return { source_device_id: entry.source_device_id, target_device_id: entry.target_device_id, created_at: timestampValue(entry.created_at, "device correction time") };
  });
  const sources = new Set(merges.map((item) => item.source_device_id));
  if (sources.size !== merges.length || merges.some((item) => sources.has(item.target_device_id))) throw new SetupRequestError("invalid_response", "Device corrections contain conflicting mappings.");
  const result: DeviceMergeList = { configured: value.configured, merges };
  if (typeof scopeID === "string") result.scope_id = scopeID;
  return result;
}

function parseDeviceSplitResult(input: unknown): DeviceSplitResult {
  const value = objectValue(input, "device split result");
  if (typeof value.observation_id !== "string" || !idPattern.test(value.observation_id) || typeof value.changed !== "boolean") throw new SetupRequestError("invalid_response", "Device split result is invalid.");
  const result: DeviceSplitResult = { observation_id: value.observation_id, changed: value.changed };
  if (value.source_device_id !== undefined) result.source_device_id = idValue(value.source_device_id, "device split source");
  if (value.target_device_id !== undefined) result.target_device_id = idValue(value.target_device_id, "device split target");
  return result;
}

export function parseDeviceSplitList(input: unknown): DeviceSplitList {
  const value = objectValue(input, "device splits");
  if (typeof value.configured !== "boolean" || !Array.isArray(value.splits) || value.splits.length > 64) throw new SetupRequestError("invalid_response", "Device split list is invalid.");
  const scopeID = value.scope_id;
  if (value.configured ? typeof scopeID !== "string" || !idPattern.test(scopeID) : scopeID !== undefined || value.splits.length !== 0) throw new SetupRequestError("invalid_response", "Device split scope is invalid.");
  const splits: DeviceSplit[] = value.splits.map((item) => {
    const entry = objectValue(item, "device split");
    const observationID = idValue(entry.observation_id, "split observation");
    const sourceID = idValue(entry.source_device_id, "split source");
    const targetID = idValue(entry.target_device_id, "split target");
    if (sourceID === targetID) throw new SetupRequestError("invalid_response", "Device split maps a device to itself.");
    return { observation_id: observationID, source_device_id: sourceID, target_device_id: targetID, created_at: timestampValue(entry.created_at, "split time") };
  });
  if (new Set(splits.map((item) => item.observation_id)).size !== splits.length) throw new SetupRequestError("invalid_response", "Device splits contain duplicate observations.");
  const result: DeviceSplitList = { configured: value.configured, splits };
  if (typeof scopeID === "string") result.scope_id = scopeID;
  return result;
}

export function validateDeviceLabelInput(label: string): string | undefined {
  if (label !== label.trim()) return "Device labels cannot start or end with whitespace.";
  if (/\p{Cc}/u.test(label)) return "Device labels cannot contain control characters.";
  if (new TextEncoder().encode(label).length > 160) return "Device labels must be 160 UTF-8 bytes or fewer.";
  return undefined;
}

function parseDeviceLabelResult(input: unknown): DeviceLabelResult {
  const value = objectValue(input, "device label response");
  if (typeof value.device_id !== "string" || !idPattern.test(value.device_id)) {
    throw new SetupRequestError("invalid_response", "Device label response has an invalid device id.");
  }
  if (typeof value.changed !== "boolean") {
    throw new SetupRequestError("invalid_response", "Device label response has an invalid changed flag.");
  }
  const userLabel = value.user_label === undefined ? "" : value.user_label;
  if (typeof userLabel !== "string" || validateDeviceLabelInput(userLabel) !== undefined) {
    throw new SetupRequestError("invalid_response", "Device label response has an invalid label.");
  }
  return { device_id: value.device_id, user_label: userLabel, changed: value.changed };
}

function parseNetworkInterface(input: unknown): NetworkInterface {
  const value = objectValue(input, "network interface");
  if (!validInterfaceName(value.interface_name)) {
    throw new SetupRequestError("invalid_response", "Network response has an invalid interface name.");
  }
  if (!Number.isSafeInteger(value.interface_index) || (value.interface_index as number) <= 0) {
    throw new SetupRequestError("invalid_response", "Network response has an invalid interface index.");
  }
  if (!Array.isArray(value.prefixes) || value.prefixes.length === 0 || value.prefixes.length > maxPrefixes) {
    throw new SetupRequestError("invalid_response", "Network response has an invalid prefix collection.");
  }
  const prefixes = value.prefixes.map((prefix) => boundedText(prefix, "network prefix", maxPrefixLength));
  if (new Set(prefixes).size !== prefixes.length) {
    throw new SetupRequestError("invalid_response", "Network response repeats a network prefix.");
  }
  return {
    interface_name: value.interface_name as string,
    interface_index: value.interface_index as number,
    prefixes,
  };
}

function parseEnrolledNetwork(input: unknown): EnrolledNetwork {
  const value = objectValue(input, "enrolled network");
  if (typeof value.scope_id !== "string" || !idPattern.test(value.scope_id)) {
    throw new SetupRequestError("invalid_response", "Enrolled network has an invalid scope id.");
  }
  const enrolledAt = timestampValue(value.enrolled_at, "enrolled_at");
  return {
    scope_id: value.scope_id,
    enrolled_at: enrolledAt,
    interface: parseNetworkInterface(value.interface),
  };
}

function parseNetworkEnrollResult(input: unknown): NetworkEnrollResult {
  const value = objectValue(input, "network enrollment response");
  const enrolled = parseEnrolledNetwork(value);
  if (typeof value.changed !== "boolean") {
    throw new SetupRequestError("invalid_response", "Network enrollment response has an invalid changed flag.");
  }
  return { ...enrolled, changed: value.changed };
}

function parseDeviceWatchControl(input: unknown): DeviceWatchControlResult {
  const value = objectValue(input, "Device Watch response");
  if (typeof value.changed !== "boolean" || typeof value.active !== "boolean") {
    throw new SetupRequestError("invalid_response", "Device Watch response has invalid control flags.");
  }
  const scopeID = value.scope_id;
  if (scopeID !== undefined && (typeof scopeID !== "string" || !idPattern.test(scopeID))) {
    throw new SetupRequestError("invalid_response", "Device Watch response has an invalid scope id.");
  }
  const state = objectValue(value.state, "Device Watch state");
  const desired = enumValue(state.desired, ["disabled", "enabled"] as const, "desired state");
  const process = enumValue(state.process, ["not-applicable", "stopped", "starting", "running", "failed"] as const, "process state");
  const verification = enumValue(state.verification, ["unverified", "verifying", "verified", "degraded", "stale"] as const, "verification state");
  const result: DeviceWatchControlResult = {
    changed: value.changed,
    active: value.active,
    state: { desired, process, verification },
  };
  if (scopeID !== undefined) result.scope_id = scopeID;
  return result;
}

async function request(path: string, init: RequestInit): Promise<Response> {
  let response: Response;
  try {
    const headers = new Headers(init.headers);
    if (!headers.has("Accept")) headers.set("Accept", "application/json");
    response = await fetch(path, {
      ...init,
      headers,
      credentials: "same-origin",
      cache: "no-store",
    });
  } catch {
    throw new SetupRequestError("controller_unavailable", "Unable to reach the local Cozy SOC web service.");
  }
  if (!response.ok) throw await responseError(response);
  return response;
}

async function responseError(response: Response): Promise<SetupRequestError> {
  let code = "request_failed";
  let message = `Local setup request failed with status ${response.status}.`;
  const contentType = response.headers.get("content-type") ?? "";
  if (contentType.toLowerCase().startsWith("application/json")) {
    try {
      const value = objectValue(await readBoundedWebJSON(response, maxWebErrorJSONBytes), "error response");
      if (typeof value.error === "string" && value.error.length <= 64 && !controlCharacters.test(value.error)) code = value.error;
      if (typeof value.message === "string" && value.message.length <= 256 && !controlCharacters.test(value.message)) message = value.message;
    } catch {
      // Keep bounded local fallback copy when an error body is malformed.
    }
  }
  return new SetupRequestError(code, message, response.status);
}

async function readJSON(response: Response, label: string): Promise<unknown> {
  try {
    return await readBoundedWebJSON(response);
  } catch {
    throw new SetupRequestError("invalid_response", `${label} was invalid or too large.`);
  }
}

function objectValue(input: unknown, label: string): Record<string, unknown> {
  if (typeof input !== "object" || input === null || Array.isArray(input)) {
    throw new SetupRequestError("invalid_response", `${label} must be an object.`);
  }
  return input as Record<string, unknown>;
}

function idValue(input: unknown, label: string): string {
  if (typeof input !== "string" || !idPattern.test(input)) throw new SetupRequestError("invalid_response", `${label} is invalid.`);
  return input;
}

function boundedText(input: unknown, label: string, maxLength: number): string {
  if (typeof input !== "string" || input.length === 0 || input.length > maxLength || controlCharacters.test(input)) {
    throw new SetupRequestError("invalid_response", `${label} is invalid.`);
  }
  return input;
}

function timestampValue(input: unknown, label: string): string {
  if (typeof input !== "string" || input.length === 0 || input.length > maxTimestampLength || Number.isNaN(Date.parse(input))) {
    throw new SetupRequestError("invalid_response", `${label} is invalid.`);
  }
  return input;
}

function validInterfaceName(input: unknown): input is string {
  return typeof input === "string"
    && input.length > 0
    && input.length <= maxInterfaceNameLength
    && input.trim() === input
    && !controlCharacters.test(input);
}

function enumValue<const T extends readonly string[]>(input: unknown, allowed: T, label: string): T[number] {
  if (typeof input !== "string" || !(allowed as readonly string[]).includes(input)) {
    throw new SetupRequestError("invalid_response", `Device Watch ${label} is invalid.`);
  }
  return input as T[number];
}
