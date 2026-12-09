import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { RefreshTick } from "../auto-read";
import type { AutomaticStatus } from "./automatic-checks";
import { ConnectionSummary, shortTime } from "./ConnectionSummary";
import { historyFixture } from "./history-fixtures.test-helper";
import { resolverHistoryFixture } from "./resolver-history-fixtures.test-helper";

afterEach(() => { cleanup(); vi.restoreAllMocks(); });
const settle = () => act(async () => { await Promise.resolve(); await Promise.resolve(); await Promise.resolve(); });
const on: AutomaticStatus = { state: "on", gateway: "192.168.50.1", resolver_included: false, last_cycle_at: "2026-09-12T11:59:59Z", last_cycle: { gateway: "ran", resolver: "not-included" } };
const headline = () => screen.getByRole("status").textContent;
const card = () => screen.getByRole("article", { name: "Network checks" }).textContent ?? "";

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
    expect(headline()).toBe("Gateway answered");
    expect(card()).toContain(`192.168.50.1: 3 of 3 replies · 0.0 ms · ${shortTime("2026-09-12T11:59:56Z")}`);
    expect(card()).toContain("Runs every 15 minutes on the approved network.");
    expect(card()).not.toContain("DNS");
    expect(loadStatus).toHaveBeenCalledTimes(1);
    expect(loadGateway).toHaveBeenCalledTimes(1);
    expect(loadResolver).not.toHaveBeenCalled();
  });

  it("adds the newest saved DNS result only when a DNS check is part of the schedule", async () => {
    const mismatch = resolverHistoryFixture("nxdomain");
    const { loadResolver } = show({ ...on, resolver_included: true }, { resolver: mismatch });
    await settle();
    expect(loadResolver).toHaveBeenCalledTimes(1);
    expect(card()).toContain(`DNS: name does not exist, not what you expected · ${shortTime("2026-09-12T11:59:56Z")}`);
    cleanup();
    show({ ...on, resolver_included: true });
    await settle();
    expect(card()).toContain("DNS: answer returned · ");
    expect(card()).not.toContain("not what you expected");
  });

  it("never words a missing or partial answer as an outage or as health", async () => {
    for (const [evidence, text] of [["no-replies", "Gateway did not answer"], ["some-replies", "Gateway answered some requests"],
      ["incomplete", "Last check has no result"], ["no-measurement", "Last check has no result"], ["missing-terminal", "Last check has no result"]] as const) {
      show(on, { gateway: historyFixture(evidence) });
      await settle();
      expect(headline()).toBe(text);
      expect(card()).not.toMatch(/internet|offline|outage|healthy|secure|protected/i);
      cleanup();
    }
  });

  it("says when nothing is saved yet and when a saved list could not be read", async () => {
    const empty = historyFixture(); empty.runs = [];
    show(on, { gateway: empty });
    await settle();
    expect(headline()).toBe("No check yet");
    cleanup();
    show({ ...on, resolver_included: true }, { gateway: new Error("private-detail"), resolver: new Error("private-detail") });
    await settle();
    expect(headline()).toBe("Result unavailable");
    expect(card()).toContain("The saved gateway checks could not be read.");
    expect(card()).toContain("DNS: the saved checks could not be read.");
    expect(card()).not.toContain("private-detail");
    cleanup();
    const noDNS = resolverHistoryFixture(); noDNS.runs = [];
    show({ ...on, resolver_included: true }, { resolver: noDNS });
    await settle();
    expect(card()).toContain("DNS: no check saved yet.");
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
    expect(headline()).toBe("Gateway answered");
    expect(card()).toContain("Paused: this Mac is not on the approved network.");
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
    expect(headline()).toBe("Gateway answered");
    expect(loadStatus).toHaveBeenCalledTimes(2);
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
