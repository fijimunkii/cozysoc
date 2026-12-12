import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi, type Mock } from "vitest";

import type { AppData } from "./app-data";
import { App } from "./App";
import { parseDeviceActivity } from "./activity/activity";
import { parseCoverageBundle } from "./coverage/bundle";
import { parseDeviceList } from "./devices/devices";
import { demoCoverageRaw } from "./demo/coverage";
import { demoCapabilitiesRaw, demoStatusRaw } from "./demo/tools";
import { parseNetworkList, SetupRequestError } from "./setup/setup";
import { parseToolsSnapshot } from "./tools/tools";
import { parseGatewayCheckReview } from "./quality/gateway-check";
import type { AutomaticStatus } from "./quality/automatic-checks";
import { diagnosisFixture } from "./quality/diagnosis-fixtures.test-helper";
import { historyFixture } from "./quality/history-fixtures.test-helper";
import { httpsHistoryFixture } from "./quality/https-history-fixtures.test-helper";
import { resolverHistoryFixture } from "./quality/resolver-history-fixtures.test-helper";

const liveData: AppData = {
  coverage: parseCoverageBundle({ as_of: "2026-09-10T01:00:00Z", reports: [demoCoverageRaw] }),
  activity: parseDeviceActivity({ configured: true, scope_id: "scope.home", since: "2026-09-09T01:00:00Z", as_of: "2026-09-10T01:00:00Z", items: [{ id: "obs.one", kind: "observed", at: "2026-09-10T00:59:00Z", device_id: "device.one", user_label: "Living Room TV", address_family: "ipv4", address: "192.168.1.20", hardware_address: "02:00:00:00:00:01", source: { observation_id: "obs.one", sensor_id: "sensor.dw", kind: "device-neighbor-seen", source_stream: "device-watch-neighbors", ingested_at: "2026-09-10T00:59:01Z", attribution: "device-watch:arp-cache" } }], truncated: false }),
  tools: parseToolsSnapshot(demoStatusRaw, demoCapabilitiesRaw),
  devices: parseDeviceList({
    configured: true,
    scope_id: "scope.home",
    as_of: "2026-09-10T01:00:00Z",
    devices: [{ id: "device.one", user_label: "Living Room TV", first_seen: "2026-09-09T20:00:00Z", last_seen: "2026-09-10T00:59:00Z", state: "visible" }],
    truncated: false,
  }),
  networks: parseNetworkList({
    candidates: [{ interface_name: "en0", interface_index: 4, prefixes: ["192.168.1.0/24"] }],
    candidates_truncated: false,
    enrolled: {
      scope_id: "scope.home",
      enrolled_at: "2026-09-09T19:00:00Z",
      interface: { interface_name: "en0", interface_index: 4, prefixes: ["192.168.1.0/24"] },
    },
  }),
};

describe("App product navigation", () => {
  it("keeps coverage visible while a failed device projection makes presence and setup unavailable", async () => {
    const partial: AppData = { ...liveData, devices: null, devices_error: "Device evidence is temporarily unavailable." };
    const loadData = vi.fn().mockResolvedValueOnce(partial).mockResolvedValue(liveData);
    render(<App loadData={loadData} />);
    await screen.findByRole("status", { name: "Live controller data" });
    expect(screen.getByText("Unavailable", { selector: "strong" })).toBeTruthy();
    expect(screen.getByText(/The device read failed, so current presence is unknown/)).toBeTruthy();
    expect(screen.getByRole("heading", { name: "Device status is unavailable" })).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Pause Device Watch" })).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Devices" }));
    expect(screen.getByRole("heading", { name: "Device evidence is temporarily unavailable" })).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Retry device evidence" }));
    await waitFor(() => expect(loadData).toHaveBeenCalledTimes(2));
    expect(await screen.findByText("Living Room TV")).toBeTruthy();
  });

  it("opens guided setup directly from unconfigured Devices", async () => {
    const unconfigured: AppData = {
      ...liveData,
      coverage: parseCoverageBundle({ as_of: "2026-09-10T01:00:00Z", reports: [] }),
      devices: parseDeviceList({ configured: false, as_of: "2026-09-10T01:00:00Z", devices: [], truncated: false }),
      networks: parseNetworkList({ candidates: [], candidates_truncated: false }),
    };
    render(<App loadData={async () => unconfigured} />);
    await screen.findByRole("status", { name: "Live controller data" });
    fireEvent.click(screen.getByRole("button", { name: "Devices" }));
    expect(screen.getByRole("heading", { name: "Device visibility is not configured" })).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Open guided setup" }));
    expect(screen.getByRole("heading", { name: "Your home at a glance" })).toBe(document.activeElement);
  });

  it("offers coverage and a fresh read when a configured network has no devices yet", async () => {
    const empty: AppData = { ...liveData, devices: parseDeviceList({ configured: true, scope_id: "scope.home", as_of: "2026-09-10T01:00:00Z", devices: [], truncated: false }) };
    const loadData = vi.fn(async () => empty);
    render(<App loadData={loadData} />);
    await screen.findByRole("status", { name: "Live controller data" });
    fireEvent.click(screen.getByRole("button", { name: "Devices" }));
    expect(screen.getByText("No devices are visible yet")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Refresh device evidence" }));
    await waitFor(() => expect(loadData).toHaveBeenCalledTimes(2));
    fireEvent.click(screen.getByRole("button", { name: "Review coverage" }));
    expect(screen.getByRole("heading", { name: "Know what is visible. Know what is not." })).toBe(document.activeElement);
  });

  it("moves keyboard focus to the selected section without stealing it on a live refresh", async () => {
    const updated = { ...liveData, devices: parseDeviceList({
      configured: true,
      scope_id: "scope.home",
      as_of: "2026-09-10T01:01:00Z",
      devices: [...liveData.devices!.devices, { id: "device.two", first_seen: "2026-09-10T01:01:00Z", last_seen: "2026-09-10T01:01:00Z", state: "visible" }],
      truncated: false,
    }) };
    const loadData = vi.fn().mockResolvedValueOnce(liveData).mockResolvedValue(updated);
    render(<App loadData={loadData} />);
    await screen.findByRole("status", { name: "Live controller data" });
    const heading = screen.getByRole("heading", { level: 1 });
    expect(document.activeElement).not.toBe(heading);

    const devices = screen.getByRole("button", { name: "Devices" });
    devices.focus();
    fireEvent.click(devices);
    expect(heading.textContent).toBe("What Cozy SOC has actually seen");
    expect(document.activeElement).toBe(heading);

    fireEvent.click(screen.getByRole("button", { name: "Tools" }));
    expect(heading.textContent).toBe("What Cozy SOC can run");
    expect(document.activeElement).toBe(heading);
    fireEvent.click(screen.getByRole("button", { name: /^Device Watch/ }));
    fireEvent.click(screen.getByRole("button", { name: "View devices" }));
    expect(heading.textContent).toBe("What Cozy SOC has actually seen");
    expect(document.activeElement).toBe(heading);

    const refresh = screen.getByRole("button", { name: "Refresh" });
    refresh.focus();
    fireEvent.click(refresh);
    expect(await screen.findByText("Ref vice.two")).toBeTruthy();
    expect(loadData).toHaveBeenCalledTimes(2);
    expect(document.activeElement).toBe(refresh);
  });

  it("refreshes live evidence on a bounded visible-tab interval without resetting navigation", async () => {
    vi.useFakeTimers({ toFake: ["setInterval", "clearInterval"] });
    try {
      const next = { ...liveData, devices: parseDeviceList({
        configured: true,
        scope_id: "scope.home",
        as_of: "2026-09-10T01:01:00Z",
        devices: [
          ...liveData.devices!.devices,
          { id: "device.two", first_seen: "2026-09-10T01:01:00Z", last_seen: "2026-09-10T01:01:00Z", state: "visible" },
        ],
        truncated: false,
      }) };
      const loadData = vi.fn().mockResolvedValueOnce(liveData).mockResolvedValue(next);
      render(<App loadData={loadData} />);
      await screen.findByRole("status", { name: "Live controller data" });
      fireEvent.click(screen.getByRole("button", { name: "Devices" }));
      expect(screen.getByText("Living Room TV")).toBeTruthy();
      await act(async () => { vi.advanceTimersByTime(60_000); });
      expect(loadData).toHaveBeenCalledTimes(2);
      expect(screen.getByRole("heading", { name: "What Cozy SOC has actually seen" })).toBeTruthy();
      expect(screen.getByText("Ref vice.two")).toBeTruthy();
    } finally {
      vi.useRealTimers();
    }
  });

  it("hides stale presence and coverage after a failed refresh and recovers on retry", async () => {
    let rejectRefresh: (error: Error) => void = () => undefined;
    const loadData = vi.fn()
      .mockResolvedValueOnce(liveData)
      .mockImplementationOnce(() => new Promise<AppData>((_resolve, reject) => { rejectRefresh = reject; }))
      .mockResolvedValue(liveData);
    render(<App loadData={loadData} />);
    await screen.findByRole("status", { name: "Live controller data" });
    fireEvent.click(screen.getByRole("button", { name: "Devices" }));
    fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
    expect(screen.getByText("Living Room TV")).toBeTruthy();
    await waitFor(() => expect(loadData).toHaveBeenCalledTimes(2));
    await act(async () => { rejectRefresh(new Error("private controller diagnostic")); });
    expect(screen.getByRole("alert", { name: "Live evidence out of date" })).toBeTruthy();
    expect(screen.queryByText(/private controller diagnostic/)).toBeNull();
    expect(screen.queryByText("Living Room TV")).toBeNull();
    expect(screen.queryByRole("button", { name: /^More actions for Living Room TV/ })).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Overview" }));
    expect(screen.queryByRole("button", { name: "Pause Device Watch" })).toBeNull();
    expect(screen.getByRole("heading", { name: "Waiting for fresh evidence" })).toBeTruthy();
    expect(screen.queryByText("1 visible now")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Retry live read" }));
    await screen.findByRole("status", { name: "Live controller data" });
    expect(screen.getByRole("button", { name: "Pause Device Watch" })).toBeTruthy();
  });

  it("on return, starts the cards that offer an action over while the evidence on screen stays where it is", async () => {
    const visibility = vi.spyOn(document, "visibilityState", "get");
    try {
      const on: AutomaticStatus = { state: "on", gateway: "192.168.50.1", resolver_included: false, last_cycle_at: "2026-09-12T11:59:59Z", last_cycle: { gateway: "ran", resolver: "not-included" } };
      const loadAutomaticStatus = vi.fn(async () => on);
      const loadGatewayHistory = vi.fn(async () => historyFixture());
      let finishRefresh: (data: AppData) => void = () => undefined;
      const loadData = vi.fn().mockResolvedValueOnce(liveData).mockImplementationOnce(() => new Promise<AppData>((resolve) => { finishRefresh = resolve; }));
      render(<App loadData={loadData} loadAutomaticStatus={loadAutomaticStatus} loadGatewayHistory={loadGatewayHistory}
        loadResolverHistory={async () => resolverHistoryFixture()} loadHTTPSHistory={async () => httpsHistoryFixture()} loadQualityDiagnosis={async () => diagnosisFixture()}
        loadLocalQuality={async () => ({ enrolled: false as const, as_of: "2026-09-10T12:00:00Z" })} loadArrivalFindings={async () => ({ as_of: "2026-09-10T01:00:00Z", items: [], truncated: false })} />);
      await screen.findByRole("status", { name: "Live controller data" });
      fireEvent.click(screen.getByRole("button", { name: "Network" }));
      expect((await screen.findAllByText(/^Round-trip time to/)).length).toBeGreaterThan(0);
      await screen.findByRole("button", { name: "Turn off automatic checks" });
      const history = screen.getByRole("heading", { name: "Saved checks over time" });
      const automatic = screen.getByRole("heading", { name: "Automatic checks" });
      const statusReads = loadAutomaticStatus.mock.calls.length, historyReads = loadGatewayHistory.mock.calls.length;

      visibility.mockReturnValue("hidden"); fireEvent(document, new Event("visibilitychange"));
      visibility.mockReturnValue("visible"); fireEvent(document, new Event("visibilitychange"));
      // While the page refreshes, every card is the card it was, inert, and
      // nothing reads: the manual retry is on the status line, outside it.
      expect(screen.getByRole("heading", { name: "Automatic checks" })).toBe(automatic);
      expect(automatic.closest(".app-content")!.hasAttribute("inert")).toBe(true);
      expect(loadAutomaticStatus.mock.calls.length).toBe(statusReads);
      expect(loadGatewayHistory.mock.calls.length).toBe(historyReads);
      const retry = screen.getByRole("button", { name: "Retry" });
      expect(retry.closest("[inert]")).toBeNull();
      // Let the page start the read it asked for, then answer it.
      await act(async () => { await Promise.resolve(); });
      await act(async () => { finishRefresh(liveData); });
      // Once the fresh read has landed, the automatic-checks card is a new
      // card that reads for itself and offers nothing from before the tab was
      // away until that read answers.
      expect(screen.getByRole("heading", { name: "Automatic checks" })).not.toBe(automatic);
      expect(loadAutomaticStatus.mock.calls.length).toBeGreaterThan(statusReads);
      // The charts card is the same card, and reads again with the refresh.
      expect(screen.getByRole("heading", { name: "Saved checks over time" })).toBe(history);
      await waitFor(() => expect(loadGatewayHistory.mock.calls.length).toBeGreaterThan(historyReads));
      expect(screen.getAllByText(/^Round-trip time to/).length).toBeGreaterThan(0);
      await screen.findByRole("button", { name: "Turn off automatic checks" });
    } finally {
      visibility.mockRestore();
    }
  });

  describe("a check's outcome", () => {
    const review = () => { const now = Date.now(); return parseGatewayCheckReview({
      review_id: "a".repeat(43), created_at: new Date(now).toISOString(), expires_at: new Date(now + 30000).toISOString(),
      target: "192.168.50.1", source: "192.168.50.23", interface_name: "en0", interface_index: 4,
      prefixes: ["192.168.50.0/24"], budget: { max_attempts: 3, min_interval_ms: 1000, attempt_timeout_ms: 1000,
        total_timeout_ms: 5000, payload_bytes: 32, max_icmp_request_bytes: 120, max_concurrent_runs: 1, min_run_interval_ms: 60000 } }); };
    const warning = /^The result could not be confirmed after approval\. Traffic may have been sent\./;
    // Each live read answers with what the test hands it.
    function setup(decide: () => Promise<never>) {
      let answer: () => Promise<AppData> = async () => liveData;
      const loadData = vi.fn(() => answer());
      const gateway = { reviewGateway: vi.fn(async () => review()), decideGateway: vi.fn(decide) };
      render(<App loadData={loadData} gatewayCheckClient={gateway} loadAutomaticStatus={async () => ({ state: "off" as const, resolver_included: false })} loadGatewayHistory={async () => historyFixture()}
        loadResolverHistory={async () => resolverHistoryFixture()} loadHTTPSHistory={async () => httpsHistoryFixture()} loadQualityDiagnosis={async () => diagnosisFixture()}
        loadLocalQuality={async () => ({ enrolled: false as const, as_of: "2026-09-10T12:00:00Z" })} loadArrivalFindings={async () => ({ as_of: "2026-09-10T01:00:00Z", items: [], truncated: false })} />);
      return { gateway, loadData, answerWith: (next: () => Promise<AppData>) => { answer = next; } };
    }
    async function approve() {
      await screen.findByRole("status", { name: "Live controller data" });
      fireEvent.click(screen.getByRole("button", { name: "Network" }));
      fireEvent.click(screen.getByRole("tab", { name: "Run a check" }));
      fireEvent.change(screen.getByLabelText("Selected gateway address"), { target: { value: "192.168.50.1" } });
      fireEvent.click(screen.getByRole("button", { name: "Review one-shot check" }));
      fireEvent.click(await screen.findByRole("button", { name: "Approve one check to 192.168.50.1" }));
      expect(screen.getByText(/^Submitting this one approval/)).toBeTruthy();
    }
    let visibility: Mock<() => DocumentVisibilityState>;
    const away = () => { visibility.mockReturnValue("hidden"); fireEvent(document, new Event("visibilitychange")); visibility.mockReturnValue("visible"); fireEvent(document, new Event("visibilitychange")); };
    async function returnToTab() {
      away();
      await act(async () => { await Promise.resolve(); await Promise.resolve(); });
      await waitFor(() => expect(document.querySelector(".app-content")?.hasAttribute("inert") ?? false).toBe(false));
    }
    beforeEach(() => { visibility = vi.spyOn(document, "visibilityState", "get"); });
    afterEach(() => { visibility.mockRestore(); });

    it("outlives the check card starting over on a return while the check is still running", async () => {
      let lose: () => void = () => undefined;
      const { gateway } = setup(() => new Promise<never>((_resolve, reject) => { lose = () => reject(new Error("lost")); }));
      await approve();
      const card = screen.getByRole("heading", { name: "Check a selected gateway" });
      await returnToTab();
      // The card started over, and still says the decision is on its way: no
      // other check can be reviewed until it has an outcome.
      expect(screen.getByRole("heading", { name: "Check a selected gateway" })).not.toBe(card);
      expect(screen.getByText(/^Submitting this one approval/)).toBeTruthy();
      expect(screen.getByText("Last decision sent for 192.168.50.1.")).toBeTruthy();
      expect((screen.getByRole("button", { name: "Review one-shot check" }) as HTMLButtonElement).disabled).toBe(true);
      // The answer is lost after the card started over; the new card says so.
      await act(async () => { lose(); await Promise.resolve(); });
      // It arrived while this card was up, so this card reads it out.
      expect(screen.getByText(warning).closest("[aria-live]")?.getAttribute("aria-live")).toBe("assertive");
      // Seen in front once it has had its time to be heard, the warning
      // raises no tab mark when its card is put back while another view is
      // in front.
      await act(async () => { await new Promise((resolve) => setTimeout(resolve, 2100)); });
      fireEvent.click(screen.getByRole("tab", { name: "Status" }));
      await returnToTab();
      await act(async () => { await new Promise((resolve) => setTimeout(resolve, 20)); });
      expect(screen.getByRole("tab", { name: "Run a check" }).textContent).toBe("Run a check");
      fireEvent.click(screen.getByRole("tab", { name: "Run a check" }));
      // Put back with the warning, the card shows it without reading it out again.
      expect(screen.getByText(warning).closest("[aria-live]")).toBeNull();
      // A new review clears it, and a review never outlives a return.
      fireEvent.change(screen.getByLabelText("Selected gateway address"), { target: { value: "192.168.50.1" } });
      fireEvent.click(screen.getByRole("button", { name: "Review one-shot check" }));
      await screen.findByRole("button", { name: "Approve one check to 192.168.50.1" });
      expect(screen.queryByText(warning)).toBeNull();
      await returnToTab();
      expect(screen.queryByRole("group", { name: "Gateway check review" })).toBeNull();
      expect(screen.queryByText(warning)).toBeNull();
      expect(gateway.decideGateway).toHaveBeenCalledTimes(1);
    });

    it("outlives a failed refresh that withholds the page, and a refusal outlives a return", async () => {
      let refuse: () => void = () => undefined;
      const { answerWith } = setup(() => new Promise<never>((_resolve, reject) => { refuse = () => reject(new SetupRequestError("cooldown", "private", 429)); }));
      await approve();
      fireEvent.click(screen.getByRole("tab", { name: "Status" }));
      // The refusal arrives while the page is away; the page's return read fails.
      let fail: () => void = () => undefined;
      answerWith(() => new Promise<AppData>((_resolve, reject) => { fail = () => reject(new Error("offline")); }));
      away();
      await act(async () => { await Promise.resolve(); });
      await act(async () => { refuse(); await Promise.resolve(); });
      await act(async () => { fail(); await Promise.resolve(); });
      expect(screen.getByRole("heading", { name: "Waiting for fresh evidence" })).toBeTruthy();
      expect(screen.queryByRole("tab", { name: /^Run a check/ })).toBeNull();
      answerWith(async () => liveData);
      fireEvent.click(screen.getByRole("button", { name: "Retry live read" }));
      await screen.findByRole("status", { name: "Live controller data" });
      // Network is back on Status; the refusal, not yet seen, marks Run a check.
      await waitFor(() => expect(screen.getByRole("tab", { name: /^Run a check/ }).textContent).toContain("has an alert"));
      fireEvent.click(screen.getByRole("tab", { name: /^Run a check/ }));
      expect(document.querySelector(".gateway-check")!.textContent).toMatch(/No check was approved\./);
      await returnToTab();
      expect(document.querySelector(".gateway-check")!.textContent).toMatch(/No check was approved\./);
    });
  });

  it("keeps a view on screen after a return only briefly: one whose read has not answered in ten seconds is withheld", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "setInterval", "clearInterval"] });
    const visibility = vi.spyOn(document, "visibilityState", "get");
    try {
      const loadData = vi.fn().mockResolvedValueOnce(liveData).mockImplementation(() => new Promise<AppData>(() => undefined));
      render(<App loadData={loadData} />);
      await act(async () => { await Promise.resolve(); await Promise.resolve(); });
      expect(screen.getByRole("status", { name: "Live controller data" })).toBeTruthy();
      visibility.mockReturnValue("hidden"); fireEvent(document, new Event("visibilitychange"));
      visibility.mockReturnValue("visible"); fireEvent(document, new Event("visibilitychange"));
      expect(screen.getByRole("status", { name: "Refreshing live evidence" })).toBeTruthy();
      await act(async () => { vi.advanceTimersByTime(9_000); });
      expect(screen.getByRole("status", { name: "Refreshing live evidence" })).toBeTruthy();
      expect(screen.getByText("1 visible now")).toBeTruthy();
      await act(async () => { vi.advanceTimersByTime(1_500); });
      expect(screen.getByRole("alert", { name: "Live evidence out of date" })).toBeTruthy();
      expect(screen.queryByText("1 visible now")).toBeNull();
      expect(screen.getByRole("button", { name: "Retry live read" })).toBeTruthy();
    } finally {
      visibility.mockRestore();
      vi.useRealTimers();
    }
  });

  it("withholds the kept snapshot when the refresh after a return fails or takes too long", async () => {
    vi.useFakeTimers({ toFake: ["setInterval", "clearInterval", "Date"] });
    const visibility = vi.spyOn(document, "visibilityState", "get");
    try {
      let failRefresh: (error: Error) => void = () => undefined;
      const loadData = vi.fn().mockResolvedValueOnce(liveData)
        .mockImplementationOnce(() => new Promise<AppData>((_resolve, reject) => { failRefresh = reject; }))
        .mockResolvedValueOnce(liveData)
        .mockImplementation(() => new Promise<AppData>(() => undefined));
      render(<App loadData={loadData} />);
      await screen.findByRole("status", { name: "Live controller data" });
      const away = () => { visibility.mockReturnValue("hidden"); fireEvent(document, new Event("visibilitychange")); visibility.mockReturnValue("visible"); fireEvent(document, new Event("visibilitychange")); };
      away();
      expect(screen.getByRole("status", { name: "Refreshing live evidence" })).toBeTruthy();
      await act(async () => { await Promise.resolve(); });
      expect(loadData).toHaveBeenCalledTimes(2);
      await act(async () => { failRefresh(new Error("offline")); });
      expect(screen.getByRole("alert", { name: "Live evidence out of date" })).toBeTruthy();
      expect(screen.queryByText("1 visible now")).toBeNull();
      expect(screen.getByRole("heading", { name: "Waiting for fresh evidence" })).toBeTruthy();

      fireEvent.click(screen.getByRole("button", { name: "Retry live read" }));
      await act(async () => { await Promise.resolve(); await Promise.resolve(); });
      expect(screen.getByRole("status", { name: "Live controller data" })).toBeTruthy();
      // A refresh that never answers does not leave old evidence up for good.
      away();
      expect(screen.getByRole("status", { name: "Refreshing live evidence" })).toBeTruthy();
      await act(async () => { vi.advanceTimersByTime(120_000); });
      expect(screen.getByRole("alert", { name: "Live evidence out of date" }).textContent).toContain("has not been refreshed recently");
      expect(screen.queryByText("1 visible now")).toBeNull();
    } finally {
      visibility.mockRestore();
      vi.useRealTimers();
    }
  });

  it("does not poll a hidden tab, and on return keeps its prior snapshot on screen only as refreshing and inert", async () => {
    vi.useFakeTimers({ toFake: ["setInterval", "clearInterval"] });
    const visibility = vi.spyOn(document, "visibilityState", "get");
    try {
      let finishRefresh: (data: AppData) => void = () => undefined;
      const loadData = vi.fn().mockResolvedValueOnce(liveData)
        .mockImplementationOnce(() => new Promise<AppData>((resolve) => { finishRefresh = resolve; }));
      render(<App loadData={loadData} />);
      await screen.findByRole("status", { name: "Live controller data" });
      await act(async () => { await Promise.resolve(); });
      visibility.mockReturnValue("hidden");
      await act(async () => { vi.advanceTimersByTime(120_000); });
      expect(loadData).toHaveBeenCalledTimes(1);
      visibility.mockReturnValue("visible");
      fireEvent(document, new Event("visibilitychange"));
      // Nothing blanks, but nothing is offered as live or usable either.
      expect(screen.getByRole("status", { name: "Refreshing live evidence" }).textContent).toContain("last read");
      expect(screen.queryByRole("status", { name: "Live controller data" })).toBeNull();
      expect(screen.queryByRole("alert")).toBeNull();
      const kept = screen.getByText("1 visible now").closest(".app-content")!;
      expect(kept.hasAttribute("inert")).toBe(true);
      expect(kept.getAttribute("aria-busy")).toBe("true");
      await act(async () => { await Promise.resolve(); });
      await waitFor(() => expect(loadData).toHaveBeenCalledTimes(2));
      await act(async () => { finishRefresh(liveData); });
      expect(screen.getByRole("status", { name: "Live controller data" })).toBeTruthy();
      expect(screen.getByText("1 visible now").closest(".app-content")!.hasAttribute("inert")).toBe(false);
      expect(loadData).toHaveBeenCalledTimes(2);
    } finally {
      visibility.mockRestore();
      vi.useRealTimers();
    }
  });

  it("starts on a live evidence-based overview and navigates to devices, activity, coverage, and tools", async () => {
    render(<App loadData={async () => liveData} />);
    expect(await screen.findByRole("status", { name: "Live controller data" })).toBeTruthy();
    expect(screen.getByRole("heading", { name: "Your home at a glance" })).toBeTruthy();
    expect(screen.getByRole("heading", { name: "Watching your home network" })).toBeTruthy();
    expect(screen.getByText("Unsigned developer build")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Review coverage" }));
    expect(screen.getByRole("heading", { name: "Know what is visible. Know what is not." })).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Overview" }));
    expect(screen.getByText("1 visible now")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Overview" }).getAttribute("aria-current")).toBe("page");

    fireEvent.click(screen.getByRole("button", { name: "Devices" }));
    expect(screen.getByRole("heading", { name: "What Cozy SOC has actually seen" })).toBeTruthy();
    expect(screen.getByText("Living Room TV")).toBeTruthy();
    expect(screen.getByText("Visible now", { selector: ".presence-pill" })).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "Activity" }));
    expect(screen.getByRole("heading", { name: "What changed on your visible network" })).toBeTruthy();
    expect(screen.getByText("Other recent sightings (1)")).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "Coverage" }));
    expect(screen.getByRole("heading", { name: "Know what is visible. Know what is not." })).toBeTruthy();
    expect(screen.getByRole("heading", { name: "What Cozy SOC can see" })).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "Tools" }));
    expect(screen.getByRole("heading", { name: "What Cozy SOC can run" })).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: /^Device Watch/ }));
    expect(screen.getByRole("heading", { name: "Device Watch" })).toBeTruthy();
    expect(screen.getByText("Candidate; release validation is still pending.")).toBeTruthy();
  });

  it("keeps a label change's guard and its error when Devices is left while it saves", async () => {
    let fail: () => void = () => undefined;
    const labelDevice = vi.fn(() => new Promise<{ device_id: string; user_label: string; changed: boolean }>((_resolve, reject) => { fail = () => reject(new Error("write failed")); }));
    render(<App loadData={async () => liveData} deviceLabelClient={{ labelDevice }} />);
    expect(await screen.findByRole("status", { name: "Live controller data" })).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Devices" }));
    fireEvent.click(screen.getByRole("button", { name: /^More actions for Living Room TV/ }));
    fireEvent.click(screen.getByRole("menuitem", { name: "Rename…" }));
    fireEvent.change(screen.getByLabelText("Device label for Living Room TV"), { target: { value: "TV" } });
    fireEvent.click(screen.getByRole("button", { name: "Save label" }));
    // Leave Devices while the change is saving, and come back.
    fireEvent.click(screen.getByRole("button", { name: "Coverage" }));
    fireEvent.click(screen.getByRole("button", { name: "Devices" }));
    // The row still says the change is saving and offers no second one.
    expect(screen.getByText("Saving a label change…")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: /^More actions for Living Room TV/ }));
    expect(screen.queryByRole("menuitem", { name: "Rename…" })).toBeNull();
    expect(screen.queryByRole("menuitem", { name: "Clear label" })).toBeNull();
    fireEvent.keyDown(document.activeElement ?? document.body, { key: "Escape" });
    // A failure while the page was away is still reported on the row.
    fireEvent.click(screen.getByRole("button", { name: "Coverage" }));
    await act(async () => { fail(); await Promise.resolve(); });
    fireEvent.click(screen.getByRole("button", { name: "Devices" }));
    expect(screen.queryByText("Saving a label change…")).toBeNull();
    expect(screen.getByText("The label change failed. Existing device evidence and label state are unchanged.")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: /^More actions for Living Room TV/ }));
    expect(screen.getByRole("menuitem", { name: "Rename…" })).toBeTruthy();
    expect(labelDevice).toHaveBeenCalledTimes(1);
  });

  it("keeps core evidence live when only activity is unavailable", async () => {
    const degraded: AppData = { ...liveData, activity: null, activity_error: "Activity projection is temporarily unavailable." };
    render(<App loadData={async () => degraded} />);
    expect(await screen.findByRole("status", { name: "Live controller data" })).toBeTruthy();
    expect(screen.queryByRole("alert", { name: "Live monitoring unavailable" })).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: "Devices" }));
    expect(screen.getByText("Living Room TV")).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "Activity" }));
    expect(screen.getByRole("heading", { name: "Activity is temporarily unavailable" })).toBeTruthy();
    expect(screen.getByText("Activity projection is temporarily unavailable.")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Retry activity" })).toBeTruthy();

    fireEvent.click(screen.getByRole("button", { name: "Coverage" }));
    expect(screen.getByRole("heading", { name: "What Cozy SOC can see" })).toBeTruthy();
  });

  it("keeps core evidence live when only tools are unavailable", async () => {
    const degraded: AppData = { ...liveData, tools: null, tools_error: "Capability projection is temporarily unavailable." };
    render(<App loadData={async () => degraded} />);
    expect(await screen.findByRole("status", { name: "Live controller data" })).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Tools" }));
    expect(screen.getByRole("heading", { name: "Tool information is temporarily unavailable" })).toBeTruthy();
    expect(screen.getByText("Capability projection is temporarily unavailable.")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Retry tools" })).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Devices" }));
    expect(screen.getByText("Living Room TV")).toBeTruthy();
  });

  it("does not silently replace an unavailable controller with demo data", async () => {
    render(<App loadData={async () => Promise.reject(new Error("private offline diagnostic"))} />);
    expect(await screen.findByRole("alert", { name: "Live monitoring unavailable" })).toBeTruthy();
    expect(screen.queryByText(/private offline diagnostic/)).toBeNull();
    expect(screen.queryByRole("status", { name: "Synthetic demo data" })).toBeNull();
    expect(screen.queryByText("Living Room TV")).toBeNull();
  });

  it("keeps the synthetic label visible while navigating demo sections and never exposes live setup controls", async () => {
    render(<App loadData={async () => Promise.reject(new Error("offline"))} />);
    await screen.findByRole("alert", { name: "Live monitoring unavailable" });
    fireEvent.click(screen.getByRole("button", { name: "Use synthetic demo" }));
    expect(screen.getByRole("status", { name: "Synthetic demo data" })).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Pause Device Watch" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Enable Device Watch" })).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Devices" }));
    expect(screen.getByText("Living Room TV")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Activity" }));
    expect(screen.getByText("Address changed", { selector: ".activity-kind" })).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Tools" }));
    fireEvent.click(screen.getByRole("button", { name: /^Device Watch/ }));
    expect(screen.getByRole("heading", { name: "Device Watch" })).toBeTruthy();
    expect(screen.getByRole("status", { name: "Synthetic demo data" })).toBeTruthy();
  });

  describe("controller pause notice", () => {
    const paused: AppData = { ...liveData, pauses: { recorded_since: "2026-09-09T19:00:00Z", gap_count: 1, last_pause: { started_at: "2026-09-09T22:00:00Z", ended_at: "2026-09-10T00:30:00Z", gap_count: 1, paused_ms: 9_000_000 } } };
    const title = "Cozy SOC recorded none of its regular health checks for about 2 hours 30 minutes";
    const failedRead = /could not read its controller's record of gaps in its health checks/;
    const pauseStatus = () => Array.from(document.querySelectorAll<HTMLElement>('[role="status"].observation-pause-status'));
    // The one pause status region on the page, which must stay the same element
    // for a later message to be announced.
    const onlyPauseStatus = () => {
      const regions = pauseStatus();
      expect(regions).toHaveLength(1);
      return regions[0]!;
    };

    it("states a controller pause where status and coverage are read, and nowhere it could mislead", async () => {
      let rejectRefresh: (error: Error) => void = () => undefined;
      const loadData = vi.fn()
        .mockResolvedValueOnce(paused)
        .mockImplementationOnce(() => new Promise<AppData>((_resolve, reject) => { rejectRefresh = reject; }))
        .mockResolvedValue(liveData);
      render(<App loadData={loadData} />);
      await screen.findByRole("status", { name: "Live controller data" });
      const notice = screen.getByRole("region", { name: title });
      expect(notice.textContent).toContain("It recorded none between ");
      expect(notice.textContent).toContain("Cozy SOC may have missed activity in this period");
      expect(notice.textContent).not.toMatch(/nothing is known/i);
      // The pause does not replace or restate current evidence.
      expect(screen.getByText("1 visible now")).toBeTruthy();
      fireEvent.click(screen.getByRole("button", { name: "Coverage" }));
      expect(screen.getByRole("region", { name: title })).toBeTruthy();
      for (const other of ["Devices", "Activity", "Findings", "Tools"]) {
        fireEvent.click(screen.getByRole("button", { name: other }));
        expect(screen.queryByRole("region", { name: title })).toBeNull();
        expect(pauseStatus()).toEqual([]);
      }
      fireEvent.click(screen.getByRole("button", { name: "Overview" }));
      fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
      await waitFor(() => expect(loadData).toHaveBeenCalledTimes(2));
      await act(async () => { rejectRefresh(new Error("offline")); });
      // A stale view hides the pause with the rest of the live evidence.
      expect(screen.getByRole("alert", { name: "Live evidence out of date" })).toBeTruthy();
      expect(screen.queryByRole("region", { name: title })).toBeNull();
      expect(onlyPauseStatus().textContent).toBe("");
      fireEvent.click(screen.getByRole("button", { name: "Retry live read" }));
      await screen.findByRole("status", { name: "Live controller data" });
      // No pause read in this result: nothing is claimed either way.
      expect(screen.queryByRole("region", { name: title })).toBeNull();
      expect(screen.queryByText(failedRead)).toBeNull();
      expect(onlyPauseStatus().textContent).toBe("");
    });

    it("announces a pause read that fails on first load in a region that was already on the page", async () => {
      let resolveFirst: (data: AppData) => void = () => undefined;
      const loadData = vi.fn().mockImplementationOnce(() => new Promise<AppData>((resolve) => { resolveFirst = resolve; }));
      render(<App loadData={loadData} />);
      // Before any read has answered the region is present and silent.
      expect(screen.getByRole("status", { name: "Live data connection status" })).toBeTruthy();
      const status = onlyPauseStatus();
      expect(status.textContent).toBe("");
      await waitFor(() => expect(loadData).toHaveBeenCalledTimes(1));

      await act(async () => { resolveFirst({ ...liveData, pauses: null }); });
      await screen.findByRole("status", { name: "Live controller data" });
      expect(onlyPauseStatus()).toBe(status);
      expect(status.textContent).toMatch(failedRead);
      expect(status.textContent).toContain("Do not take that as continuous observation");
      expect(screen.queryByRole("region", { name: /regular health checks/ })).toBeNull();
      // The other evidence is unaffected.
      expect(screen.getByText("1 visible now")).toBeTruthy();
      // Coverage shows the same region, not a new one.
      fireEvent.click(screen.getByRole("button", { name: "Coverage" }));
      expect(onlyPauseStatus()).toBe(status);
      expect(status.textContent).toMatch(failedRead);
    });

    it("announces a pause read that fails after the first connection attempt failed", async () => {
      const loadData = vi.fn().mockRejectedValueOnce(new Error("offline")).mockResolvedValue({ ...liveData, pauses: null });
      render(<App loadData={loadData} />);
      await screen.findByRole("alert", { name: "Live monitoring unavailable" });
      const status = onlyPauseStatus();
      expect(status.textContent).toBe("");
      fireEvent.click(screen.getByRole("button", { name: "Retry live connection" }));
      await screen.findByRole("status", { name: "Live controller data" });
      expect(onlyPauseStatus()).toBe(status);
      expect(status.textContent).toMatch(failedRead);
    });

    it("announces a pause read that fails on recovery from a stale view", async () => {
      const loadData = vi.fn().mockResolvedValueOnce(paused).mockRejectedValueOnce(new Error("offline")).mockResolvedValue({ ...liveData, pauses: null });
      render(<App loadData={loadData} />);
      await screen.findByRole("status", { name: "Live controller data" });
      const status = onlyPauseStatus();
      expect(status.textContent).toBe("");
      expect(screen.getByRole("region", { name: title })).toBeTruthy();

      fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
      await screen.findByRole("alert", { name: "Live evidence out of date" });
      // Stale: the pause is withheld, and the region stays, silent.
      expect(screen.queryByRole("region", { name: title })).toBeNull();
      expect(onlyPauseStatus()).toBe(status);
      expect(status.textContent).toBe("");

      fireEvent.click(screen.getByRole("button", { name: "Retry live read" }));
      await screen.findByRole("status", { name: "Live controller data" });
      expect(onlyPauseStatus()).toBe(status);
      expect(status.textContent).toMatch(failedRead);
      expect(status.textContent).toContain("Do not take that as continuous observation");
      expect(screen.queryByRole("region", { name: title })).toBeNull();
    });

    it("announces a pause read that fails on refresh and recovers in the same region", async () => {
      const loadData = vi.fn().mockResolvedValueOnce(paused).mockResolvedValueOnce({ ...liveData, pauses: null }).mockResolvedValue(paused);
      render(<App loadData={loadData} />);
      await screen.findByRole("status", { name: "Live controller data" });
      const status = onlyPauseStatus();
      expect(status.textContent).toBe("");

      // The refresh keeps the page mounted, so the message lands in the status
      // region that was already there and is announced without moving focus.
      fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
      await waitFor(() => expect(loadData).toHaveBeenCalledTimes(2));
      await waitFor(() => expect(status.textContent).toMatch(failedRead));
      expect(onlyPauseStatus()).toBe(status);
      expect(screen.queryByRole("region", { name: title })).toBeNull();
      expect(screen.getByText("1 visible now")).toBeTruthy();

      fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
      await screen.findByRole("region", { name: title });
      expect(onlyPauseStatus()).toBe(status);
      expect(status.textContent).toBe("");
    });

    it("does not let a superseded refresh replace the newer pause read", async () => {
      let resolveSuperseded: (data: AppData) => void = () => undefined;
      const loadData = vi.fn()
        .mockResolvedValueOnce(liveData)
        .mockImplementationOnce(() => new Promise<AppData>((resolve) => { resolveSuperseded = resolve; }))
        .mockResolvedValue(paused);
      render(<App loadData={loadData} />);
      await screen.findByRole("status", { name: "Live controller data" });
      expect(screen.queryByRole("region", { name: title })).toBeNull();

      // The second refresh starts while the first is still waiting, as it does
      // when the first one's pause read is inside its grace.
      fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
      await waitFor(() => expect(loadData).toHaveBeenCalledTimes(2));
      fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
      await screen.findByRole("region", { name: title });
      expect(loadData).toHaveBeenCalledTimes(3);

      // The superseded refresh then answers with a failed pause read.
      await act(async () => { resolveSuperseded({ ...liveData, pauses: null }); });
      expect(screen.getByRole("region", { name: title })).toBeTruthy();
      expect(onlyPauseStatus().textContent).toBe("");
      expect(screen.queryByText(failedRead)).toBeNull();
    });

    it("never shows pauses in the synthetic demo", async () => {
      render(<App loadData={async () => Promise.reject(new Error("offline"))} />);
      await screen.findByRole("alert", { name: "Live monitoring unavailable" });
      fireEvent.click(screen.getByRole("button", { name: "Use synthetic demo" }));
      expect(screen.getByRole("status", { name: "Synthetic demo data" })).toBeTruthy();
      for (const page of ["Overview", "Coverage"]) {
        fireEvent.click(screen.getByRole("button", { name: page }));
        expect(screen.queryByText(/regular health checks|record of gaps/)).toBeNull();
        expect(onlyPauseStatus().textContent).toBe("");
      }
    });

    const noGap: AppData = { ...liveData, pauses: { recorded_since: "2026-09-09T19:00:00Z", gap_count: 0 } };
    type Visibility = { mockReturnValue: (state: DocumentVisibilityState) => unknown };
    const hide = (visibility: Visibility) => {
      visibility.mockReturnValue("hidden");
      fireEvent(document, new Event("visibilitychange"));
    };
    const show = (visibility: Visibility) => {
      visibility.mockReturnValue("visible");
      fireEvent(document, new Event("visibilitychange"));
    };
    const awayAndBack = (visibility: Visibility) => { hide(visibility); show(visibility); };
    const settle = () => act(async () => { await Promise.resolve(); await Promise.resolve(); });
    // A read the test answers by hand.
    const heldRead = () => {
      const read: { finish: (data: AppData) => void; load: () => Promise<AppData> } = { finish: () => undefined, load: () => new Promise<AppData>((resolve) => { read.finish = resolve; }) };
      return read;
    };

    it("does not let a refresh that began before the page was hidden set the view live", async () => {
      const visibility = vi.spyOn(document, "visibilityState", "get");
      try {
        const earlier = heldRead();
        const later = heldRead();
        const loadData = vi.fn().mockResolvedValueOnce(noGap).mockImplementationOnce(earlier.load).mockImplementationOnce(later.load);
        render(<App loadData={loadData} />);
        await screen.findByRole("status", { name: "Live controller data" });

        // A refresh has read a pause record with no gap in it and is still
        // waiting on another read when the computer sleeps.
        fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
        await waitFor(() => expect(loadData).toHaveBeenCalledTimes(2));
        awayAndBack(visibility);
        expect(screen.getByRole("status", { name: "Refreshing live evidence" })).toBeTruthy();
        // No second read starts beside the one in flight.
        await settle();
        expect(loadData).toHaveBeenCalledTimes(2);

        // The earlier read's last part arrives. Its pause record predates the
        // sleep, so it must not make the view live. One fresh read follows it.
        await act(async () => { earlier.finish(noGap); });
        expect(screen.getByRole("status", { name: "Refreshing live evidence" })).toBeTruthy();
        expect(screen.queryByRole("status", { name: "Live controller data" })).toBeNull();
        expect(screen.getByText("1 visible now").closest(".app-content")!.hasAttribute("inert")).toBe(true);
        await waitFor(() => expect(loadData).toHaveBeenCalledTimes(3));

        // The read made after the return carries the gap recorded meanwhile.
        await act(async () => { later.finish(paused); });
        expect(screen.getByRole("status", { name: "Live controller data" })).toBeTruthy();
        expect(screen.getByRole("region", { name: title })).toBeTruthy();
        await settle();
        expect(loadData).toHaveBeenCalledTimes(3);
      } finally {
        visibility.mockRestore();
      }
    });

    it("does not let a read that settles in the same turn as the return set the view live", async () => {
      const visibility = vi.spyOn(document, "visibilityState", "get");
      try {
        const earlier = heldRead();
        const later = heldRead();
        const loadData = vi.fn().mockResolvedValueOnce(noGap).mockImplementationOnce(earlier.load).mockImplementationOnce(later.load);
        render(<App loadData={loadData} />);
        await screen.findByRole("status", { name: "Live controller data" });
        fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
        await waitFor(() => expect(loadData).toHaveBeenCalledTimes(2));

        // The page returns and the read in flight answers before anything
        // else can run: it is already marked when its answer is handled.
        await act(async () => {
          hide(visibility);
          visibility.mockReturnValue("visible");
          document.dispatchEvent(new Event("visibilitychange"));
          earlier.finish(noGap);
        });
        expect(screen.getByRole("status", { name: "Refreshing live evidence" })).toBeTruthy();
        expect(screen.queryByRole("status", { name: "Live controller data" })).toBeNull();
        await waitFor(() => expect(loadData).toHaveBeenCalledTimes(3));
        await act(async () => { later.finish(paused); });
        expect(screen.getByRole("status", { name: "Live controller data" })).toBeTruthy();
        expect(screen.getByRole("region", { name: title })).toBeTruthy();
      } finally {
        visibility.mockRestore();
      }
    });

    it("starts no extra read however often the page is hidden and shown, and one when the read in flight settles", async () => {
      const visibility = vi.spyOn(document, "visibilityState", "get");
      try {
        const earlier = heldRead();
        const later = heldRead();
        const last = heldRead();
        const loadData = vi.fn().mockResolvedValueOnce(noGap).mockImplementationOnce(earlier.load).mockImplementationOnce(later.load).mockImplementationOnce(last.load);
        render(<App loadData={loadData} />);
        await screen.findByRole("status", { name: "Live controller data" });
        fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
        await waitFor(() => expect(loadData).toHaveBeenCalledTimes(2));

        for (let i = 0; i < 6; i++) {
          awayAndBack(visibility);
          await settle();
        }
        for (let i = 0; i < 6; i++) awayAndBack(visibility);
        await settle();
        expect(loadData).toHaveBeenCalledTimes(2);

        await act(async () => { earlier.finish(noGap); });
        await waitFor(() => expect(loadData).toHaveBeenCalledTimes(3));
        // More returns while the fresh read is in flight mark it too, and it
        // is replaced by one more when it settles, never by several at once.
        awayAndBack(visibility);
        awayAndBack(visibility);
        await settle();
        expect(loadData).toHaveBeenCalledTimes(3);
        await act(async () => { later.finish(paused); });
        expect(screen.queryByRole("status", { name: "Live controller data" })).toBeNull();
        expect(screen.queryByRole("region", { name: title })).toBeNull();
        await waitFor(() => expect(loadData).toHaveBeenCalledTimes(4));
        await act(async () => { last.finish(noGap); });
        expect(screen.getByRole("status", { name: "Live controller data" })).toBeTruthy();
        await settle();
        expect(loadData).toHaveBeenCalledTimes(4);
      } finally {
        visibility.mockRestore();
      }
    });

    it("starts one read, not two, when a visible page with nothing in flight is shown twice at once", async () => {
      const visibility = vi.spyOn(document, "visibilityState", "get");
      try {
        const later = heldRead();
        const loadData = vi.fn().mockResolvedValueOnce(noGap).mockImplementationOnce(later.load).mockResolvedValue(noGap);
        render(<App loadData={loadData} />);
        await screen.findByRole("status", { name: "Live controller data" });
        await settle();
        awayAndBack(visibility);
        awayAndBack(visibility);
        await waitFor(() => expect(loadData).toHaveBeenCalledTimes(2));
        await settle();
        expect(loadData).toHaveBeenCalledTimes(2);
      } finally {
        visibility.mockRestore();
      }
    });

    it("discards a read that was in flight when the page was hidden, even with no return yet", async () => {
      const visibility = vi.spyOn(document, "visibilityState", "get");
      try {
        const earlier = heldRead();
        const later = heldRead();
        const loadData = vi.fn().mockResolvedValueOnce(liveData).mockImplementationOnce(earlier.load).mockImplementationOnce(later.load);
        render(<App loadData={loadData} />);
        await screen.findByRole("status", { name: "Live controller data" });
        fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
        await waitFor(() => expect(loadData).toHaveBeenCalledTimes(2));
        hide(visibility);
        await act(async () => { earlier.finish(paused); });
        // Its result is not shown; one fresh read replaces it.
        expect(screen.queryByRole("region", { name: title })).toBeNull();
        await waitFor(() => expect(loadData).toHaveBeenCalledTimes(3));
        await act(async () => { later.finish(paused); });
        expect(screen.getByRole("region", { name: title })).toBeTruthy();
      } finally {
        visibility.mockRestore();
      }
    });

    it("does not let a first read that began before the page was hidden set the view live", async () => {
      const visibility = vi.spyOn(document, "visibilityState", "get");
      try {
        const earlier = heldRead();
        const later = heldRead();
        const loadData = vi.fn().mockImplementationOnce(earlier.load).mockImplementationOnce(later.load);
        render(<App loadData={loadData} />);
        await waitFor(() => expect(loadData).toHaveBeenCalledTimes(1));
        awayAndBack(visibility);
        await settle();
        expect(loadData).toHaveBeenCalledTimes(1);
        await act(async () => { earlier.finish(noGap); });
        expect(screen.getByRole("status", { name: "Live data connection status" })).toBeTruthy();
        expect(screen.queryByRole("status", { name: "Live controller data" })).toBeNull();
        await waitFor(() => expect(loadData).toHaveBeenCalledTimes(2));
        await act(async () => { later.finish(paused); });
        expect(screen.getByRole("status", { name: "Live controller data" })).toBeTruthy();
        expect(screen.getByRole("region", { name: title })).toBeTruthy();
      } finally {
        visibility.mockRestore();
      }
    });

    it("refreshes a first read from a background tab that is shown before its live view is rendered", async () => {
      // The app opens in a background tab and its first read is in flight
      // across a sleep. The read settles, its in-flight state is cleared, and
      // the tab is shown before the page has rendered the live view.
      const visibility = vi.spyOn(document, "visibilityState", "get");
      visibility.mockReturnValue("hidden");
      try {
        const beforeSleep = heldRead();
        const afterWake = heldRead();
        const loadData = vi.fn().mockImplementationOnce(beforeSleep.load).mockImplementationOnce(afterWake.load).mockResolvedValue(noGap);
        render(<App loadData={loadData} />);
        await waitFor(() => expect(loadData).toHaveBeenCalledTimes(1));
        await act(async () => {
          beforeSleep.finish(noGap);
          for (let i = 0; i < 10; i++) await Promise.resolve();
          visibility.mockReturnValue("visible");
          document.dispatchEvent(new Event("visibilitychange"));
        });
        // The just-published view is not shown as live: it is refreshing and
        // inert, and one fresh read starts.
        expect(screen.getByRole("status", { name: "Refreshing live evidence" })).toBeTruthy();
        expect(screen.queryByRole("status", { name: "Live controller data" })).toBeNull();
        expect(screen.getByText("1 visible now").closest(".app-content")!.hasAttribute("inert")).toBe(true);
        await waitFor(() => expect(loadData).toHaveBeenCalledTimes(2));
        await settle();
        expect(loadData).toHaveBeenCalledTimes(2);
        await act(async () => { afterWake.finish(paused); });
        expect(screen.getByRole("status", { name: "Live controller data" })).toBeTruthy();
        expect(screen.getByRole("region", { name: title })).toBeTruthy();
        await settle();
        expect(loadData).toHaveBeenCalledTimes(2);
      } finally {
        visibility.mockRestore();
      }
    });

    it("does not refresh an unavailable or demo view that the page has not rendered yet when the tab is shown", async () => {
      const visibility = vi.spyOn(document, "visibilityState", "get");
      visibility.mockReturnValue("hidden");
      try {
        let fail: (error: Error) => void = () => undefined;
        const loadData = vi.fn().mockImplementationOnce(() => new Promise<AppData>((_resolve, reject) => { fail = reject; }));
        render(<App loadData={loadData} />);
        await waitFor(() => expect(loadData).toHaveBeenCalledTimes(1));
        await act(async () => {
          fail(new Error("offline"));
          for (let i = 0; i < 10; i++) await Promise.resolve();
          visibility.mockReturnValue("visible");
          document.dispatchEvent(new Event("visibilitychange"));
        });
        expect(screen.getByRole("alert", { name: "Live monitoring unavailable" })).toBeTruthy();
        await settle();
        expect(loadData).toHaveBeenCalledTimes(1);
      } finally {
        visibility.mockRestore();
      }
    });

    it("replaces a first read that fails after the page was hidden, without calling the page unavailable", async () => {
      const visibility = vi.spyOn(document, "visibilityState", "get");
      try {
        let failEarlier: (error: Error) => void = () => undefined;
        const loadData = vi.fn()
          .mockImplementationOnce(() => new Promise<AppData>((_resolve, reject) => { failEarlier = reject; }))
          .mockResolvedValue(paused);
        render(<App loadData={loadData} />);
        await waitFor(() => expect(loadData).toHaveBeenCalledTimes(1));
        awayAndBack(visibility);
        await act(async () => { failEarlier(new Error("offline")); });
        await screen.findByRole("status", { name: "Live controller data" });
        expect(screen.queryByRole("alert", { name: "Live monitoring unavailable" })).toBeNull();
        expect(loadData).toHaveBeenCalledTimes(2);
      } finally {
        visibility.mockRestore();
      }
    });

    it("does not spend the one-time session token twice when the page is hidden during the first read", async () => {
      const visibility = vi.spyOn(document, "visibilityState", "get");
      window.history.replaceState(null, document.title, `/#bootstrap=${"b".repeat(43)}`);
      let releaseSession: () => void = () => undefined;
      const sessionHeld = new Promise<void>((resolve) => { releaseSession = resolve; });
      const requests: string[] = [];
      const made = (request: string) => requests.filter((entry) => entry === request).length;
      const json = (value: unknown, status = 200) => new Response(JSON.stringify(value), { status, headers: { "Content-Type": "application/json" } });
      // The web process accepts a bootstrap token once: a second exchange is refused.
      let exchanged = false;
      const fetcher = vi.spyOn(globalThis, "fetch").mockImplementation(async (input, init) => {
        const path = String(input);
        const method = init?.method ?? "GET";
        requests.push(`${method} ${path}`);
        if (path === "/api/session" && method === "POST") {
          if (exchanged) return json({ error: "unauthorized" }, 401);
          exchanged = true;
          await sessionHeld;
          return new Response(null, { status: 204 });
        }
        if (path === "/api/coverage") return json({ as_of: "2026-09-10T01:00:00Z", reports: [] });
        if (path === "/api/controller/pauses") return json({ recorded_since: "2026-09-09T19:00:00Z", gap_count: 0 });
        return json({ error: "unavailable" }, 503);
      });
      try {
        // The real loader: the first read exchanges the token before anything else.
        render(<App />);
        await waitFor(() => expect(made("POST /api/session")).toBe(1));
        awayAndBack(visibility);
        awayAndBack(visibility);
        await settle();
        expect(made("POST /api/session")).toBe(1);
        expect(made("GET /api/coverage")).toBe(0);

        releaseSession();
        await screen.findByRole("status", { name: "Live controller data" });
        expect(screen.queryByRole("alert", { name: "Live monitoring unavailable" })).toBeNull();
        // The interrupted first read was discarded and read again once, with
        // the session it had established.
        expect(made("POST /api/session")).toBe(1);
        expect(made("GET /api/coverage")).toBe(2);
      } finally {
        fetcher.mockRestore();
        visibility.mockRestore();
        window.history.replaceState(null, document.title, "/");
      }
    });

    it("starts no read on return to a page that is unavailable or showing the demo", async () => {
      const visibility = vi.spyOn(document, "visibilityState", "get");
      try {
        const loadData = vi.fn().mockRejectedValue(new Error("offline"));
        render(<App loadData={loadData} />);
        await screen.findByRole("alert", { name: "Live monitoring unavailable" });
        awayAndBack(visibility);
        fireEvent.click(screen.getByRole("button", { name: "Use synthetic demo" }));
        awayAndBack(visibility);
        await settle();
        expect(screen.getByRole("status", { name: "Synthetic demo data" })).toBeTruthy();
        expect(loadData).toHaveBeenCalledTimes(1);
      } finally {
        visibility.mockRestore();
      }
    });
  });

  it("answers the latest check on Overview, leads Network with the answer, keeps every check card one view away, and reads them without a click", async () => {
    const on: AutomaticStatus = { state: "on", gateway: "192.168.50.1", resolver_included: true, last_cycle_at: "2026-09-12T11:59:59Z", last_cycle: { gateway: "ran", resolver: "ran" } };
    const loadAutomaticStatus = vi.fn(async () => on);
    const loadGatewayHistory = vi.fn(async () => historyFixture());
    const loadResolverHistory = vi.fn(async () => { const history = resolverHistoryFixture(); history.runs[0]!.approval = "automatic"; return history; });
    const loadHTTPSHistory = vi.fn(async () => httpsHistoryFixture());
    const loadQualityDiagnosis = vi.fn(async () => diagnosisFixture());
    const loadLocalQuality = vi.fn(async () => ({ enrolled: false as const, as_of: "2026-09-10T12:00:00Z" }));
    render(<App loadData={async () => liveData} loadAutomaticStatus={loadAutomaticStatus} loadGatewayHistory={loadGatewayHistory} loadResolverHistory={loadResolverHistory}
      loadHTTPSHistory={loadHTTPSHistory} loadQualityDiagnosis={loadQualityDiagnosis} loadLocalQuality={loadLocalQuality} loadArrivalFindings={async () => ({ as_of: "2026-09-10T01:00:00Z", items: [], truncated: false })} />);
    await screen.findByRole("status", { name: "Live controller data" });
    const summary = screen.getByRole("article", { name: "Network checks" });
    await waitFor(() => expect(summary.textContent).toContain("Your router answered"));
    expect(summary.textContent).toContain("DNS: answer returned");
    // Overview carries the answer, not the forms and lists behind it.
    for (const name of ["Automatic checks", "Recent gateway checks", "Recent DNS checks", "Recent HTTPS checks", "Local connection", "Check a selected gateway"]) expect(screen.queryByRole("heading", { name })).toBeNull();
    expect(loadHTTPSHistory).not.toHaveBeenCalled();
    expect(loadQualityDiagnosis).not.toHaveBeenCalled();
    expect(loadLocalQuality).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole("button", { name: "View network checks" }));
    expect(document.activeElement).toBe(screen.getByRole("heading", { name: "How your connection is checking out" }));
    // Network leads with the answer: the schedule, the charts and the summaries.
    expect(screen.getByRole("tab", { name: "Status" }).getAttribute("aria-selected")).toBe("true");
    for (const name of ["Automatic checks", "Saved checks over time", "Local connection"]) expect(screen.getByRole("heading", { name })).toBeTruthy();
    for (const name of ["Recent gateway checks", "Check a selected gateway", "DNS check targets"]) expect(screen.queryByRole("heading", { name })).toBeNull();
    expect((await screen.findAllByText(/^Round-trip time to/)).length).toBeGreaterThan(0);
    expect(screen.getAllByText(/^DNS response time/).length).toBeGreaterThan(0);
    // Every view stays mounted, so the History card reads beside the chart.
    await waitFor(() => expect(loadHTTPSHistory).toHaveBeenCalledTimes(2));
    expect(loadQualityDiagnosis).toHaveBeenCalledTimes(1);
    expect(loadLocalQuality).toHaveBeenCalledTimes(1);
    expect(screen.queryByRole("button", { name: /^(Read|Load) / })).toBeNull();
    expect(document.body.textContent).not.toContain("no background polling");

    // The page's one refresh reads every card on screen again.
    const before = { gateway: loadGatewayHistory.mock.calls.length, https: loadHTTPSHistory.mock.calls.length, automatic: loadAutomaticStatus.mock.calls.length };
    fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
    await waitFor(() => {
      expect(loadGatewayHistory.mock.calls.length).toBeGreaterThan(before.gateway);
      expect(loadHTTPSHistory.mock.calls.length).toBeGreaterThan(before.https);
      expect(loadAutomaticStatus.mock.calls.length).toBeGreaterThan(before.automatic);
    });

    // Every other card is one view away, and reads as soon as it is shown.
    fireEvent.click(screen.getByRole("tab", { name: "History" }));
    expect(screen.getByRole("tab", { name: "History" }).getAttribute("aria-selected")).toBe("true");
    for (const name of ["Recent gateway checks", "Recent DNS checks", "Recent HTTPS checks"]) expect(screen.getByRole("heading", { name })).toBeTruthy();
    await waitFor(() => expect(screen.getAllByText(/All three requests answered/).length).toBeGreaterThan(0));
    expect(screen.queryByRole("heading", { name: "Automatic checks" })).toBeNull();
    // The views follow the arrow keys, and the view lasts across pages.
    fireEvent.keyDown(screen.getByRole("tab", { name: "History" }), { key: "Home" });
    expect(document.activeElement).toBe(screen.getByRole("tab", { name: "Status" }));
    fireEvent.keyDown(screen.getByRole("tab", { name: "Status" }), { key: "ArrowRight" });
    expect(screen.getByRole("tab", { name: "Run a check" }).getAttribute("aria-selected")).toBe("true");
    expect(screen.getByRole("heading", { name: "Check a selected gateway" })).toBeTruthy();
    fireEvent.keyDown(screen.getByRole("tab", { name: "Run a check" }), { key: "ArrowRight" });
    expect(screen.getByRole("heading", { name: "DNS check targets" })).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Devices" }));
    fireEvent.click(screen.getByRole("button", { name: "Network" }));
    expect(screen.getByRole("tab", { name: "Saved targets" }).getAttribute("aria-selected")).toBe("true");
    // A link from another page is about the automatic checks, so it opens Status.
    fireEvent.click(screen.getByRole("button", { name: "Overview" }));
    fireEvent.click(await screen.findByRole("button", { name: "View network checks" }));
    expect(screen.getByRole("tab", { name: "Status" }).getAttribute("aria-selected")).toBe("true");
    expect(screen.getByRole("heading", { name: "Automatic checks" })).toBeTruthy();
  });

  it("raises unreviewed new devices on Overview and opens Findings with their addresses", async () => {
    const activity = parseDeviceActivity({ configured: true, scope_id: "scope.home", since: "2026-09-09T01:00:00Z", as_of: "2026-09-10T01:00:00Z", truncated: false, items: [
      { id: "obs.new", kind: "first-observed", at: "2026-09-10T00:30:00Z", device_id: "device.one", user_label: "Living Room TV", address_family: "ipv4", address: "192.0.2.44", hardware_address: "00:11:22:33:44:55",
        source: { observation_id: "obs.new", sensor_id: "sensor.dw", kind: "device-neighbor-seen", source_stream: "device-watch-neighbors", ingested_at: "2026-09-10T00:30:01Z", attribution: "device-watch:arp-cache" } }] });
    const loadArrivalFindings = vi.fn(async () => ({ as_of: "2026-09-10T01:00:00Z", truncated: false,
      items: [{ id: "finding.new", scope_id: "scope.home", observed_at: "2026-09-10T00:30:00Z", recorded_at: "2026-09-10T00:30:02Z", evidence_observation_id: "obs.new", evidence_retained: true }] }));
    render(<App loadData={async () => ({ ...liveData, activity })} loadArrivalFindings={loadArrivalFindings} />);
    const notice = await screen.findByRole("status", { name: "New devices to review" });
    expect(notice.textContent).toContain("1 new device to review");
    // The same activity read names the device on Overview and Devices.
    expect(screen.getByText("192.0.2.44 · 00:11:22:33:44:55")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Review" }));
    expect(document.activeElement).toBe(screen.getByRole("heading", { name: "What Cozy SOC has recorded" }));
    expect(await screen.findByRole("heading", { name: "Living Room TV · 192.0.2.44" })).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Devices" }));
    expect(screen.getByText("192.0.2.44 · 00:11:22:33:44:55")).toBeTruthy();
    expect(document.body.textContent).not.toContain("device.one");
  });

  it("keeps core evidence live when only the local sample read fails", async () => {
    render(<App loadData={async () => liveData} loadLocalQuality={async () => { throw new Error("private-source-error"); }} />);
    await screen.findByRole("status", { name: "Live controller data" });
    fireEvent.click(screen.getByRole("button", { name: "Network" }));
    expect(await screen.findByText(/The local interface could not be read/)).toBeTruthy();
    expect(screen.queryByText(/private-source-error/)).toBeNull();
    expect(screen.getByRole("status", { name: "Live controller data" })).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Devices" }));
    expect(screen.getByText("Living Room TV")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Coverage" }));
    expect(screen.getByRole("heading", { name: "What Cozy SOC can see" })).toBeTruthy();
  });

  it("does not take a local sample while entering or navigating the synthetic demo", async () => {
    let reads = 0;
    render(<App loadData={async () => { throw new Error("offline"); }} loadLocalQuality={async () => { reads++; return { enrolled: false, as_of: "2026-09-10T12:00:00Z" }; }} />);
    await screen.findByRole("alert", { name: "Live monitoring unavailable" });
    fireEvent.click(screen.getByRole("button", { name: "Use synthetic demo" }));
    fireEvent.click(screen.getByRole("button", { name: "Network" }));
    expect(screen.getByText(/Synthetic demo: no local interface sample/)).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Tools" }));
    expect(screen.getByRole("status", { name: "Synthetic demo data" })).toBeTruthy();
    expect(reads).toBe(0);
  });
});
