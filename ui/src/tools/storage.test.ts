import { describe, expect, it } from "vitest";
import { parseStorageOverview } from "./storage";

const overview = {
  as_of: "2026-09-25T12:00:00Z", quota_state: "pressure", database_bytes: 80, used_bytes: 70,
  reusable_bytes: 10, max_bytes: 100, filesystem_state: "full", filesystem_supported: true,
  filesystem_total_bytes: 1000, filesystem_available_bytes: 0,
  retention: [
    { class: "ephemeral", duration_seconds: 86400 },
    { class: "short", duration_seconds: 7 * 86400 },
    { class: "standard", duration_seconds: 30 * 86400 },
    { class: "audit", duration_seconds: 180 * 86400 },
  ],
  inventory: { batch_evidence_records: 12, other_observations: 1, identity_claims: 2, coverage_samples: 3, findings: 0, audit_events: 4, saved_check_selections: 1, labeled_devices: 2 },
  device_deletions: { pending: 0, stuck: 0, stuck_error_classes: [] },
  retention_apply: { state: "idle" },
};

describe("storage overview", () => {
  it("keeps quota and host-volume signals separate", () => {
    const parsed = parseStorageOverview(overview);
    expect(parsed.quota_state).toBe("pressure");
    expect(parsed.filesystem_state).toBe("full");
    expect(parsed.retention[2]?.duration_seconds).toBe(30 * 86400);
    expect(parsed.inventory.batch_evidence_records).toBe(12);
  });

  it("rejects inconsistent page accounting and incomplete retention", () => {
    expect(() => parseStorageOverview({ ...overview, reusable_bytes: 9 })).toThrow();
    expect(() => parseStorageOverview({ ...overview, retention: overview.retention.slice(0, 3) })).toThrow();
    expect(() => parseStorageOverview({ ...overview, filesystem_available_bytes: 1001 })).toThrow();
    expect(() => parseStorageOverview({ ...overview, inventory: { ...overview.inventory, findings: -1 } })).toThrow();
  });

  it("reads stuck device deletions as counts and fixed error classes only", () => {
    const stuck = { pending: 1, stuck: 2, oldest_stuck_requested_at: "2026-09-25T11:00:00Z", stuck_error_classes: ["corrupt-evidence", "storage"] };
    expect(parseStorageOverview({ ...overview, device_deletions: stuck }).device_deletions).toEqual({ unavailable: false, ...stuck });
    expect(parseStorageOverview(overview).device_deletions).toEqual({ unavailable: false, pending: 0, stuck: 0, oldest_stuck_requested_at: null, stuck_error_classes: [] });
    const { device_deletions: _omitted, ...withoutDeletions } = overview;
    expect(() => parseStorageOverview(withoutDeletions)).toThrow();
    expect(() => parseStorageOverview({ ...overview, device_deletions: { ...stuck, stuck_error_classes: ["device.secret"] } })).toThrow();
    expect(() => parseStorageOverview({ ...overview, device_deletions: { ...stuck, oldest_stuck_requested_at: undefined } })).toThrow();
    expect(() => parseStorageOverview({ ...overview, device_deletions: { ...stuck, stuck: -1 } })).toThrow();
  });

  it("reads an unavailable deletion summary without failing the overview", () => {
    const parsed = parseStorageOverview({ ...overview, device_deletions: { unavailable: true, pending: 5, stuck: 0, stuck_error_classes: [] } });
    expect(parsed.device_deletions).toEqual({ unavailable: true, pending: 0, stuck: 0, oldest_stuck_requested_at: null, stuck_error_classes: [] });
    expect(parsed.used_bytes).toBe(70);
    expect(() => parseStorageOverview({ ...overview, device_deletions: { ...overview.device_deletions, unavailable: "yes" } })).toThrow();
  });

  it("reads a retention change as fixed states, phases and error classes only", () => {
    const stuck = { state: "stuck", phase: "batches", changed_at: "2026-09-25T10:00:00Z", attempts: 2, error_class: "storage", next_attempt_at: "2026-09-25T12:01:00Z" };
    expect(parseStorageOverview({ ...overview, retention_apply: stuck }).retention_apply).toEqual({
      state: "stuck", phase: "batches", changed_at: "2026-09-25T10:00:00Z", error_class: "storage", next_attempt_at: "2026-09-25T12:01:00Z",
    });
    expect(parseStorageOverview({ ...overview, retention_apply: { state: "applying", phase: "observations" } }).retention_apply).toEqual({ state: "applying", phase: "observations", changed_at: null });
    expect(parseStorageOverview(overview).retention_apply).toEqual({ state: "idle" });
    expect(parseStorageOverview({ ...overview, retention_apply: { unavailable: true } }).retention_apply).toEqual({ state: "unavailable" });
    const { retention_apply: _omitted, ...withoutApply } = overview;
    expect(() => parseStorageOverview(withoutApply)).toThrow();
    expect(() => parseStorageOverview({ ...overview, retention_apply: { state: "done" } })).toThrow();
    expect(() => parseStorageOverview({ ...overview, retention_apply: { ...stuck, phase: "device.secret" } })).toThrow();
    expect(() => parseStorageOverview({ ...overview, retention_apply: { ...stuck, error_class: "02:00:00:00:00:01" } })).toThrow();
    expect(() => parseStorageOverview({ ...overview, retention_apply: { ...stuck, next_attempt_at: undefined } })).toThrow();
  });
});
