import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { RefreshTick } from "../auto-read";
import { OPNsenseNeighborHistoryPanel } from "./OPNsenseNeighborHistoryPanel";
import { parseOPNsenseNeighborHistory, type OPNsenseNeighborHistory } from "./opnsense-neighbors";

afterEach(() => { cleanup(); });

const one = () => parseOPNsenseNeighborHistory({
  scope_enrolled: true, scope_id: "scope.home", as_of: "2026-09-26T12:01:00Z", truncated: true,
  reports: [{ observation_id: "obs.opnsense.one", captured_at: "2026-09-26T12:00:00Z", address: "192.168.1.8",
    hardware_address: "02:00:00:00:00:08", interface: "lan", family: "ipv4" }],
});
const none = () => parseOPNsenseNeighborHistory({ scope_enrolled: true, scope_id: "scope.home", as_of: "2026-09-26T12:02:00Z", truncated: false, reports: [] });
// The card reads by itself when it appears; this lets that read settle.
const settle = () => act(async () => { await Promise.resolve(); });

describe("OPNsenseNeighborHistoryPanel", () => {
  it("reads retained source reports by itself once and keeps the coverage limit in the card", async () => {
    const load = vi.fn().mockResolvedValue(one());
    render(<OPNsenseNeighborHistoryPanel mode="live" load={load} />);
    await settle();
    expect(load).toHaveBeenCalledTimes(1);
    expect(screen.getByText(/192\.168\.1\.8/)).toBeTruthy();
    expect(screen.getByText(/obs\.opnsense\.one/)).toBeTruthy();
    expect(screen.getByText(/Older reports may be omitted/)).toBeTruthy();
    expect(screen.getByText(/not verified device identity, current presence, or monitoring coverage/)).toBeTruthy();
    expect(screen.queryByRole("button")).toBeNull();
  });

  it("reads again with the page's refresh without clearing what is shown", async () => {
    let resolve!: (value: OPNsenseNeighborHistory) => void;
    const load = vi.fn<(signal: AbortSignal) => Promise<OPNsenseNeighborHistory>>().mockResolvedValueOnce(one()).mockReturnValueOnce(new Promise((r) => { resolve = r; }));
    const { rerender } = render(<RefreshTick.Provider value={0}><OPNsenseNeighborHistoryPanel mode="live" load={load} /></RefreshTick.Provider>);
    await settle();
    rerender(<RefreshTick.Provider value={1}><OPNsenseNeighborHistoryPanel mode="live" load={load} /></RefreshTick.Provider>);
    expect(load).toHaveBeenCalledTimes(2);
    expect(screen.getByText(/192\.168\.1\.8/)).toBeTruthy();
    await act(async () => resolve(none()));
    expect(screen.getByText(/No retained router reports were found/)).toBeTruthy();
  });

  it("reads again after a collection, and not when nothing was collected", async () => {
    const load = vi.fn().mockResolvedValueOnce(none()).mockResolvedValueOnce(one());
    const { rerender } = render(<OPNsenseNeighborHistoryPanel mode="live" load={load} collected={0} />);
    await settle();
    rerender(<OPNsenseNeighborHistoryPanel mode="live" load={load} collected={0} />);
    await settle();
    expect(load).toHaveBeenCalledTimes(1);
    rerender(<OPNsenseNeighborHistoryPanel mode="live" load={load} collected={1} />);
    await settle();
    expect(load).toHaveBeenCalledTimes(2);
    expect(screen.getByText(/192\.168\.1\.8/)).toBeTruthy();
  });

  it("contains a failed read and retries only that read", async () => {
    const load = vi.fn().mockRejectedValueOnce(new Error("private-secret")).mockResolvedValue(one());
    render(<OPNsenseNeighborHistoryPanel mode="live" load={load} />);
    await settle();
    expect(screen.getByRole("alert").textContent).toContain("Saved router reports could not be read");
    expect(screen.queryByText(/private-secret/)).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    await settle();
    expect(screen.getByText(/192\.168\.1\.8/)).toBeTruthy();
    expect(load).toHaveBeenCalledTimes(2);
  });

  it("does not read in demo mode and explains a missing enrolled scope", async () => {
    const load = vi.fn().mockResolvedValue(parseOPNsenseNeighborHistory({ scope_enrolled: false, as_of: "2026-09-26T12:01:00Z", reports: [], truncated: false }));
    const { rerender } = render(<OPNsenseNeighborHistoryPanel mode="demo" load={load} />);
    expect(screen.queryByRole("button")).toBeNull();
    expect(load).not.toHaveBeenCalled();
    rerender(<OPNsenseNeighborHistoryPanel mode="live" load={load} />);
    await settle();
    expect(screen.getByText("No network scope is enrolled for router reports.")).toBeTruthy();
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("rejects malformed source records", () => {
    expect(() => parseOPNsenseNeighborHistory({ scope_enrolled: true, scope_id: "scope.home", as_of: "2026-09-26T12:01:00Z", truncated: false,
      reports: [{ observation_id: "obs.one", captured_at: "2026-09-26T12:00:00Z", address: "192.168.1.8", hardware_address: "not-a-mac", interface: "lan", family: "ipv4" }] })).toThrow();
  });
});
