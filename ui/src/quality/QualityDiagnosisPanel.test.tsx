import { httpsDiagnosisFixture } from "./diagnosis-fixtures.test-helper";
import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { RefreshTick } from "../auto-read";
import { QualityDiagnosisPanel } from "./QualityDiagnosisPanel";
import type { DiagnosisConclusion, QualityDiagnosis } from "./quality-diagnosis";
import { diagnosisFixture } from "./diagnosis-fixtures.test-helper";
beforeEach(() => vi.useFakeTimers());
afterEach(() => { cleanup(); vi.useRealTimers(); vi.restoreAllMocks(); });
// The panel reads by itself when it appears; this lets that read settle.
async function read() { await act(async () => { await Promise.resolve(); }); }
it("reads by itself once, leads with the conclusion and preserves historical times without probes or focus polling", async () => {
  const load = vi.fn(async () => diagnosisFixture()); const { container } = render(<QualityDiagnosisPanel mode="live" load={load} />);
  await read(); expect(load).toHaveBeenCalledTimes(1);
  expect(screen.getByRole("heading", { level: 3, name: "Selected checks met their expectations" })).toBeTruthy(); expect(screen.getByText("NXDOMAIN")).toBeTruthy();
  expect(container.querySelector('time[datetime="2026-09-12T11:59:55Z"]')).toBeTruthy();
  expect(screen.getByText("Original comparison time")).toBeTruthy(); expect(screen.getByText("History read at")).toBeTruthy();
  act(() => { vi.advanceTimersByTime(120000); window.dispatchEvent(new Event("focus")); }); expect(load).toHaveBeenCalledTimes(1);
  expect(screen.queryByRole("button")).toBeNull();
  expect(screen.getByText(/it sends no probes, never replaces the original sample times, and grants no approval to repeat a check/)).toBeTruthy();
  expect(screen.getByText(/limited to 20 runs and 256 audit records/)).toBeTruthy();
});
it("reads again with the app's refresh, without clearing what is shown", async () => {
  let resolve!: (v: QualityDiagnosis) => void;
  const load = vi.fn<(signal: AbortSignal) => Promise<QualityDiagnosis>>().mockResolvedValueOnce(diagnosisFixture()).mockReturnValueOnce(new Promise((r) => { resolve = r; }));
  const { rerender } = render(<RefreshTick.Provider value={0}><QualityDiagnosisPanel mode="live" load={load} /></RefreshTick.Provider>);
  await read();
  rerender(<RefreshTick.Provider value={1}><QualityDiagnosisPanel mode="live" load={load} /></RefreshTick.Provider>);
  expect(load).toHaveBeenCalledTimes(2);
  expect(screen.getByText("Selected checks met their expectations")).toBeTruthy();
  await act(async () => resolve(diagnosisFixture("not-enrolled")));
  expect(screen.getByText("No network selected")).toBeTruthy();
  expect(screen.queryByText("Selected checks met their expectations")).toBeNull();
});
it("shows unknowns, context mismatches and cross-layer problems distinctly", async () => {
  for (const [conclusion, title] of [["not-enrolled", "No network selected"], ["history-incomplete", "History is incomplete"], ["latest-run-unmeasured", "Latest result cannot be compared"], ["observation-context-mismatch", "Checks came from different contexts"], ["icmp-misses-with-responses", "ICMP misses alongside other replies"], ["problems-across-selected-layers", "Several selected checks recorded problems"]] satisfies [DiagnosisConclusion, string][]) {
    render(<QualityDiagnosisPanel mode="live" load={async () => diagnosisFixture(conclusion)} />); await read(); expect(screen.getByText(title)).toBeTruthy();
    if (conclusion === "history-incomplete") expect(screen.getByRole("note").textContent).toContain("audit read limit");
    if (conclusion === "latest-run-unmeasured") expect(screen.getByText(/An older success has not been substituted/)).toBeTruthy(); cleanup();
  }
});
it("explains controller pauses, restarts and clock changes without a network verdict", async () => {
  for (const [conclusion, title] of [["controller-continuity-unknown", "Controller continuity is unknown"], ["controller-observation-gap", "The controller was not observing throughout these checks"], ["controller-clock-changed", "Saved times disagree with the controller's clock"]] satisfies [DiagnosisConclusion, string][]) {
    render(<QualityDiagnosisPanel mode="live" load={async () => diagnosisFixture(conclusion)} />); await read();
    expect(screen.getByText(title)).toBeTruthy(); expect(screen.getByText("Unknown — no supported comparison")).toBeTruthy();
    expect(screen.queryByText("Used in this comparison", { exact: false })).toBeNull();
    expect(screen.queryByText(/recorded no pause, restart or clock reset/)).toBeNull();
    expect(document.body.textContent).not.toMatch(/stamps show/);
    if (conclusion === "controller-observation-gap") expect(screen.getByRole("note").textContent).toBe("The controller recorded 3 gaps in its health checks, about 12 min in all, while these checks were taken.");
    else expect(screen.queryByRole("note")).toBeNull();
    cleanup();
  }
  for (const [gap, text] of [
    [{ kind: "paused", gap_count: 1, paused_ms: 7500 }, "The controller recorded no health check for about 8 s while these checks were taken."],
    [{ kind: "paused", gap_count: 2, paused_ms: 400 }, "The controller recorded 2 gaps in its health checks, about 400 ms in all, while these checks were taken."],
    [{ kind: "paused", gap_count: 9, paused_ms: 5400000 }, "The controller recorded 9 gaps in its health checks, about 1 h 30 min in all, while these checks were taken."],
    [{ kind: "restarted" }, "The controller restarted, or its clock was reset, between these checks, so they were not observed in one continuous controller run."],
  ] satisfies [NonNullable<QualityDiagnosis["controller_gap"]>, string][]) {
    const data = diagnosisFixture("controller-observation-gap"); data.controller_gap = gap;
    render(<QualityDiagnosisPanel mode="live" load={async () => data} />); await read();
    expect(screen.getByRole("note").textContent).toBe(text); cleanup();
  }
});
it("states what the controller's stamps showed only for a comparison", async () => {
  render(<QualityDiagnosisPanel mode="live" load={async () => diagnosisFixture()} />); await read();
  expect(screen.getByText("The controller recorded no pause, restart or clock reset between the earliest and latest stamped records of the compared checks. Pauses are recorded when more than six seconds pass between the controller's health ticks, so a shorter interruption may not be. Nothing is known about other times.")).toBeTruthy(); cleanup();
  for (const conclusion of ["latest-run-unmeasured", "controller-continuity-unknown"] satisfies DiagnosisConclusion[]) {
    render(<QualityDiagnosisPanel mode="live" load={async () => diagnosisFixture(conclusion)} />); await read();
    expect(screen.queryByText(/recorded no pause, restart or clock reset/)).toBeNull(); cleanup();
  }
});
it("contains errors and retries only the read", async () => {
  const load = vi.fn().mockRejectedValueOnce(new Error("private-secret")).mockResolvedValue(diagnosisFixture());
  render(<QualityDiagnosisPanel mode="live" load={load} />); await read(); expect(screen.getByRole("alert")).toBeTruthy(); expect(screen.queryByText(/private-secret/)).toBeNull();
  // No data-specific method note is shown while there is no comparison.
  expect(screen.queryByText(/History window:/)).toBeNull();
  await act(async () => fireEvent.click(screen.getByRole("button", { name: "Try again" })));
  expect(screen.getByText("Selected checks met their expectations")).toBeTruthy(); expect(load).toHaveBeenCalledTimes(2);
});
it("bounds a hanging read and ignores a late result", async () => {
  let resolve!: (v: QualityDiagnosis) => void, signal!: AbortSignal;
  const load = vi.fn((s: AbortSignal) => { signal = s; return new Promise<QualityDiagnosis>(r => { resolve = r; }); });
  render(<QualityDiagnosisPanel mode="live" load={load} />); await read(); expect(load).toHaveBeenCalledTimes(1);
  expect(screen.getByText("Reading the comparison of saved checks…")).toBeTruthy();
  act(() => vi.advanceTimersByTime(6000)); expect(signal.aborted).toBe(true); await act(async () => resolve(diagnosisFixture())); expect(screen.getByRole("alert")).toBeTruthy();
  expect(screen.queryByText("Selected checks met their expectations")).toBeNull();
});
it("aborts on demo transition, never loads live data in demo, and reads afresh when live returns", async () => {
  let resolve!: (v: QualityDiagnosis) => void, signal!: AbortSignal;
  const load = vi.fn((s: AbortSignal) => { signal = s; return new Promise<QualityDiagnosis>(r => { resolve = r; }); });
  const { rerender } = render(<QualityDiagnosisPanel mode="live" load={load} />); await read();
  rerender(<QualityDiagnosisPanel mode="demo" load={load} />); expect(signal.aborted).toBe(true); await act(async () => resolve(diagnosisFixture()));
  expect(screen.queryByRole("button")).toBeNull(); expect(screen.getByText(/Synthetic demo: historical diagnosis is not loaded/)).toBeTruthy();
  expect(load).toHaveBeenCalledTimes(1);
  rerender(<QualityDiagnosisPanel mode="live" load={load} />); await read();
  expect(screen.getByText("Reading the comparison of saved checks…")).toBeTruthy(); expect(load).toHaveBeenCalledTimes(2);
});

it("shows original HTTP status and expectation with separate execution and phase provenance", async () => {
 const v = httpsDiagnosisFixture(); const r = v.selected[2]!;
 r.execution_outcome = "failed"; r.https!.outcome = "failed";
 render(<QualityDiagnosisPanel mode="live" load={async () => v} />); await read();
 expect(screen.getByText("HTTP 503 response · matched expectation")).toBeTruthy();
 expect(screen.getByText(/Selected HTTPS check/)).toBeTruthy();
 expect(screen.getByText("Retained HTTPS records")).toBeTruthy();
 expect(screen.getByText("0 ms")).toBeTruthy();
 expect(screen.getByText(/failed · separate from the measured result/)).toBeTruthy();
 expect(screen.getByText(/not-sent does not rule out connection or TLS traffic/)).toBeTruthy();
 expect(screen.queryByRole("button", { name: /approve|run|enable/i })).toBeNull();
});
it("says which runs it compared", async () => {
  const oneShot = diagnosisFixture();
  const cycle: QualityDiagnosis = { ...diagnosisFixture(), basis: "automatic-cycle", cycle: { started_at: "2026-09-12T11:59:50Z", finished: true, gateway: "ran", resolver: "skipped" } };
  const unfinished: QualityDiagnosis = { ...diagnosisFixture("insufficient-evidence"), basis: "automatic-cycle", cycle: { started_at: "2026-09-12T11:59:50Z", finished: false, gateway: "unknown", resolver: "unknown" } };
  render(<QualityDiagnosisPanel mode="live" load={async () => oneShot} />);
  await read(); expect(screen.getByText(/latest check that a person approved\. Automatic checks are left out/)).toBeTruthy();
  cleanup();
  const { container } = render(<QualityDiagnosisPanel mode="live" load={async () => cycle} />);
  await read();
  expect(screen.getByText(/The automatic cycle that started at/)).toBeTruthy();
  expect(container.querySelector('time[datetime="2026-09-12T11:59:50Z"]')).toBeTruthy();
  expect(screen.getByText("Gateway: completed · DNS: did not complete")).toBeTruthy();
  cleanup();
  render(<QualityDiagnosisPanel mode="live" load={async () => unfinished} />);
  await read();
  expect(screen.getByText(/has not finished; its missing checks are unknown/)).toBeTruthy();
  expect(screen.queryByText("What the cycle ran")).toBeNull();
});
