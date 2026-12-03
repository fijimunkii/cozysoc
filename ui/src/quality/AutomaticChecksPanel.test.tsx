import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { AutomaticChecksPanel } from "./AutomaticChecksPanel";
import type { AutomaticStatus } from "./automatic-checks";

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
