import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";

import { resolverPoints } from "../quality/CheckCharts";
import { resolverHistoryFixture } from "../quality/resolver-history-fixtures.test-helper";
import { formatMs, tickLabel } from "./scale";
import { Sparkline } from "./Sparkline";
import { bucketEvents, StackedTimeBars } from "./StackedTimeBars";
import { TimeSeriesChart } from "./TimeSeriesChart";

afterEach(cleanup);
const t0 = Date.parse("2026-12-10T12:00:00Z");
const min = 60_000;

describe("chart regressions", () => {
  it("never print a sub-millisecond time or distinct ticks as zero", () => {
    expect(formatMs(0.04)).toBe("0.04 ms");
    expect(formatMs(2.345)).toBe("2.3 ms");
    expect(formatMs(123.4)).toBe("123 ms");
    expect([0.01, 0.02, 0.03, 0.04].map((t) => tickLabel(t, 0.01))).toEqual(["0.01", "0.02", "0.03", "0.04"]);
    expect([2.5, 5, 7.5].map((t) => tickLabel(t, 2.5))).toEqual(["2.5", "5.0", "7.5"]);
    expect(tickLabel(40, 20)).toBe("40");
  });

  it("bucket a zero-width window without throwing", () => {
    const buckets = bucketEvents([{ at: t0, series: "a" }], t0, t0, 24);
    expect(buckets).toHaveLength(24);
    expect(buckets[0]!.counts).toEqual({ a: 1 });
  });

  it("call hours before a bounded list's oldest item unknown, and the hour holding it a lower bound", () => {
    const buckets = bucketEvents([{ at: t0 + 150 * min, series: "new" }], t0, t0 + 180 * min, 3);
    render(<StackedTimeBars title="Changes per hour" windowLabel="last 3 hours" series={[{ key: "new", label: "First seen", slot: 1 }]} buckets={buckets} unknownBefore={t0 + 90 * min} />);
    const group = screen.getByRole("group");
    const live = () => document.querySelector("[aria-live]")!.textContent!;
    fireEvent.keyDown(group, { key: "Home" });
    expect(live()).toContain("Hour 1 of 3");
    expect(live()).toContain("Not in the list");
    expect(live()).not.toContain("0 first seen");
    fireEvent.keyDown(group, { key: "ArrowRight" });
    expect(live()).toContain("at least 0 first seen");
    fireEvent.keyDown(group, { key: "ArrowRight" });
    expect(live()).toContain("Hour 3 of 3");
    expect(live()).toContain(": 1 first seen");
    const cells = [...document.querySelectorAll("table tbody tr")].map((row) => row.lastElementChild!.textContent);
    expect(cells).toEqual(["Not in the list", "at least 0", "1"]);
  });

  it("keep a small stacked count visible under a tall one", () => {
    const buckets = [{ from: t0, to: t0 + 60 * min, counts: { a: 99, b: 1 } }];
    const { container } = render(<StackedTimeBars title="x" windowLabel="w" series={[{ key: "a", label: "A", slot: 1 }, { key: "b", label: "B", slot: 2 }]} buckets={buckets} />);
    const top = container.querySelector("svg.chart-svg path.chart-fill-2")!;
    expect(top.getAttribute("d")).not.toBe("");
  });

  it("announce each run with its position, so equal runs still speak", () => {
    const same = [{ at: t0, value: 2, detail: "ok" }, { at: t0, value: 2, detail: "ok" }];
    render(<TimeSeriesChart title="t" valueLabel="v" missingLabel="No time" points={same} from={t0} to={t0} windowLabel="w" />);
    const group = screen.getByRole("group");
    fireEvent.keyDown(group, { key: "ArrowRight" });
    const first = document.querySelector("[aria-live]")!.textContent;
    fireEvent.keyDown(group, { key: "ArrowRight" });
    expect(document.querySelector("[aria-live]")!.textContent).not.toBe(first);
    expect(document.querySelector("[aria-live]")!.textContent).toContain("Run 2 of 2");
  });

  it("dot a sparkline measurement that has no measured neighbor, and name its attention runs", () => {
    const { container } = render(<Sparkline label="Recent" valueLabel="Time" missingLabel="No time" attentionLabel="Some requests unanswered"
      points={[{ at: t0, value: 3, detail: "" }, { at: t0 + min, detail: "" }, { at: t0 + 2 * min, value: 4, mark: "attention", detail: "" }]} />);
    expect(container.querySelectorAll("circle.chart-dot")).toHaveLength(2);
    expect(screen.getByRole("img").getAttribute("aria-label")).toContain("1 some requests unanswered.");
  });

  it("chart a DNS run with no final record as no time, not as no reply", () => {
    const [point] = resolverPoints(resolverHistoryFixture("unknown").runs);
    expect(point!.value).toBeUndefined();
    expect(point!.detail).toBe("Outcome unknown");
  });

  it("measure a chart that first rendered empty once it has runs", () => {
    const { rerender } = render(<TimeSeriesChart title="t" valueLabel="v" missingLabel="No time" points={[]} from={t0} to={t0 + min} windowLabel="w" />);
    rerender(<TimeSeriesChart title="t" valueLabel="v" missingLabel="No time" points={[{ at: t0, value: 1, detail: "" }]} from={t0} to={t0 + min} windowLabel="w" />);
    expect(screen.getByRole("group")).toBeTruthy();
  });
});
