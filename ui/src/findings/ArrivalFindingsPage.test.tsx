import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { parseDeviceActivity } from "../activity/activity";
import { RefreshTick } from "../auto-read";
import { ArrivalFindingsPage } from "./ArrivalFindingsPage";
import type { ArrivalFindingItem, ArrivalFindingList } from "./arrivals";

afterEach(() => { cleanup(); vi.unstubAllGlobals(); });
const settle = () => act(async () => { await Promise.resolve(); await Promise.resolve(); });
const finding = (n: number, extra: Partial<ArrivalFindingItem> = {}): ArrivalFindingItem => ({ id: `finding.${n}`, scope_id: "scope.home", observed_at: `2026-09-26T16:0${n}:00Z`, recorded_at: `2026-09-26T16:0${n}:30Z`, evidence_observation_id: `obs.${n}`, evidence_retained: true, ...extra });
const list = (items: ArrivalFindingItem[], truncated = false): ArrivalFindingList => ({ as_of: "2026-09-26T17:00:00Z", truncated, items });
const activity = parseDeviceActivity({ configured: true, scope_id: "scope.home", since: "2026-09-25T17:00:00Z", as_of: "2026-09-26T17:00:00Z", truncated: false, items: [
  { id: "obs.2", kind: "first-observed", at: "2026-09-26T16:02:00Z", device_id: "device.phone", address_family: "ipv4", address: "192.0.2.20", hardware_address: "ba:af:9e:53:1a:ad",
    source: { observation_id: "obs.2", sensor_id: "sensor.dw", kind: "device-neighbor-seen", source_stream: "device-watch-neighbors", ingested_at: "2026-09-26T16:02:01Z", attribution: "device-watch:arp-cache" } },
  { id: "obs.1", kind: "first-observed", at: "2026-09-26T16:01:00Z", device_id: "device.tv", user_label: "Living Room TV", address_family: "ipv4", address: "192.0.2.10", hardware_address: "00:11:22:33:44:55",
    source: { observation_id: "obs.1", sensor_id: "sensor.dw", kind: "device-neighbor-seen", source_stream: "device-watch-neighbors", ingested_at: "2026-09-26T16:01:01Z", attribution: "device-watch:arp-cache" } },
] });

describe("arrival findings page", () => {
  it("reads by itself and names each new device by what is known about it", async () => {
    const load = vi.fn(async () => list([finding(1), finding(2), finding(3), finding(4, { evidence_retained: false })]));
    render(<ArrivalFindingsPage mode="live" onNavigate={() => undefined} activity={activity} load={load} />);
    expect(screen.getByRole("status").textContent).toContain("Reading retained findings");
    await settle();
    expect(load).toHaveBeenCalledTimes(1);
    expect(screen.getByRole("heading", { name: "Living Room TV · 192.0.2.10" })).toBeTruthy();
    expect(screen.getByRole("heading", { name: "Unnamed device · 192.0.2.20" })).toBeTruthy();
    expect(screen.getByText(/\(private address\)/)).toBeTruthy();
    expect(screen.getAllByRole("heading", { name: "New device" })).toHaveLength(2);
    expect(screen.getByText(/no longer in the 24-hour activity window/)).toBeTruthy();
    expect(screen.getByText(/source observation has expired or is unavailable/i)).toBeTruthy();
    expect(screen.getByText(/not security verdicts or desktop notifications/i)).toBeTruthy();
    expect(screen.getByText(/arrival alone calls for no network action/i)).toBeTruthy();
    expect(screen.getByText("obs.3")).toBeTruthy();
  });

  it("marks one entry reviewed and says what that does not mean", async () => {
    const acknowledge = vi.fn(async () => "2026-09-26T17:05:00Z");
    render(<ArrivalFindingsPage mode="live" onNavigate={() => undefined} activity={activity} load={async () => list([finding(1)])} acknowledge={acknowledge} />);
    await settle();
    expect(screen.queryByRole("button", { name: /Mark all/ })).toBeNull();
    await act(async () => fireEvent.click(screen.getByRole("button", { name: /^Mark as reviewed/ })));
    expect(acknowledge).toHaveBeenCalledWith("finding.1");
    expect(screen.getByText(/^Reviewed/)).toBeTruthy();
    expect(screen.queryByRole("button", { name: /^Mark as reviewed/ })).toBeNull();
    expect(screen.getByText(/records review only; it does not verify identity or suppress later findings/)).toBeTruthy();
  });

  it("marks every unreviewed entry in one action, one request each, in order", async () => {
    const acknowledge = vi.fn(async () => "2026-09-26T17:05:00Z");
    render(<ArrivalFindingsPage mode="live" onNavigate={() => undefined} load={async () => list([finding(1), finding(2, { acknowledged_at: "2026-09-26T16:30:00Z" }), finding(3)])} acknowledge={acknowledge} />);
    await settle();
    await act(async () => fireEvent.click(screen.getByRole("button", { name: "Mark all 2 as reviewed" })));
    expect(acknowledge.mock.calls).toEqual([["finding.1"], ["finding.3"]]);
    expect(screen.getAllByText(/^Reviewed/)).toHaveLength(3);
    expect(screen.queryByRole("button", { name: /reviewed/i })).toBeNull();
  });

  it("stops at the first unconfirmed review, sends nothing more, and reads the list again on request", async () => {
    const acknowledge = vi.fn<(id: string) => Promise<string>>().mockResolvedValueOnce("2026-09-26T17:05:00Z").mockRejectedValueOnce(new Error("private-detail"));
    const load = vi.fn<() => Promise<ArrivalFindingList>>().mockResolvedValueOnce(list([finding(1), finding(2), finding(3)]))
      .mockResolvedValueOnce(list([finding(1, { acknowledged_at: "2026-09-26T17:05:00Z" }), finding(2, { acknowledged_at: "2026-09-26T17:05:01Z" }), finding(3)]));
    render(<ArrivalFindingsPage mode="live" onNavigate={() => undefined} load={load} acknowledge={acknowledge} />);
    await settle();
    await act(async () => fireEvent.click(screen.getByRole("button", { name: "Mark all 3 as reviewed" })));
    expect(acknowledge).toHaveBeenCalledTimes(2);
    expect(screen.getByRole("alert").textContent).toContain("could not be confirmed");
    expect(document.body.textContent).not.toContain("private-detail");
    for (const button of screen.getAllByRole("button", { name: /^Mark as reviewed/ })) expect((button as HTMLButtonElement).disabled).toBe(true);
    await act(async () => fireEvent.click(screen.getByRole("button", { name: "Refresh findings" })));
    await settle();
    expect(load).toHaveBeenCalledTimes(2);
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.getAllByText(/^Reviewed/)).toHaveLength(2);
    expect((screen.getByRole("button", { name: /^Mark as reviewed/ }) as HTMLButtonElement).disabled).toBe(false);
  });

  it("reads again with the app's refresh, contains a failed read, and retries it", async () => {
    const load = vi.fn<() => Promise<ArrivalFindingList>>().mockResolvedValueOnce(list([], true)).mockRejectedValueOnce(new Error("private-detail")).mockResolvedValue(list([finding(1)]));
    const tree = (tick: number) => <RefreshTick.Provider value={tick}><ArrivalFindingsPage mode="live" onNavigate={() => undefined} load={load} /></RefreshTick.Provider>;
    const { rerender } = render(tree(0));
    await settle();
    expect(screen.getByText(/No retained arrival findings. This does not prove that no devices joined/)).toBeTruthy();
    expect(screen.getByText("Older arrival findings are outside this bounded view.")).toBeTruthy();
    rerender(tree(1));
    await settle();
    expect(screen.getByRole("heading", { name: "Findings are temporarily unavailable" })).toBeTruthy();
    expect(document.body.textContent).not.toContain("private-detail");
    await act(async () => fireEvent.click(screen.getByRole("button", { name: "Retry findings" })));
    await settle();
    expect(screen.getByRole("heading", { name: "New device" })).toBeTruthy();
  });

  it("links to devices and activity, and reads nothing in the demo", async () => {
    const navigate = vi.fn();
    const load = vi.fn(async () => list([]));
    render(<ArrivalFindingsPage mode="live" onNavigate={navigate} load={load} />);
    await settle();
    fireEvent.click(screen.getByRole("button", { name: "Review devices" }));
    fireEvent.click(screen.getByRole("button", { name: "Review activity" }));
    expect(navigate.mock.calls).toEqual([["devices"], ["activity"]]);
    cleanup();
    const unread = vi.fn(async () => list([finding(1)]));
    render(<ArrivalFindingsPage mode="demo" onNavigate={navigate} load={unread} />);
    expect(screen.getByRole("heading", { name: "Arrival findings are live evidence only" })).toBeTruthy();
    expect(unread).not.toHaveBeenCalled();
  });

  it("records a reviewed state through the CSRF-protected route", async () => {
    const calls: string[] = [];
    vi.stubGlobal("fetch", vi.fn((input: string, init?: RequestInit) => {
      calls.push(input);
      const value = input === "/api/session" ? { csrf_token: "c".repeat(43) } : input.endsWith("/acknowledge")
        ? { finding_id: "finding.one", acknowledged_at: "2026-09-26T17:05:00Z", changed: true }
        : { as_of: "2026-09-26T17:00:00Z", truncated: false, items: [{ id: "finding.one", scope_id: "scope.home", observed_at: "2026-09-26T16:00:00Z", recorded_at: "2026-09-26T16:01:00Z", evidence_observation_id: "obs.one", evidence_retained: true }] };
      if (input.endsWith("/acknowledge")) expect(new Headers(init?.headers).get("X-Cozy-CSRF")).toBe("c".repeat(43));
      return Promise.resolve(new Response(JSON.stringify(value), { headers: { "Content-Type": "application/json" } }));
    }));
    render(<ArrivalFindingsPage mode="live" onNavigate={() => undefined} />);
    fireEvent.click(await screen.findByRole("button", { name: /^Mark as reviewed/ }));
    expect(await screen.findByText(/^Reviewed/)).toBeTruthy();
    expect(calls).toEqual(["/api/findings/arrivals", "/api/session", "/api/findings/arrivals/acknowledge"]);
  });
});
