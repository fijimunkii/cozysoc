import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { RefreshTick } from "../auto-read";
import { LocalConnectionPanel } from "./LocalConnectionPanel";
import { parseLocalQuality, type LocalQuality } from "./local-quality";
import { qualityAsOf, qualityRaw } from "./fixtures.test-helper";

beforeEach(() => { vi.useFakeTimers(); vi.setSystemTime(new Date(qualityAsOf)); });
afterEach(() => { cleanup(); vi.useRealTimers(); vi.restoreAllMocks(); });
// The panel reads by itself when it appears; this lets that read settle.
async function read() { await act(async () => { await Promise.resolve(); }); }
const recent = "Recent sample — not continuous monitoring.";
const older = "Older sample — the current interface state is unknown until the page refreshes.";

describe("Local connection panel", () => {
  it("reads by itself once, explains administrative state, and ages evidence without reading again", async () => {
    const load = vi.fn(async () => parseLocalQuality(qualityRaw()));
    render(<LocalConnectionPanel mode="live" load={load} />);
    await read();
    expect(load).toHaveBeenCalledTimes(1);
    expect(screen.getByText("Up", { selector: "dd" })).toBeTruthy();
    expect(screen.getByText(recent)).toBeTruthy();
    expect(screen.getByText(/not that its physical link or internet connection works/)).toBeTruthy();
    expect(screen.queryByRole("button")).toBeNull();
    await act(async () => { vi.advanceTimersByTime(29999); });
    expect(screen.queryByText(older)).toBeNull();
    await act(async () => { vi.advanceTimersByTime(1); });
    expect(screen.getByText(older)).toBeTruthy();
    expect(screen.getByText("Last sampled administrative state")).toBeTruthy();
    await act(async () => { vi.advanceTimersByTime(600000); });
    expect(load).toHaveBeenCalledTimes(1);
  });

  it("reads again with the app's refresh, keeping the sample shown until the new one arrives", async () => {
    const raw = qualityRaw();
    let resolve!: (data: LocalQuality) => void;
    const load = vi.fn<(signal: AbortSignal) => Promise<LocalQuality>>().mockResolvedValueOnce(parseLocalQuality(raw)).mockReturnValueOnce(new Promise((r) => { resolve = r; }));
    const { rerender } = render(<RefreshTick.Provider value={0}><LocalConnectionPanel mode="live" load={load} /></RefreshTick.Provider>);
    await read();
    await act(async () => { vi.advanceTimersByTime(30000); });
    expect(screen.getByText(older)).toBeTruthy();
    rerender(<RefreshTick.Provider value={1}><LocalConnectionPanel mode="live" load={load} /></RefreshTick.Provider>);
    expect(load).toHaveBeenCalledTimes(2);
    expect(screen.getByText("Up", { selector: "dd" })).toBeTruthy();
    expect(screen.getByText(older)).toBeTruthy();
    const later = new Date(Date.parse(qualityAsOf) + 30000);
    raw.as_of = later.toISOString(); raw.check.started_at = raw.as_of; raw.check.completed_at = raw.as_of;
    raw.check.fresh_until = new Date(later.getTime() + 30000).toISOString();
    raw.check.administrative_up = false; raw.check.state = "issue-observed";
    await act(async () => { resolve(parseLocalQuality(raw)); });
    expect(screen.getByText("Down", { selector: "dd" })).toBeTruthy();
    expect(screen.getByText(recent)).toBeTruthy();
  });

  it("keeps Down local, and preserves unknown gaps without fabricated metrics", async () => {
    const raw = qualityRaw(); raw.check.state = "issue-observed"; raw.check.administrative_up = false;
    render(<LocalConnectionPanel mode="live" load={async () => parseLocalQuality(raw)} />);
    await read();
    expect(screen.getByText("Down", { selector: "dd" })).toBeTruthy();
    cleanup();
    raw.check.state = "not-measured"; raw.check.confidence = "unknown"; raw.check.gap = "network-changed"; delete raw.check.administrative_up;
    render(<LocalConnectionPanel mode="live" load={async () => parseLocalQuality(raw)} />);
    await read();
    expect(screen.getByText("Not measured", { selector: "dd" })).toBeTruthy();
    expect(screen.queryByText("Down", { selector: "dd" })).toBeNull();
    expect(screen.getByText(/interface binding no longer matches enrollment/)).toBeTruthy();
    expect(screen.getByText(/Gateway, DNS, internet reachability, signal strength, latency, and packet loss have not been measured/)).toBeTruthy();
  });

  it("explains enrollment without enabling monitoring", async () => {
    render(<LocalConnectionPanel mode="live" load={async () => ({ enrolled: false, as_of: qualityAsOf })} />);
    await read();
    expect(screen.getByText(/No network is enrolled/)).toBeTruthy();
    expect(screen.queryByText("Up", { selector: "dd" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Enable Device Watch" })).toBeNull();
  });

  it("stops calling a sample recent on focus, page restore and visibility events, without reading", async () => {
    for (const event of ["blur", "focus", "pagehide", "pageshow", "visibilitychange"]) {
      const load = vi.fn(async () => parseLocalQuality(qualityRaw()));
      render(<LocalConnectionPanel mode="live" load={load} />);
      await read();
      expect(screen.getByText(recent)).toBeTruthy();
      act(() => { (event === "visibilitychange" ? document : window).dispatchEvent(new Event(event)); });
      expect(screen.getByText(older)).toBeTruthy();
      expect(load).toHaveBeenCalledTimes(1);
      cleanup();
    }
  });

  it("never calls a sample recent when the page lost focus while it was being read", async () => {
    let resolve!: (data: LocalQuality) => void;
    const load = vi.fn(() => new Promise<LocalQuality>((r) => { resolve = r; }));
    render(<LocalConnectionPanel mode="live" load={load} />);
    await read();
    act(() => { window.dispatchEvent(new Event("blur")); });
    await act(async () => { resolve(parseLocalQuality(qualityRaw())); });
    expect(screen.getByText("Up", { selector: "dd" })).toBeTruthy();
    expect(screen.getByText(older)).toBeTruthy();
    expect(screen.queryByText(recent)).toBeNull();
    expect(load).toHaveBeenCalledTimes(1);
  });

  it("contains raw failures and retries only this read", async () => {
    let failed = true;
    const load = vi.fn(async () => { if (failed) throw new Error("private-secret-url"); return parseLocalQuality(qualityRaw()); });
    render(<LocalConnectionPanel mode="live" load={load} />);
    await read();
    expect(screen.getByRole("alert").textContent).toContain("The local interface could not be read");
    expect(screen.queryByText(/private-secret/)).toBeNull();
    failed = false;
    await act(async () => { fireEvent.click(screen.getByRole("button", { name: "Try again" })); });
    expect(screen.getByText("Up", { selector: "dd" })).toBeTruthy();
    expect(load).toHaveBeenCalledTimes(2);
  });

  it("bounds hanging reads and ignores late completion", async () => {
    let resolve!: (data: LocalQuality) => void;
    let signal!: AbortSignal;
    const load = vi.fn((s: AbortSignal) => { signal = s; return new Promise<LocalQuality>((r) => { resolve = r; }); });
    render(<LocalConnectionPanel mode="live" load={load} />);
    await read();
    expect(screen.getByRole("status", { name: "Local connection sample" }).textContent).toContain("Reading local interface metadata");
    expect(load).toHaveBeenCalledTimes(1);
    await act(async () => { vi.advanceTimersByTime(6000); });
    expect(signal.aborted).toBe(true);
    expect(screen.getByRole("alert")).toBeTruthy();
    await act(async () => { resolve(parseLocalQuality(qualityRaw())); });
    expect(screen.queryByText("Up", { selector: "dd" })).toBeNull();
  });

  it("aborts when navigating away and never imports late live results into demo", async () => {
    let resolve!: (data: LocalQuality) => void;
    let signal!: AbortSignal;
    const load = vi.fn((s: AbortSignal) => { signal = s; return new Promise<LocalQuality>((r) => { resolve = r; }); });
    const { rerender } = render(<LocalConnectionPanel mode="live" load={load} />);
    await read();
    rerender(<LocalConnectionPanel mode="demo" load={load} />);
    expect(signal.aborted).toBe(true);
    await act(async () => { resolve(parseLocalQuality(qualityRaw())); });
    expect(screen.getByText(/Synthetic demo: no local interface sample/)).toBeTruthy();
    expect(screen.queryByRole("button")).toBeNull();
    expect(screen.queryByText("Up", { selector: "dd" })).toBeNull();
    expect(load).toHaveBeenCalledTimes(1);
  });

  it("reads nothing in the demo", async () => {
    const load = vi.fn(async () => parseLocalQuality(qualityRaw()));
    render(<LocalConnectionPanel mode="demo" load={load} />);
    await read();
    expect(load).not.toHaveBeenCalled();
  });
});
