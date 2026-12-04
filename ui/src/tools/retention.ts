// The standard retention setting (ADR 0011). The browser reads it, previews a
// change and confirms it through the web process, which keeps the
// controller's review ID; one confirmation consumes the browser's review ID.
import { readBoundedWebJSON } from "../web-json";
import { parseRetentionApply, type StorageRetentionApply } from "./storage";

const FIXED_CLASSES = ["ephemeral", "short", "audit"] as const;
export type FixedRetentionClass = typeof FIXED_CLASSES[number];
const maxSeconds = 3650 * 86400;

export interface RetentionSettings {
  standard_seconds: number;
  saved: boolean;
  default_days: number;
  preset_days: number[];
  previous_seconds: number | null;
  changed_at: string | null;
  fixed: { class: FixedRetentionClass; duration_seconds: number }[];
  apply: StorageRetentionApply;
}

export interface RetentionExpiring {
  observations: number;
  identity_claims: number;
  findings: number;
  audit_events: number;
  automatic_check_cycles: number;
  batch_observations: number;
  batch_claims: number;
  batch_counts_at_least: boolean;
}

export interface RetentionDatabaseUse { used_bytes: number; max_bytes: number; quota_state: "current" | "pressure" | "at-quota" }

/**
 * A previewed change. A shorter duration carries the counts it would expire
 * now, a longer one database use. A preview of the duration in force carries
 * no review ID: there is nothing to confirm.
 */
export type RetentionPreview = {
  as_of: string; current_seconds: number; target_days: number; replaces_applying: boolean;
} & (
  | { direction: "same" }
  | { direction: "shorter"; review_id: string; expires_at: string; expiring: RetentionExpiring }
  | { direction: "longer"; review_id: string; expires_at: string; database: RetentionDatabaseUse }
);

export interface RetentionApplyResult {
  outcome: "changed" | "unchanged";
  previous_seconds: number;
  standard_seconds: number;
  shortened: boolean;
  replaced: boolean;
  clamping: boolean;
  settings: RetentionSettings;
}

export interface RetentionSettingsClient {
  previewRetention(days: number): Promise<RetentionPreview>;
  applyRetention(reviewID: string, days: number): Promise<RetentionApplyResult>;
}
export type RetentionSettingsLoader = (signal: AbortSignal) => Promise<RetentionSettings>;

export const retentionReviewIDPattern = /^[A-Za-z0-9_-]{43}$/;

function invalid(): never { throw new Error("Retention settings are invalid."); }

function object(value: unknown, required: string[], optional: string[] = []): Record<string, unknown> {
  if (value === null || typeof value !== "object" || Array.isArray(value)) return invalid();
  const v = value as Record<string, unknown>;
  if (required.some((key) => !Object.hasOwn(v, key)) || Object.keys(v).some((key) => !required.includes(key) && !optional.includes(key))) return invalid();
  return v;
}

function seconds(value: unknown): number {
  return typeof value === "number" && Number.isSafeInteger(value) && value > 0 && value <= maxSeconds ? value : invalid();
}

function count(value: unknown): number {
  return typeof value === "number" && Number.isSafeInteger(value) && value >= 0 ? value : invalid();
}

function bool(value: unknown): boolean {
  return typeof value === "boolean" ? value : invalid();
}

function timestamp(value: unknown): string {
  return typeof value === "string" && /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d{1,9})?Z$/.test(value) && Number.isFinite(Date.parse(value)) ? value : invalid();
}

function days(value: unknown): number {
  return typeof value === "number" && Number.isSafeInteger(value) && value >= 1 && value <= 3650 ? value : invalid();
}

export function parseRetentionSettings(raw: unknown): RetentionSettings {
  const v = object(raw, ["standard_seconds", "saved", "default_days", "preset_days", "fixed", "apply"], ["previous_seconds", "changed_at"]);
  if (!Array.isArray(v.preset_days) || v.preset_days.length === 0 || v.preset_days.length > 16) return invalid();
  const presets = v.preset_days.map(days);
  if (presets.some((d, i) => i > 0 && d <= presets[i - 1]!)) return invalid();
  const defaultDays = days(v.default_days);
  if (!presets.includes(defaultDays)) return invalid();
  if (!Array.isArray(v.fixed) || v.fixed.length !== FIXED_CLASSES.length) return invalid();
  const fixed = v.fixed.map((item, i) => {
    const c = object(item, ["class", "duration_seconds"]);
    if (c.class !== FIXED_CLASSES[i]) return invalid();
    return { class: FIXED_CLASSES[i]!, duration_seconds: seconds(c.duration_seconds) };
  });
  let apply: StorageRetentionApply;
  try {
    apply = parseRetentionApply(object(v.apply, [], ["unavailable", "state", "phase", "changed_at", "attempts", "error_class", "next_attempt_at"]));
  } catch {
    return invalid();
  }
  return {
    standard_seconds: seconds(v.standard_seconds), saved: bool(v.saved), default_days: defaultDays, preset_days: presets,
    previous_seconds: v.previous_seconds === undefined ? null : seconds(v.previous_seconds),
    changed_at: v.changed_at === undefined ? null : timestamp(v.changed_at), fixed, apply,
  };
}

export function parseRetentionPreview(raw: unknown, targetDays: number): RetentionPreview {
  const v = object(raw, ["as_of", "current_seconds", "target_days", "direction", "replaces_applying"], ["review_id", "expires_at", "expiring", "database"]);
  if (v.target_days !== targetDays) return invalid();
  const base = { as_of: timestamp(v.as_of), current_seconds: seconds(v.current_seconds), target_days: days(v.target_days), replaces_applying: bool(v.replaces_applying) };
  const target = targetDays * 86400;
  if (v.direction === "same") {
    if (base.current_seconds !== target || ["review_id", "expires_at", "expiring", "database"].some((key) => Object.hasOwn(v, key))) return invalid();
    return { ...base, direction: "same" };
  }
  if (typeof v.review_id !== "string" || !retentionReviewIDPattern.test(v.review_id)) return invalid();
  const review = { review_id: v.review_id, expires_at: timestamp(v.expires_at) };
  if (v.direction === "shorter") {
    if (base.current_seconds <= target || Object.hasOwn(v, "database")) return invalid();
    const e = object(v.expiring, ["observations", "identity_claims", "findings", "audit_events", "automatic_check_cycles", "batch_observations", "batch_claims", "batch_counts_at_least"]);
    return { ...base, ...review, direction: "shorter", expiring: {
      observations: count(e.observations), identity_claims: count(e.identity_claims), findings: count(e.findings), audit_events: count(e.audit_events),
      automatic_check_cycles: count(e.automatic_check_cycles), batch_observations: count(e.batch_observations), batch_claims: count(e.batch_claims),
      batch_counts_at_least: bool(e.batch_counts_at_least),
    } };
  }
  if (v.direction === "longer") {
    if (base.current_seconds >= target || Object.hasOwn(v, "expiring")) return invalid();
    const d = object(v.database, ["used_bytes", "max_bytes", "quota_state"]);
    const used = count(d.used_bytes), max = count(d.max_bytes);
    if (max === 0 || used > max || (d.quota_state !== "current" && d.quota_state !== "pressure" && d.quota_state !== "at-quota")) return invalid();
    return { ...base, ...review, direction: "longer", database: { used_bytes: used, max_bytes: max, quota_state: d.quota_state } };
  }
  return invalid();
}

export function parseRetentionApplyResult(raw: unknown, targetDays: number): RetentionApplyResult {
  const v = object(raw, ["outcome", "previous_seconds", "standard_seconds", "shortened", "replaced", "clamping", "settings"]);
  if (v.outcome !== "changed" && v.outcome !== "unchanged") return invalid();
  const standard = seconds(v.standard_seconds);
  const settings = parseRetentionSettings(v.settings);
  if (standard !== targetDays * 86400 || settings.standard_seconds !== standard) return invalid();
  return { outcome: v.outcome, previous_seconds: seconds(v.previous_seconds), standard_seconds: standard, shortened: bool(v.shortened),
    replaced: bool(v.replaced), clamping: bool(v.clamping), settings };
}

export const loadRetentionSettingsFromWeb: RetentionSettingsLoader = async (signal) => {
  const response = await fetch("/api/storage/retention", { method: "GET", credentials: "same-origin", cache: "no-store", redirect: "error", signal, headers: { Accept: "application/json" } });
  if (!response.ok) {
    await response.body?.cancel().catch(() => undefined);
    throw new Error("The retention setting is unavailable.");
  }
  return parseRetentionSettings(await readBoundedWebJSON(response, 16 * 1024));
};

/** Renders a duration of two days or more in whole days, else in hours. */
export function formatRetentionSeconds(value: number): string {
  if (value >= 2 * 86400 && value % 86400 === 0) return `${value / 86400} days`;
  if (value % 3600 === 0) return `${value / 3600} ${value === 3600 ? "hour" : "hours"}`;
  return `${value} seconds`;
}
