import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { RefreshTick } from "../auto-read";
import { AdGuardStatusPanel } from "./AdGuardStatusPanel";
import { parseAdGuardStatus, type AdGuardStatus } from "./adguard-status";

afterEach(() => { cleanup(); vi.useRealTimers(); });

const connected = (overrides: Record<string, unknown> = {}) => parseAdGuardStatus({ connected: true, endpoint: "https://192.0.2.5:3000", version: "v0.107.79", running: true,
  protection_enabled: true, filtering_enabled: true, query_log_enabled: false, anonymized_clients: true, ...overrides });
const settle = () => act(async () => { await Promise.resolve(); });
// Nothing is read until the person asks; this asks and lets the read settle.
async function check() { await act(async () => { fireEvent.click(screen.getByRole("button", { name: "Check AdGuard Home status" })); await Promise.resolve(); }); }

describe("AdGuardStatusPanel", () => {
  it("asks the instance only when the person checks, and offers a deliberate credential-free admin link", async () => {
    const load = vi.fn().mockResolvedValue(connected());
    render(<AdGuardStatusPanel mode="live" connection="connected" load={load} />);
    await settle();
    expect(load).not.toHaveBeenCalled();
    expect(screen.getByText("Connected. Cozy SOC asks the AdGuard Home instance for its status only when you check.")).toBeTruthy();
    await check();
    expect(load).toHaveBeenCalledTimes(1);
    expect(screen.getByText(/^Checked/)).toBeTruthy();
    const link = screen.getByRole("link", { name: "Open AdGuard Home admin UI" });
    expect(link.getAttribute("href")).toBe("https://192.0.2.5:3000");
    expect(link.getAttribute("target")).toBe("_blank");
    expect(link.getAttribute("rel")).toContain("noreferrer");
    expect(screen.getByText(/not household coverage/)).toBeTruthy();
    expect(screen.getByText(/does not read DNS query history, change its settings, or prove any client is using it/)).toBeTruthy();
    expect(screen.queryByText(/no background polling/i)).toBeNull();
  });

  it("does not ask the instance again when the page refreshes, only when asked", async () => {
    const load = vi.fn().mockResolvedValue(connected());
    const { rerender } = render(<RefreshTick.Provider value={1}><AdGuardStatusPanel mode="live" load={load} /></RefreshTick.Provider>);
    await check();
    rerender(<RefreshTick.Provider value={2}><AdGuardStatusPanel mode="live" load={load} /></RefreshTick.Provider>);
    rerender(<RefreshTick.Provider value={3}><AdGuardStatusPanel mode="live" load={load} /></RefreshTick.Provider>);
    await settle();
    expect(load).toHaveBeenCalledTimes(1);
    fireEvent.click(screen.getByRole("button", { name: "Check again" }));
    await settle();
    expect(load).toHaveBeenCalledTimes(2);
    expect(screen.getByRole("link", { name: "Open AdGuard Home admin UI" })).toBeTruthy();
  });

  it("says no instance is connected without asking anything, when the capability list says so", async () => {
    const load = vi.fn().mockResolvedValue(connected());
    render(<AdGuardStatusPanel mode="live" connection="not-connected" load={load} />);
    await settle();
    expect(screen.getByText(/^Not connected\./)).toBeTruthy();
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.queryByRole("button")).toBeNull();
    expect(load).not.toHaveBeenCalled();
  });

  it("says so when the answer to a check is that nothing is connected, and can be checked again", async () => {
    const load = vi.fn().mockResolvedValueOnce(parseAdGuardStatus({ connected: false })).mockResolvedValue(connected());
    render(<AdGuardStatusPanel mode="live" load={load} />);
    expect(screen.getByText("Cozy SOC asks the AdGuard Home instance for its status only when you check.")).toBeTruthy();
    await check();
    expect(screen.getByText(/^Not connected\./)).toBeTruthy();
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.queryByRole("button", { name: "Review one DNS history collection" })).toBeNull();
    // Connected a moment later in Terminal: the card can be asked again.
    fireEvent.click(screen.getByRole("button", { name: "Check again" }));
    await settle();
    expect(screen.getByText("v0.107.79")).toBeTruthy();
    expect(load).toHaveBeenCalledTimes(2);
  });

  it("keeps nothing between visits: a card that comes back has to be asked again", async () => {
    const load = vi.fn().mockResolvedValue(connected());
    const first = render(<AdGuardStatusPanel mode="live" connection="connected" load={load} />);
    await check();
    expect(screen.getByText("v0.107.79")).toBeTruthy();
    first.unmount();
    render(<AdGuardStatusPanel mode="live" connection="connected" load={load} />);
    await settle();
    expect(load).toHaveBeenCalledTimes(1);
    expect(screen.queryByText("v0.107.79")).toBeNull();
    expect(screen.getByRole("button", { name: "Check AdGuard Home status" })).toBeTruthy();
  });

  it("shows nothing remembered about a connection once the capability list says it is gone", async () => {
    const load = vi.fn().mockResolvedValue(connected());
    const { rerender, unmount } = render(<AdGuardStatusPanel mode="live" connection="connected" load={load} />);
    await check();
    expect(screen.getByText("v0.107.79")).toBeTruthy();
    // Disconnected in Terminal; the page's refresh brings the new capability list.
    rerender(<AdGuardStatusPanel mode="live" connection="not-connected" load={load} />);
    expect(screen.getByText(/^Not connected\./)).toBeTruthy();
    expect(screen.queryByText("v0.107.79")).toBeNull();
    expect(screen.queryByRole("button")).toBeNull();
    expect(screen.queryByRole("link")).toBeNull();
    // The same after leaving Tools and coming back.
    unmount();
    const back = render(<AdGuardStatusPanel mode="live" connection="not-connected" load={load} />);
    expect(screen.queryByText("v0.107.79")).toBeNull();
    expect(screen.queryByRole("button")).toBeNull();
    expect(load).toHaveBeenCalledTimes(1);
    // Another service is connected later. Nothing of the first one's answer
    // is shown for it; it has to be asked.
    back.rerender(<AdGuardStatusPanel mode="live" connection="connected" load={load} />);
    expect(screen.queryByText("v0.107.79")).toBeNull();
    expect(screen.getByRole("button", { name: /^Check .* status$/ })).toBeTruthy();
    expect(load).toHaveBeenCalledTimes(1);
  });

  it("contains a failed read and retries only when asked", async () => {
    const load = vi.fn().mockRejectedValueOnce(new Error("private-secret")).mockResolvedValue(connected());
    render(<AdGuardStatusPanel mode="live" load={load} />);
    await check();
    expect(screen.getByRole("alert").textContent).toContain("AdGuard Home status could not be read");
    expect(screen.queryByText(/private-secret/)).toBeNull();
    expect(load).toHaveBeenCalledTimes(1);
    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    await settle();
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.getByText("v0.107.79")).toBeTruthy();
    expect(load).toHaveBeenCalledTimes(2);
  });

  it("bounds a read that does not answer", async () => {
    vi.useFakeTimers();
    let signal: AbortSignal | undefined;
    render(<AdGuardStatusPanel mode="live" load={(s) => { signal = s; return new Promise<AdGuardStatus>(() => undefined); }} />);
    fireEvent.click(screen.getByRole("button", { name: "Check AdGuard Home status" }));
    expect(screen.getByRole("status").textContent).toBe("Checking AdGuard Home…");
    act(() => { vi.advanceTimersByTime(6000); });
    expect(signal?.aborted).toBe(true);
    expect(screen.getByRole("alert")).toBeTruthy();
  });

  it("does not probe in demo mode and stops a read when the demo replaces live", async () => {
    const load = vi.fn();
    const { rerender } = render(<AdGuardStatusPanel mode="demo" load={load} />);
    expect(screen.queryByRole("button")).toBeNull();
    expect(load).not.toHaveBeenCalled();
    let signal: AbortSignal | undefined;
    const pending = vi.fn((s: AbortSignal) => { signal = s; return new Promise<AdGuardStatus>(() => undefined); });
    rerender(<AdGuardStatusPanel mode="live" load={pending} />);
    expect(pending).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "Check AdGuard Home status" }));
    expect(pending).toHaveBeenCalledTimes(1);
    rerender(<AdGuardStatusPanel mode="demo" load={pending} />);
    expect(signal?.aborted).toBe(true);
    expect(screen.getByText("Connect to the local controller to read a real AdGuard Home connection.")).toBeTruthy();
  });

  it("withholds a direct same-host admin link", async () => {
    const load = vi.fn().mockResolvedValue(connected({ endpoint: "http://127.0.0.1:3000", anonymized_clients: false }));
    render(<AdGuardStatusPanel mode="live" load={load} webHostname="127.0.0.1" />);
    await check();
    expect(screen.getByText(/withholds the direct link/)).toBeTruthy();
    expect(screen.queryByRole("link", { name: "Open AdGuard Home admin UI" })).toBeNull();
  });

  it("shows resolver-reported filter sources without URLs or custom rule text", async () => {
    const load = vi.fn().mockResolvedValue(connected({ anonymized_clients: false,
      filter_inventory: { blocklist_total: 1, allowlist_total: 0, truncated: false, sources: [{ kind: "blocklist", id: "7", name: "Example source", enabled: true, rules_count: 12, last_updated: "2026-09-25T12:00:00Z" }] } }));
    render(<AdGuardStatusPanel mode="live" load={load} />);
    await check();
    expect(screen.getByText("Filter lists reported by AdGuard Home · 1 blocklists, 0 allowlists")).toBeTruthy();
    expect(screen.getByText("Example source")).toBeTruthy();
    expect(screen.getByText(/12 rules/)).toBeTruthy();
    expect(screen.getByText(/not a verified source version/)).toBeTruthy();
    expect(screen.getByText(/Filter list metadata does not prove any client used filtering/)).toBeTruthy();
    expect(screen.queryByText(/private.example/)).toBeNull();
  });

  it("requires a separate review and decision before reading DNS history", async () => {
    const load = vi.fn().mockResolvedValue(connected({ query_log_enabled: true, anonymized_clients: false }));
    const review = vi.fn().mockResolvedValue({ review_id: "r".repeat(43), expires_at: "2999-01-01T00:00:00Z", endpoint: "https://192.0.2.5:3000", scope_id: "scope.home", interface: { interface_name: "en0", interface_index: 7, prefixes: ["192.0.2.0/24"] }, max_queries: 100, max_query_age_hours: 24 });
    const decide = vi.fn().mockResolvedValue({ outcome: "declined" });
    render(<AdGuardStatusPanel mode="live" load={load} collection={{ review, decide }} />);
    await check();
    expect(screen.getByRole("button", { name: "Review one DNS history collection" })).toBeTruthy();
    expect(review).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "Review one DNS history collection" }));
    await waitFor(() => expect(screen.getByRole("button", { name: "Approve one read" })).toBeTruthy());
    expect(screen.getByText(/192\.0\.2\.0\/24/)).toBeTruthy();
    // A review in progress is not replaced by another status read.
    expect(screen.getByRole("button", { name: "Check again" })).toHaveProperty("disabled", true);
    expect(decide).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "Decline" }));
    await waitFor(() => expect(screen.getByText("No DNS history read was approved.")).toBeTruthy());
    expect(decide).toHaveBeenCalledWith(expect.objectContaining({ scope_id: "scope.home" }), false);
    expect(load).toHaveBeenCalledTimes(1);
  });
});
