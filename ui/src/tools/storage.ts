import { readBoundedWebJSON } from "../web-json";

const QUOTA_STATES = new Set(["current", "pressure", "at-quota"]);
const FILESYSTEM_STATES = new Set(["current", "pressure", "full", "unavailable", "unsupported"]);
const RETENTION_CLASSES = ["ephemeral", "short", "standard", "audit"] as const;
const DELETION_ERROR_CLASSES = ["corrupt-evidence", "work-budget", "storage"] as const;
export type DeletionErrorClass = typeof DELETION_ERROR_CLASSES[number];
const RETENTION_APPLY_PHASES = ["observations", "identity_claims", "findings", "audit_events", "automatic_check_cycles", "batches", "sweep"] as const;

export interface StorageOverview {
  as_of: string;
  quota_state: "current" | "pressure" | "at-quota";
  database_bytes: number;
  used_bytes: number;
  reusable_bytes: number;
  max_bytes: number;
  filesystem_state: string;
  filesystem_supported: boolean;
  filesystem_total_bytes: number;
  filesystem_available_bytes: number;
  retention: { class: typeof RETENTION_CLASSES[number]; duration_seconds: number }[];
  inventory: StorageInventory;
  device_deletions: StorageDeviceDeletions;
  retention_apply: StorageRetentionApply;
}

/**
 * Unfinished device deletions. A stuck deletion is not complete. When
 * unavailable is true the summary could not be read and the counts are zero.
 */
export interface StorageDeviceDeletions {
  unavailable: boolean;
  pending: number;
  stuck: number;
  oldest_stuck_requested_at: string | null;
  stuck_error_classes: DeletionErrorClass[];
}

/** A retention change still being applied. A stuck change is not finished. */
export type StorageRetentionApply =
  | { state: "unavailable" }
  | { state: "idle" }
  | { state: "applying"; phase: typeof RETENTION_APPLY_PHASES[number]; changed_at: string | null }
  | { state: "stuck"; phase: typeof RETENTION_APPLY_PHASES[number]; changed_at: string | null; error_class: DeletionErrorClass; next_attempt_at: string };

export interface StorageInventory {
  batch_evidence_records: number;
  other_observations: number;
  identity_claims: number;
  coverage_samples: number;
  findings: number;
  audit_events: number;
  saved_check_selections: number;
  labeled_devices: number;
}

export async function loadStorageOverviewFromWeb(): Promise<StorageOverview> {
  const response = await fetch("/api/storage", { credentials: "same-origin", headers: { Accept: "application/json" } });
  if (!response.ok) throw new Error("Storage information is unavailable.");
  return parseStorageOverview(await readBoundedWebJSON(response));
}

export function parseStorageOverview(raw: unknown): StorageOverview {
  const value = object(raw);
  const asOf = value.as_of;
  if (typeof asOf !== "string" || !Number.isFinite(Date.parse(asOf))) throw new Error("Storage read time is invalid.");
  if (typeof value.quota_state !== "string" || !QUOTA_STATES.has(value.quota_state)) throw new Error("Storage quota state is invalid.");
  if (typeof value.filesystem_state !== "string" || !FILESYSTEM_STATES.has(value.filesystem_state)) throw new Error("Storage volume state is invalid.");
  if (typeof value.filesystem_supported !== "boolean") throw new Error("Storage volume support is invalid.");
  const databaseBytes = bytes(value.database_bytes);
  const usedBytes = bytes(value.used_bytes);
  const reusableBytes = bytes(value.reusable_bytes);
  const maxBytes = bytes(value.max_bytes);
  const totalBytes = bytes(value.filesystem_total_bytes);
  const availableBytes = bytes(value.filesystem_available_bytes);
  if (maxBytes === 0 || usedBytes + reusableBytes !== databaseBytes || databaseBytes > maxBytes || availableBytes > totalBytes) throw new Error("Storage accounting is invalid.");
  if (!Array.isArray(value.retention) || value.retention.length !== RETENTION_CLASSES.length) throw new Error("Storage retention policy is incomplete.");
  const retention = value.retention.map((rawItem, index) => {
    const item = object(rawItem);
    const retentionClass = RETENTION_CLASSES[index];
    if (retentionClass === undefined || item.class !== retentionClass) throw new Error("Storage retention policy order is invalid.");
    const duration = item.duration_seconds;
    if (typeof duration !== "number" || !Number.isSafeInteger(duration) || duration <= 0 || duration > 10 * 365 * 86400) throw new Error("Storage retention duration is invalid.");
    return { class: retentionClass, duration_seconds: duration };
  });
  const rawInventory = object(value.inventory);
  const inventory: StorageInventory = {
    batch_evidence_records: count(rawInventory.batch_evidence_records),
    other_observations: count(rawInventory.other_observations),
    identity_claims: count(rawInventory.identity_claims),
    coverage_samples: count(rawInventory.coverage_samples),
    findings: count(rawInventory.findings),
    audit_events: count(rawInventory.audit_events),
    saved_check_selections: count(rawInventory.saved_check_selections),
    labeled_devices: count(rawInventory.labeled_devices),
  };
  const rawDeletions = object(value.device_deletions);
  const deviceDeletions = rawDeletions.unavailable === true
    ? { unavailable: true, pending: 0, stuck: 0, oldest_stuck_requested_at: null, stuck_error_classes: [] }
    : parseDeviceDeletions(rawDeletions);
  return {
    as_of: asOf, quota_state: value.quota_state as StorageOverview["quota_state"],
    database_bytes: databaseBytes, used_bytes: usedBytes, reusable_bytes: reusableBytes, max_bytes: maxBytes,
    filesystem_state: value.filesystem_state, filesystem_supported: value.filesystem_supported,
    filesystem_total_bytes: totalBytes, filesystem_available_bytes: availableBytes, retention, inventory,
    device_deletions: deviceDeletions,
    retention_apply: parseRetentionApply(object(value.retention_apply)),
  };
}

function parseDeviceDeletions(rawDeletions: Record<string, unknown>): StorageDeviceDeletions {
  if (rawDeletions.unavailable !== undefined && rawDeletions.unavailable !== false) throw new Error("Storage deletion state is invalid.");
  const oldestStuck = rawDeletions.oldest_stuck_requested_at;
  if (oldestStuck !== undefined && (typeof oldestStuck !== "string" || !Number.isFinite(Date.parse(oldestStuck)))) throw new Error("Storage deletion time is invalid.");
  const rawClasses = rawDeletions.stuck_error_classes;
  if (!Array.isArray(rawClasses) || rawClasses.length > DELETION_ERROR_CLASSES.length) throw new Error("Storage deletion error classes are invalid.");
  const stuckErrorClasses = rawClasses.map((item) => {
    const known = DELETION_ERROR_CLASSES.find((errorClass) => errorClass === item);
    if (known === undefined) throw new Error("Storage deletion error class is invalid.");
    return known;
  });
  const deviceDeletions: StorageDeviceDeletions = {
    unavailable: false, pending: count(rawDeletions.pending), stuck: count(rawDeletions.stuck),
    oldest_stuck_requested_at: oldestStuck ?? null, stuck_error_classes: stuckErrorClasses,
  };
  if ((deviceDeletions.stuck === 0) !== (deviceDeletions.oldest_stuck_requested_at === null)) throw new Error("Storage deletion state is invalid.");
  return deviceDeletions;
}

export function parseRetentionApply(raw: Record<string, unknown>): StorageRetentionApply {
  if (raw.unavailable === true) return { state: "unavailable" };
  if (raw.unavailable !== undefined && raw.unavailable !== false) throw new Error("Storage retention change is invalid.");
  if (raw.state === "idle") return { state: "idle" };
  if (raw.state !== "applying" && raw.state !== "stuck") throw new Error("Storage retention change state is invalid.");
  const phase = RETENTION_APPLY_PHASES.find((item) => item === raw.phase);
  if (phase === undefined) throw new Error("Storage retention change phase is invalid.");
  const changedAt = optionalTime(raw.changed_at, "Storage retention change time is invalid.");
  if (raw.state === "applying") return { state: "applying", phase, changed_at: changedAt };
  const errorClass = DELETION_ERROR_CLASSES.find((item) => item === raw.error_class);
  const nextAttempt = optionalTime(raw.next_attempt_at, "Storage retention retry time is invalid.");
  if (errorClass === undefined || nextAttempt === null) throw new Error("Storage retention change is invalid.");
  return { state: "stuck", phase, changed_at: changedAt, error_class: errorClass, next_attempt_at: nextAttempt };
}

function optionalTime(value: unknown, message: string): string | null {
  if (value === undefined) return null;
  if (typeof value !== "string" || !Number.isFinite(Date.parse(value))) throw new Error(message);
  return value;
}

function object(value: unknown): Record<string, unknown> {
  if (value === null || typeof value !== "object" || Array.isArray(value)) throw new Error("Storage overview is invalid.");
  return value as Record<string, unknown>;
}

function bytes(value: unknown): number {
  if (typeof value !== "number" || !Number.isSafeInteger(value) || value < 0) throw new Error("Storage byte count is invalid.");
  return value;
}

function count(value: unknown): number {
  if (typeof value !== "number" || !Number.isSafeInteger(value) || value < 0) throw new Error("Storage record count is invalid.");
  return value;
}
