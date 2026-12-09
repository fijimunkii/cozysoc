import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { RefreshTick } from "../auto-read";
import { HTTPSHistoryPanel } from "./HTTPSHistoryPanel";
import { type HTTPSHistory, type HTTPSEvidence } from "./https-history";
import { httpsHistoryFixture } from "./https-history-fixtures.test-helper";

beforeEach(() => vi.useFakeTimers());
afterEach(() => { cleanup(); vi.useRealTimers(); vi.restoreAllMocks(); });
// The panel reads by itself when it appears; this lets that read settle.
async function read() { await act(async () => { await Promise.resolve(); }); }
async function press(name: string) { await act(async () => fireEvent.click(screen.getByRole("button", { name }))); }
describe("retained history panel", () => {
  it("reads by itself once, keeps original times and never treats time passing or focus as a reason to read", async () => {
    const load = vi.fn(async () => httpsHistoryFixture());
    const { container } = render(<HTTPSHistoryPanel mode="live" load={load} />);
    await read();
    expect(load).toHaveBeenCalledTimes(1);
    expect(screen.getByRole("status").textContent).toContain("up to 20 shown");
    expect(container.querySelector('time[datetime="2026-09-12T11:59:56Z"]')).toBeTruthy();
    expect(screen.getByText(/0.000 ms/)).toBeTruthy();
    expect(screen.getByText(/Completed · separate from HTTP status/)).toBeTruthy();
    expect(container.querySelector("summary span")!.textContent).toMatch(/ · as expected · 0\.0 ms to header$/);
    act(() => { vi.advanceTimersByTime(120000); window.dispatchEvent(new Event("focus")); });
    expect(load).toHaveBeenCalledTimes(1);
    expect(screen.queryByRole("button", { name: /run|approve|enable|read|refresh/i })).toBeNull();
    expect(screen.getByText(/It never repeats a check and does not renew approval/)).toBeTruthy();
  });
  it("reads again with the app's refresh, without clearing what is shown", async () => {
    const second = httpsHistoryFixture(); second.runs = [];
    let resolve!: (value: HTTPSHistory) => void;
    const load = vi.fn<(signal: AbortSignal) => Promise<HTTPSHistory>>().mockResolvedValueOnce(httpsHistoryFixture()).mockReturnValueOnce(new Promise((r) => { resolve = r; }));
    const { rerender } = render(<RefreshTick.Provider value={0}><HTTPSHistoryPanel mode="live" load={load} /></RefreshTick.Provider>);
    await read();
    rerender(<RefreshTick.Provider value={1}><HTTPSHistoryPanel mode="live" load={load} /></RefreshTick.Provider>);
    expect(load).toHaveBeenCalledTimes(2);
    expect(screen.getByText(/HTTP 204 response/)).toBeTruthy();
    await act(async () => resolve(second));
    expect(screen.getByText(/No HTTPS checks are saved for this period/)).toBeTruthy();
  });
  it("keeps negative replies, incomplete and missing evidence distinct", async () => {
    for (const [evidence, title] of [["unknown", "Outcome unknown"], ["incomplete", "Incomplete exchange"], ["timeout", "Phase timed out"], ["redirect-response", "HTTP 301 response"], ["tls-failure", "TLS verification or handshake failed"]] satisfies [HTTPSEvidence, string][]) {
      const { container } = render(<HTTPSHistoryPanel mode="live" load={async () => httpsHistoryFixture(evidence)} />); await read();
      expect(screen.getByText(`HEAD · ${title}`)).toBeTruthy();
      const summary = container.querySelector("summary span")!.textContent!;
      if (evidence === "redirect-response") {
        expect(screen.getByText("Differed from the recorded expectation")).toBeTruthy();
        expect(summary).toContain(" · not the expected status");
      } else {
        // Only a received HTTP status puts a result on the summary line.
        expect(summary).not.toMatch(/expected| ms/);
      }
      expect(screen.queryByText(/ICMP reply loss/)).toBeNull(); cleanup();
    }
  });
  it("separates a received error status from failed execution and missing timing", async () => {
    const value = httpsHistoryFixture(); const run = value.runs[0]!;
    run.measurement!.status_code = 503; run.expectation_matched = false; run.outcome = "failed";
    render(<HTTPSHistoryPanel mode="live" load={async () => value} />); await read();
    expect(screen.getByText("HEAD · HTTP 503 response")).toBeTruthy();
    expect(screen.getByText("Failed · separate from HTTP status")).toBeTruthy();
    expect(screen.getByText("Differed from the recorded expectation")).toBeTruthy();
    cleanup();
    render(<HTTPSHistoryPanel mode="live" load={async () => httpsHistoryFixture("tls-failure")} />); await read();
    expect(screen.getByText(/HTTP request not sent; connection or TLS traffic may have occurred/)).toBeTruthy();
    expect(screen.queryByText(/0.000 ms/)).toBeNull();
  });
  it("explains empty and unenrolled history and both truncation limits", async () => {
    const value = httpsHistoryFixture(); value.runs = []; value.truncated = true; value.scan_truncated = true;
    render(<HTTPSHistoryPanel mode="live" load={async () => value} />); await read();
    // The read stopped at its record limit, so an empty list is not "none saved".
    expect(screen.queryByText(/No HTTPS checks are saved for this period/)).toBeNull();
    expect(screen.getByRole("note").textContent).toContain("20-run limit");
    expect(screen.getByRole("note").textContent).toContain("record read limit");
    cleanup();
    const empty = httpsHistoryFixture(); empty.runs = [];
    render(<HTTPSHistoryPanel mode="live" load={async () => empty} />); await read();
    expect(screen.getByText(/No HTTPS checks are saved for this period/)).toBeTruthy();
    cleanup();
    const unenrolled = httpsHistoryFixture(); unenrolled.runs = []; unenrolled.enrolled = false;
    render(<HTTPSHistoryPanel mode="live" load={async () => unenrolled} />); await read();
    expect(screen.getByText(/No network was enrolled/)).toBeTruthy();
    expect(screen.queryByText(/No HTTPS checks are saved for this period/)).toBeNull();
  });
  it("contains errors and retries only the history read", async () => {
    const load = vi.fn().mockRejectedValueOnce(new Error("private-secret")).mockResolvedValue(httpsHistoryFixture());
    render(<HTTPSHistoryPanel mode="live" load={load} />); await read();
    expect(screen.getByRole("alert")).toBeTruthy(); expect(screen.queryByText(/private-secret/)).toBeNull();
    await press("Try again"); expect(screen.getByText(/HTTP 204 response/)).toBeTruthy();
    expect(load).toHaveBeenCalledTimes(2);
  });
  it("bounds a hanging request and ignores its late result", async () => {
    let resolve!: (value: HTTPSHistory) => void, signal!: AbortSignal;
    const load = vi.fn((s: AbortSignal) => { signal = s; return new Promise<HTTPSHistory>((r) => { resolve = r; }); });
    render(<HTTPSHistoryPanel mode="live" load={load} />); await read();
    expect(load).toHaveBeenCalledTimes(1);
    act(() => vi.advanceTimersByTime(6000)); expect(signal.aborted).toBe(true);
    await act(async () => resolve(httpsHistoryFixture()));
    expect(screen.getByRole("alert")).toBeTruthy(); expect(screen.queryByText(/HTTP 204 response/)).toBeNull();
  });
  it("aborts on demo transition, reads nothing in the demo, and reads afresh when live returns", async () => {
    let resolve!: (value: HTTPSHistory) => void, signal!: AbortSignal;
    const load = vi.fn((s: AbortSignal) => { signal = s; return new Promise<HTTPSHistory>((r) => { resolve = r; }); });
    const { rerender } = render(<HTTPSHistoryPanel mode="live" load={load} />); await read();
    rerender(<HTTPSHistoryPanel mode="demo" load={load} />); expect(signal.aborted).toBe(true);
    await act(async () => resolve(httpsHistoryFixture())); expect(screen.queryByRole("button")).toBeNull();
    expect(screen.getByText(/Synthetic demo: retained HTTPS history is not loaded/)).toBeTruthy();
    expect(load).toHaveBeenCalledTimes(1);
    rerender(<HTTPSHistoryPanel mode="live" load={load} />); await read();
    expect(screen.getByText(/Reading saved HTTPS checks/)).toBeTruthy();
    expect(load).toHaveBeenCalledTimes(2);
  });
});
