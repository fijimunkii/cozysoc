import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { RefreshTick } from "../auto-read";
import { ResolverHistoryPanel } from "./ResolverHistoryPanel";
import { type ResolverHistory, type ResolverEvidence } from "./resolver-history";
import { resolverHistoryFixture } from "./resolver-history-fixtures.test-helper";

beforeEach(() => vi.useFakeTimers());
afterEach(() => { cleanup(); vi.useRealTimers(); vi.restoreAllMocks(); });
// The panel reads by itself when it appears; this lets that read settle.
async function read() { await act(async () => { await Promise.resolve(); }); }
async function press(name: string) { await act(async () => fireEvent.click(screen.getByRole("button", { name }))); }
describe("retained history panel", () => {
  it("says who approved each run", async () => {
    const data = resolverHistoryFixture(); data.runs.push({ ...data.runs[0]!, run_id: "b".repeat(32), approval: "automatic" });
    render(<ResolverHistoryPanel mode="live" load={vi.fn(async () => data)} />); await read();
    expect(screen.getByText("One-shot check, approved by a person in Terminal or the browser")).toBeTruthy();
    expect(screen.getByText("Automatic check, under your standing approval of automatic checks")).toBeTruthy();
    expect(screen.getAllByText(/· Automatic$/)).toHaveLength(1);
  });
  it("reads by itself once, keeps original times and never treats time passing or focus as a reason to read", async () => {
    const load = vi.fn(async () => resolverHistoryFixture());
    const { container } = render(<ResolverHistoryPanel mode="live" load={load} />);
    await read();
    expect(load).toHaveBeenCalledTimes(1);
    expect(screen.getByRole("status").textContent).toContain("up to 20 shown");
    expect(container.querySelector('time[datetime="2026-09-12T11:59:56Z"]')).toBeTruthy();
    expect(screen.getByText("0.000 ms")).toBeTruthy();
    expect(screen.getByText(/Completed · separate from DNS result/)).toBeTruthy();
    expect(container.querySelector("summary span")!.textContent).toMatch(/ · as expected · 0\.0 ms$/);
    act(() => { vi.advanceTimersByTime(120000); window.dispatchEvent(new Event("focus")); });
    expect(load).toHaveBeenCalledTimes(1);
    expect(screen.queryByRole("button", { name: /run|approve|enable|read|refresh/i })).toBeNull();
    expect(screen.getByText(/It never repeats a check and does not renew approval/)).toBeTruthy();
  });
  it("reads again with the app's refresh, without clearing what is shown", async () => {
    const second = resolverHistoryFixture(); second.runs = [];
    let resolve!: (value: ResolverHistory) => void;
    const load = vi.fn<(signal: AbortSignal) => Promise<ResolverHistory>>().mockResolvedValueOnce(resolverHistoryFixture()).mockReturnValueOnce(new Promise((r) => { resolve = r; }));
    const { rerender } = render(<RefreshTick.Provider value={0}><ResolverHistoryPanel mode="live" load={load} /></RefreshTick.Provider>);
    await read();
    rerender(<RefreshTick.Provider value={1}><ResolverHistoryPanel mode="live" load={load} /></RefreshTick.Provider>);
    expect(load).toHaveBeenCalledTimes(2);
    expect(screen.getByText(/Answer returned/)).toBeTruthy();
    await act(async () => resolve(second));
    expect(screen.getByText(/No DNS checks are saved for this period/)).toBeTruthy();
  });
  it("keeps negative replies, incomplete and missing evidence distinct", async () => {
    for (const [evidence, title] of [["unknown", "Outcome unknown"], ["incomplete", "Incomplete exchange"], ["timeout", "No matched reply before timeout"], ["nxdomain", "Name does not exist (NXDOMAIN)"], ["refused", "Query refused (REFUSED)"]] satisfies [ResolverEvidence, string][]) {
      const { container } = render(<ResolverHistoryPanel mode="live" load={async () => resolverHistoryFixture(evidence)} />); await read();
      expect(screen.getByText(`AAAA · ${title}`)).toBeTruthy();
      const summary = container.querySelector("summary span")!.textContent!;
      if (evidence === "nxdomain") {
        expect(screen.getByText("Differed from the recorded expectation")).toBeTruthy();
        expect(summary).toContain(" · not the expected reply");
      }
      // Only a matching reply puts a result on the summary line.
      if (evidence === "unknown" || evidence === "incomplete" || evidence === "timeout") expect(summary).not.toMatch(/expected| ms/);
      expect(screen.queryByText(/ICMP reply loss/)).toBeNull(); cleanup();
    }
  });
  it("explains empty and unenrolled history and both truncation limits", async () => {
    const value = resolverHistoryFixture(); value.runs = []; value.truncated = true; value.scan_truncated = true;
    render(<ResolverHistoryPanel mode="live" load={async () => value} />); await read();
    // The read stopped at its record limit, so an empty list is not "none saved".
    expect(screen.queryByText(/No DNS checks are saved for this period/)).toBeNull();
    expect(screen.getByRole("note").textContent).toContain("20-run limit");
    expect(screen.getByRole("note").textContent).toContain("record read limit");
    cleanup();
    const empty = resolverHistoryFixture(); empty.runs = [];
    render(<ResolverHistoryPanel mode="live" load={async () => empty} />); await read();
    expect(screen.getByText(/No DNS checks are saved for this period/)).toBeTruthy();
    cleanup();
    const unenrolled = resolverHistoryFixture(); unenrolled.runs = []; unenrolled.enrolled = false;
    render(<ResolverHistoryPanel mode="live" load={async () => unenrolled} />); await read();
    expect(screen.getByText(/No network was enrolled/)).toBeTruthy();
    expect(screen.queryByText(/No DNS checks are saved for this period/)).toBeNull();
  });
  it("contains errors and retries only the history read", async () => {
    const load = vi.fn().mockRejectedValueOnce(new Error("private-secret")).mockResolvedValue(resolverHistoryFixture());
    render(<ResolverHistoryPanel mode="live" load={load} />); await read();
    expect(screen.getByRole("alert")).toBeTruthy(); expect(screen.queryByText(/private-secret/)).toBeNull();
    await press("Try again"); expect(screen.getByText(/Answer returned/)).toBeTruthy();
    expect(load).toHaveBeenCalledTimes(2);
  });
  it("bounds a hanging request and ignores its late result", async () => {
    let resolve!: (value: ResolverHistory) => void, signal!: AbortSignal;
    const load = vi.fn((s: AbortSignal) => { signal = s; return new Promise<ResolverHistory>((r) => { resolve = r; }); });
    render(<ResolverHistoryPanel mode="live" load={load} />); await read();
    expect(load).toHaveBeenCalledTimes(1);
    act(() => vi.advanceTimersByTime(6000)); expect(signal.aborted).toBe(true);
    await act(async () => resolve(resolverHistoryFixture()));
    expect(screen.getByRole("alert")).toBeTruthy(); expect(screen.queryByText(/Answer returned/)).toBeNull();
  });
  it("aborts on demo transition, reads nothing in the demo, and reads afresh when live returns", async () => {
    let resolve!: (value: ResolverHistory) => void, signal!: AbortSignal;
    const load = vi.fn((s: AbortSignal) => { signal = s; return new Promise<ResolverHistory>((r) => { resolve = r; }); });
    const { rerender } = render(<ResolverHistoryPanel mode="live" load={load} />); await read();
    rerender(<ResolverHistoryPanel mode="demo" load={load} />); expect(signal.aborted).toBe(true);
    await act(async () => resolve(resolverHistoryFixture())); expect(screen.queryByRole("button")).toBeNull();
    expect(screen.getByText(/Synthetic demo: retained resolver history is not loaded/)).toBeTruthy();
    expect(load).toHaveBeenCalledTimes(1);
    rerender(<ResolverHistoryPanel mode="live" load={load} />); await read();
    expect(screen.getByText(/Reading saved DNS checks/)).toBeTruthy();
    expect(load).toHaveBeenCalledTimes(2);
  });
});
