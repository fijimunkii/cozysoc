import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";

import { GatewayChart, gatewayPoints } from "../quality/CheckCharts";
import { historyFixture } from "../quality/history-fixtures.test-helper";
import { linear, niceTicks, timeTicks } from "./scale";
import { Sparkline } from "./Sparkline";
import { bucketEvents, StackedTimeBars } from "./StackedTimeBars";
import { describeSeries, TimeSeriesChart, type SeriesPoint } from "./TimeSeriesChart";

afterEach(cleanup);

const t0 = Date.parse("2026-12-10T12:00:00Z");
const min = 60_000;

describe("scales", () => {
  it("map linearly and survive a zero-width domain", () => {
    expect(linear([0, 10], [0, 100])(5)).toBe(50);
    expect(linear([3, 3], [0, 100])(3)).toBe(50);
  });
  it("round a value axis up to clean ticks from zero", () => {
    expect(niceTicks(7.3)).toEqual({ max: 8, ticks: [0, 2, 4, 6, 8] });
    expect(niceTicks(0.42).max).toBeCloseTo(0.6);
    expect(niceTicks(0)).toEqual({ max: 1, ticks: [0, 0.5, 1] });
    expect(niceTicks(Number.NaN).max).toBe(1);
  });
  it("puts time ticks on round local steps inside the window", () => {
    const ticks = timeTicks(t0 + 7 * min, t0 + 5 * 60 * min, 5);
    expect(ticks.length).toBeGreaterThan(1);
    expect(ticks.length).toBeLessThanOrEqual(5);
    for (const t of ticks) {
      expect(t).toBeGreaterThanOrEqual(t0 + 7 * min);
      expect(new Date(t).getMinutes()).toBe(0);
    }
  });
});

const points: SeriesPoint[] = [
  { at: t0, value: 2.1, detail: "All answered" },
  { at: t0 + 15 * min, value: 2.4, detail: "All answered" },
  { at: t0 + 30 * min, detail: "No requests answered" },
  { at: t0 + 45 * min, value: 9.8, mark: "attention", detail: "Some answered" },
  { at: t0 + 60 * min, value: 2.2, detail: "All answered" },
];

describe("time series chart", () => {
  it("breaks the line at a run with no value and marks it below instead of at zero", () => {
    const { container } = render(<TimeSeriesChart title="Round-trip time" valueLabel="Round-trip time" missingLabel="No time" points={points} from={t0} to={t0 + 60 * min} windowLabel="last hour" />);
    expect(container.querySelectorAll("svg.chart-svg path.chart-line")).toHaveLength(2);
    expect(container.querySelectorAll("svg.chart-svg path.chart-mark-missing")).toHaveLength(1);
    expect(container.querySelectorAll("svg.chart-svg path.chart-mark-attention")).toHaveLength(1);
    expect(screen.getByText("No time, not drawn as zero")).toBeTruthy();
    // The table view lists every run, the one without a value as such.
    const rows = container.querySelectorAll("table tbody tr");
    expect(rows).toHaveLength(5);
    expect(rows[2]!.textContent).toContain("No time");
    expect(rows[2]!.textContent).not.toContain("0 ms");
  });
  it("summarizes the runs for assistive technology and reads one run per arrow key", () => {
    render(<TimeSeriesChart title="Round-trip time" valueLabel="Round-trip time" missingLabel="No time" points={points} from={t0} to={t0 + 60 * min} windowLabel="last hour" />);
    const group = screen.getByRole("group");
    expect(group.getAttribute("aria-label")).toContain("last hour: 5 runs. Round-trip time from 2.1 ms to 9.8 ms, median 2.3 ms. 1 no time. 1 needs a look.");
    fireEvent.keyDown(group, { key: "ArrowRight" });
    expect(document.querySelector("[aria-live]")!.textContent).toContain("2.1 ms");
    fireEvent.keyDown(group, { key: "End" });
    expect(document.querySelector("[aria-live]")!.textContent).toContain("2.2 ms");
    fireEvent.keyDown(group, { key: "ArrowLeft" });
    fireEvent.keyDown(group, { key: "ArrowLeft" });
    expect(document.querySelector("[aria-live]")!.textContent).toContain("No time");
    fireEvent.keyDown(group, { key: "Escape" });
    expect(document.querySelector("[aria-live]")!.textContent).toBe("");
  });
  it("says so when there is nothing to chart", () => {
    render(<TimeSeriesChart title="DNS" valueLabel="Response time" missingLabel="No reply" points={[]} from={t0} to={t0 + min} windowLabel="today" />);
    expect(screen.getByText("Nothing to chart in this window.")).toBeTruthy();
    expect(screen.queryByRole("group")).toBeNull();
  });
  it("describes a window with no measured value without inventing one", () => {
    expect(describeSeries([{ at: t0, detail: "x" }], "Time", "No reply", "Needs a look", "today")).toBe("today: 1 run. 1 no reply.");
  });
});

describe("gateway runs", () => {
  it("chart only a complete sample's mean time; no replies is no value, not zero", () => {
    const [all] = gatewayPoints(historyFixture().runs);
    expect(all!.value).toBeDefined();
    const [none] = gatewayPoints(historyFixture("no-replies").runs);
    expect(none!.value).toBeUndefined();
    const [some] = gatewayPoints(historyFixture("some-replies").runs);
    expect(some!.mark).toBe(some!.value === undefined ? undefined : "attention");
  });
});

describe("stacked bars", () => {
  it("bucket events by hour and series, leaving out events outside the window", () => {
    const buckets = bucketEvents([{ at: t0 + 5 * min, series: "a" }, { at: t0 + 6 * min, series: "a" }, { at: t0 + 70 * min, series: "b" }, { at: t0 - min, series: "a" }], t0, t0 + 120 * min, 2);
    expect(buckets.map((b) => b.counts)).toEqual([{ a: 2 }, { b: 1 }]);
  });
  it("shade the hours a bounded list does not cover, and summarize the totals", () => {
    const buckets = bucketEvents([{ at: t0 + 600 * min, series: "new" }], t0, t0 + 24 * 60 * min, 24);
    const { container } = render(<StackedTimeBars title="Changes per hour" windowLabel="last 24 hours" series={[{ key: "new", label: "First seen", slot: 1 }, { key: "moved", label: "Address changed", slot: 2 }]}
      buckets={buckets} unknownBefore={t0 + 500 * min} />);
    expect(container.querySelector("svg.chart-svg rect.chart-unknown")).not.toBeNull();
    expect(screen.getByRole("group").getAttribute("aria-label")).toContain("last 24 hours: 1 first seen, 0 address changed. Up to");
    expect(container.querySelectorAll("svg.chart-svg path.chart-fill-1")).toHaveLength(1);
    expect(container.querySelectorAll("table tbody tr")).toHaveLength(24);
  });
});

describe("sparkline", () => {
  it("needs two runs, and is one image with a summary", () => {
    const { container, rerender } = render(<Sparkline points={points.slice(0, 1)} label="Recent" valueLabel="Time" missingLabel="No time" />);
    expect(container.firstChild).toBeNull();
    rerender(<Sparkline points={points} label="Recent" valueLabel="Time" missingLabel="No time" />);
    expect(screen.getByRole("img").getAttribute("aria-label")).toContain("Recent: 5 runs.");
    expect(container.querySelectorAll("path.chart-mark-missing")).toHaveLength(1);
  });
});

describe("GatewayChart title", () => {
  it("calls the automatic checks' address the router, and keeps a one-off check's address", () => {
    const history = historyFixture();
    const automatic = { ...history, runs: history.runs.map((run) => ({ ...run, approval: "automatic" as const })) };
    render(<GatewayChart data={automatic} />);
    expect(screen.getAllByText("Round-trip time to your router").length).toBeGreaterThan(0);
    cleanup();
    const oneShot = { ...history, runs: history.runs.map((run) => ({ ...run, approval: "one-shot" as const })) };
    render(<GatewayChart data={oneShot} />);
    expect(screen.getAllByText(`Round-trip time to ${history.runs[0]!.target}`).length).toBeGreaterThan(0);
  });
});
