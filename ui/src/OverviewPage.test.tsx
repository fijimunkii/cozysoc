import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import type { AppData } from "./app-data";
import { parseCoverageBundle } from "./coverage/bundle";
import { demoCoverageRaw } from "./demo/coverage";
import { parseDeviceList } from "./devices/devices";
import type { ArrivalFindingItem, ArrivalFindingList } from "./findings/arrivals";
import { findingsDoubt } from "./findings/ArrivalFindingsPage";
import { OverviewPage } from "./OverviewPage";
import { parseNetworkList } from "./setup/setup";

afterEach(cleanup);
const settle = () => act(async () => { await Promise.resolve(); });
const device = (n: number, state: "visible" | "uncertain", label?: string) => ({ id: `device.dw.${String(n).padStart(8, "0")}abcd${n}${n}${n}${n}`, ...(label ? { user_label: label } : {}), first_seen: "2026-09-09T20:00:00Z", last_seen: `2026-09-10T00:${String(10 + n).padStart(2, "0")}:00Z`, state });
function data(devices: ReturnType<typeof device>[] | null | "unconfigured"): AppData {
  return {
    coverage: parseCoverageBundle({ as_of: "2026-09-10T01:00:00Z", reports: [demoCoverageRaw] }),
    activity: null, tools: null,
    devices: devices === null ? null : devices === "unconfigured"
      ? parseDeviceList({ configured: false, as_of: "2026-09-10T01:00:00Z", devices: [], truncated: false })
      : parseDeviceList({ configured: true, scope_id: "scope.home", as_of: "2026-09-10T01:00:00Z", devices, truncated: false }),
    networks: parseNetworkList({ candidates: [], candidates_truncated: false }),
  };
}
const finding = (n: number, acknowledged = false): ArrivalFindingItem => ({ id: `finding.dw.arrival.${n}`, scope_id: "scope.home", observed_at: `2026-09-10T00:0${n}:00Z`, recorded_at: `2026-09-10T00:0${n}:00Z`, evidence_observation_id: `obs.dw.${n}`, evidence_retained: true, ...(acknowledged ? { acknowledged_at: "2026-09-10T00:30:00Z" } : {}) });
const findings = (items: ArrivalFindingItem[], truncated = false) => async (): Promise<ArrivalFindingList> => ({ as_of: "2026-09-10T01:00:00Z", items, truncated });
const connection = <article aria-label="Network checks">connection card</article>;

describe("overview", () => {
  it("answers devices, checks and coverage on one screen, with limits stated and no score", async () => {
    const navigate = vi.fn();
    render(<OverviewPage data={data([device(1, "visible", "Living Room TV"), device(2, "visible"), device(3, "uncertain")])} mode="live" connection={connection} onNavigate={navigate} loadFindings={findings([])} />);
    await settle();
    const devices = screen.getByRole("article", { name: "Devices" });
    expect(devices.textContent).toContain("2 visible now");
    expect(devices.textContent).toContain("1 not seen recently · 3 known");
    expect(screen.getByRole("article", { name: "Network checks" }).textContent).toBe("connection card");
    const coverage = screen.getByRole("article", { name: "Coverage" });
    expect(coverage.textContent).toContain("Active, with limits");
    expect(coverage.textContent).toMatch(/\d+ known limits? on what this Mac can see/);
    expect(document.body.textContent).not.toMatch(/%|score:|protected|secure/i);
    fireEvent.click(screen.getByRole("button", { name: "View devices" }));
    fireEvent.click(screen.getByRole("button", { name: "Review coverage" }));
    expect(navigate.mock.calls).toEqual([["devices"], ["coverage"]]);
  });

  it("lists the devices seen most recently by name, newest first, with a short reference instead of the full identifier", async () => {
    const many = [1, 2, 3, 4, 5, 6, 7, 8].map((n) => device(n, n % 2 ? "visible" : "uncertain", n === 8 ? "Kitchen speaker" : undefined));
    render(<OverviewPage data={data(many)} mode="live" connection={connection} onNavigate={() => undefined} loadFindings={findings([])} />);
    await settle();
    const rows = screen.getAllByRole("listitem");
    expect(rows).toHaveLength(6);
    expect(rows[0]!.textContent).toContain("Kitchen speaker");
    expect(rows[0]!.textContent).toContain("Last seen");
    expect(rows[1]!.textContent).toContain("Unnamed device");
    expect(rows[1]!.textContent).toContain("Ref abcd7777");
    expect(rows[1]!.textContent).toContain("Visible now");
    expect(document.body.textContent).not.toContain(many[6]!.id);
  });

  it("raises new devices only when some are unreviewed, and sends the user to review them", async () => {
    const navigate = vi.fn();
    render(<OverviewPage data={data([device(1, "visible")])} mode="live" connection={connection} onNavigate={navigate} loadFindings={findings([finding(1), finding(2, true), finding(3)])} />);
    expect(screen.queryByRole("status", { name: "New devices to review" })).toBeNull();
    await settle();
    const notice = screen.getByRole("status", { name: "New devices to review" });
    expect(notice.textContent).toContain("2 new devices to review");
    expect(notice.textContent).toContain("A device that changed its address can also appear as new.");
    fireEvent.click(screen.getByRole("button", { name: "Review" }));
    expect(navigate).toHaveBeenCalledWith("findings");
    cleanup();
    render(<OverviewPage data={data([device(1, "visible")])} mode="live" connection={connection} onNavigate={navigate} loadFindings={findings([finding(1)], true)} />);
    await settle();
    // The list holds only the newest findings, so a count from a cut list is a floor.
    expect(screen.getByRole("status", { name: "New devices to review" }).textContent).toContain("At least 1 new device to review");
    cleanup();
    render(<OverviewPage data={data([device(1, "visible")])} mode="live" connection={connection} onNavigate={navigate} loadFindings={findings([finding(1), finding(2)], true)} />);
    await settle();
    expect(screen.getByRole("status", { name: "New devices to review" }).textContent).toContain("At least 2 new devices to review");
    cleanup();
    render(<OverviewPage data={data([device(1, "visible")])} mode="live" connection={connection} onNavigate={navigate} loadFindings={findings([finding(1)])} />);
    await settle();
    expect(screen.getByRole("status", { name: "New devices to review" }).textContent).toContain("1 new device to review");
    expect(screen.getByRole("status", { name: "New devices to review" }).textContent).not.toContain("At least");
  });

  it("shows no new-device notice when all are reviewed, the read fails, Device Watch is off, or in the demo", async () => {
    const failing = vi.fn(async () => { throw new Error("private-detail"); });
    for (const view of [
      <OverviewPage data={data([device(1, "visible")])} mode="live" connection={connection} onNavigate={() => undefined} loadFindings={findings([finding(1, true)])} />,
      <OverviewPage data={data([device(1, "visible")])} mode="live" connection={connection} onNavigate={() => undefined} loadFindings={failing} />,
    ]) {
      render(view);
      await settle();
      expect(screen.queryByRole("status", { name: "New devices to review" })).toBeNull();
      expect(document.body.textContent).not.toContain("private-detail");
      cleanup();
    }
    const unread = vi.fn(findings([finding(1)]));
    render(<OverviewPage data={data("unconfigured")} mode="live" connection={connection} onNavigate={() => undefined} loadFindings={unread} />);
    await settle();
    expect(screen.getByRole("article", { name: "Devices" }).textContent).toContain("Not watching yet");
    cleanup();
    render(<OverviewPage data={data([device(1, "visible")])} mode="demo" connection={connection} onNavigate={() => undefined} loadFindings={unread} />);
    await settle();
    expect(screen.queryByRole("status", { name: "New devices to review" })).toBeNull();
    expect(unread).not.toHaveBeenCalled();
  });

  it("withdraws the new-device count while a review's outcome is unknown, until the findings are read again", async () => {
    let answer!: (value: ArrivalFindingList) => void;
    const load = vi.fn<() => Promise<ArrivalFindingList>>().mockResolvedValueOnce({ as_of: "2026-09-10T01:00:00Z", items: [finding(1), finding(2)], truncated: false })
      .mockImplementationOnce(() => new Promise((resolve) => { answer = resolve; }));
    render(<OverviewPage data={data([device(1, "visible")])} mode="live" connection={connection} onNavigate={() => undefined} loadFindings={load} />);
    await settle();
    expect(screen.getByRole("status", { name: "New devices to review" }).textContent).toContain("2 new devices");
    act(() => findingsDoubt.raise());
    expect(screen.queryByRole("status", { name: "New devices to review" })).toBeNull();
    expect(load).toHaveBeenCalledTimes(2);
    await act(async () => { answer({ as_of: "2026-09-10T01:01:00Z", items: [finding(1, true), finding(2)], truncated: false }); });
    expect(screen.getByRole("status", { name: "New devices to review" }).textContent).toContain("1 new device to review");
    findingsDoubt.settle();
  });

  it("counts only arrivals on the network being watched now, not ones left from a network since retired", async () => {
    const elsewhere = { ...finding(1), scope_id: "scope.retired" };
    render(<OverviewPage data={data([device(1, "visible")])} mode="live" connection={connection} onNavigate={() => undefined} loadFindings={findings([elsewhere])} />);
    await settle();
    expect(screen.queryByRole("status", { name: "New devices to review" })).toBeNull();
    cleanup();
    render(<OverviewPage data={data([device(1, "visible")])} mode="live" connection={connection} onNavigate={() => undefined} loadFindings={findings([elsewhere, finding(2)])} />);
    await settle();
    expect(screen.getByRole("status", { name: "New devices to review" }).textContent).toContain("1 new device to review");
  });

  it("does not infer presence or absence when the device read failed", async () => {
    render(<OverviewPage data={data(null)} mode="live" connection={connection} onNavigate={() => undefined} loadFindings={findings([finding(1)])} />);
    await settle();
    expect(screen.getByRole("article", { name: "Devices" }).textContent).toContain("Unavailable");
    expect(screen.getByText(/No current presence or absence is inferred/)).toBeTruthy();
    expect(screen.queryByRole("status", { name: "New devices to review" })).toBeNull();
  });
});
