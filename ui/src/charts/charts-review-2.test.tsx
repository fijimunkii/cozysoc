import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";

import { resolverPoints } from "../quality/CheckCharts";
import { resolverHistoryFixture } from "../quality/resolver-history-fixtures.test-helper";
import { tickLabel } from "./scale";
import { bucketEvents, StackedTimeBars } from "./StackedTimeBars";
import { TimeSeriesChart, type SeriesPoint } from "./TimeSeriesChart";

afterEach(cleanup);
const t0 = Date.parse("2026-12-10T12:00:00Z");
const min = 60_000;
const live = () => document.querySelector("[aria-live]")!.textContent!;

describe("chart regressions, second round", () => {
  it("count an hour that starts at a bounded list's cutoff only as a lower bound", () => {
    const buckets = bucketEvents([{ at: t0 + 60 * min, series: "new" }], t0, t0 + 120 * min, 2);
    render(<StackedTimeBars title="c" windowLabel="w" series={[{ key: "new", label: "First seen", slot: 1 }, { key: "moved", label: "Address changed", slot: 2 }]} buckets={buckets} unknownBefore={t0 + 60 * min} />);
    fireEvent.keyDown(screen.getByRole("group"), { key: "End" });
    expect(live()).toContain("at least 1 first seen, at least 0 address changed");
  });

  it("say how a DNS run ended when it did not complete, and mark an error reply", () => {
    const blocked = resolverHistoryFixture("not-measured");
    blocked.runs[0]!.outcome = "blocked";
    expect(resolverPoints(blocked.runs)[0]!.detail).toContain("Blocked before execution");
    const formerr = resolverPoints(resolverHistoryFixture("format-error").runs)[0]!;
    expect(formerr.detail).toBe("Format error");
    expect(formerr.mark).toBe("attention");
    expect(resolverPoints(resolverHistoryFixture("answer").runs)[0]!.mark).toBeUndefined();
  });

  it("drop the selection when the runs are read again", () => {
    const first: SeriesPoint[] = [{ at: t0, value: 1, detail: "a" }, { at: t0 + min, value: 2, detail: "b" }];
    const { rerender } = render(<TimeSeriesChart title="t" valueLabel="v" missingLabel="No time" points={first} from={t0} to={t0 + min} windowLabel="w" />);
    fireEvent.keyDown(screen.getByRole("group"), { key: "End" });
    expect(live()).toContain("Run 2 of 2");
    rerender(<TimeSeriesChart title="t" valueLabel="v" missingLabel="No time" points={[...first.slice(1), { at: t0 + 2 * min, value: 3, detail: "c" }]} from={t0} to={t0 + 2 * min} windowLabel="w" />);
    expect(live()).toBe("");
  });

  it("print tiny distinct ticks distinctly", () => {
    expect(tickLabel(0.00000025, 0.00000025)).not.toBe(tickLabel(0.0000005, 0.00000025));
    expect(Number(tickLabel(0.00000025, 0.00000025))).toBeGreaterThan(0);
  });
});

describe("chart regressions, third round", () => {
  it("treat a cutoff at the window's end as a lower bound on the last hour, and one at its start as a warning", () => {
    const buckets = bucketEvents([{ at: t0 + 120 * min, series: "new" }], t0, t0 + 120 * min, 2);
    render(<StackedTimeBars title="c" windowLabel="w" series={[{ key: "new", label: "First seen", slot: 1 }]} buckets={buckets} unknownBefore={t0 + 120 * min} />);
    fireEvent.keyDown(screen.getByRole("group"), { key: "End" });
    expect(live()).toContain("at least 1 first seen");
    cleanup();
    render(<StackedTimeBars title="c" windowLabel="w" series={[{ key: "new", label: "First seen", slot: 1 }]} buckets={buckets} unknownBefore={t0} />);
    expect(screen.getByRole("group").getAttribute("aria-label")).toContain("the list may be incomplete");
  });
});
