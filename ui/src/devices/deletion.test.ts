import { afterEach, describe, expect, it, vi } from "vitest";

import { createWebSetupClient, SetupRequestError } from "../setup/setup";
import { completeRecord, pendingRecord, readyPreview, reviewID, stuckRecord } from "./deletion-fixtures.test-helper";
import { deviceDeletionRemainderCodes, parseDeviceDeleteResult, parseDeviceDeletionList, parseDeviceDeletionPreview, parseDeviceDeletionRecord } from "./deletion";

describe("device deletion parsers", () => {
  it("accepts a confirmable preview with every remainder in order", () => {
    const preview = parseDeviceDeletionPreview(readyPreview(), "device.one");
    expect(preview.state).toBe("ready");
    if (preview.state !== "ready") return;
    expect(preview.remains.map((item) => item.code)).toEqual([...deviceDeletionRemainderCodes]);
    expect(preview.settings[0]?.kind).toBe("resolver-check");
  });

  it("refuses a preview that hides a remainder, adds a field, or belongs to another device", () => {
    const missing = readyPreview();
    missing.remains = (missing.remains as unknown[]).slice(1);
    const reordered = readyPreview();
    reordered.remains = [...(reordered.remains as unknown[])].reverse();
    const unknown = readyPreview();
    (unknown.remains as { code: string }[])[0]!.code = "nothing";
    const extra = { ...readyPreview(), controller_review_id: "f".repeat(64) };
    const badSetting = readyPreview();
    (badSetting.settings as { kind: string }[])[0]!.kind = "shell";
    const badReview = { ...readyPreview(), review_id: "short" };
    for (const raw of [missing, reordered, unknown, extra, badSetting, badReview]) expect(() => parseDeviceDeletionPreview(raw, "device.one")).toThrow();
    expect(() => parseDeviceDeletionPreview(readyPreview(), "device.two")).toThrow();
  });

  it("accepts refusals that name corrections and pending deletions", () => {
    const refused = parseDeviceDeletionPreview({ device_id: "device.one", state: "refused", hardware_addresses: [], current_addresses: [], remains: [], settings: [],
      refusal: { code: "corrected", message: "Undo first.", corrections: [{ kind: "merge", source_device_id: "device.one", target_device_id: "device.two" }, { kind: "split", source_device_id: "device.three", target_device_id: "device.one", observation_id: "obs.one" }] } }, "device.one");
    expect(refused.state === "refused" && refused.refusal.corrections).toHaveLength(2);
    expect(() => parseDeviceDeletionPreview({ device_id: "device.one", state: "refused", hardware_addresses: [], current_addresses: [], remains: [], settings: [],
      refusal: { code: "corrected", message: "Undo first.", corrections: [] } }, "device.one")).toThrow();
    expect(() => parseDeviceDeletionPreview({ device_id: "device.one", state: "refused", review_id: reviewID, hardware_addresses: [], current_addresses: [], remains: [], settings: [],
      refusal: { code: "address-limit", message: "Too many.", corrections: [] } }, "device.one")).toThrow();
    const pending = parseDeviceDeletionPreview({ device_id: "device.one", state: "pending", hardware_addresses: [], current_addresses: [], remains: [], settings: [], pending: pendingRecord }, "device.one");
    expect(pending.state).toBe("pending");
  });

  it("checks each record state's fields", () => {
    expect(parseDeviceDeletionRecord(stuckRecord).error_class).toBe("work-budget");
    expect(parseDeviceDeletionRecord(completeRecord).removed?.findings).toBe(1);
    for (const raw of [{ ...pendingRecord, state: "gone" }, { ...pendingRecord, error_class: "storage" }, { ...stuckRecord, error_class: "disk" }, { ...stuckRecord, error_class: undefined },
      { ...completeRecord, completed_at: undefined }, { ...pendingRecord, hardware_addresses_kept: -1 }, { ...pendingRecord, device_id: "Device One" }]) {
      expect(() => parseDeviceDeletionRecord(JSON.parse(JSON.stringify(raw)) as unknown)).toThrow();
    }
    expect(parseDeviceDeletionList({ deletions: [pendingRecord, stuckRecord, completeRecord], truncated: true }).deletions).toHaveLength(3);
    expect(() => parseDeviceDeleteResult({ outcome: "accepted", deletion: { ...pendingRecord, device_id: "device.two" } }, "device.one")).toThrow();
    expect(() => parseDeviceDeleteResult({ outcome: "deleted", deletion: pendingRecord }, "device.one")).toThrow();
  });
});

afterEach(() => vi.unstubAllGlobals());

describe("device deletion web client", () => {
  function stub(reply: (path: string, init?: RequestInit) => Response) {
    const calls: { path: string; init: RequestInit | undefined }[] = [];
    vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const path = String(input);
      calls.push({ path, init });
      if (path === "/api/session") return new Response(JSON.stringify({ csrf_token: "A".repeat(43) }), { status: 200, headers: { "Content-Type": "application/json" } });
      return reply(path, init);
    }));
    return calls;
  }
  const json = (value: unknown, status = 200) => new Response(JSON.stringify(value), { status, headers: { "Content-Type": "application/json" } });

  it("previews and confirms through the CSRF-protected routes with only the reviewed IDs", async () => {
    const calls = stub((path) => path === "/api/devices/delete/preview" ? json(readyPreview()) : json({ outcome: "accepted", deletion: pendingRecord }));
    const client = createWebSetupClient();
    const preview = await client.previewDeviceDeletion("device.one");
    expect(preview.state).toBe("ready");
    await expect(client.confirmDeviceDeletion(reviewID, "device.one")).resolves.toMatchObject({ outcome: "accepted" });
    const mutations = calls.filter((call) => call.path !== "/api/session");
    expect(mutations.map((call) => [call.path, JSON.parse(String(call.init?.body)) as unknown])).toEqual([
      ["/api/devices/delete/preview", { device_id: "device.one" }],
      ["/api/devices/delete/confirm", { review_id: reviewID, device_id: "device.one" }],
    ]);
    for (const call of mutations) expect(new Headers(call.init?.headers).get("X-Cozy-CSRF")).toBe("A".repeat(43));
  });

  it("marks a change that failed while reading the session token as never sent", async () => {
    const fetchMock = vi.fn(async () => { throw new TypeError("Failed to fetch"); });
    vi.stubGlobal("fetch", fetchMock);
    const error = await createWebSetupClient().confirmDeviceDeletion(reviewID, "device.one").catch((caught: unknown) => caught);
    expect(error).toBeInstanceOf(SetupRequestError);
    expect(error).toMatchObject({ code: "controller_unavailable", status: 0, notSent: true });
    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(String((fetchMock.mock.calls[0] as unknown[])[0])).toBe("/api/session");
    // Once the change itself is sent, a lost connection is not "never sent".
    stub(() => { throw new TypeError("Failed to fetch"); });
    await expect(createWebSetupClient().confirmDeviceDeletion(reviewID, "device.one")).rejects.toMatchObject({ code: "controller_unavailable", notSent: false });
  });

  it("reports an unreadable confirmation answer as invalid_response, and server codes with their status", async () => {
    stub(() => json({ outcome: "accepted", deletion: { ...pendingRecord, device_id: "device.two" } }));
    const client = createWebSetupClient();
    await expect(client.confirmDeviceDeletion(reviewID, "device.one")).rejects.toMatchObject({ code: "invalid_response", status: 0 });
    stub(() => json({ error: "review_expired", message: "expired" }, 409));
    await expect(createWebSetupClient().confirmDeviceDeletion(reviewID, "device.one")).rejects.toMatchObject({ code: "review_expired", status: 409 });
    const fetchMock = vi.fn();
    vi.stubGlobal("fetch", fetchMock);
    await expect(createWebSetupClient().confirmDeviceDeletion("short", "device.one")).rejects.toBeInstanceOf(SetupRequestError);
    expect(fetchMock).not.toHaveBeenCalled();
  });
});
