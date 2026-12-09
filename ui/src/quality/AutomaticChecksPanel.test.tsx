import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { RefreshTick } from "../auto-read";
import { AutomaticChecksPanel, automaticDoubt } from "./AutomaticChecksPanel";
import type { AutomaticControlClient, AutomaticReview, AutomaticStatus } from "./automatic-checks";
import { SetupRequestError } from "../setup/setup";

beforeEach(() => vi.useFakeTimers());
afterEach(() => { cleanup(); vi.useRealTimers(); vi.restoreAllMocks(); automaticDoubt.settle(); });
// The panel reads by itself when it appears; this lets that read settle.
async function read() { await act(async () => { await Promise.resolve(); }); }
async function click(name: string) { await act(async () => fireEvent.click(screen.getByRole("button", { name }))); }
const on: AutomaticStatus = { state: "on", gateway: "192.168.1.1", resolver_included: false, last_cycle_at: "2026-12-03T21:54:09.665314Z", last_cycle: { gateway: "ran", resolver: "not-included" } };
const alerts = () => screen.getAllByRole("alert").map((node) => node.textContent ?? "").join("\n");
// Each status in turn, in a panel of its own.
async function shown(status: AutomaticStatus) {
  cleanup();
  render(<AutomaticChecksPanel mode="live" load={async () => status} />); await read();
}

describe("automatic checks panel", () => {
  it("reads by itself once, leads with the state and last cycle, and shows no control without a client", async () => {
    const load = vi.fn(async () => on);
    const { container } = render(<AutomaticChecksPanel mode="live" load={load} />);
    await read();
    expect(load).toHaveBeenCalledTimes(1);
    expect(screen.getByText("On")).toBeTruthy();
    expect(screen.getByText("On").parentElement!.textContent).toBe("On · every 15 minutes while this Mac is on the approved network");
    expect(screen.getByText("192.168.1.1")).toBeTruthy();
    expect(screen.getByText("Gateway: Completed · DNS: Not included")).toBeTruthy();
    expect(container.querySelector('time[datetime="2026-12-03T21:54:09.665314Z"]')).toBeTruthy();
    act(() => { vi.advanceTimersByTime(20 * 60 * 1000); window.dispatchEvent(new Event("focus")); });
    expect(load).toHaveBeenCalledTimes(1);
    expect(screen.queryByRole("button")).toBeNull();
    expect(screen.getByText(/reports the schedule, not network health or monitoring coverage/)).toBeTruthy();
  });
  it("reads again with the app's refresh, without clearing what is shown", async () => {
    let resolve!: (value: AutomaticStatus) => void;
    const load = vi.fn<(signal: AbortSignal) => Promise<AutomaticStatus>>().mockResolvedValueOnce(on).mockReturnValueOnce(new Promise((r) => { resolve = r; }));
    const { rerender } = render(<RefreshTick.Provider value={0}><AutomaticChecksPanel mode="live" load={load} /></RefreshTick.Provider>);
    await read();
    rerender(<RefreshTick.Provider value={1}><AutomaticChecksPanel mode="live" load={load} /></RefreshTick.Provider>);
    expect(load).toHaveBeenCalledTimes(2);
    expect(screen.getByText("On")).toBeTruthy();
    await act(async () => resolve({ state: "off", resolver_included: false }));
    expect(screen.getByText("Off")).toBeTruthy();
    expect(screen.queryByText("On")).toBeNull();
  });
  it("says when no cycle has run yet", async () => {
    await shown({ state: "on", gateway: "192.168.1.1", resolver_included: false });
    expect(screen.getByText("No cycle yet for this approval since the controller started.")).toBeTruthy();
  });
  it("explains pauses, stops and off", async () => {
    await shown({ ...on, state: "paused", reason: "not-attached" });
    expect(screen.getByText("Paused")).toBeTruthy();
    expect(screen.getByText(/could not confirm that this Mac is on the approved network/)).toBeTruthy();
    await shown({ ...on, state: "stopped", reason: "stop-incomplete" });
    expect(screen.getByText("Stopped")).toBeTruthy();
    expect(screen.getByText(/turning them off has not finished/)).toBeTruthy();
    await shown({ state: "off", resolver_included: false });
    expect(screen.getByText(/No standing approval is active/)).toBeTruthy();
    expect(screen.queryByText("Approved gateway")).toBeNull();
  });
  it("explains the other pauses and an included DNS check", async () => {
    await shown({ ...on, state: "paused", reason: "clock-unavailable" });
    expect(screen.getByText(/could not read its clock/)).toBeTruthy();
    await shown({ state: "paused", reason: "storage-unavailable", resolver_included: false });
    expect(screen.getByText(/could not read or write its database/)).toBeTruthy();
    await shown({ state: "off", reason: "unavailable", resolver_included: false });
    expect(screen.getByText(/cannot run automatic checks/)).toBeTruthy();
    await shown({ ...on, resolver_included: true, last_cycle: { gateway: "ran", resolver: "skipped" } });
    expect(screen.getByText("One saved DNS check runs after the gateway check")).toBeTruthy();
    expect(screen.getByText("Gateway: Completed · DNS: Did not complete")).toBeTruthy();
  });
  it("contains errors, retries the read, and makes no read in demo mode", async () => {
    const load = vi.fn<(signal: AbortSignal) => Promise<AutomaticStatus>>().mockRejectedValueOnce(new Error("private detail")).mockResolvedValue(on);
    const { unmount } = render(<AutomaticChecksPanel mode="live" load={load} />);
    await read(); expect(screen.getByRole("alert").textContent).not.toContain("private");
    await click("Try again"); expect(screen.getByText("On")).toBeTruthy(); expect(load).toHaveBeenCalledTimes(2);
    unmount();
    const demo = vi.fn(async () => on);
    render(<AutomaticChecksPanel mode="demo" load={demo} />); await read();
    expect(screen.queryByRole("button")).toBeNull(); expect(demo).not.toHaveBeenCalled();
  });
  it("bounds a hanging read and ignores its late result", async () => {
    let resolve!: (value: AutomaticStatus) => void, signal!: AbortSignal;
    const load = vi.fn((s: AbortSignal) => { signal = s; return new Promise<AutomaticStatus>((r) => { resolve = r; }); });
    render(<AutomaticChecksPanel mode="live" load={load} />); await read();
    expect(screen.getByText("Reading automatic-check status…")).toBeTruthy();
    act(() => vi.advanceTimersByTime(6000)); expect(signal.aborted).toBe(true);
    await act(async () => resolve(on));
    expect(screen.getByRole("alert")).toBeTruthy(); expect(screen.queryByText("On")).toBeNull();
  });
});

describe("automatic checks controls", () => {
  const off: AutomaticStatus = { state: "off", resolver_included: false };
  const review: AutomaticReview = { review_id: "r".repeat(43), expires_at: "2026-12-03T22:00:00Z", gateway: "192.168.1.1", interface_name: "en0", prefixes: ["192.168.1.0/24"], interval_minutes: 15, router_names: false, replaces: false };
  function client(overrides: Partial<AutomaticControlClient> = {}): AutomaticControlClient {
    return { reviewAutomatic: vi.fn(async () => review), decideAutomatic: vi.fn(async () => ({ outcome: "declined" as const })), turnOffAutomatic: vi.fn(async () => off), ...overrides };
  }
  // A loader whose second read stays pending until released.
  function heldSecondRead(first: AutomaticStatus) {
    let release!: (value: AutomaticStatus) => void;
    const load = vi.fn<(signal: AbortSignal) => Promise<AutomaticStatus>>().mockResolvedValueOnce(first).mockReturnValueOnce(new Promise((r) => { release = r; }));
    return { load, release: (value: AutomaticStatus) => act(async () => release(value)) };
  }
  const actions = /Review automatic checks|Turn (on|off) automatic checks|Decline/;

  it("reviews, shows what will be sent and turns checks on only on approval", async () => {
    const c = client({ decideAutomatic: vi.fn(async () => ({ outcome: "approved" as const, status: { state: "on" as const, gateway: "192.168.1.1", resolver_included: false } })) });
    const load = vi.fn(async () => off);
    render(<AutomaticChecksPanel mode="live" load={load} control={c} />);
    await read();
    expect(screen.queryByRole("button", { name: "Turn off automatic checks" })).toBeNull();
    await click("Review automatic checks");
    expect(screen.getByRole("group", { name: "Automatic-check review" }).textContent).toContain("at most 3 ICMP echo requests (40 bytes each), 1 second apart, to the gateway 192.168.1.1");
    expect(screen.getByText(/network match is best effort/)).toBeTruthy();
    expect(c.decideAutomatic).not.toHaveBeenCalled();
    await click("Turn on automatic checks");
    expect(c.decideAutomatic).toHaveBeenCalledWith("r".repeat(43), true);
    expect(screen.getByText(/Automatic checks are on/)).toBeTruthy();
    expect(screen.getByText("On")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Turn off automatic checks" })).toBeTruthy();
    expect(screen.queryByRole("group", { name: "Automatic-check review" })).toBeNull();
    // The approval's own answer is shown; it needed no further read.
    expect(load).toHaveBeenCalledTimes(1);
  });
  it("reads the status again when an approval is answered without one", async () => {
    const c = client({ decideAutomatic: vi.fn(async () => ({ outcome: "approved" as const })) });
    const { load, release } = heldSecondRead(off);
    render(<AutomaticChecksPanel mode="live" load={load} control={c} />);
    await read(); await click("Review automatic checks"); await click("Turn on automatic checks");
    expect(screen.getByText(/Automatic checks are on/)).toBeTruthy();
    expect(load).toHaveBeenCalledTimes(2);
    expect(screen.queryByText("Off")).toBeNull();
    expect(screen.queryByRole("button", { name: actions })).toBeNull();
    await release(on);
    expect(screen.getByText("On")).toBeTruthy();
  });
  it("shows an action's answer and drops a read that started before it", async () => {
    const c = client();
    const { load, release } = heldSecondRead(on);
    const { rerender } = render(<RefreshTick.Provider value={0}><AutomaticChecksPanel mode="live" load={load} control={c} /></RefreshTick.Provider>);
    await read();
    rerender(<RefreshTick.Provider value={1}><AutomaticChecksPanel mode="live" load={load} control={c} /></RefreshTick.Provider>);
    await click("Turn off automatic checks");
    expect(screen.getByText("Off")).toBeTruthy();
    await release(on);
    expect(screen.getByText("Off")).toBeTruthy();
    expect(screen.queryByText("On")).toBeNull();
  });
  it("declines without changing anything", async () => {
    const c = client({ decideAutomatic: vi.fn(async () => ({ outcome: "declined" as const })) });
    const load = vi.fn(async () => off);
    render(<AutomaticChecksPanel mode="live" load={load} control={c} />);
    await read(); await click("Review automatic checks"); await click("Decline");
    expect(c.decideAutomatic).toHaveBeenCalledWith("r".repeat(43), false);
    expect(screen.getByText("Declined. Nothing changed.")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Review automatic checks" })).toBeTruthy();
    expect(load).toHaveBeenCalledTimes(1);
  });
  it("turns checks off and reports an unfinished stop without guessing", async () => {
    const c = client({ turnOffAutomatic: vi.fn().mockRejectedValueOnce(new SetupRequestError("stop_incomplete", "automatic checks are stopped, but turning them off has not finished; try again.", 503)).mockResolvedValueOnce(off) });
    const { load, release } = heldSecondRead(on);
    render(<AutomaticChecksPanel mode="live" load={load} control={c} />);
    await read(); await click("Turn off automatic checks");
    expect(screen.getByRole("alert").textContent).toContain("has not finished");
    // The status that offered the action is withdrawn while it is read again.
    expect(load).toHaveBeenCalledTimes(2);
    expect(screen.queryByText("On")).toBeNull();
    expect(screen.queryByRole("button", { name: actions })).toBeNull();
    await release({ ...on, state: "stopped", reason: "stop-incomplete" });
    expect(screen.getByText("Stopped")).toBeTruthy();
    await click("Turn off automatic checks");
    expect(screen.getByText(/Automatic checks are off/)).toBeTruthy();
    expect(screen.getByText("Off")).toBeTruthy();
  });
  it("calls an approval whose result was lost unknown, and offers nothing until the status is read again", async () => {
    for (const error of [new Error("Unable to reach the local Cozy SOC web service."), new SetupRequestError("status_unknown", "read the status", 503), new SetupRequestError("invalid_response", "Automatic-check status is invalid.", 200)]) {
      const c = client({ decideAutomatic: vi.fn(async () => { throw error; }) });
      const { load, release } = heldSecondRead(off);
      const { unmount } = render(<AutomaticChecksPanel mode="live" load={load} control={c} />);
      await read(); await click("Review automatic checks"); await click("Turn on automatic checks");
      expect(screen.getByRole("alert").textContent).toContain("The result is unknown");
      expect(load).toHaveBeenCalledTimes(2);
      expect(screen.queryByText("Off")).toBeNull();
      expect(screen.queryByRole("button", { name: actions })).toBeNull();
      await release(on);
      expect(screen.getByText("On")).toBeTruthy();
      expect(screen.getByRole("button", { name: "Turn off automatic checks" })).toBeTruthy();
      unmount();
    }
  });
  it("distrusts the status in a card that appeared after a turn-off was sent, when that turn-off's answer is lost", async () => {
    let fail!: (error: Error) => void;
    const c = client({ turnOffAutomatic: vi.fn(() => new Promise<never>((_resolve, reject) => { fail = reject; })) });
    const first = render(<AutomaticChecksPanel mode="live" load={async () => on} control={c} />);
    await read();
    fireEvent.click(screen.getByRole("button", { name: "Turn off automatic checks" }));
    // The person leaves Network and comes back while the turn-off is pending.
    first.unmount();
    let answer!: (value: AutomaticStatus) => void;
    const load = vi.fn<() => Promise<AutomaticStatus>>().mockResolvedValueOnce(on).mockImplementationOnce(() => new Promise((resolve) => { answer = resolve; }));
    render(<AutomaticChecksPanel mode="live" load={load} control={c} />);
    await read();
    expect(screen.getByText("On")).toBeTruthy();
    await act(async () => { fail(new Error("lost")); });
    expect(load).toHaveBeenCalledTimes(2);
    expect(screen.queryByText("On")).toBeNull();
    expect(screen.queryByRole("button", { name: actions })).toBeNull();
    await act(async () => { answer(off); });
    expect(screen.getByText("Off")).toBeTruthy();
  });

  it("withdraws an open review, and turns nothing on, once the status it was made against comes into doubt", async () => {
    const c = client();
    const load = vi.fn<() => Promise<AutomaticStatus>>().mockResolvedValueOnce(off).mockReturnValue(new Promise(() => undefined));
    render(<AutomaticChecksPanel mode="live" load={load} control={c} />);
    await read(); await click("Review automatic checks");
    expect(screen.getByRole("button", { name: "Turn on automatic checks" })).toBeTruthy();
    // A change made elsewhere ends with an unknown outcome.
    act(() => automaticDoubt.raise());
    expect(screen.queryByRole("button", { name: "Turn on automatic checks" })).toBeNull();
    expect(screen.queryByRole("group", { name: "Automatic-check review" })).toBeNull();
    expect(c.decideAutomatic).not.toHaveBeenCalled();
  });

  it("does not show a review that answers after the status it was asked about came into doubt", async () => {
    let answer!: (value: AutomaticReview) => void;
    const c = client({ reviewAutomatic: vi.fn(() => new Promise<AutomaticReview>((resolve) => { answer = resolve; })) });
    const load = vi.fn<() => Promise<AutomaticStatus>>().mockResolvedValue(off);
    render(<AutomaticChecksPanel mode="live" load={load} control={c} />);
    await read();
    fireEvent.click(screen.getByRole("button", { name: "Review automatic checks" }));
    await act(async () => { automaticDoubt.raise(); await Promise.resolve(); });
    await read();
    await act(async () => { answer(await client().reviewAutomatic()); });
    expect(screen.queryByRole("button", { name: "Turn on automatic checks" })).toBeNull();
    expect(screen.queryByRole("group", { name: "Automatic-check review" })).toBeNull();
  });

  it("drops what an action said about the state once the page has refreshed", async () => {
    const c = client();
    const load = vi.fn<() => Promise<AutomaticStatus>>().mockResolvedValueOnce(on).mockResolvedValue(on);
    const tree = (tick: number) => <RefreshTick.Provider value={tick}><AutomaticChecksPanel mode="live" load={load} control={c} /></RefreshTick.Provider>;
    const { rerender } = render(tree(0));
    await read(); await click("Turn off automatic checks");
    expect(screen.getByText(/Automatic checks are off/)).toBeTruthy();
    // Turned back on in Terminal; the refresh reads the state itself.
    rerender(tree(1));
    await read();
    expect(screen.getByText("On")).toBeTruthy();
    expect(screen.queryByText(/Automatic checks are off/)).toBeNull();
  });

  it("calls a lost turn-off unknown and reads the status again", async () => {
    const c = client({ turnOffAutomatic: vi.fn(async () => { throw new Error("Unable to reach the local Cozy SOC web service."); }) });
    const { load, release } = heldSecondRead(on);
    render(<AutomaticChecksPanel mode="live" load={load} control={c} />);
    await read(); await click("Turn off automatic checks");
    expect(screen.getByRole("alert").textContent).toContain("The result is unknown");
    expect(screen.queryByText("On")).toBeNull();
    expect(screen.queryByRole("button", { name: actions })).toBeNull();
    await release(off);
    expect(screen.getByText("Off")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Review automatic checks" })).toBeTruthy();
  });
  it("offers nothing when the read after an unknown outcome fails", async () => {
    const c = client({ turnOffAutomatic: vi.fn(async () => { throw new Error("Unable to reach the local Cozy SOC web service."); }) });
    const load = vi.fn<(signal: AbortSignal) => Promise<AutomaticStatus>>().mockResolvedValueOnce(on).mockRejectedValueOnce(new Error("gone"));
    render(<AutomaticChecksPanel mode="live" load={load} control={c} />);
    await read(); await click("Turn off automatic checks"); await read();
    expect(alerts()).toContain("The result is unknown");
    expect(alerts()).toContain("Automatic-check status could not be read");
    expect(screen.queryByText("On")).toBeNull();
    expect(screen.queryByRole("button", { name: actions })).toBeNull();
    expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
  });
  it("reports an approval or turn-off that was never sent as definite", async () => {
    const notSent = () => new SetupRequestError("controller_unavailable", "Unable to reach the local Cozy SOC web service; nothing was sent.", 0, true);
    const c = client({ decideAutomatic: vi.fn(async () => { throw notSent(); }) });
    const loadOff = vi.fn(async () => off);
    const { unmount } = render(<AutomaticChecksPanel mode="live" load={loadOff} control={c} />);
    await read(); await click("Review automatic checks"); await click("Turn on automatic checks");
    expect(screen.getByRole("alert").textContent).toContain("nothing was sent. Automatic checks were not turned on.");
    expect(screen.getByText("Off")).toBeTruthy();
    expect(loadOff).toHaveBeenCalledTimes(1);
    unmount();
    const loadOn = vi.fn(async () => on);
    render(<AutomaticChecksPanel mode="live" load={loadOn} control={client({ turnOffAutomatic: vi.fn(async () => { throw notSent(); }) })} />);
    await read(); await click("Turn off automatic checks");
    expect(screen.getByRole("alert").textContent).toContain("nothing was sent");
    expect(screen.getByRole("alert").textContent).not.toContain("The result is unknown");
    expect(screen.getByText("On")).toBeTruthy();
    expect(loadOn).toHaveBeenCalledTimes(1);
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
  it("withdraws a status the server contradicts and reads it again", async () => {
    const c = client({ decideAutomatic: vi.fn(async () => { throw new SetupRequestError("not_approved", "automatic checks are already on; turn them off first", 409); }),
      turnOffAutomatic: vi.fn(async () => { throw new SetupRequestError("not_on", "automatic checks are not on", 409); }) });
    const first = heldSecondRead(off);
    const { unmount } = render(<AutomaticChecksPanel mode="live" load={first.load} control={c} />);
    await read(); await click("Review automatic checks"); await click("Turn on automatic checks");
    expect(screen.getByRole("alert").textContent).toContain("already on");
    expect(screen.queryByText("Off")).toBeNull();
    expect(screen.queryByRole("button", { name: actions })).toBeNull();
    await first.release(on);
    expect(screen.getByText("On")).toBeTruthy();
    unmount();
    const second = heldSecondRead(on);
    render(<AutomaticChecksPanel mode="live" load={second.load} control={c} />);
    await read(); await click("Turn off automatic checks");
    expect(screen.getByRole("alert").textContent).toContain("not on");
    expect(screen.queryByText("On")).toBeNull();
    await second.release(off);
    expect(screen.getByText("Off")).toBeTruthy();
  });
});
