import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { RefreshTick, TabReturns } from "../auto-read";
import { GatewayHistoryPanel } from "./GatewayHistoryPanel";
import { type GatewayHistory, type HistoryEvidence } from "./gateway-history";
import { historyFixture } from "./history-fixtures.test-helper";

beforeEach(() => vi.useFakeTimers());
afterEach(() => { cleanup(); vi.useRealTimers(); vi.restoreAllMocks(); vi.unstubAllGlobals(); });
// The panel reads by itself when it appears; this lets that read settle.
async function read() { await act(async () => { await Promise.resolve(); }); }
async function press(name: string) { await act(async () => fireEvent.click(screen.getByRole("button", { name }))); }
describe("retained history panel", () => {
  it("keeps a canceled run in view even when its sample answered fully", async () => {
    const data = historyFixture();
    data.runs = [{ ...data.runs[0]!, outcome: "canceled" }];
    render(<GatewayHistoryPanel mode="live" load={vi.fn(async () => data)} />); await read();
    expect(screen.getByRole("heading", { name: "1 check needs a look" })).toBeTruthy();
    expect(document.querySelector(".history-summary")!.textContent).toMatch(/^0 of 1 answered all three requests/);
  });
  it("says who approved each run", async () => {
    const data = historyFixture(); data.runs.push({ ...data.runs[0]!, run_id: "b".repeat(32), approval: "automatic" });
    render(<GatewayHistoryPanel mode="live" load={vi.fn(async () => data)} />); await read();
    expect(screen.getByText("One-shot check, approved by a person in Terminal or the browser")).toBeTruthy();
    expect(screen.getByText("Automatic check, under your standing approval of automatic checks")).toBeTruthy();
    expect(screen.getAllByText(/· Automatic$/)).toHaveLength(1);
  });
  it("reads by itself once, keeps original times and never treats time passing or focus as a reason to read", async () => {
    const load = vi.fn(async () => historyFixture());
    const { container } = render(<GatewayHistoryPanel mode="live" load={load} />);
    await read();
    expect(load).toHaveBeenCalledTimes(1);
    expect(screen.getByRole("status").textContent).toContain("up to 20 shown");
    expect(container.querySelector('time[datetime="2026-09-12T11:59:56Z"]')).toBeTruthy();
    expect(screen.getByText("0.000 ms")).toBeTruthy();
    expect(screen.getByText(/Completed · separate from connectivity/)).toBeTruthy();
    act(() => { vi.advanceTimersByTime(120000); window.dispatchEvent(new Event("focus")); });
    expect(load).toHaveBeenCalledTimes(1);
    expect(screen.queryByRole("button", { name: /run|approve|enable|read|refresh/i })).toBeNull();
    expect(screen.getByText(/It never repeats a check and does not renew approval/)).toBeTruthy();
  });
  it("reads again with the app's refresh, without clearing what is shown", async () => {
    const second = historyFixture(); second.runs = [];
    let resolve!: (value: GatewayHistory) => void;
    const load = vi.fn<(signal: AbortSignal) => Promise<GatewayHistory>>().mockResolvedValueOnce(historyFixture()).mockReturnValueOnce(new Promise((r) => { resolve = r; }));
    const { rerender } = render(<RefreshTick.Provider value={0}><GatewayHistoryPanel mode="live" load={load} /></RefreshTick.Provider>);
    await read();
    rerender(<RefreshTick.Provider value={1}><GatewayHistoryPanel mode="live" load={load} /></RefreshTick.Provider>);
    expect(load).toHaveBeenCalledTimes(2);
    expect(screen.getByText(/All three requests answered/, { selector: "strong" })).toBeTruthy();
    await act(async () => resolve(second));
    expect(screen.getByText(/No gateway checks are saved for this period/)).toBeTruthy();
  });
  it("previews the exact local export and saves the preview as reviewed, even after the list refreshes", async () => {
    const first = historyFixture(); first.truncated = true;
    const second = historyFixture(); second.runs = [];
    const load = vi.fn().mockResolvedValueOnce(first).mockResolvedValueOnce(second);
    const createObjectURL = vi.fn(() => "blob:local-export");
    const revokeObjectURL = vi.fn();
    vi.stubGlobal("URL", class ExportURL extends URL {
      static createObjectURL = createObjectURL;
      static revokeObjectURL = revokeObjectURL;
    });
    const click = vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(() => undefined);
    const { rerender } = render(<RefreshTick.Provider value={0}><GatewayHistoryPanel mode="live" load={load} /></RefreshTick.Provider>);
    expect(screen.queryByRole("button", { name: "Review gateway history JSON" })).toBeNull();
    await read();
    fireEvent.click(screen.getByRole("button", { name: "Review gateway history JSON" }));
    const preview = screen.getByLabelText("gateway history JSON preview").textContent!;
    expect(JSON.parse(preview)).toEqual({ format: "cozysoc-gateway-history", version: 1, snapshot: first });
    expect(screen.queryByText(/has refreshed since this preview/)).toBeNull();
    rerender(<RefreshTick.Provider value={1}><GatewayHistoryPanel mode="live" load={load} /></RefreshTick.Provider>);
    await read();
    expect(load).toHaveBeenCalledTimes(2);
    expect(screen.getByText(/has refreshed since this preview/)).toBeTruthy();
    expect(screen.getByLabelText("gateway history JSON preview").textContent).toBe(preview);
    fireEvent.click(screen.getByRole("button", { name: "Save gateway history JSON" }));
    expect(load).toHaveBeenCalledTimes(2);
    expect(click).toHaveBeenCalledTimes(1);
    expect(await (createObjectURL.mock.calls[0] as unknown as [Blob])[0].text()).toBe(preview);
    fireEvent.click(screen.getByRole("button", { name: "Review gateway history JSON" }));
    expect(JSON.parse(screen.getByLabelText("gateway history JSON preview").textContent!)).toEqual({ format: "cozysoc-gateway-history", version: 1, snapshot: second });
    expect(screen.queryByText(/has refreshed since this preview/)).toBeNull();
  });
  it("offers no export review while the list is being read again", async () => {
    let resolve!: (value: GatewayHistory) => void;
    const load = vi.fn<(signal: AbortSignal) => Promise<GatewayHistory>>().mockResolvedValueOnce(historyFixture()).mockReturnValueOnce(new Promise((r) => { resolve = r; }));
    const tree = (tick: number) => <RefreshTick.Provider value={tick}><GatewayHistoryPanel mode="live" load={load} /></RefreshTick.Provider>;
    const { rerender } = render(tree(0));
    await read();
    const review = () => screen.getByRole("button", { name: "Review gateway history JSON" }) as HTMLButtonElement;
    expect(review().disabled).toBe(false);
    rerender(tree(1));
    expect(review().disabled).toBe(true);
    await act(async () => resolve(historyFixture()));
    expect(review().disabled).toBe(false);
  });

  it("asks for the export to be reviewed again after the tab was away", async () => {
    const load = async () => historyFixture();
    const tree = (returns: number) => <TabReturns.Provider value={returns}><GatewayHistoryPanel mode="live" load={load} /></TabReturns.Provider>;
    const { rerender } = render(tree(0));
    await read();
    fireEvent.click(screen.getByRole("button", { name: "Review gateway history JSON" }));
    expect(screen.getByRole("button", { name: "Save gateway history JSON" })).toBeTruthy();
    rerender(tree(1));
    expect(screen.queryByRole("button", { name: "Save gateway history JSON" })).toBeNull();
    expect(screen.queryByLabelText("gateway history JSON preview")).toBeNull();
    expect(screen.getByRole("button", { name: "Review gateway history JSON" })).toBeTruthy();
  });
  it("keeps no replies, incomplete, missing and legacy evidence distinct", async () => {
    for (const [evidence, title] of [
      ["missing-terminal", "Outcome unknown"], ["execution-only", "Execution record only"], ["no-measurement", "No usable measurement"],
      ["incomplete", "Incomplete sample"], ["no-replies", "No requests answered"], ["some-replies", "Some requests answered"],
    ] satisfies [HistoryEvidence, string][]) {
      render(<GatewayHistoryPanel mode="live" load={async () => historyFixture(evidence)} />); await read();
      expect(screen.getByText(`192.168.50.1 · ${title}`)).toBeTruthy();
      if (["missing-terminal", "execution-only", "no-measurement", "incomplete"].includes(evidence)) expect(screen.queryByText("ICMP reply loss at sample time")).toBeNull();
      if (evidence === "incomplete") expect(screen.getByText(/Unsent requests are not timeouts/)).toBeTruthy();
      if (evidence === "no-replies") {
        expect(screen.getByText(/One target's silence does not prove an internet outage/)).toBeTruthy();
        expect(screen.getByText("Unknown", { selector: "dd" })).toBeTruthy();
      }
      cleanup();
    }
  });
  it("explains empty and unenrolled history and both truncation limits", async () => {
    const value = historyFixture(); value.runs = []; value.truncated = true; value.scan_truncated = true;
    render(<GatewayHistoryPanel mode="live" load={async () => value} />); await read();
    // The read stopped at its record limit, so an empty list is not "none saved".
    expect(screen.queryByText(/No gateway checks are saved for this period/)).toBeNull();
    expect(screen.getByRole("note").textContent).toContain("20-run limit");
    expect(screen.getByRole("note").textContent).toContain("record read limit");
    cleanup();
    const empty = historyFixture(); empty.runs = [];
    render(<GatewayHistoryPanel mode="live" load={async () => empty} />); await read();
    expect(screen.getByText(/No gateway checks are saved for this period/)).toBeTruthy();
    cleanup();
    const unenrolled = historyFixture(); unenrolled.runs = []; unenrolled.enrolled = false;
    render(<GatewayHistoryPanel mode="live" load={async () => unenrolled} />); await read();
    expect(screen.getByText(/No network was enrolled/)).toBeTruthy();
    expect(screen.queryByText(/No gateway checks are saved for this period/)).toBeNull();
  });
  it("contains errors and retries only the history read", async () => {
    const load = vi.fn().mockRejectedValueOnce(new Error("private-secret")).mockResolvedValue(historyFixture());
    render(<GatewayHistoryPanel mode="live" load={load} />); await read();
    expect(screen.getByRole("alert")).toBeTruthy(); expect(screen.queryByText(/private-secret/)).toBeNull();
    await press("Try again"); expect(screen.getByText(/All three requests answered/, { selector: "strong" })).toBeTruthy();
    expect(load).toHaveBeenCalledTimes(2);
  });
  it("bounds a hanging request and ignores its late result", async () => {
    let resolve!: (value: GatewayHistory) => void, signal!: AbortSignal;
    const load = vi.fn((s: AbortSignal) => { signal = s; return new Promise<GatewayHistory>((r) => { resolve = r; }); });
    render(<GatewayHistoryPanel mode="live" load={load} />); await read();
    expect(load).toHaveBeenCalledTimes(1);
    act(() => vi.advanceTimersByTime(6000)); expect(signal.aborted).toBe(true);
    await act(async () => resolve(historyFixture()));
    expect(screen.getByRole("alert")).toBeTruthy(); expect(screen.queryByText(/All three requests answered/)).toBeNull();
  });
  it("aborts on demo transition, reads nothing in the demo, and reads afresh when live returns", async () => {
    let resolve!: (value: GatewayHistory) => void, signal!: AbortSignal;
    const load = vi.fn((s: AbortSignal) => { signal = s; return new Promise<GatewayHistory>((r) => { resolve = r; }); });
    const { rerender } = render(<GatewayHistoryPanel mode="live" load={load} />); await read();
    rerender(<GatewayHistoryPanel mode="demo" load={load} />); expect(signal.aborted).toBe(true);
    await act(async () => resolve(historyFixture())); expect(screen.queryByRole("button")).toBeNull();
    expect(screen.getByText(/Synthetic demo: retained gateway history is not loaded/)).toBeTruthy();
    expect(load).toHaveBeenCalledTimes(1);
    rerender(<GatewayHistoryPanel mode="live" load={load} />); await read();
    expect(screen.getByText(/Reading saved gateway checks/)).toBeTruthy();
    expect(load).toHaveBeenCalledTimes(2);
  });
});
