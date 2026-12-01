import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";

import { formatPauseDuration, ObservationPauseNotice } from "./ObservationPauseNotice";
import type { ControllerPauses } from "./pauses";

afterEach(cleanup);

// One gap: no health check was recorded between the two times.
const single: ControllerPauses = { recorded_since: "2026-09-10T08:00:00Z", gap_count: 1, last_pause: { started_at: "2026-09-10T10:00:00Z", ended_at: "2026-09-10T17:12:00Z", gap_count: 1, paused_ms: 25_920_000 } };
const singleTitle = "Cozy SOC recorded none of its regular health checks for about 7 hours 12 minutes";
// One sleep as the controller records it: eight gaps over 94 minutes, with 80
// minutes inside the gaps and checks recorded between them.
const grouped: ControllerPauses = { recorded_since: "2026-09-10T08:00:00Z", gap_count: 8, last_pause: { started_at: "2026-09-10T10:00:00Z", ended_at: "2026-09-10T11:34:00Z", gap_count: 8, paused_ms: 4_800_000 } };
const groupedTitle = "Cozy SOC recorded 8 gaps in its regular health checks, about 1 hour 20 minutes in all";
// What the controller reports once it has dropped a gap: all 1,024 kept gaps
// in one pause, marked truncated, with 1,025 recorded in all. Each gap here is
// seven seconds with two seconds of recorded checks between neighbours.
const truncated: ControllerPauses = { recorded_since: "2026-09-10T08:00:00Z", gap_count: 1025, last_pause: { started_at: "2026-09-10T10:00:00Z", ended_at: "2026-09-10T12:33:34Z", gap_count: 1024, paused_ms: 7_168_000, truncated: true } };
// Nothing the record cannot establish is stated as fact: not a cause, not that
// the check did not run or stopped, and nothing about the network.
const overClaims = /nothing is known|outage|offline|internet|safe|protected|secure|quiet|no activity|was asleep|probably|did not run|stopped|paused|suspended|usual|do not cover|whole period|was not running/i;
const failedRead = "could not read its controller's record of gaps in its health checks";

describe("ObservationPauseNotice", () => {
  it("states one gap as a period with no recorded health check and leaves the cause open", () => {
    const { container } = render(<ObservationPauseNotice pauses={single} />);
    const region = screen.getByRole("region", { name: singleTitle });
    const text = region.textContent ?? "";
    expect(text).toContain("Cozy SOC's controller records a health check every few seconds. It recorded none between ");
    expect(text).toContain(", about 7 hours 12 minutes.");
    expect(region.querySelector('time[datetime="2026-09-10T10:00:00Z"]')).toBeTruthy();
    expect(region.querySelector('time[datetime="2026-09-10T17:12:00Z"]')).toBeTruthy();
    expect(text).not.toContain("between the gaps");
    expect(text).not.toContain("in all");
    // The cause is not known; sleep is named as one cause among others.
    expect(text).toContain("The record does not say why. A sleeping computer is one cause; others are the controller being held up, or being unable to read its clock.");
    expect(text).toContain("Cozy SOC may have missed activity in this period, so a device or change that came and went then may be absent from what it shows.");
    expect(text).toContain("not a measurement of your network, and some evidence may still have been recorded during it");
    expect(text).not.toMatch(overClaims);
    // The limits of the record.
    expect(text).toContain("Recorded by the running controller since ");
    expect(region.querySelector('time[datetime="2026-09-10T08:00:00Z"]')).toBeTruthy();
    expect(text).toContain("The record starts again whenever the controller restarts or finds its clock reset or not advancing, so gaps from before that are not in it.");
    expect(text).toContain("Times are shown on this computer's current clock and move if that clock is changed.");
    expect(text).not.toContain("may have started earlier");
    expect(text).not.toContain("Since then it has recorded");
    // A persistent fact, not an interruption.
    expect(container.querySelector('[role="alert"]')).toBeNull();
    // The status region exists but says nothing while the read succeeds.
    expect(screen.getByRole("status").textContent).toBe("");
  });

  it("states several gaps with their total and that checks were recorded between them", () => {
    render(<ObservationPauseNotice pauses={grouped} />);
    const region = screen.getByRole("region", { name: groupedTitle });
    const text = region.textContent ?? "";
    expect(text).toContain(" it recorded 8 gaps in those checks, about 1 hour 20 minutes in all. Health checks were recorded between the gaps.");
    expect(region.querySelector('time[datetime="2026-09-10T10:00:00Z"]')).toBeTruthy();
    expect(region.querySelector('time[datetime="2026-09-10T11:34:00Z"]')).toBeTruthy();
    // The 94-minute span is never given as time without a check.
    expect(text).not.toContain("1 hour 34 minutes");
    expect(text).not.toContain("recorded none");
    expect(text).toContain("The record does not say why.");
    expect(text).toContain("Cozy SOC may have missed activity in this period");
    expect(text).not.toMatch(overClaims);
  });

  it("gives the total number of gaps only when it exceeds the ones shown", () => {
    render(<ObservationPauseNotice pauses={{ ...grouped, gap_count: 12 }} />);
    expect(screen.getByRole("region").textContent).toContain("Since then it has recorded 12 gaps in all; 4 of them came before these.");
    cleanup();
    render(<ObservationPauseNotice pauses={{ ...single, gap_count: 2 }} />);
    expect(screen.getByRole("region").textContent).toContain("Since then it has recorded 2 gaps in all; 1 of them came before this one.");
    cleanup();
    render(<ObservationPauseNotice pauses={grouped} />);
    expect(screen.getByRole("region").textContent).not.toContain("Since then it has recorded");
  });

  it("does not place dropped gaps before a truncated pause", () => {
    render(<ObservationPauseNotice pauses={truncated} />);
    const region = screen.getByRole("region", { name: "Cozy SOC recorded 1024 gaps in its regular health checks, about 1 hour 59 minutes in all" });
    const text = region.textContent ?? "";
    // The one gap the controller dropped may belong to this period.
    expect(text).toContain("Since then it has recorded 1025 gaps in all. The controller keeps only its most recent gaps and had dropped older ones, so this period may have started earlier and some of the other gaps may belong to it.");
    expect(text).not.toMatch(/came before|of them/);
    expect(text).not.toMatch(overClaims);
  });

  it("claims nothing when no gap was recorded or no live read applies", () => {
    const none = render(<ObservationPauseNotice pauses={{ recorded_since: "2026-09-10T08:00:00Z", gap_count: 0 }} />);
    expect(none.container.textContent).toBe("");
    cleanup();
    const absent = render(<ObservationPauseNotice pauses={undefined} />);
    expect(absent.container.textContent).toBe("");
    // The empty status region is there before any read has answered.
    expect(screen.getByRole("status").textContent).toBe("");
    expect(screen.queryByRole("region")).toBeNull();
  });

  it("announces a failed read in a status region that was on the page before the read answered", () => {
    // First load or recovery: no read applies yet, then the read fails.
    const { rerender } = render(<ObservationPauseNotice pauses={undefined} />);
    const status = screen.getByRole("status");
    expect(status.textContent).toBe("");
    rerender(<ObservationPauseNotice pauses={null} />);
    expect(screen.getByRole("status")).toBe(status);
    expect(status.textContent).toContain(failedRead);
    expect(status.textContent).toContain("Do not take that as continuous observation");
    expect(status.textContent).not.toMatch(overClaims);
    expect(screen.queryByRole("region")).toBeNull();
    expect(screen.queryByRole("alert")).toBeNull();

    // A later read that succeeds empties the same region, and one that fails
    // after a gap was shown fills it again.
    rerender(<ObservationPauseNotice pauses={grouped} />);
    expect(screen.getByRole("status")).toBe(status);
    expect(status.textContent).toBe("");
    rerender(<ObservationPauseNotice pauses={null} />);
    expect(screen.getByRole("status")).toBe(status);
    expect(status.textContent).toContain(failedRead);
    rerender(<ObservationPauseNotice pauses={{ recorded_since: "2026-09-10T08:00:00Z", gap_count: 0 }} />);
    expect(screen.getByRole("status")).toBe(status);
    expect(status.textContent).toBe("");
  });

  it("keeps both ends of a gap distinct across a daylight-saving change", () => {
    // 01:30 EDT and, one hour later, 01:30 EST on the night US clocks go back.
    const fallBack: ControllerPauses = { recorded_since: "2026-10-31T12:00:00Z", gap_count: 1, last_pause: { started_at: "2026-11-01T05:30:00Z", ended_at: "2026-11-01T06:30:00Z", gap_count: 1, paused_ms: 3_600_000 } };
    const ends = () => Array.from(screen.getByRole("region").querySelectorAll("p:not(.eyebrow):not(.observation-pause-record) time")).map((element) => element.textContent ?? "");

    // The locale is fixed: zone names and clock style differ between locales,
    // so the exact text is only asserted for one that is pinned here.
    render(<ObservationPauseNotice pauses={fallBack} timeZone="America/New_York" locale="en-US" />);
    expect(screen.getByRole("region", { name: "Cozy SOC recorded none of its regular health checks for about 1 hour" })).toBeTruthy();
    const [started, ended] = ends();
    expect(started).toMatch(/1:30:00\s?AM EDT/);
    expect(ended).toMatch(/1:30:00\s?AM EST/);
    cleanup();
    render(<ObservationPauseNotice pauses={fallBack} timeZone="UTC" locale="en-US" />);
    expect(ends().join(" ")).toMatch(/5:30:00\s?AM UTC.*6:30:00\s?AM UTC/);
    cleanup();

    // Whatever locale this runs under, the two ends never read the same.
    for (const locale of [undefined, "en-GB", "de-DE", "ja-JP"]) {
      render(<ObservationPauseNotice pauses={fallBack} timeZone="America/New_York" {...(locale ? { locale } : {})} />);
      const [from, to] = ends();
      expect(from).not.toBe("");
      expect(from).not.toBe(to);
      cleanup();
    }
  });

  it("shows a time written to the nanosecond", () => {
    const precise: ControllerPauses = { recorded_since: "2026-09-10T08:00:00.123456789Z", gap_count: 1, last_pause: { started_at: "2026-09-10T10:00:00.000000001Z", ended_at: "2026-09-10T10:00:07.5Z", gap_count: 1, paused_ms: 7499 } };
    render(<ObservationPauseNotice pauses={precise} timeZone="UTC" locale="en-US" />);
    const region = screen.getByRole("region", { name: "Cozy SOC recorded none of its regular health checks for about 7 seconds" });
    expect(region.querySelector('time[datetime="2026-09-10T10:00:00.000000001Z"]')?.textContent).toMatch(/10:00:00\s?AM UTC/);
    expect(region.textContent).not.toContain("Invalid Date");
  });

  it("rounds a duration once, from its original value", () => {
    expect(formatPauseDuration(0)).toBe("about 1 second");
    expect(formatPauseDuration(400)).toBe("about 1 second");
    expect(formatPauseDuration(14_000)).toBe("about 14 seconds");
    expect(formatPauseDuration(59_400)).toBe("about 59 seconds");
    expect(formatPauseDuration(59_600)).toBe("about 1 minute");
    // 89.6 seconds is nearer one minute than two; rounding it to 90 seconds
    // first and then to minutes would say two.
    expect(formatPauseDuration(89_600)).toBe("about 1 minute");
    expect(formatPauseDuration(89_999)).toBe("about 1 minute");
    expect(formatPauseDuration(90_000)).toBe("about 2 minutes");
    expect(formatPauseDuration(12 * 60_000)).toBe("about 12 minutes");
    expect(formatPauseDuration(59 * 60_000 + 29_600)).toBe("about 59 minutes");
    expect(formatPauseDuration(59 * 60_000 + 30_000)).toBe("about 1 hour");
    expect(formatPauseDuration(60 * 60_000)).toBe("about 1 hour");
    expect(formatPauseDuration(61 * 60_000)).toBe("about 1 hour 1 minute");
    expect(formatPauseDuration((7 * 60 + 12) * 60_000)).toBe("about 7 hours 12 minutes");
    expect(formatPauseDuration(47 * 3_600_000 + 59 * 60_000)).toBe("about 47 hours 59 minutes");
    expect(formatPauseDuration(47 * 3_600_000 + 59 * 60_000 + 30_000)).toBe("about 2 days");
    expect(formatPauseDuration(48 * 3_600_000)).toBe("about 2 days");
    // 48 hours 29.6 minutes is nearer 48 hours than 49.
    expect(formatPauseDuration(48 * 3_600_000 + 29 * 60_000 + 36_000)).toBe("about 2 days");
    expect(formatPauseDuration(48 * 3_600_000 + 30 * 60_000)).toBe("about 2 days 1 hour");
    expect(formatPauseDuration(49 * 3_600_000)).toBe("about 2 days 1 hour");
    expect(formatPauseDuration(77 * 3_600_000)).toBe("about 3 days 5 hours");
  });
});
