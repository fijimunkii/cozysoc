import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { loadDeviceActivityFromWeb } from "./activity/activity";
import { loadAppDataFromWeb, pauseReadGraceMS } from "./app-data";
import { loadCoverageFromWeb } from "./coverage/bundle";
import { loadDevicesFromWeb } from "./devices/devices";
import { loadControllerPausesFromWeb, type ControllerPauses } from "./pauses/pauses";
import { loadNetworksFromWeb } from "./setup/setup";
import { loadToolsFromWeb } from "./tools/tools";
import { loadStorageOverviewFromWeb } from "./tools/storage";

vi.mock("./activity/activity", () => ({ loadDeviceActivityFromWeb: vi.fn() }));
vi.mock("./coverage/bundle", () => ({ loadCoverageFromWeb: vi.fn() }));
vi.mock("./devices/devices", () => ({ loadDevicesFromWeb: vi.fn() }));
vi.mock("./setup/setup", () => ({ loadNetworksFromWeb: vi.fn() }));
vi.mock("./tools/tools", () => ({ loadToolsFromWeb: vi.fn() }));
vi.mock("./tools/storage", () => ({ loadStorageOverviewFromWeb: vi.fn() }));
vi.mock("./pauses/pauses", () => ({ loadControllerPausesFromWeb: vi.fn() }));

const coverage = { as_of: "2026-09-10T12:00:00Z", reports: [] };
const devices = { configured: false, as_of: "2026-09-10T12:00:00Z", devices: [], truncated: false };
const networks = { candidates: [], candidates_truncated: false };
const pauses: ControllerPauses = { recorded_since: "2026-09-10T08:00:00Z", gap_count: 1, last_pause: { started_at: "2026-09-10T09:00:00Z", ended_at: "2026-09-10T11:00:00Z", gap_count: 1, paused_ms: 7_200_000 } };
const tools = { status: { controller_version: "dev", build_channel: "developer" as const, started_at: "2026-09-10T11:00:00Z", config_schema_version: 1, transport: "unix" as const }, catalog_schema_version: 2, capabilities: [] };

describe("loadAppDataFromWeb", () => {
  beforeEach(() => {
    vi.resetAllMocks();
    vi.mocked(loadCoverageFromWeb).mockResolvedValue(coverage);
    vi.mocked(loadDevicesFromWeb).mockResolvedValue(devices);
    vi.mocked(loadNetworksFromWeb).mockResolvedValue(networks);
    vi.mocked(loadToolsFromWeb).mockResolvedValue(tools);
    vi.mocked(loadControllerPausesFromWeb).mockResolvedValue(pauses);
    vi.mocked(loadStorageOverviewFromWeb).mockResolvedValue({
      as_of: "2026-09-10T12:00:00Z", quota_state: "current", database_bytes: 10,
      used_bytes: 8, reusable_bytes: 2, max_bytes: 100, filesystem_state: "unavailable",
      filesystem_supported: false, filesystem_total_bytes: 0, filesystem_available_bytes: 0,
      retention: [
        { class: "ephemeral", duration_seconds: 86400 }, { class: "short", duration_seconds: 7 * 86400 },
        { class: "standard", duration_seconds: 30 * 86400 }, { class: "audit", duration_seconds: 180 * 86400 },
      ],
      inventory: { batch_evidence_records: 0, other_observations: 0, identity_claims: 0, coverage_samples: 0, findings: 0, audit_events: 0, saved_check_selections: 0, labeled_devices: 0 },
      device_deletions: { unavailable: false, pending: 0, stuck: 0, oldest_stuck_requested_at: null, stuck_error_classes: [] },
      retention_apply: { state: "idle" },
    });
    vi.mocked(loadDeviceActivityFromWeb).mockResolvedValue({
      configured: false,
      since: "2026-09-09T12:00:00Z",
      as_of: "2026-09-10T12:00:00Z",
      items: [],
      truncated: false,
    });
  });

  it("keeps coverage and devices usable when only activity fails", async () => {
    vi.mocked(loadDeviceActivityFromWeb).mockRejectedValue(new Error("activity projection unavailable"));

    const result = await loadAppDataFromWeb();

    expect(result.coverage).toBe(coverage);
    expect(result.devices).toBe(devices);
    expect(result.networks).toBe(networks);
    expect(result.tools).toBe(tools);
    expect(result.activity).toBeNull();
    expect(result.activity_error).toMatch(/Device activity is temporarily unavailable/);
    expect(JSON.stringify(result)).not.toContain("activity projection unavailable");
  });

  it("keeps core evidence live when only tools fail", async () => {
    vi.mocked(loadToolsFromWeb).mockRejectedValue(new Error("capability projection unavailable"));

    const result = await loadAppDataFromWeb();

    expect(result.coverage).toBe(coverage);
    expect(result.devices).toBe(devices);
    expect(result.tools).toBeNull();
    expect(result.tools_error).toMatch(/Tool information is temporarily unavailable/);
    expect(JSON.stringify(result)).not.toContain("capability projection unavailable");
  });

  it("keeps coverage live but marks current presence unknown when the device read fails", async () => {
    vi.mocked(loadDevicesFromWeb).mockRejectedValue(new Error("private device diagnostic"));
    const result = await loadAppDataFromWeb();
    expect(result.coverage).toBe(coverage);
    expect(result.devices).toBeNull();
    expect(result.devices_error).toBe("Device evidence is temporarily unavailable.");
    expect(result.activity).not.toBeNull();
    expect(result.networks).toBe(networks);
    expect(JSON.stringify(result)).not.toContain("private device diagnostic");
  });

  it("keeps the capability catalog available when storage is unavailable", async () => {
    vi.mocked(loadStorageOverviewFromWeb).mockRejectedValue(new Error("private database path"));
    const result = await loadAppDataFromWeb();
    expect(result.tools).toBe(tools);
    expect(result.storage).toBeNull();
    expect(result.storage_error).toBe("Storage information is temporarily unavailable.");
  });

  it("carries the controller pause record and keeps a failed pause read explicit", async () => {
    expect((await loadAppDataFromWeb()).pauses).toBe(pauses);
    vi.mocked(loadControllerPausesFromWeb).mockRejectedValue(new Error("private controller diagnostic"));
    const result = await loadAppDataFromWeb();
    expect(result.pauses).toBeNull();
    expect(result.coverage).toBe(coverage);
    expect(result.devices).toBe(devices);
    expect(JSON.stringify(result)).not.toContain("private controller diagnostic");
  });

  describe("pause read grace", () => {
    type Result = Awaited<ReturnType<typeof loadAppDataFromWeb>>;
    // A pause read the test answers by hand, recording the signal it was given.
    function pendingPauseRead() {
      const read: { signal?: AbortSignal; resolve: (value: ControllerPauses) => void; reject: (error: Error) => void } = { resolve: () => undefined, reject: () => undefined };
      vi.mocked(loadControllerPausesFromWeb).mockImplementationOnce((signal) => {
        if (signal) read.signal = signal;
        return new Promise<ControllerPauses>((resolve, reject) => { read.resolve = resolve; read.reject = reject; });
      });
      return read;
    }
    function start() {
      const load: { result?: Result } = {};
      void loadAppDataFromWeb().then((value) => { load.result = value; });
      return load;
    }

    beforeEach(() => { vi.useFakeTimers(); });
    afterEach(() => { vi.useRealTimers(); });

    it("delays the other evidence by no more than the grace when a pause read never completes", async () => {
      const read = pendingPauseRead();
      const load = start();
      await vi.advanceTimersByTimeAsync(pauseReadGraceMS - 1);
      expect(load.result).toBeUndefined();
      expect(read.signal?.aborted).toBe(false);
      await vi.advanceTimersByTimeAsync(1);
      expect(load.result?.coverage).toBe(coverage);
      expect(load.result?.devices).toBe(devices);
      expect(load.result?.tools).toBe(tools);
      // Aborted and reported as a failed read, never as "no pause".
      expect(load.result?.pauses).toBeNull();
      expect(read.signal?.aborted).toBe(true);
      expect(vi.getTimerCount()).toBe(0);
    });

    it("does not wait out the grace or abort a pause read that answers before the other evidence", async () => {
      let signal: AbortSignal | undefined;
      vi.mocked(loadControllerPausesFromWeb).mockImplementation(async (given) => { signal = given; return pauses; });
      const result = await loadAppDataFromWeb();
      expect(result.pauses).toBe(pauses);
      expect(signal?.aborted).toBe(false);
      expect(vi.getTimerCount()).toBe(0);
    });

    it("uses a pause read that answers inside the grace, without waiting for the rest of it", async () => {
      const read = pendingPauseRead();
      const load = start();
      await vi.advanceTimersByTimeAsync(pauseReadGraceMS / 2);
      expect(load.result).toBeUndefined();
      read.resolve(pauses);
      await vi.advanceTimersByTimeAsync(0);
      expect(load.result?.pauses).toBe(pauses);
      expect(read.signal?.aborted).toBe(false);
      // The grace timer is gone: nothing aborts the read afterwards.
      expect(vi.getTimerCount()).toBe(0);
      await vi.advanceTimersByTimeAsync(pauseReadGraceMS);
      expect(read.signal?.aborted).toBe(false);
    });

    it("reports a pause read that fails inside the grace as failed at once", async () => {
      const read = pendingPauseRead();
      const load = start();
      await vi.advanceTimersByTimeAsync(pauseReadGraceMS / 2);
      read.reject(new Error("private controller diagnostic"));
      await vi.advanceTimersByTimeAsync(0);
      expect(load.result?.pauses).toBeNull();
      expect(load.result?.coverage).toBe(coverage);
      expect(vi.getTimerCount()).toBe(0);
    });

    it("does not use an answer that arrives after the read was aborted", async () => {
      const unhandled = vi.fn();
      process.on("unhandledRejection", unhandled);
      try {
        // One read ignores the abort and answers late; the next rejects late.
        for (const settle of [(read: ReturnType<typeof pendingPauseRead>) => read.resolve(pauses), (read: ReturnType<typeof pendingPauseRead>) => read.reject(new Error("aborted"))]) {
          const read = pendingPauseRead();
          const load = start();
          await vi.advanceTimersByTimeAsync(pauseReadGraceMS);
          expect(read.signal?.aborted).toBe(true);
          const result = load.result;
          expect(result?.pauses).toBeNull();
          settle(read);
          await vi.advanceTimersByTimeAsync(pauseReadGraceMS);
          // The result already handed out stays a failed read.
          expect(load.result).toBe(result);
          expect(result?.pauses).toBeNull();
        }
        expect(unhandled).not.toHaveBeenCalled();
      } finally {
        process.off("unhandledRejection", unhandled);
      }
    });

    it("keeps a refresh that supersedes a pending one separate from it", async () => {
      // The first refresh's pause read is still pending when a second refresh
      // starts and answers. Each has its own read, timer and abort.
      const first = pendingPauseRead();
      const earlier = start();
      await vi.advanceTimersByTimeAsync(pauseReadGraceMS / 2);
      const second = pendingPauseRead();
      const later = start();
      await vi.advanceTimersByTimeAsync(0);
      second.resolve(pauses);
      await vi.advanceTimersByTimeAsync(0);
      expect(later.result?.pauses).toBe(pauses);
      expect(earlier.result).toBeUndefined();
      expect(first.signal).not.toBe(second.signal);

      // The first refresh's grace ends: only its own read is aborted, and the
      // newer result is unchanged.
      await vi.advanceTimersByTimeAsync(pauseReadGraceMS / 2);
      expect(earlier.result?.pauses).toBeNull();
      expect(first.signal?.aborted).toBe(true);
      expect(second.signal?.aborted).toBe(false);
      expect(later.result?.pauses).toBe(pauses);
      expect(vi.getTimerCount()).toBe(0);
    });
  });

  it("does not copy network parser diagnostics into the setup view", async () => {
    vi.mocked(loadNetworksFromWeb).mockRejectedValue(new Error("private interface name"));
    const result = await loadAppDataFromWeb();
    expect(result.network_error).toMatch(/Network setup information is temporarily unavailable/);
    expect(JSON.stringify(result)).not.toContain("private interface name");
  });

  it("still fails the live bundle when the core coverage read fails", async () => {
    vi.mocked(loadCoverageFromWeb).mockRejectedValue(new Error("controller unavailable"));

    await expect(loadAppDataFromWeb()).rejects.toThrow("controller unavailable");
  });
});
