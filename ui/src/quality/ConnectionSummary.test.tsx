import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { RefreshTick } from "../auto-read";
import type { AutomaticStatus } from "./automatic-checks";
import { automaticDoubt } from "./AutomaticChecksPanel";
import { ConnectionSummary, shortTime } from "./ConnectionSummary";
import { historyFixture } from "./history-fixtures.test-helper";
import { resolverHistoryFixture } from "./resolver-history-fixtures.test-helper";

afterEach(() => { cleanup(); vi.restoreAllMocks(); });
const settle = () => act(async () => { await Promise.resolve(); await Promise.resolve(); await Promise.resolve(); });
const on: AutomaticStatus = { state: "on", gateway: "192.168.50.1", resolver_included: false, last_cycle_at: "2026-09-12T11:59:59Z", last_cycle: { gateway: "ran", resolver: "not-included" } };
// A schedule that includes a DNS check, whose last cycle ran both checks.
const withDNS: AutomaticStatus = { ...on, resolver_included: true, last_cycle: { gateway: "ran", resolver: "ran" } };
const headline = () => screen.getByRole("status").textContent;
const card = () => screen.getByRole("article", { name: "Network checks" }).textContent ?? "";
// The saved DNS run of the automatic schedule, which is the one the card reports.
function automaticDNS(evidence: Parameters<typeof resolverHistoryFixture>[0] = "answer") {
  const history = resolverHistoryFixture(evidence);
  history.runs[0]!.approval = "automatic";
  return history;
}

function show(status: AutomaticStatus | Error, options: { gateway?: ReturnType<typeof historyFixture> | Error; resolver?: ReturnType<typeof resolverHistoryFixture> | Error; onOpen?: () => void } = {}) {
  const answer = <T,>(value: T | Error) => value instanceof Error ? Promise.reject(value) : Promise.resolve(value);
  const loadStatus = vi.fn(() => answer(status));
  const loadGateway = vi.fn(() => answer(options.gateway ?? historyFixture()));
  const loadResolver = vi.fn(() => answer(options.resolver ?? resolverHistoryFixture()));
  const view = render(<ConnectionSummary mode="live" loadStatus={loadStatus} loadGateway={loadGateway} loadResolver={loadResolver} onOpen={options.onOpen ?? (() => undefined)} />);
  return { loadStatus, loadGateway, loadResolver, ...view };
}

describe("connection summary", () => {
  it("shows the newest saved gateway result without a click, with its count, time and target", async () => {
    const { loadStatus, loadGateway, loadResolver } = show(on);
    expect(headline()).toBe("Reading…");
    await settle();
    expect(headline()).toBe("192.168.50.1 answered");
    expect(card()).toContain(`Approved gateway address 192.168.50.1: 3 of 3 replies · 0.0 ms · ${shortTime("2026-09-12T11:59:56Z")}`);
    expect(card()).toContain("Runs every 15 minutes on the approved network.");
    expect(card()).not.toContain("DNS");
    expect(loadStatus).toHaveBeenCalledTimes(1);
    expect(loadGateway).toHaveBeenCalledTimes(1);
    expect(loadResolver).not.toHaveBeenCalled();
  });

  it("adds the newest saved DNS result only when a DNS check is part of the schedule", async () => {
    const mismatch = automaticDNS("nxdomain");
    const { loadResolver } = show(withDNS, { resolver: mismatch });
    await settle();
    expect(loadResolver).toHaveBeenCalledTimes(1);
    expect(card()).toContain(`DNS: name does not exist, not what you expected · ${shortTime("2026-09-12T11:59:56Z")}`);
    cleanup();
    show(withDNS, { resolver: automaticDNS() });
    await settle();
    expect(card()).toContain("DNS: answer returned · ");
    expect(card()).not.toContain("not what you expected");
  });

  it("reports only checks of the approved address and of the automatic schedule, not a one-off check of something else", async () => {
    // Newest first: a person's one-off check of another address, then the
    // automatic check of the approved one, which did not answer.
    const history = historyFixture("no-replies");
    const other = { ...historyFixture().runs[0]!, run_id: "c".repeat(32), target: "192.168.50.44" };
    history.runs.unshift(other);
    // A one-off DNS check that answered, and no automatic one.
    show(withDNS, { gateway: history, resolver: resolverHistoryFixture() });
    await settle();
    expect(headline()).toBe("192.168.50.1 did not answer");
    expect(card()).not.toContain("192.168.50.44");
    expect(card()).toContain("DNS: the last cycle's check is not in the saved list.");
    expect(card()).not.toContain("answer returned");
    cleanup();
    // Only checks of other addresses are saved: nothing is said about the approved one.
    const unrelated = historyFixture(); unrelated.runs = [other];
    show(on, { gateway: unrelated });
    await settle();
    expect(headline()).toBe("No recent check");
    expect(card()).toContain("No check of 192.168.50.1 is saved from the last 24 hours.");
    expect(card()).not.toMatch(/answered|saved yet|first one runs/);
  });

  it("does not say no check is saved when the bounded list was filled by other checks", async () => {
    const other = { ...historyFixture().runs[0]!, run_id: "c".repeat(32), target: "192.168.50.44" };
    for (const flag of ["truncated", "scan_truncated"] as const) {
      const crowded = historyFixture(); crowded.runs = [other]; crowded[flag] = true;
      const dns = resolverHistoryFixture(); dns[flag] = true;
      show(withDNS, { gateway: crowded, resolver: dns });
      await settle();
      expect(headline()).toBe("Not in the recent list");
      expect(card()).toContain("No check of 192.168.50.1 is among the most recent saved checks. Older ones may be saved.");
      expect(card()).toContain("DNS: the last cycle's check is not among the most recent saved checks.");
      expect(card()).not.toMatch(/saved yet|answered/);
      cleanup();
    }
  });

  it("names the address beside a check that has no usable result", async () => {
    show(on, { gateway: historyFixture("no-measurement") });
    await settle();
    expect(headline()).toBe("Last check has no result");
    expect(card()).toContain("Approved gateway address 192.168.50.1: ");
  });

  it("never words a missing or partial answer as an outage or as health", async () => {
    for (const [evidence, text] of [["no-replies", "192.168.50.1 did not answer"], ["some-replies", "192.168.50.1 answered some requests"],
      ["incomplete", "Last check has no result"], ["no-measurement", "Last check has no result"], ["missing-terminal", "Last check has no result"]] as const) {
      show(on, { gateway: historyFixture(evidence) });
      await settle();
      expect(headline()).toBe(text);
      expect(card()).not.toMatch(/internet|offline|outage|healthy|secure|protected|your gateway (answered|did)/i);
      cleanup();
    }
  });

  it("says when nothing is saved yet and when a saved list could not be read", async () => {
    const empty = historyFixture(); empty.runs = [];
    show(on, { gateway: empty });
    await settle();
    // The list covers 24 hours: older checks may be retained, so it does not say none exist.
    expect(headline()).toBe("No recent check");
    expect(card()).not.toMatch(/saved yet|first one runs/);
    cleanup();
    show(withDNS, { gateway: new Error("private-detail"), resolver: new Error("private-detail") });
    await settle();
    expect(headline()).toBe("Result unavailable");
    expect(card()).toContain("The saved gateway checks could not be read.");
    expect(card()).toContain("DNS: the saved checks could not be read.");
    expect(card()).not.toContain("private-detail");
    cleanup();
    const noDNS = resolverHistoryFixture(); noDNS.runs = [];
    show(withDNS, { resolver: noDNS });
    await settle();
    expect(card()).toContain("DNS: the last cycle's check is not in the saved list.");
  });

  it("does not show an earlier schedule's DNS result as the current schedule's", async () => {
    // The newest automatic DNS run is from a schedule replaced since: the
    // current schedule's last cycle is hours later.
    const later: AutomaticStatus = { ...withDNS, last_cycle_at: "2026-09-12T15:00:00Z" };
    show(later, { resolver: automaticDNS("nxdomain") });
    await settle();
    expect(card()).toContain("DNS: the last cycle's check is not in the saved list.");
    expect(card()).not.toMatch(/name does not exist|not what you expected/);
    cleanup();
    // A new schedule that has not run a cycle yet says so, and shows no result.
    const fresh: AutomaticStatus = { state: "on", gateway: "192.168.50.1", resolver_included: true };
    show(fresh, { resolver: automaticDNS() });
    await settle();
    // True both after a new approval and after a controller restart.
    expect(card()).toContain("DNS: no cycle has run yet for this approval since the controller started.");
    expect(card()).not.toContain("answer returned");
    cleanup();
    // The last cycle's DNS check did not complete: the list's older answer is not shown for it.
    show({ ...withDNS, last_cycle: { gateway: "ran", resolver: "skipped" } }, { resolver: automaticDNS() });
    await settle();
    expect(card()).toContain("DNS: the check did not complete in the last cycle.");
    expect(card()).not.toContain("answer returned");
  });

  it("reads no history while checks are off and offers to set them up", async () => {
    const onOpen = vi.fn();
    const { loadGateway, loadResolver } = show({ state: "off", resolver_included: false }, { onOpen });
    await settle();
    expect(headline()).toBe("Off");
    expect(loadGateway).not.toHaveBeenCalled();
    expect(loadResolver).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "Set up automatic checks" }));
    expect(onOpen).toHaveBeenCalledTimes(1);
    cleanup();
    show({ state: "off", reason: "unavailable", resolver_included: false });
    await settle();
    expect(headline()).toBe("Not available");
    expect(screen.getByRole("button", { name: "View network checks" })).toBeTruthy();
  });

  it("says why checks are paused or stopped beside the last saved result", async () => {
    show({ ...on, state: "paused", reason: "not-attached" });
    await settle();
    expect(headline()).toBe("192.168.50.1 answered");
    expect(card()).toContain("Paused: the controller could not confirm this Mac is on the approved network.");
    expect(card()).not.toContain("is not on the approved network");
    cleanup();
    show({ ...on, state: "paused", reason: "storage-unavailable" });
    await settle();
    expect(card()).toContain("Paused: the last cycle did not run.");
    cleanup();
    show({ ...on, state: "stopped", reason: "stop-incomplete" });
    await settle();
    expect(card()).toContain("Stopped: turning checks off has not finished.");
  });

  it("contains a failed status read and reads again with the app's refresh", async () => {
    const loadStatus = vi.fn<() => Promise<AutomaticStatus>>().mockRejectedValueOnce(new Error("private-detail")).mockResolvedValue(on);
    const loadGateway = vi.fn(async () => historyFixture());
    const tree = (tick: number) => <RefreshTick.Provider value={tick}><ConnectionSummary mode="live" loadStatus={loadStatus} loadGateway={loadGateway} onOpen={() => undefined} /></RefreshTick.Provider>;
    const { rerender } = render(tree(0));
    await settle();
    expect(headline()).toBe("Checks unavailable");
    expect(card()).not.toContain("private-detail");
    rerender(tree(1));
    await settle();
    expect(headline()).toBe("192.168.50.1 answered");
    expect(loadStatus).toHaveBeenCalledTimes(2);
  });

  it("does not go on stating the schedule after a change to it ends with an unknown outcome", async () => {
    let answer!: (value: AutomaticStatus) => void;
    const loadStatus = vi.fn<() => Promise<AutomaticStatus>>().mockResolvedValueOnce(on).mockImplementationOnce(() => new Promise((resolve) => { answer = resolve; }));
    render(<ConnectionSummary mode="live" loadStatus={loadStatus} loadGateway={async () => historyFixture()} onOpen={() => undefined} />);
    await settle();
    expect(headline()).toBe("192.168.50.1 answered");
    act(() => automaticDoubt.raise());
    expect(headline()).toBe("Reading…");
    expect(card()).not.toContain("Runs every 15 minutes");
    expect(loadStatus).toHaveBeenCalledTimes(2);
    await act(async () => { answer({ state: "off", resolver_included: false }); });
    await settle();
    expect(headline()).toBe("Off");
    automaticDoubt.settle();
  });

  it("reads nothing in the synthetic demo", () => {
    const loadStatus = vi.fn(async () => on);
    render(<ConnectionSummary mode="demo" loadStatus={loadStatus} onOpen={() => undefined} />);
    expect(screen.getByText("Not in the demo")).toBeTruthy();
    expect(loadStatus).not.toHaveBeenCalled();
    expect(screen.queryByRole("button")).toBeNull();
  });

  it("gives a time today as a time and any other day with its date", () => {
    const now = new Date(2026, 8, 12, 15, 0, 0);
    const today = new Date(2026, 8, 12, 9, 30, 0).toISOString(), earlier = new Date(2026, 8, 11, 9, 30, 0).toISOString();
    expect(shortTime(today, now)).toBe(new Intl.DateTimeFormat(undefined, { timeStyle: "short" }).format(new Date(today)));
    expect(shortTime(earlier, now)).toBe(new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "short" }).format(new Date(earlier)));
  });
});
