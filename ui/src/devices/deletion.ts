import { readBoundedWebJSON } from "../web-json";

// Device deletion (ADR 0010 §5). The web process keeps the controller's review
// ID; the browser holds only its own single-use review ID. Every line of text
// here was rebuilt by the web process from allowlisted codes and counts.

export type DeviceDeletionState = "pending" | "stuck" | "complete";
export type DeviceDeletionErrorClass = "corrupt-evidence" | "work-budget" | "storage";
export const deviceDeletionRemainderCodes = ["audit-history", "saved-checks", "other-sources", "other-device-records", "files-outside-controller", "disk-contents", "can-reappear"] as const;
export type DeviceDeletionRemainderCode = typeof deviceDeletionRemainderCodes[number];
export type DeviceDeletionSettingKind = "resolver-check" | "https-check" | "automatic-check-gateway";

export interface DeviceDeletionRecord {
  device_id: string;
  state: DeviceDeletionState;
  requested_at: string;
  hardware_addresses_kept: number;
  error_class?: DeviceDeletionErrorClass;
  attempts?: number;
  next_attempt_at?: string;
  removed?: { observations: number; claims: number; links: number; findings: number };
  completed_at?: string;
}

export interface DeviceDeletionCorrection { kind: "merge" | "split"; source_device_id: string; target_device_id: string; observation_id?: string }

export interface DeviceDeletionReady {
  state: "ready";
  device_id: string;
  review_id: string;
  expires_at: string;
  label?: string;
  created_at?: string;
  hardware_addresses: string[];
  current_addresses: string[];
  removes: { observations: number; claims: number; counts_at_least: boolean; unlinked_sightings: number; unlinked_at_least: boolean; text: string[] };
  remains: { code: DeviceDeletionRemainderCode; text: string }[];
  settings: { kind: DeviceDeletionSettingKind; id: string; text: string }[];
}
export interface DeviceDeletionRefused {
  state: "refused";
  device_id: string;
  refusal: { code: "corrected" | "address-limit"; message: string; corrections: DeviceDeletionCorrection[] };
}
export interface DeviceDeletionPending { state: "pending"; device_id: string; pending: DeviceDeletionRecord }
export type DeviceDeletionPreview = DeviceDeletionReady | DeviceDeletionRefused | DeviceDeletionPending;

export interface DeviceDeleteResult { outcome: "accepted" | "already_pending"; deletion: DeviceDeletionRecord }
export interface DeviceDeletionList { deletions: DeviceDeletionRecord[]; truncated: boolean }

export interface DeviceDeletionClient {
  previewDeviceDeletion(deviceID: string): Promise<DeviceDeletionPreview>;
  confirmDeviceDeletion(reviewID: string, deviceID: string): Promise<DeviceDeleteResult>;
}
export type DeviceDeletionStatusLoader = (signal?: AbortSignal) => Promise<DeviceDeletionList>;

export const deviceDeletionConfirmationWord = "delete";
export const deviceDeletionReviewIDPattern = /^[A-Za-z0-9_-]{43}$/;
const idPattern = /^[a-z][a-z0-9._:-]{0,127}$/;
const macPattern = /^[0-9a-f]{2}(?::[0-9a-f]{2}){5,19}$/;
const ipPattern = /^[0-9A-Za-z.:%_-]{2,64}$/;

function invalid(): never { throw new Error("Device deletion response is invalid."); }
function object(value: unknown, required: string[], optional: string[] = []): Record<string, unknown> {
  if (value === null || typeof value !== "object" || Array.isArray(value)) return invalid();
  const v = value as Record<string, unknown>;
  if (required.some((key) => !Object.hasOwn(v, key)) || Object.keys(v).some((key) => !required.includes(key) && !optional.includes(key))) return invalid();
  return v;
}
function choice<T extends string>(value: unknown, choices: readonly T[]): T {
  return typeof value === "string" && choices.includes(value as T) ? value as T : invalid();
}
function count(value: unknown): number {
  return typeof value === "number" && Number.isSafeInteger(value) && value >= 0 ? value : invalid();
}
function flag(value: unknown): boolean { return typeof value === "boolean" ? value : invalid(); }
function id(value: unknown): string { return typeof value === "string" && idPattern.test(value) ? value : invalid(); }
function text(value: unknown, max = 1024): string { return typeof value === "string" && value.length > 0 && value.length <= max ? value : invalid(); }
function timestamp(value: unknown): string {
  if (typeof value !== "string" || !/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d{1,9})?Z$/.test(value) || !Number.isFinite(Date.parse(value))) return invalid();
  return value;
}
function list<T>(value: unknown, max: number, item: (raw: unknown) => T): T[] {
  if (!Array.isArray(value) || value.length > max) return invalid();
  return value.map(item);
}

export function parseDeviceDeletionRecord(raw: unknown): DeviceDeletionRecord {
  const v = object(raw, ["device_id", "state", "requested_at", "hardware_addresses_kept"], ["error_class", "attempts", "next_attempt_at", "removed", "completed_at"]);
  const out: DeviceDeletionRecord = { device_id: id(v.device_id), state: choice(v.state, ["pending", "stuck", "complete"] as const),
    requested_at: timestamp(v.requested_at), hardware_addresses_kept: count(v.hardware_addresses_kept) };
  if (out.hardware_addresses_kept > 64) return invalid();
  const has = (key: string) => Object.hasOwn(v, key);
  if (out.state === "stuck") {
    if (!has("error_class") || has("removed") || has("completed_at")) return invalid();
    out.error_class = choice(v.error_class, ["corrupt-evidence", "work-budget", "storage"] as const);
    if (has("attempts")) out.attempts = count(v.attempts);
    if (has("next_attempt_at")) out.next_attempt_at = timestamp(v.next_attempt_at);
  } else if (has("error_class") || has("attempts") || has("next_attempt_at")) {
    return invalid();
  }
  if (out.state === "pending" && (has("removed") || has("completed_at"))) return invalid();
  if (out.state === "complete") {
    if (has("removed") !== has("completed_at")) return invalid();
    if (has("removed")) {
      const r = object(v.removed, ["observations", "claims", "links", "findings"]);
      out.removed = { observations: count(r.observations), claims: count(r.claims), links: count(r.links), findings: count(r.findings) };
      out.completed_at = timestamp(v.completed_at);
    }
  }
  return out;
}

export function parseDeviceDeletionPreview(raw: unknown, deviceID: string): DeviceDeletionPreview {
  const v = object(raw, ["device_id", "state", "hardware_addresses", "current_addresses", "remains", "settings"],
    ["review_id", "expires_at", "label", "created_at", "removes", "refusal", "pending"]);
  if (v.device_id !== deviceID) return invalid();
  const state = choice(v.state, ["ready", "refused", "pending"] as const);
  const keys = Object.keys(v);
  if (state === "pending") {
    if (keys.some((key) => ["review_id", "expires_at", "label", "created_at", "removes", "refusal"].includes(key)) || !Object.hasOwn(v, "pending")) return invalid();
    const pending = parseDeviceDeletionRecord(v.pending);
    if (pending.device_id !== deviceID) return invalid();
    return { state, device_id: deviceID, pending };
  }
  if (state === "refused") {
    if (keys.some((key) => ["review_id", "expires_at", "label", "created_at", "removes", "pending"].includes(key)) || !Object.hasOwn(v, "refusal")) return invalid();
    const r = object(v.refusal, ["code", "message", "corrections"]);
    const code = choice(r.code, ["corrected", "address-limit"] as const);
    const corrections = list(r.corrections, 64, (item): DeviceDeletionCorrection => {
      const c = object(item, ["kind", "source_device_id", "target_device_id"], ["observation_id"]);
      const kind = choice(c.kind, ["merge", "split"] as const);
      const out: DeviceDeletionCorrection = { kind, source_device_id: id(c.source_device_id), target_device_id: id(c.target_device_id) };
      if ((kind === "split") !== Object.hasOwn(c, "observation_id")) return invalid();
      if (kind === "split") out.observation_id = id(c.observation_id);
      return out;
    });
    if ((code === "corrected") !== (corrections.length > 0)) return invalid();
    return { state, device_id: deviceID, refusal: { code, message: text(r.message), corrections } };
  }
  if (keys.some((key) => ["refusal", "pending"].includes(key)) || typeof v.review_id !== "string" || !deviceDeletionReviewIDPattern.test(v.review_id)) return invalid();
  const removes = object(v.removes, ["observations", "claims", "counts_at_least", "unlinked_sightings", "unlinked_at_least", "text"]);
  const remains = list(v.remains, deviceDeletionRemainderCodes.length, (item) => {
    const r = object(item, ["code", "text"]);
    return { code: choice(r.code, deviceDeletionRemainderCodes), text: text(r.text) };
  });
  // Every reason the deletion leaves something behind, in the controller's order.
  if (remains.length !== deviceDeletionRemainderCodes.length || remains.some((item, index) => item.code !== deviceDeletionRemainderCodes[index])) return invalid();
  const out: DeviceDeletionReady = {
    state, device_id: deviceID, review_id: v.review_id, expires_at: timestamp(v.expires_at),
    hardware_addresses: list(v.hardware_addresses, 64, (item) => typeof item === "string" && macPattern.test(item) ? item : invalid()),
    current_addresses: list(v.current_addresses, 64, (item) => typeof item === "string" && ipPattern.test(item) ? item : invalid()),
    removes: { observations: count(removes.observations), claims: count(removes.claims), counts_at_least: flag(removes.counts_at_least),
      unlinked_sightings: count(removes.unlinked_sightings), unlinked_at_least: flag(removes.unlinked_at_least), text: list(removes.text, 8, (item) => text(item)) },
    remains,
    settings: list(v.settings, 64, (item) => {
      const s = object(item, ["kind", "id", "text"]);
      return { kind: choice(s.kind, ["resolver-check", "https-check", "automatic-check-gateway"] as const), id: id(s.id), text: text(s.text) };
    }),
  };
  if (out.removes.text.length === 0) return invalid();
  if (Object.hasOwn(v, "label")) out.label = text(v.label, 160);
  if (Object.hasOwn(v, "created_at")) out.created_at = timestamp(v.created_at);
  return out;
}

export function parseDeviceDeleteResult(raw: unknown, deviceID: string): DeviceDeleteResult {
  const v = object(raw, ["outcome", "deletion"]);
  const deletion = parseDeviceDeletionRecord(v.deletion);
  if (deletion.device_id !== deviceID || deletion.state === "complete" && v.outcome === "accepted") return invalid();
  return { outcome: choice(v.outcome, ["accepted", "already_pending"] as const), deletion };
}

export function parseDeviceDeletionList(raw: unknown): DeviceDeletionList {
  const v = object(raw, ["deletions", "truncated"]);
  return { deletions: list(v.deletions, 64, parseDeviceDeletionRecord), truncated: flag(v.truncated) };
}

export const loadDeviceDeletionsFromWeb: DeviceDeletionStatusLoader = async (signal) => {
  const init: RequestInit = { method: "GET", credentials: "same-origin", cache: "no-store", redirect: "error", headers: { Accept: "application/json" } };
  if (signal !== undefined) init.signal = signal;
  const response = await fetch("/api/devices/deletions", init);
  if (!response.ok) {
    await response.body?.cancel().catch(() => undefined);
    throw new Error("Device deletion status is unavailable.");
  }
  return parseDeviceDeletionList(await readBoundedWebJSON(response, 256 * 1024));
};

export const deletionErrorClassText: Record<DeviceDeletionErrorClass, string> = {
  "corrupt-evidence": "a step found evidence it could not safely read",
  "work-budget": "a step ran out of its work budget",
  storage: "the database stayed busy or could not be written",
};
