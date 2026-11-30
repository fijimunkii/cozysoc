import { afterEach, describe, expect, it, vi } from "vitest";

import { loadControllerPausesFromWeb, parseControllerPauses, pauseTimeMilliseconds, type ControllerPauses } from "./pauses";

afterEach(() => vi.restoreAllMocks());

// Three gaps grouped into one pause: 30 minutes inside the gaps over a span of
// 40. Five gaps were recorded in all.
const paused = (): ControllerPauses => ({ recorded_since: "2026-09-10T08:00:00Z", gap_count: 5, last_pause: { started_at: "2026-09-10T10:00:00Z", ended_at: "2026-09-10T10:40:00Z", gap_count: 3, paused_ms: 1_800_000 } });
const json = (value: unknown, status = 200) => new Response(JSON.stringify(value), { status, headers: { "Content-Type": "application/json" } });

describe("controller pause record boundary", () => {
  it("accepts a grouped pause, a single gap, a truncated pause and a record with no pause", () => {
    expect(parseControllerPauses(paused())).toEqual(paused());
    const single = { recorded_since: "2026-09-10T08:00:00Z", gap_count: 1, last_pause: { started_at: "2026-09-10T10:00:00Z", ended_at: "2026-09-10T10:40:00Z", gap_count: 1, paused_ms: 2_400_000 } };
    expect(parseControllerPauses(single)).toEqual(single);
    // What the controller reports once it has dropped a gap: all 1,024 kept
    // gaps in one pause, with 1,025 recorded in all.
    const truncated = { recorded_since: "2026-09-10T08:00:00Z", gap_count: 1025, last_pause: { started_at: "2026-09-10T10:00:00Z", ended_at: "2026-09-10T12:33:34Z", gap_count: 1024, paused_ms: 7_168_000, truncated: true } };
    expect(parseControllerPauses(truncated)).toEqual(truncated);
    // A pause that is not truncated carries no marker either way.
    expect(parseControllerPauses({ ...paused(), last_pause: { ...paused().last_pause, truncated: false } })).toEqual(paused());
    const none = { recorded_since: "2026-09-10T08:00:00.123456789Z", gap_count: 0 };
    expect(parseControllerPauses(none)).toEqual(none);
  });

  it("reads controller times to the millisecond whatever their precision", () => {
    expect(pauseTimeMilliseconds("2026-09-10T08:00:00Z")).toBe(Date.UTC(2026, 8, 10, 8));
    expect(pauseTimeMilliseconds("2026-09-10T08:00:00.5Z")).toBe(Date.UTC(2026, 8, 10, 8) + 500);
    expect(pauseTimeMilliseconds("2026-09-10T08:00:00.123456789Z")).toBe(Date.UTC(2026, 8, 10, 8) + 123);
    expect(pauseTimeMilliseconds("2026-09-10 08:00:00")).toBeNaN();
    // The web process compares at full precision: a single gap of 6000.2 ms
    // from x.9998 to x.0000 reads as 6001 whole milliseconds here.
    const subMillisecond = { recorded_since: "2026-09-10T08:00:00Z", gap_count: 1, last_pause: { started_at: "2026-09-10T10:00:00.9998Z", ended_at: "2026-09-10T10:00:07.0000Z", gap_count: 1, paused_ms: 6000 } };
    expect(parseControllerPauses(subMillisecond)).toEqual(subMillisecond);
    // Whether one gap's paused time matches its span is the web process's
    // check, made at full precision. Here it only has to fit inside the span.
    const looser = { ...subMillisecond, last_pause: { ...subMillisecond.last_pause, paused_ms: 5990 } };
    expect(parseControllerPauses(looser)).toEqual(looser);
  });

  const pause = (v: Record<string, unknown>) => v.last_pause as Record<string, unknown>;
  const edits: Record<string, (v: Record<string, unknown>) => void> = {
    "a missing record start": (v) => { delete v.recorded_since; },
    "a local-time record start": (v) => { v.recorded_since = "2026-09-10T08:00:00+02:00"; },
    "an impossible record start": (v) => { v.recorded_since = "2026-13-45T08:00:00Z"; },
    "a missing count": (v) => { delete v.gap_count; },
    "the earlier field name for the count": (v) => { v.pause_count = v.gap_count; delete v.gap_count; },
    "a count without a pause": (v) => { delete v.last_pause; },
    "a pause without a count": (v) => { v.gap_count = 0; },
    "a negative count": (v) => { v.gap_count = -1; },
    "a fractional count": (v) => { v.gap_count = 5.5; },
    "an inexact count": (v) => { v.gap_count = 2 ** 53; },
    "a text count": (v) => { v.gap_count = "5"; },
    "an empty pause": (v) => { pause(v).ended_at = pause(v).started_at; },
    "a reversed pause": (v) => { pause(v).started_at = "2026-09-10T10:40:00Z"; pause(v).ended_at = "2026-09-10T10:00:00Z"; },
    "a pause before the record": (v) => { pause(v).started_at = "2026-09-10T06:00:00Z"; pause(v).ended_at = "2026-09-10T06:40:00Z"; },
    "a pause starting before the record": (v) => { pause(v).started_at = "2026-09-10T07:59:59Z"; },
    "a pause without an end": (v) => { delete pause(v).ended_at; },
    "a pause without its gap count": (v) => { delete pause(v).gap_count; },
    "a pause without its paused time": (v) => { delete pause(v).paused_ms; },
    "a pause with no gaps": (v) => { pause(v).gap_count = 0; },
    "a pause with more gaps than were recorded": (v) => { pause(v).gap_count = 6; },
    "a pause with no paused time": (v) => { pause(v).paused_ms = 0; },
    "a pause with negative paused time": (v) => { pause(v).paused_ms = -1; },
    "a pause with fractional paused time": (v) => { pause(v).paused_ms = 1_800_000.5; },
    "a pause paused for longer than its span": (v) => { pause(v).paused_ms = 2_400_001; },
    "a truncated pause that is the whole record": (v) => { v.gap_count = 3; pause(v).truncated = true; },
    "a text truncation marker": (v) => { pause(v).truncated = "true"; },
    "a null pause": (v) => { v.last_pause = null; },
    "a health state": (v) => { v.state = "ok"; },
    "a latest tick": (v) => { v.last_tick_at = "2026-09-10T10:41:00Z"; },
    "a cause": (v) => { pause(v).reason = "network-outage"; },
  };
  for (const [name, edit] of Object.entries(edits)) {
    it(`rejects ${name}`, () => {
      const v = paused() as unknown as Record<string, unknown>;
      edit(v);
      expect(() => parseControllerPauses(v)).toThrow("Controller pause record is invalid.");
    });
  }

  it("rejects values that are not a record", () => {
    for (const raw of [null, [], "paused", 3]) expect(() => parseControllerPauses(raw)).toThrow();
  });

  it("performs one parameterless authenticated read", async () => {
    const fetcher = vi.spyOn(globalThis, "fetch").mockResolvedValue(json(paused()));
    const signal = new AbortController().signal;
    expect(await loadControllerPausesFromWeb(signal)).toEqual(paused());
    expect(fetcher).toHaveBeenCalledTimes(1);
    expect(fetcher).toHaveBeenCalledWith("/api/controller/pauses", { credentials: "same-origin", cache: "no-store", headers: { Accept: "application/json" }, signal });
  });

  it("fails when the caller aborts the read", async () => {
    vi.spyOn(globalThis, "fetch").mockImplementation((_input, init) => new Promise((_resolve, reject) => {
      init?.signal?.addEventListener("abort", () => reject(new DOMException("aborted", "AbortError")));
    }));
    const controller = new AbortController();
    const read = loadControllerPausesFromWeb(controller.signal);
    controller.abort();
    await expect(read).rejects.toThrow();
  });

  it("rejects an unavailable, mistyped or oversized response without repeating its body", async () => {
    for (const response of [json({ error: "private-detail" }, 503), new Response(JSON.stringify(paused())), json({ ...paused(), padding: "x".repeat(5000) })]) {
      vi.spyOn(globalThis, "fetch").mockResolvedValueOnce(response);
      await expect(loadControllerPausesFromWeb()).rejects.toThrow(/^(?!.*private-detail)/);
    }
  });
});
