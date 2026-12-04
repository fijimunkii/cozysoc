import { deviceDeletionRemainderCodes } from "./deletion";

export const reviewID = "R".repeat(43);

export function readyPreview(): Record<string, unknown> {
  return {
    device_id: "device.one", state: "ready", review_id: reviewID, expires_at: "2026-12-04T12:02:00.123456789Z",
    label: "<img src=x onerror=alert(1)>", created_at: "2026-12-01T08:00:00Z",
    hardware_addresses: ["02:00:00:00:00:01"], current_addresses: ["192.168.1.20", "fe80::1"],
    removes: { observations: 3, claims: 6, counts_at_least: false, unlinked_sightings: 2, unlinked_at_least: false, text: [
      "The device record and its label.",
      "3 observations and 6 identity claims (hardware and IP addresses) linked to it, in both evidence formats.",
      "2 unlinked sightings in this network that carry one of its hardware addresses. Device Watch could not assign them because more than one device matched; any other device that shares the address loses them too.",
      "Findings that cite a removed observation, such as arrival findings.",
      "The device disappears from every view at once. Its evidence is removed in the background in steps; until that completes, the deletion record keeps its hardware addresses.",
    ] },
    remains: deviceDeletionRemainderCodes.map((code) => ({ code, text: `Remains text for ${code}.` })),
    settings: [{ kind: "resolver-check", id: "selection.0123456789abcdef0123456789abcdef", text: "Saved DNS check selection.0123456789abcdef0123456789abcdef sends to one of this device's current addresses; it and its run history keep that address." }],
  };
}

export const pendingRecord = { device_id: "device.one", state: "pending", requested_at: "2026-12-04T12:00:00Z", hardware_addresses_kept: 1 };
export const stuckRecord = { device_id: "device.two", state: "stuck", requested_at: "2026-12-04T11:00:00Z", hardware_addresses_kept: 2, error_class: "work-budget", attempts: 3, next_attempt_at: "2026-12-04T13:00:00Z" };
export const completeRecord = { device_id: "device.three", state: "complete", requested_at: "2026-12-04T10:00:00Z", hardware_addresses_kept: 0, removed: { observations: 3, claims: 6, links: 6, findings: 1 }, completed_at: "2026-12-04T10:05:00Z" };
