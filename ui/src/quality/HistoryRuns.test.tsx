import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import { HistoryRuns } from "./HistoryRuns";

afterEach(cleanup);
type Run = { run_id: string; ok: boolean; ms?: number; at: string };
const runs: Run[] = [
  { run_id: "r4", ok: true, ms: 10, at: "2026-12-09T16:00:00Z" },
  { run_id: "r3", ok: false, at: "2026-12-09T15:45:00Z" },
  { run_id: "r2", ok: true, ms: 30, at: "2026-12-09T15:30:00Z" },
  { run_id: "r1", ok: true, ms: 20, at: "2026-12-09T15:15:00Z" },
];
const show = (list: Run[]) => render(<HistoryRuns runs={list} kind="check" usualLabel="answered" usual={(r) => r.ok} millis={(r) => r.ms}
  startedAt={(r) => r.at} render={(r) => <span>{r.run_id}</span>} />);

describe("HistoryRuns", () => {
  it("summarizes, lists unusual runs in view and folds each usual run once", () => {
    const { container } = show(runs);
    expect(container.querySelector(".history-summary")!.textContent).toMatch(/^3 of 4 answered · median 20\.0 ms · newest .*2026/);
    expect(screen.getByRole("heading", { name: "1 check needs a look" })).toBeTruthy();
    expect(screen.getAllByText("r3")).toHaveLength(1);
    const fold = container.querySelector("details")!;
    expect(fold.open).toBe(false);
    expect(fold.textContent).toContain("3 checks that answered");
    expect([...fold.querySelectorAll("li")].map((li) => li.textContent)).toEqual(["r4", "r2", "r1"]);
    expect(fold.textContent).not.toContain("r3");
  });
  it("leaves out the fold, the median and the heading when there is nothing to put in them", () => {
    const { container } = show([{ run_id: "x", ok: false, at: "2026-12-09T16:00:00Z" }]);
    expect(container.querySelector(".history-summary")!.textContent).not.toContain("median");
    expect(container.querySelector("details")).toBeNull();
    cleanup();
    show([]);
    expect(document.body.textContent).toBe("");
  });
});
