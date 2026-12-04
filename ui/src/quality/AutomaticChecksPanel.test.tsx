import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { AutomaticChecksPanel } from "./AutomaticChecksPanel";
import type { AutomaticControlClient, AutomaticReview, AutomaticStatus } from "./automatic-checks";
import { SetupRequestError } from "../setup/setup";

beforeEach(() => vi.useFakeTimers());
afterEach(() => { cleanup(); vi.useRealTimers(); vi.restoreAllMocks(); });
async function read(name = "Read automatic-check status") { await act(async () => fireEvent.click(screen.getByRole("button", { name }))); }
const on: AutomaticStatus = { state: "on", gateway: "192.168.1.1", resolver_included: false, last_cycle_at: "2026-12-03T21:54:09.665314Z", last_cycle: { gateway: "ran", resolver: "not-included" } };

describe("automatic checks panel", () => {
  it("reads only on request and shows the schedule without any control", async () => {
    const load = vi.fn(async () => on);
    const { container } = render(<AutomaticChecksPanel mode="live" load={load} />);
    expect(load).not.toHaveBeenCalled(); await read();
    expect(screen.getByText("On")).toBeTruthy();
    expect(screen.getByText("192.168.1.1")).toBeTruthy();
    expect(screen.getByText("Gateway: Completed · DNS: Not included")).toBeTruthy();
    expect(container.querySelector('time[datetime="2026-12-03T21:54:09.665314Z"]')).toBeTruthy();
    act(() => { vi.advanceTimersByTime(20 * 60 * 1000); window.dispatchEvent(new Event("focus")); });
    expect(load).toHaveBeenCalledTimes(1);
    expect(screen.queryByRole("button", { name: /turn|approve|enable|disable|on|off/i })).toBeNull();
  });
  it("explains pauses, stops and off", async () => {
    const load = vi.fn()
      .mockResolvedValueOnce({ ...on, state: "paused", reason: "not-attached" })
      .mockResolvedValueOnce({ ...on, state: "stopped", reason: "stop-incomplete" })
      .mockResolvedValueOnce({ state: "off", resolver_included: false });
    render(<AutomaticChecksPanel mode="live" load={load} />);
    await read(); expect(screen.getByText(/could not confirm that this Mac is on the approved network/)).toBeTruthy();
    await read("Refresh status"); expect(screen.getByText(/turning them off has not finished/)).toBeTruthy();
    await read("Refresh status"); expect(screen.getByText(/No standing approval is active/)).toBeTruthy();
    expect(screen.queryByText("Approved gateway")).toBeNull();
  });
  it("explains the other pauses and an included DNS check", async () => {
    const load = vi.fn()
      .mockResolvedValueOnce({ ...on, state: "paused", reason: "clock-unavailable" })
      .mockResolvedValueOnce({ state: "paused", reason: "storage-unavailable", resolver_included: false })
      .mockResolvedValueOnce({ state: "off", reason: "unavailable", resolver_included: false })
      .mockResolvedValueOnce({ ...on, resolver_included: true, last_cycle: { gateway: "ran", resolver: "skipped" } });
    render(<AutomaticChecksPanel mode="live" load={load} />);
    await read(); expect(screen.getByText(/could not read its clock/)).toBeTruthy();
    await read("Refresh status"); expect(screen.getByText(/could not read or write its database/)).toBeTruthy();
    await read("Refresh status"); expect(screen.getByText(/cannot run automatic checks/)).toBeTruthy();
    await read("Refresh status"); expect(screen.getByText("One saved DNS check runs after the gateway check")).toBeTruthy();
    expect(screen.getByText("Gateway: Completed · DNS: Did not complete")).toBeTruthy();
  });
  it("contains errors and makes no read in demo mode", async () => {
    const load = vi.fn(async () => { throw new Error("private detail"); });
    const { unmount } = render(<AutomaticChecksPanel mode="live" load={load} />);
    await read(); expect(screen.getByRole("alert").textContent).not.toContain("private");
    unmount();
    const demo = vi.fn(async () => on);
    render(<AutomaticChecksPanel mode="demo" load={demo} />);
    expect(screen.queryByRole("button")).toBeNull(); expect(demo).not.toHaveBeenCalled();
  });
});

describe("automatic checks controls", () => {
  const off: AutomaticStatus = { state: "off", resolver_included: false };
  const review: AutomaticReview = { review_id: "r".repeat(43), expires_at: "2026-12-03T22:00:00Z", gateway: "192.168.1.1", interface_name: "en0", prefixes: ["192.168.1.0/24"], interval_minutes: 15 };
  function client(overrides: Partial<AutomaticControlClient> = {}): AutomaticControlClient {
    return { reviewAutomatic: vi.fn(async () => review), decideAutomatic: vi.fn(async () => ({ outcome: "declined" as const })), turnOffAutomatic: vi.fn(async () => off), ...overrides };
  }
  async function click(name: string) { await act(async () => fireEvent.click(screen.getByRole("button", { name }))); }
  it("reviews, shows what will be sent and turns checks on only on approval", async () => {
    const c = client({ decideAutomatic: vi.fn(async () => ({ outcome: "approved" as const, status: { state: "on" as const, gateway: "192.168.1.1", resolver_included: false } })) });
    render(<AutomaticChecksPanel mode="live" load={vi.fn(async () => off)} control={c} />);
    await read();
    expect(screen.queryByRole("button", { name: "Turn off automatic checks" })).toBeNull();
    await click("Review automatic checks");
    expect(screen.getByRole("group", { name: "Automatic-check review" }).textContent).toContain("at most 3 ICMP echo requests (40 bytes each), 1 second apart, to the gateway 192.168.1.1");
    expect(screen.getByText(/network match is best effort/)).toBeTruthy();
    expect(c.decideAutomatic).not.toHaveBeenCalled();
    await click("Turn on automatic checks");
    expect(c.decideAutomatic).toHaveBeenCalledWith("r".repeat(43), true);
    expect(screen.getByText(/Automatic checks are on/)).toBeTruthy();
    expect(screen.getByRole("button", { name: "Turn off automatic checks" })).toBeTruthy();
    expect(screen.queryByRole("group", { name: "Automatic-check review" })).toBeNull();
  });
  it("declines without changing anything", async () => {
    const c = client({ decideAutomatic: vi.fn(async () => ({ outcome: "declined" as const })) });
    render(<AutomaticChecksPanel mode="live" load={vi.fn(async () => off)} control={c} />);
    await read(); await click("Review automatic checks"); await click("Decline");
    expect(c.decideAutomatic).toHaveBeenCalledWith("r".repeat(43), false);
    expect(screen.getByText("Declined. Nothing changed.")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Review automatic checks" })).toBeTruthy();
  });
  it("turns checks off and reports an unfinished stop without guessing", async () => {
    const c = client({ turnOffAutomatic: vi.fn().mockRejectedValueOnce(new SetupRequestError("stop_incomplete", "automatic checks are stopped, but turning them off has not finished; try again.", 503)).mockResolvedValueOnce(off) });
    const load = vi.fn(async () => on);
    render(<AutomaticChecksPanel mode="live" load={load} control={c} />);
    await read(); await click("Turn off automatic checks");
    expect(screen.getByRole("alert").textContent).toContain("has not finished");
    expect(screen.queryByText("On")).toBeNull();
    await read("Read automatic-check status"); await click("Turn off automatic checks");
    expect(screen.getByText(/Automatic checks are off/)).toBeTruthy();
    expect(screen.getByText("Off")).toBeTruthy();
  });
  it("calls an approval whose result was lost unknown, and offers nothing until status is read", async () => {
    for (const error of [new Error("Unable to reach the local Cozy SOC web service."), new SetupRequestError("status_unknown", "read the status", 503), new SetupRequestError("invalid_response", "Automatic-check status is invalid.", 200)]) {
      const c = client({ decideAutomatic: vi.fn(async () => { throw error; }) });
      const { unmount } = render(<AutomaticChecksPanel mode="live" load={vi.fn(async () => off)} control={c} />);
      await read(); await click("Review automatic checks"); await click("Turn on automatic checks");
      expect(screen.getByRole("alert").textContent).toContain("The result is unknown");
      expect(screen.queryByText("Off")).toBeNull();
      expect(screen.queryByRole("button", { name: /Review automatic checks|Turn (on|off) automatic checks/ })).toBeNull();
      unmount();
    }
  });
  it("calls a lost turn-off unknown", async () => {
    const c = client({ turnOffAutomatic: vi.fn(async () => { throw new Error("Unable to reach the local Cozy SOC web service."); }) });
    render(<AutomaticChecksPanel mode="live" load={vi.fn(async () => on)} control={c} />);
    await read(); await click("Turn off automatic checks");
    expect(screen.getByRole("alert").textContent).toContain("The result is unknown");
    expect(screen.queryByText("On")).toBeNull();
  });
  it("reports an approval or turn-off that was never sent as definite", async () => {
    const notSent = () => new SetupRequestError("controller_unavailable", "Unable to reach the local Cozy SOC web service; nothing was sent.", 0, true);
    const c = client({ decideAutomatic: vi.fn(async () => { throw notSent(); }) });
    const { unmount } = render(<AutomaticChecksPanel mode="live" load={vi.fn(async () => off)} control={c} />);
    await read(); await click("Review automatic checks"); await click("Turn on automatic checks");
    expect(screen.getByRole("alert").textContent).toContain("nothing was sent. Automatic checks were not turned on.");
    expect(screen.getByText("Off")).toBeTruthy();
    unmount();
    render(<AutomaticChecksPanel mode="live" load={vi.fn(async () => on)} control={client({ turnOffAutomatic: vi.fn(async () => { throw notSent(); }) })} />);
    await read(); await click("Turn off automatic checks");
    expect(screen.getByRole("alert").textContent).toContain("nothing was sent");
    expect(screen.getByRole("alert").textContent).not.toContain("The result is unknown");
    expect(screen.getByText("On")).toBeTruthy();
  });
  it("reports a refused approval as definite and keeps the status", async () => {
    const c = client({ decideAutomatic: vi.fn(async () => { throw new SetupRequestError("review_changed", "the network changed since the review; automatic checks were not turned on", 409); }) });
    render(<AutomaticChecksPanel mode="live" load={vi.fn(async () => off)} control={c} />);
    await read(); await click("Review automatic checks"); await click("Turn on automatic checks");
    expect(screen.getByRole("alert").textContent).toContain("were not turned on");
    expect(screen.getByText("Off")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Review automatic checks" })).toBeTruthy();
  });
  it("offers no approval when the controller cannot run automatic checks", async () => {
    render(<AutomaticChecksPanel mode="live" load={vi.fn(async () => ({ state: "off" as const, reason: "unavailable" as const, resolver_included: false }))} control={client()} />);
    await read();
    expect(screen.queryByRole("button", { name: /Review automatic checks|Turn off/ })).toBeNull();
  });
  it("clears a status the server contradicts", async () => {
    const c = client({ decideAutomatic: vi.fn(async () => { throw new SetupRequestError("not_approved", "automatic checks are already on; turn them off first", 409); }),
      turnOffAutomatic: vi.fn(async () => { throw new SetupRequestError("not_on", "automatic checks are not on", 409); }) });
    const { unmount } = render(<AutomaticChecksPanel mode="live" load={vi.fn(async () => off)} control={c} />);
    await read(); await click("Review automatic checks"); await click("Turn on automatic checks");
    expect(screen.getByRole("alert").textContent).toContain("already on");
    expect(screen.queryByText("Off")).toBeNull();
    unmount();
    render(<AutomaticChecksPanel mode="live" load={vi.fn(async () => on)} control={c} />);
    await read(); await click("Turn off automatic checks");
    expect(screen.getByRole("alert").textContent).toContain("not on");
    expect(screen.queryByText("On")).toBeNull();
  });
});
