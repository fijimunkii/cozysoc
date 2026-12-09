import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { RefreshTick } from "../auto-read";
import { OPNsenseStatusPanel } from "./OPNsenseStatusPanel";
import { type OPNsenseCollectionClient } from "./opnsense-collection";
import { parseOPNsenseStatus, type OPNsenseStatus } from "./opnsense-status";

afterEach(() => { cleanup(); });

const settle = () => act(async () => { await Promise.resolve(); });
// Nothing is read until the person asks; this asks and lets the read settle.
async function check() { await act(async () => { fireEvent.click(screen.getByRole("button", { name: "Check OPNsense status" })); await Promise.resolve(); }); }

describe("OPNsenseStatusPanel", () => {
  it("asks the router only when the person checks, and links to the approved origin without credentials", async () => {
    const load = vi.fn().mockResolvedValue(parseOPNsenseStatus({ connected: true, endpoint: "https://192.168.1.1:8443", version: "26.7.4" }));
    render(<OPNsenseStatusPanel mode="live" connection="connected" load={load} />);
    await settle();
    expect(load).not.toHaveBeenCalled();
    expect(screen.getByText("Connected. Cozy SOC asks the router for its status only when you check.")).toBeTruthy();
    await check();
    expect(load).toHaveBeenCalledTimes(1);
    expect(screen.getByText(/^Checked/)).toBeTruthy();
    const link = screen.getByRole("link", { name: "Open OPNsense admin UI" });
    expect(link.getAttribute("href")).toBe("https://192.168.1.1:8443");
    expect(link.getAttribute("target")).toBe("_blank");
    expect(link.getAttribute("rel")).toContain("noreferrer");
    expect(screen.getByText(/does not prove network coverage/)).toBeTruthy();
    expect(screen.queryByText(/no background polling/i)).toBeNull();
  });

  it("does not ask the router again when the page refreshes, only when asked", async () => {
    const load = vi.fn().mockResolvedValue(parseOPNsenseStatus({ connected: true, endpoint: "https://192.168.1.1:8443", version: "26.7.4" }));
    const { rerender } = render(<RefreshTick.Provider value={1}><OPNsenseStatusPanel mode="live" load={load} /></RefreshTick.Provider>);
    await check();
    rerender(<RefreshTick.Provider value={2}><OPNsenseStatusPanel mode="live" load={load} /></RefreshTick.Provider>);
    await settle();
    expect(load).toHaveBeenCalledTimes(1);
    fireEvent.click(screen.getByRole("button", { name: "Check again" }));
    await settle();
    expect(load).toHaveBeenCalledTimes(2);
  });

  it("says no router is connected without asking anything, when the capability list says so", async () => {
    const load = vi.fn();
    render(<OPNsenseStatusPanel mode="live" connection="not-connected" load={load} />);
    await settle();
    expect(screen.getByText(/^Not connected\./)).toBeTruthy();
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.queryByRole("button")).toBeNull();
    expect(load).not.toHaveBeenCalled();
  });

  it("says so when the answer to a check is that nothing is connected", async () => {
    render(<OPNsenseStatusPanel mode="live" load={vi.fn().mockResolvedValue(parseOPNsenseStatus({ connected: false }))} />);
    await check();
    expect(screen.getByText(/^Not connected\./)).toBeTruthy();
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.getByRole("button", { name: "Check again" })).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Review one router neighbor collection" })).toBeNull();
  });

  it("shows nothing remembered about a connection once the capability list says it is gone", async () => {
    const load = vi.fn().mockResolvedValue(parseOPNsenseStatus({ connected: true, endpoint: "https://192.168.1.1:8443", version: "26.7.4" }));
    const { rerender, unmount } = render(<OPNsenseStatusPanel mode="live" connection="connected" load={load} />);
    await check();
    expect(screen.getByText("26.7.4")).toBeTruthy();
    // Disconnected in Terminal; the page's refresh brings the new capability list.
    rerender(<OPNsenseStatusPanel mode="live" connection="not-connected" load={load} />);
    expect(screen.getByText(/^Not connected\./)).toBeTruthy();
    expect(screen.queryByText("26.7.4")).toBeNull();
    expect(screen.queryByRole("button")).toBeNull();
    expect(screen.queryByRole("link")).toBeNull();
    // The same after leaving Tools and coming back.
    unmount();
    const back = render(<OPNsenseStatusPanel mode="live" connection="not-connected" load={load} />);
    expect(screen.queryByText("26.7.4")).toBeNull();
    expect(screen.queryByRole("button")).toBeNull();
    expect(load).toHaveBeenCalledTimes(1);
    // Another service is connected later. Nothing of the first one's answer
    // is shown for it; it has to be asked.
    back.rerender(<OPNsenseStatusPanel mode="live" connection="connected" load={load} />);
    expect(screen.queryByText("26.7.4")).toBeNull();
    expect(screen.getByRole("button", { name: /^Check .* status$/ })).toBeTruthy();
    expect(load).toHaveBeenCalledTimes(1);
  });

  it("contains a failed read and retries only when asked", async () => {
    const load = vi.fn().mockRejectedValueOnce(new Error("private-secret")).mockResolvedValue(parseOPNsenseStatus({ connected: true, endpoint: "https://192.168.1.1", version: "26.7.4" }));
    render(<OPNsenseStatusPanel mode="live" load={load} />);
    await check();
    expect(screen.getByRole("alert").textContent).toContain("OPNsense status could not be read");
    expect(screen.queryByText(/private-secret/)).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    await settle();
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.getByText("26.7.4")).toBeTruthy();
    expect(load).toHaveBeenCalledTimes(2);
  });

  it("withholds a same-host link, never probes in demo mode and stops a read when the demo replaces live", async () => {
    const load = vi.fn().mockResolvedValue(parseOPNsenseStatus({ connected: true, endpoint: "https://192.168.1.1", version: "26.7.4" }));
    const { rerender } = render(<OPNsenseStatusPanel mode="demo" load={load} webHostname="192.168.1.1" />);
    expect(screen.queryByRole("button")).toBeNull();
    expect(load).not.toHaveBeenCalled();
    rerender(<OPNsenseStatusPanel mode="live" load={load} webHostname="192.168.1.1" />);
    await settle();
    expect(load).not.toHaveBeenCalled();
    await check();
    expect(screen.getByText(/withholds the direct link/)).toBeTruthy();
    expect(screen.queryByRole("link", { name: "Open OPNsense admin UI" })).toBeNull();
    let signal: AbortSignal | undefined;
    const pending = (s: AbortSignal) => { signal = s; return new Promise<OPNsenseStatus>(() => undefined); };
    rerender(<OPNsenseStatusPanel mode="live" load={pending} webHostname="192.168.1.1" />);
    fireEvent.click(screen.getByRole("button", { name: /^Check/ }));
    rerender(<OPNsenseStatusPanel mode="demo" load={pending} webHostname="192.168.1.1" />);
    expect(signal?.aborted).toBe(true);
  });

  it("rejects unsafe status payloads", () => {
    expect(() => parseOPNsenseStatus({ connected: true, endpoint: "https://key:secret@192.168.1.1", version: "26.7.4" })).toThrow();
    expect(() => parseOPNsenseStatus({ connected: true, endpoint: "http://192.168.1.1", version: "26.7.4" })).toThrow();
    expect(() => parseOPNsenseStatus({ connected: true, endpoint: "https://192.168.1.1", version: "26.7.3" })).toThrow();
  });

  it("requires an explicit review before one router read, then says the saved reports may have changed", async () => {
    const load = vi.fn().mockResolvedValue(parseOPNsenseStatus({ connected: true, endpoint: "https://192.168.50.1", version: "26.7.4" }));
    const review = { review_id: "r".repeat(43), expires_at: "2999-01-01T00:00:00Z", endpoint: "https://192.168.50.1", scope_id: "scope.home",
      interface: { interface_name: "en0", interface_index: 7, prefixes: ["192.168.50.0/24"] }, max_rows_per_family: 256 as const };
    const collection: OPNsenseCollectionClient = { review: vi.fn().mockResolvedValue(review), decide: vi.fn().mockResolvedValue({ outcome: "completed", result: {
      scope_id: "scope.home", read: 2, ipv4_total: 2, ipv6_total: 0, ipv4_truncated: false, ipv6_truncated: false,
      inserted: 1, deduplicated: 0, skipped_outside_scope: 1, skipped_duplicate: 0 } }) };
    const onCollected = vi.fn();
    render(<OPNsenseStatusPanel mode="live" load={load} collection={collection} onCollected={onCollected} />);
    await check();
    expect(collection.review).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "Review one router neighbor collection" }));
    expect(await screen.findByText(/consider up to 256 rows from each/)).toBeTruthy();
    expect(screen.getByText("192.168.50.0/24")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Check again" })).toHaveProperty("disabled", true);
    expect(collection.decide).not.toHaveBeenCalled();
    expect(onCollected).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "Approve one read" }));
    await waitFor(() => expect(collection.decide).toHaveBeenCalledWith(review, true));
    expect(await screen.findByText(/Read 2 router rows/)).toBeTruthy();
    expect(onCollected).toHaveBeenCalledTimes(1);
    expect(load).toHaveBeenCalledTimes(1);
  });

  it("does not report a collection after a decline", async () => {
    const load = vi.fn().mockResolvedValue(parseOPNsenseStatus({ connected: true, endpoint: "https://192.168.50.1", version: "26.7.4" }));
    const review = { review_id: "r".repeat(43), expires_at: "2999-01-01T00:00:00Z", endpoint: "https://192.168.50.1", scope_id: "scope.home",
      interface: { interface_name: "en0", interface_index: 7, prefixes: ["192.168.50.0/24"] }, max_rows_per_family: 256 as const };
    const collection: OPNsenseCollectionClient = { review: vi.fn().mockResolvedValue(review), decide: vi.fn().mockResolvedValue({ outcome: "declined" }) };
    const onCollected = vi.fn();
    render(<OPNsenseStatusPanel mode="live" load={load} collection={collection} onCollected={onCollected} />);
    await check();
    fireEvent.click(screen.getByRole("button", { name: "Review one router neighbor collection" }));
    fireEvent.click(await screen.findByRole("button", { name: "Decline" }));
    expect(await screen.findByText("No router neighbor read was approved.")).toBeTruthy();
    expect(collection.decide).toHaveBeenCalledWith(review, false);
    expect(onCollected).not.toHaveBeenCalled();
  });
});
