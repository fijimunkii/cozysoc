import { afterEach, describe, expect, it, vi } from "vitest";
import { deviceEvidenceExportJSON, loadDeviceDetailFromWeb, parseDeviceDetail, type DeviceDetail } from "./detail";

const fixture = {
  scope_id: "scope.home", as_of: "2026-09-10T13:00:00Z", truncated: false,
  device: { id: "device.one", user_label: "Speaker", first_seen: "2026-09-10T12:00:00Z", last_seen: "2026-09-10T12:59:00Z", state: "visible" },
  evidence: [{ kind: "mac", value: "02:00:00:00:00:01", observed_at: "2026-09-10T12:59:00Z", valid_until: "2026-09-10T13:09:00Z", current: true, claim_confidence: .9, link_confidence: .9, link_valid_until: "2026-09-10T13:09:00Z", authority: "inferred", reason: "device-watch:new-mac-candidate:mac", source_sensor_id: "sensor.dw", source: { observation_id: "obs.one", sensor_id: "sensor.dw", kind: "device-neighbor-seen", source_stream: "device-watch-neighbors", ingested_at: "2026-09-10T12:59:00Z", attribution: "device-watch:arp-cache" } }],
};

afterEach(() => vi.unstubAllGlobals());

describe("device detail contract", () => {
  it("parses bounded current and historical identity evidence", () => {
    const parsed = parseDeviceDetail({ ...fixture, evidence: [...fixture.evidence, { ...fixture.evidence[0], kind: "ipv4", value: "192.168.1.20", observed_at: "2026-09-10T12:30:00Z", current: false, valid_until: "2026-09-10T12:58:00Z" }] });
    expect(parsed.device.id).toBe("device.one");
    expect(parsed.evidence.map((item) => item.current)).toEqual([true, false]);
    expect(parsed.evidence[0]?.link_valid_until).toBe("2026-09-10T13:09:00Z");
  });

  it("rejects invalid enum, confidence, future evidence, and oversized collections", () => {
    expect(() => parseDeviceDetail({ ...fixture, evidence: [{ ...fixture.evidence[0], kind: "trust-score" }] })).toThrow();
    expect(() => parseDeviceDetail({ ...fixture, evidence: [{ ...fixture.evidence[0], link_confidence: 2 }] })).toThrow();
    expect(() => parseDeviceDetail({ ...fixture, evidence: [{ ...fixture.evidence[0], observed_at: "2026-09-10T14:00:00Z" }] })).toThrow();
    expect(() => parseDeviceDetail({ ...fixture, evidence: Array.from({ length: 101 }, () => fixture.evidence[0]) })).toThrow();
  });

  it("retains a corrected association's original device without accepting forged identity", () => {
	const corrected = parseDeviceDetail({ ...fixture, evidence: [{ ...fixture.evidence[0], original_device_id: "device.earlier" }] });
	expect(corrected.evidence[0]?.original_device_id).toBe("device.earlier");
	expect(() => parseDeviceDetail({ ...fixture, evidence: [{ ...fixture.evidence[0], original_device_id: "../outside" }] })).toThrow();
	expect(() => parseDeviceDetail({ ...fixture, evidence: [{ ...fixture.evidence[0], original_device_id: "device.one" }] })).toThrow();
  });

  it("exports only the validated bounded snapshot, with its original read time", () => {
    const privateDNS = { observed_at: "2026-09-10T12:59:00Z", client_ip: "192.168.1.20", name: "private.example", query_type: "A", filtering: "blocked" };
    const untrusted = {
      ...fixture,
      dns_history: [privateDNS], dns_history_truncated: false,
      credential: "hidden root field",
      device: { ...fixture.device, credential: "hidden device field", ip_addresses: ["192.0.2.99"], hardware_addresses: "02:00:00:00:00:99" },
      evidence: [{ ...fixture.evidence[0], credential: "hidden evidence field", source: { ...fixture.evidence[0]!.source, credential: "hidden source field" } }],
    };
    const detail = parseDeviceDetail(untrusted);
    const json = deviceEvidenceExportJSON(untrusted as unknown as DeviceDetail);
    expect(json).not.toContain("credential");
    // The list's address label is not part of the detail projection or export,
    // and is not read at all: a malformed one changes nothing.
    expect(detail.device).not.toHaveProperty("ip_addresses");
    expect(detail.device).not.toHaveProperty("hardware_addresses");
    expect(json).not.toContain("192.0.2.99");
    expect(json).not.toContain("02:00:00:00:00:99");
    const exported = JSON.parse(json);
    expect(exported).toEqual({ format: "cozysoc-device-evidence", version: 1, snapshot: { scope_id: detail.scope_id, as_of: detail.as_of, device: detail.device, evidence: detail.evidence, truncated: detail.truncated } });
    expect(json).not.toContain("private.example");
    expect(exported.snapshot.as_of).toBe("2026-09-10T13:00:00Z");
    expect(exported.snapshot.truncated).toBe(false);
  });

  it("validates bounded resolver history independently of identity export", () => {
    const query = { observed_at: "2026-09-10T12:59:00Z", client_ip: "192.168.1.20", name: "private.example", query_type: "A", filtering: "blocked" };
    expect(parseDeviceDetail({ ...fixture, dns_history: [query], dns_history_truncated: true }).dns_history[0]?.name).toBe("private.example");
    expect(() => parseDeviceDetail({ ...fixture, dns_history: [{ ...query, observed_at: "2026-09-10T14:00:00Z" }] })).toThrow();
    expect(() => parseDeviceDetail({ ...fixture, dns_history: [{ ...query, filtering: "safe" }] })).toThrow();
    expect(() => parseDeviceDetail({ ...fixture, dns_history: Array.from({ length: 101 }, () => query) })).toThrow();
  });

  it("requests only the device id and maps scoped 404", async () => {
    const fetchMock = vi.fn().mockResolvedValueOnce(new Response(JSON.stringify(fixture), { status: 200, headers: { "Content-Type": "application/json" } })).mockResolvedValueOnce(new Response(JSON.stringify({ error: "not_found" }), { status: 404, headers: { "Content-Type": "application/json" } }));
    vi.stubGlobal("fetch", fetchMock);
    await expect(loadDeviceDetailFromWeb("device.one")).resolves.toMatchObject({ scope_id: "scope.home" });
    expect(String(fetchMock.mock.calls[0]?.[0])).toBe("/api/devices/detail?device_id=device.one");
    await expect(loadDeviceDetailFromWeb("device.one")).rejects.toThrow("current authorized scope");
    expect(fetchMock).toHaveBeenCalledTimes(2);
  });
});
