import { act, fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { demoCapabilitiesRaw, demoStatusRaw } from "../demo/tools";
import { RefreshTick, TabReturns } from "../auto-read";
import { parseToolsSnapshot } from "./tools";
import { ToolsPage } from "./ToolsPage";
import { parseStorageOverview } from "./storage";
import { parseRetentionApplyResult, parseRetentionPreview, parseRetentionSettings } from "./retention";
import { retentionApplyFixture, retentionPreviewFixture, retentionSettingsFixture } from "./retention-fixtures.test-helper";

// Opens a tool's tile; its panel shows below the tiles.
const openTool = (name: string) => fireEvent.click(screen.getByRole("button", { name: new RegExp(`^${name}`) }));

const storageRaw = (overrides: Record<string, unknown> = {}) => ({
  as_of: "2026-09-25T12:00:00Z", quota_state: "current", database_bytes: 1048576, used_bytes: 1048576, reusable_bytes: 0, max_bytes: 100 * 1048576,
  filesystem_state: "current", filesystem_supported: true, filesystem_total_bytes: 1000 * 1048576, filesystem_available_bytes: 500 * 1048576,
  retention: [{ class: "ephemeral", duration_seconds: 86400 }, { class: "short", duration_seconds: 7 * 86400 },
    { class: "standard", duration_seconds: 30 * 86400 }, { class: "audit", duration_seconds: 180 * 86400 }],
  inventory: { batch_evidence_records: 0, other_observations: 0, identity_claims: 0, coverage_samples: 0, findings: 0, audit_events: 0, saved_check_selections: 0, labeled_devices: 0 },
  device_deletions: { pending: 0, stuck: 0, stuck_error_classes: [] }, retention_apply: { state: "idle" },
  ...overrides,
});

describe("ToolsPage tiles", () => {
  const tile = (name: string) => screen.getByRole("button", { name: new RegExp(`^${name}`) });
  const badge = (name: string) => tile(name).querySelector(".tool-badge")?.textContent;
  const flagged = (name: string) => [...tile(name).querySelectorAll(".tool-badge")].some((node) => node.textContent === "Alert in card");
  const withServices = (adguard: "enabled" | "disabled", router: "enabled" | "disabled", verification = "verified") => parseToolsSnapshot(demoStatusRaw, { ...demoCapabilitiesRaw, capabilities: [
    ...demoCapabilitiesRaw.capabilities,
    { ...demoCapabilitiesRaw.capabilities[0]!, id: "adguard-home", display_name: "AdGuard Home", state: { ...demoCapabilitiesRaw.capabilities[0]!.state, desired: adguard, verification } },
    { ...demoCapabilitiesRaw.capabilities[0]!, id: "opnsense", display_name: "OPNsense", state: { ...demoCapabilitiesRaw.capabilities[0]!.state, desired: router, verification } },
  ] });

  it("lead with each tool's status, read from what the page already has", async () => {
    const names = vi.fn(async () => ({ enabled: true, approval_on: false, included: false }));
    await act(async () => {
      const stuck = (id: string) => ({ device_id: id, state: "stuck" as const, requested_at: "2026-09-25T11:00:00Z", hardware_addresses_kept: 1 });
      render(<ToolsPage tools={withServices("disabled", "enabled", "degraded")} storage={parseStorageOverview(storageRaw({ quota_state: "pressure" }))}
        mode="live" loadDeletions={async () => ({ deletions: [stuck("device.a"), stuck("device.b")], truncated: false })} onNavigate={() => undefined}
        deviceNames={{ load: names, client: { setDeviceNames: vi.fn() }, control: { review: vi.fn(), decide: vi.fn() } as never }} />);
    });
    expect(badge("Controller")).toBe("Running");
    expect(badge("Device names")).toBe("On");
    expect(badge("Storage")).toBe("Low space");
    expect(badge("Device deletions")).toBe("2 stuck");
    expect(badge("AdGuard Home")).toBe("Not set up");
    expect(badge("OPNsense")).toBe("Needs attention");
    expect(badge("Device Watch")).toBe("On · verified");
    expect(badge("Diagnostics")).toBe("On request");
    // No panel is open until a tile is chosen.
    for (const tile of screen.getAllByRole("button", { expanded: false })) expect(tile.getAttribute("aria-controls")).toMatch(/^tool-panel-/);
    expect(screen.queryByRole("heading", { name: "Local Cozy SOC controller" })).toBeNull();
  });

  it("never calls a tool healthy without a reading that says so", async () => {
    await act(async () => {
      render(<ToolsPage tools={parseToolsSnapshot(demoStatusRaw, demoCapabilitiesRaw)} storage={null} mode="live" loadDeletions={async () => { throw new Error("private"); }} onNavigate={() => undefined}
        deviceNames={{ load: async () => { throw new Error("private"); }, client: { setDeviceNames: vi.fn() }, control: { review: vi.fn(), decide: vi.fn() } as never }} />);
    });
    expect(badge("Device names")).toBe("Couldn't read");
    expect(badge("Storage")).toBe("Couldn't read");
    expect(badge("Device deletions")).toBe("Couldn't read");
    expect(badge("AdGuard Home")).toBe("Unknown");
    expect(badge("OPNsense")).toBe("Unknown");
    // The router's saved reports could not be read either (nothing answers
    // here): the closed card's alert shows on its tile.
    expect(flagged("OPNsense")).toBe(true);
  });

  it("open one at a time, and close by tile, button or Escape, returning focus to the tile", () => {
    render(<ToolsPage tools={parseToolsSnapshot(demoStatusRaw, demoCapabilitiesRaw)} onNavigate={() => undefined} />);
    const controller = screen.getByRole("button", { name: /^Controller/ });
    fireEvent.click(controller);
    expect(controller.getAttribute("aria-expanded")).toBe("true");
    // The opened card takes focus, so the next Tab goes into it.
    expect(document.activeElement).toBe(screen.getByRole("button", { name: "Close Controller" }));
    expect(screen.getByRole("heading", { name: "Local Cozy SOC controller" })).toBeTruthy();
    openTool("Device Watch");
    expect(controller.getAttribute("aria-expanded")).toBe("false");
    expect(screen.queryByRole("heading", { name: "Local Cozy SOC controller" })).toBeNull();
    const watch = screen.getByRole("heading", { name: "Device Watch" });
    fireEvent.keyDown(watch, { key: "Escape" });
    expect(screen.queryByRole("heading", { name: "Device Watch" })).toBeNull();
    expect(document.activeElement).toBe(screen.getByRole("button", { name: /^Device Watch/ }));
    fireEvent.click(controller);
    fireEvent.click(screen.getByRole("button", { name: "Close Controller" }));
    expect(screen.queryByRole("heading", { name: "Local Cozy SOC controller" })).toBeNull();
    expect(document.activeElement).toBe(controller);
    fireEvent.click(controller);
    fireEvent.click(controller);
    expect(controller.getAttribute("aria-expanded")).toBe("false");
    expect(document.activeElement).toBe(controller);
    // Escape on the tile itself closes its open card.
    fireEvent.click(controller);
    fireEvent.keyDown(controller, { key: "Escape" });
    expect(controller.getAttribute("aria-expanded")).toBe("false");
    // So does Escape after focus fell to the page, as when a check's button
    // goes away while the check runs.
    fireEvent.click(controller);
    (document.activeElement as HTMLElement).blur();
    fireEvent.keyDown(document.body, { key: "Escape" });
    expect(controller.getAttribute("aria-expanded")).toBe("false");
    expect(document.activeElement).toBe(controller);
  });

  it("leave the open card alone on Escape while the page is inert, as during a refresh", () => {
    const page = (inert: boolean) => <div inert={inert}><ToolsPage tools={parseToolsSnapshot(demoStatusRaw, demoCapabilitiesRaw)} onNavigate={() => undefined} /></div>;
    const { rerender, container } = render(page(false));
    const controller = container.querySelector<HTMLButtonElement>("button.tool-tile")!;
    fireEvent.click(controller);
    rerender(page(true));
    (document.activeElement as HTMLElement).blur();
    fireEvent.keyDown(document.body, { key: "Escape" });
    expect(controller.getAttribute("aria-expanded")).toBe("true");
    rerender(page(false));
    fireEvent.keyDown(document.body, { key: "Escape" });
    expect(controller.getAttribute("aria-expanded")).toBe("false");
  });

  it("follow a change made in the device-names card", async () => {
    const setDeviceNames = vi.fn(async (enabled: boolean) => ({ enabled, approval_on: false, included: false }));
    await act(async () => {
      render(<ToolsPage tools={parseToolsSnapshot(demoStatusRaw, demoCapabilitiesRaw)} mode="live" loadDeletions={async () => ({ deletions: [], truncated: false })} onNavigate={() => undefined}
        deviceNames={{ load: async () => ({ enabled: true, approval_on: false, included: false }), client: { setDeviceNames }, control: { review: vi.fn(), decide: vi.fn() } as never }} />);
    });
    expect(badge("Device names")).toBe("On");
    openTool("Device names");
    await act(async () => fireEvent.click(screen.getByRole("checkbox", { name: "Find device names automatically" })));
    expect(setDeviceNames).toHaveBeenCalledWith(false);
    expect(badge("Device names")).toBe("Off");
  });

  it("say what a check or a read in a closed card found: a service no longer connected, an alert, and nothing stale after a return", async () => {
    const answers: Record<string, unknown> = {
      "/api/opnsense/status": { connected: false },
      "/api/opnsense/neighbors": { scope_enrolled: false, as_of: "2026-09-25T12:00:00Z", reports: [], truncated: false },
    };
    const fetched = vi.fn((input: string) => input in answers
      ? Promise.resolve(new Response(JSON.stringify(answers[input]), { headers: { "Content-Type": "application/json" } }))
      : Promise.reject(new Error("unavailable")));
    vi.stubGlobal("fetch", fetched);
    try {
      const client = { previewRetention: vi.fn(), applyRetention: vi.fn() };
      const page = (returns: number) => <TabReturns.Provider value={returns}><ToolsPage tools={withServices("disabled", "enabled")} storage={parseStorageOverview(storageRaw())} mode="live" retentionClient={client}
        loadRetention={async () => { throw new Error("private"); }} loadDeletions={async () => ({ deletions: [], truncated: false })} onNavigate={() => undefined} /></TabReturns.Provider>;
      let view!: ReturnType<typeof render>;
      await act(async () => { view = render(page(0)); });
      // The retention setting could not be read: its closed card holds an alert.
      expect(badge("Storage")).toBe("Within quota");
      expect(flagged("Storage")).toBe(true);
      const region = screen.getAllByRole("status").find((node) => node.classList.contains("visually-hidden"))!;
      expect(region.textContent).toContain("Storage: The retention setting could not be read.");
      expect(badge("OPNsense")).toBe("Connected · verified");
      openTool("OPNsense");
      await act(async () => fireEvent.click(screen.getByRole("button", { name: "Check OPNsense status" })));
      openTool("Diagnostics");
      expect(badge("OPNsense")).toBe("Not connected");
      expect(region.textContent).toContain("OPNsense: Not connected.");
      // After the tab was away the card starts over, and so does its tile.
      await act(async () => { view.rerender(page(1)); });
      expect(badge("OPNsense")).toBe("Connected · verified");
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("announce a new alert in a closed card that already held one", async () => {
    let fail: (reason: Error) => void = () => undefined;
    const fetched = vi.fn((input: string) => input === "/api/opnsense/status"
      ? new Promise<Response>((_resolve, reject) => { fail = reject; })
      : Promise.reject(new Error("unavailable")));
    vi.stubGlobal("fetch", fetched);
    try {
      await act(async () => {
        render(<ToolsPage tools={withServices("disabled", "enabled")} mode="live" loadDeletions={async () => ({ deletions: [], truncated: false })} onNavigate={() => undefined} />);
      });
      const region = screen.getAllByRole("status").find((node) => node.classList.contains("visually-hidden"))!;
      // The saved router reports could not be read: the closed card already holds an alert.
      expect(region.textContent).toContain("OPNsense: Saved router reports could not be read.");
      openTool("OPNsense");
      await act(async () => fireEvent.click(screen.getByRole("button", { name: "Check OPNsense status" })));
      openTool("Diagnostics");
      await act(async () => fail(new Error("private")));
      expect(region.textContent).toContain("OPNsense status could not be read.");
      expect(region.textContent).toContain("Saved router reports could not be read.");
      expect(badge("OPNsense")).toBe("Check failed");
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("say a repeat check is under way rather than keep the earlier answer", async () => {
    let answer: (value: Response) => void = () => undefined;
    const fetched = vi.fn((input: string) => {
      if (input === "/api/opnsense/status" && fetched.mock.calls.filter((call) => call[0] === input).length > 1) return new Promise<Response>((resolve) => { answer = resolve; });
      if (input === "/api/opnsense/status") return Promise.resolve(new Response(JSON.stringify({ connected: true, endpoint: "https://192.0.2.1", version: "26.7.4" }), { headers: { "Content-Type": "application/json" } }));
      return Promise.reject(new Error("unavailable"));
    });
    vi.stubGlobal("fetch", fetched);
    try {
      await act(async () => {
        render(<ToolsPage tools={withServices("disabled", "enabled")} mode="live" loadDeletions={async () => ({ deletions: [], truncated: false })} onNavigate={() => undefined} />);
      });
      openTool("OPNsense");
      await act(async () => fireEvent.click(screen.getByRole("button", { name: "Check OPNsense status" })));
      expect(badge("OPNsense")).toBe("Connected · verified");
      await act(async () => fireEvent.click(screen.getByRole("button", { name: "Check again" })));
      expect(badge("OPNsense")).toBe("Checking…");
      await act(async () => answer(new Response(JSON.stringify({ connected: false }), { headers: { "Content-Type": "application/json" } })));
      expect(badge("OPNsense")).toBe("Not connected");
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("announce a closed tool that needs a look, and call a volume of unknown space unknown", async () => {
    await act(async () => {
      render(<ToolsPage tools={parseToolsSnapshot(demoStatusRaw, demoCapabilitiesRaw)} storage={parseStorageOverview(storageRaw({ filesystem_state: "unavailable", filesystem_supported: false }))}
        mode="live" loadDeletions={async () => { throw new Error("private"); }} onNavigate={() => undefined} />);
    });
    expect(badge("Storage")).toBe("Volume space unknown");
    const region = screen.getAllByRole("status").find((node) => node.classList.contains("visually-hidden"))!;
    expect(region.textContent).toContain("Storage: Volume space unknown.");
    expect(region.textContent).toContain("Device deletions: Couldn't read.");
    expect(region.textContent).not.toContain("Controller");
  });
});

describe("ToolsPage", () => {
  it("labels a release controller as a release build", () => {
    render(<ToolsPage tools={parseToolsSnapshot({ ...demoStatusRaw, controller_version: "0.1.1", build_channel: "release" }, demoCapabilitiesRaw)} onNavigate={() => undefined} />);
    expect(screen.getByText("0.1.1 · release build")).toBeTruthy();
  });

  it("tells whether an external service is connected from the capability list, without asking the service", () => {
    const fetched = vi.fn(() => Promise.reject(new Error("no request expected")));
    vi.stubGlobal("fetch", fetched);
    try {
      const withServices = (adguard: "enabled" | "disabled", router: "enabled" | "disabled") => parseToolsSnapshot(demoStatusRaw, { ...demoCapabilitiesRaw, capabilities: [
        ...demoCapabilitiesRaw.capabilities,
        { ...demoCapabilitiesRaw.capabilities[0]!, id: "adguard-home", state: { ...demoCapabilitiesRaw.capabilities[0]!.state, desired: adguard } },
        { ...demoCapabilitiesRaw.capabilities[0]!, id: "opnsense", state: { ...demoCapabilitiesRaw.capabilities[0]!.state, desired: router } },
      ] });
      const { unmount } = render(<ToolsPage tools={withServices("disabled", "enabled")} mode="live" loadDeletions={async () => ({ deletions: [], truncated: false })} onNavigate={() => undefined} />);
      openTool("AdGuard Home");
      expect(screen.getByText(/^Not connected\. Connect an existing instance/)).toBeTruthy();
      expect(screen.queryByRole("button", { name: "Check AdGuard Home status" })).toBeNull();
      openTool("OPNsense");
      expect(screen.getByText("Connected. Cozy SOC asks the router for its status only when you check.")).toBeTruthy();
      expect(screen.getByRole("button", { name: "Check OPNsense status" })).toBeTruthy();
      const asked = fetched.mock.calls.map((call) => String((call as unknown[])[0]));
      expect(asked.filter((url) => /adguard\/status|opnsense\/status/.test(url))).toEqual([]);
      unmount();
      // A list without the capability says nothing either way: the person can still check.
      render(<ToolsPage tools={parseToolsSnapshot(demoStatusRaw, demoCapabilitiesRaw)} mode="live" loadDeletions={async () => ({ deletions: [], truncated: false })} onNavigate={() => undefined} />);
      openTool("AdGuard Home");
      expect(screen.getByText("Cozy SOC asks the AdGuard Home instance for its status only when you check.")).toBeTruthy();
      expect(screen.getByRole("button", { name: "Check AdGuard Home status" })).toBeTruthy();
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("forgets an external service's answer when the tab comes back, so it is asked again before anything about it is shown", async () => {
    const answer = { connected: true, endpoint: "https://192.0.2.5:3000", version: "v0.107.79", running: true, protection_enabled: true, filtering_enabled: true, query_log_enabled: false, anonymized_clients: true };
    const fetched = vi.fn((input: string) => input === "/api/adguard/status"
      ? Promise.resolve(new Response(JSON.stringify(answer), { headers: { "Content-Type": "application/json" } }))
      : Promise.reject(new Error("unavailable")));
    vi.stubGlobal("fetch", fetched);
    try {
      const tools = parseToolsSnapshot(demoStatusRaw, demoCapabilitiesRaw);
      const page = (returns: number) => <TabReturns.Provider value={returns}><ToolsPage tools={tools} mode="live" loadDeletions={async () => ({ deletions: [], truncated: false })} onNavigate={() => undefined} /></TabReturns.Provider>;
      const { rerender } = render(page(0));
      openTool("AdGuard Home");
      fireEvent.click(screen.getByRole("button", { name: "Check AdGuard Home status" }));
      expect(await screen.findByText("v0.107.79")).toBeTruthy();
      const asked = () => fetched.mock.calls.filter((call) => call[0] === "/api/adguard/status").length;
      expect(asked()).toBe(1);
      rerender(page(1));
      expect(screen.queryByText("v0.107.79")).toBeNull();
      expect(screen.queryByRole("link", { name: "Open AdGuard Home admin UI" })).toBeNull();
      expect(screen.getByRole("button", { name: "Check AdGuard Home status" })).toBeTruthy();
      expect(asked()).toBe(1);
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it("keeps candidate and unmeasured claims explicit", () => {
    render(<ToolsPage tools={parseToolsSnapshot(demoStatusRaw, demoCapabilitiesRaw)} onNavigate={() => undefined} />);
    openTool("Controller");
    expect(screen.getByRole("heading", { name: "Local Cozy SOC controller" })).toBeTruthy();
    expect(screen.getByText("synthetic-demo · unsigned developer build")).toBeTruthy();
    openTool("Device Watch");
    expect(screen.getByRole("heading", { name: "Device Watch" })).toBeTruthy();
    expect(screen.getByText("Candidate; release validation is still pending.")).toBeTruthy();
    expect(screen.getByText("Not measured yet")).toBeTruthy();
    expect(screen.getByText("Built into Cozy SOC")).toBeTruthy();
    expect(screen.getAllByText("Verification passed").length).toBeGreaterThan(0);
    expect(screen.getByText("Coverage is still evaluated separately from this lifecycle state.")).toBeTruthy();
    expect(screen.getByText(/no separate engine UI/i)).toBeTruthy();
    expect(screen.getByRole("heading", { name: "What this capability collects" })).toBeTruthy();
    expect(screen.getByText("Collection starts only after network enrollment and separate Device Watch enablement. Device Watch sends no discovery probes or scans.")).toBeTruthy();
    expect(screen.getByText("Packet payloads and browsing history.")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Enable Device Watch" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Disable Device Watch" })).toBeNull();
    expect(screen.queryByText(/fully protected/i)).toBeNull();
  });

  it("reads device deletion status by itself in live mode only, and again with the page's refresh", async () => {
    const tools = parseToolsSnapshot(demoStatusRaw, demoCapabilitiesRaw);
    const pending = { device_id: "device.dw.one", state: "pending" as const, requested_at: "2026-09-25T11:00:00Z", hardware_addresses_kept: 1 };
    const load = vi.fn().mockResolvedValueOnce({ deletions: [], truncated: false }).mockResolvedValueOnce({ deletions: [pending], truncated: true });
    const page = (tick: number) => <RefreshTick.Provider value={tick}><ToolsPage tools={tools} mode="live" loadDeletions={load} onNavigate={() => undefined} /></RefreshTick.Provider>;
    let view!: ReturnType<typeof render>;
    await act(async () => { view = render(page(0)); });
    openTool("Device deletions");
    expect(screen.getByRole("heading", { level: 2, name: "Device deletions" })).toBeTruthy();
    expect(screen.getByText("No device deletions are pending, stuck or recently completed.")).toBeTruthy();
    expect(load).toHaveBeenCalledTimes(1);
    expect(screen.queryByRole("button", { name: /deletion status/ })).toBeNull();
    expect(screen.queryByText(/no background polling/i)).toBeNull();
    await act(async () => { view.rerender(page(1)); });
    expect(load).toHaveBeenCalledTimes(2);
    const records = screen.getByRole("list", { name: "Device deletion records" });
    expect(records.textContent).toContain("device.dw.one");
    expect(records.textContent).toContain("In progress: requested");
    expect(screen.getByText("More deletions exist than are listed.")).toBeTruthy();
    expect(screen.getByText(/stuck if a step stopped \(it retries and is never reported as complete\)/)).toBeTruthy();
    view.unmount();
    render(<ToolsPage tools={tools} onNavigate={() => undefined} />);
    expect(screen.queryByRole("heading", { name: "Device deletions" })).toBeNull();
    expect(load).toHaveBeenCalledTimes(2);
  });

  it("contains a failed deletion status read and retries only that read", async () => {
    const tools = parseToolsSnapshot(demoStatusRaw, demoCapabilitiesRaw);
    const load = vi.fn().mockRejectedValueOnce(new Error("private-secret")).mockResolvedValue({ deletions: [], truncated: false });
    await act(async () => { render(<ToolsPage tools={tools} mode="live" loadDeletions={load} onNavigate={() => undefined} />); });
    openTool("Device deletions");
    const card = screen.getByRole("heading", { name: "Device deletions" }).closest("section")!;
    expect(card.querySelector('[role="alert"]')?.textContent).toContain("Device deletion status could not be read");
    expect(card.textContent).not.toContain("private-secret");
    await act(async () => fireEvent.click(card.querySelector("button")!));
    expect(card.querySelector('[role="alert"]')).toBeNull();
    expect(load).toHaveBeenCalledTimes(2);
  });

  it("reads nothing live in the demo", () => {
    const fetchSpy = vi.spyOn(globalThis, "fetch");
    const loadDeletions = vi.fn(), loadRetention = vi.fn();
    render(<ToolsPage tools={parseToolsSnapshot(demoStatusRaw, demoCapabilitiesRaw)} mode="demo" loadDeletions={loadDeletions} loadRetention={loadRetention}
      retentionClient={{ previewRetention: vi.fn(), applyRetention: vi.fn() }} onNavigate={() => undefined} />);
    expect(loadDeletions).not.toHaveBeenCalled();
    expect(loadRetention).not.toHaveBeenCalled();
    expect(fetchSpy).not.toHaveBeenCalled();
    expect(screen.getByText("Connect to the local controller to read a real AdGuard Home connection.")).toBeTruthy();
    expect(screen.getByText("Connect to the local controller to read a real OPNsense connection.")).toBeTruthy();
    expect(screen.getByText("Connect to the local controller to inspect retained router reports.")).toBeTruthy();
    fetchSpy.mockRestore();
  });

  it("keeps secondary capability detail in the card, behind one disclosure", () => {
    render(<ToolsPage tools={parseToolsSnapshot(demoStatusRaw, demoCapabilitiesRaw)} onNavigate={() => undefined} />);
    openTool("Device Watch");
    const card = screen.getByRole("heading", { name: "Device Watch" }).closest("section")!;
    const more = card.querySelector("details.capability-more")!;
    expect(more.querySelector("summary")?.textContent).toBe("Platform support, resources and permissions");
    expect(more.hasAttribute("open")).toBe(false);
    for (const heading of ["Platform support", "Resource evidence", "Permissions"]) expect(more.textContent).toContain(heading);
    // What a capability collects stays in the open.
    expect(card.querySelector(".capability-data-handling")?.closest("details")).toBeNull();
  });

  it("routes Device Watch back to internal evidence views", () => {
    const navigate = vi.fn();
    render(<ToolsPage tools={parseToolsSnapshot(demoStatusRaw, demoCapabilitiesRaw)} onNavigate={navigate} />);
    openTool("Device Watch");
    fireEvent.click(screen.getByRole("button", { name: "View devices" }));
    fireEvent.click(screen.getByRole("button", { name: "View activity" }));
    fireEvent.click(screen.getByRole("button", { name: "View coverage" }));
    expect(navigate.mock.calls.map(([page]) => page)).toEqual(["devices", "activity", "coverage"]);
  });

  it("states the retention period once: the setting below says it, and the storage read above does not repeat it", async () => {
    const raw = {
      as_of: "2026-09-25T12:00:00Z", quota_state: "current", database_bytes: 80 * 1048576, used_bytes: 70 * 1048576, reusable_bytes: 10 * 1048576, max_bytes: 1000 * 1048576,
      filesystem_state: "full", filesystem_supported: true, filesystem_total_bytes: 1000 * 1048576, filesystem_available_bytes: 500 * 1048576,
      retention: [{ class: "ephemeral", duration_seconds: 86400 }, { class: "short", duration_seconds: 7 * 86400 }, { class: "standard", duration_seconds: 30 * 86400 }, { class: "audit", duration_seconds: 180 * 86400 }],
      inventory: { batch_evidence_records: 12, other_observations: 1, identity_claims: 2, coverage_samples: 3, findings: 0, audit_events: 4, saved_check_selections: 1, labeled_devices: 2 },
      device_deletions: { pending: 0, stuck: 0, stuck_error_classes: [] }, retention_apply: { state: "idle" },
    };
    const tools = parseToolsSnapshot(demoStatusRaw, demoCapabilitiesRaw);
    const storage = parseStorageOverview(raw);
    // Without the setting on screen (demo, or no mutation client) the storage card says it.
    const { unmount } = render(<ToolsPage tools={tools} storage={storage} onNavigate={() => undefined} />);
    expect(screen.getByText("Device evidence kept for").parentElement!.textContent).toContain("30 days");
    expect(screen.getByText("Retention change")).toBeTruthy();
    unmount();
    // With the setting on screen, which withholds itself after a change of
    // unknown outcome, the storage read does not state the same figures.
    const c = { previewRetention: vi.fn(), applyRetention: vi.fn() };
    await act(async () => { render(<ToolsPage tools={tools} storage={storage} mode="live" retentionClient={c} loadRetention={async () => parseRetentionSettings(retentionSettingsFixture())} loadDeletions={async () => ({ deletions: [], truncated: false })} onNavigate={() => undefined} />); });
    expect(screen.queryByText("Device evidence kept for")).toBeNull();
    expect(screen.queryByText("Retention change")).toBeNull();
    expect(screen.getByText(/Standard evidence is kept for 30 days/)).toBeTruthy();
    expect(screen.queryByText("Standard evidence")).toBeNull();
    expect(screen.getByText("Audit records")).toBeTruthy();
  });

  it("explains live database usage and retention without treating volume space as quota", () => {
    const storage = parseStorageOverview({
      as_of: "2026-09-25T12:00:00Z", quota_state: "pressure", database_bytes: 80 * 1048576,
      used_bytes: 70 * 1048576, reusable_bytes: 10 * 1048576, max_bytes: 100 * 1048576,
      filesystem_state: "full", filesystem_supported: true, filesystem_total_bytes: 1000 * 1048576,
      filesystem_available_bytes: 0, retention: [
        { class: "ephemeral", duration_seconds: 86400 }, { class: "short", duration_seconds: 7 * 86400 },
        { class: "standard", duration_seconds: 30 * 86400 }, { class: "audit", duration_seconds: 180 * 86400 },
      ],
      inventory: { batch_evidence_records: 12, other_observations: 1, identity_claims: 2, coverage_samples: 3, findings: 0, audit_events: 4, saved_check_selections: 1, labeled_devices: 2 },
      device_deletions: { pending: 1, stuck: 2, oldest_stuck_requested_at: "2026-09-25T11:00:00Z", stuck_error_classes: ["work-budget", "storage"] },
      retention_apply: { state: "stuck", phase: "batches", changed_at: "2026-09-25T10:00:00Z", attempts: 2, error_class: "corrupt-evidence", next_attempt_at: "2026-09-25T12:02:00Z" },
    });
    render(<ToolsPage tools={parseToolsSnapshot(demoStatusRaw, demoCapabilitiesRaw)} storage={storage} onNavigate={() => undefined} />);
    openTool("Storage");
    expect(screen.getByText("70 MiB")).toBeTruthy();
    expect(screen.getByText("100 MiB · Approaching quota")).toBeTruthy();
    expect(screen.getByText("0 MiB available · Volume full")).toBeTruthy();
    // The lead facts name what a person looks for; the rest is one click away.
    const lead = screen.getByText("Database in use").closest("dl")!;
    expect(lead.closest("details")).toBeNull();
    for (const label of ["Database quota", "Host volume", "Device evidence kept for", "Device deletions", "Retention change"]) expect(lead.textContent).toContain(label);
    expect(screen.getByText("Device evidence kept for").nextElementSibling?.textContent).toBe("30 days");
    expect(screen.getByText("180 days")).toBeTruthy();
    expect(screen.getByRole("heading", { name: "Stored data inventory" }).closest("details")?.querySelector("summary")?.textContent).toBe("Evidence expiry and stored records");
    expect(screen.getByText("Allocated database pages").nextElementSibling?.textContent).toBe("80 MiB");
    expect(screen.getByText(/Database quota and host-volume space are separate limits/).closest("details")?.className).toBe("card-limits");
    expect(screen.getByText(/These evidence deadlines do not delete saved network enrollment/)).toBeTruthy();
    expect(screen.getByText("Device Watch evidence records")).toBeTruthy();
    expect(screen.getByText(/^2 stuck, not complete, oldest requested .+ \(work budget exhausted, storage error\) · 1 in progress$/)).toBeTruthy();
    expect(screen.getByText(/^Stopped, not complete \(corrupt evidence\); retrying .+$/)).toBeTruthy();
  });

  it("shows an unreadable work summary as unavailable and keeps the rest of storage", () => {
    const storage = parseStorageOverview({
      as_of: "2026-09-25T12:00:00Z", quota_state: "current", database_bytes: 80 * 1048576,
      used_bytes: 70 * 1048576, reusable_bytes: 10 * 1048576, max_bytes: 100 * 1048576,
      filesystem_state: "current", filesystem_supported: true, filesystem_total_bytes: 1000 * 1048576,
      filesystem_available_bytes: 500 * 1048576, retention: [
        { class: "ephemeral", duration_seconds: 86400 }, { class: "short", duration_seconds: 7 * 86400 },
        { class: "standard", duration_seconds: 7 * 86400 }, { class: "audit", duration_seconds: 180 * 86400 },
      ],
      inventory: { batch_evidence_records: 12, other_observations: 1, identity_claims: 2, coverage_samples: 3, findings: 0, audit_events: 4, saved_check_selections: 1, labeled_devices: 2 },
      device_deletions: { unavailable: true, pending: 0, stuck: 0, stuck_error_classes: [] },
      retention_apply: { unavailable: true },
    });
    render(<ToolsPage tools={parseToolsSnapshot(demoStatusRaw, demoCapabilitiesRaw)} storage={storage} onNavigate={() => undefined} />);
    expect(screen.getAllByText("Status unavailable")).toHaveLength(2);
    expect(screen.getByText("70 MiB")).toBeTruthy();
  });

  it("keeps the retention setting through a failed storage re-read, but not across a return to the tab", async () => {
    const tools = parseToolsSnapshot(demoStatusRaw, demoCapabilitiesRaw);
    const storage = parseStorageOverview({
      as_of: "2026-09-25T12:00:00Z", quota_state: "current", database_bytes: 1048576, used_bytes: 1048576, reusable_bytes: 0, max_bytes: 100 * 1048576,
      filesystem_state: "current", filesystem_supported: true, filesystem_total_bytes: 1000 * 1048576, filesystem_available_bytes: 500 * 1048576,
      retention: [{ class: "ephemeral", duration_seconds: 86400 }, { class: "short", duration_seconds: 7 * 86400 },
        { class: "standard", duration_seconds: 30 * 86400 }, { class: "audit", duration_seconds: 180 * 86400 }],
      inventory: { batch_evidence_records: 0, other_observations: 0, identity_claims: 0, coverage_samples: 0, findings: 0, audit_events: 0, saved_check_selections: 0, labeled_devices: 0 },
      device_deletions: { pending: 0, stuck: 0, stuck_error_classes: [] }, retention_apply: { state: "idle" },
    });
    const load = async () => parseRetentionSettings(retentionSettingsFixture());
    const client = { previewRetention: vi.fn(), applyRetention: vi.fn() };
    const page = (returns: number, read: typeof storage | null) => <TabReturns.Provider value={returns}>
      <ToolsPage tools={tools} storage={read} storageError="Storage information is temporarily unavailable." mode="live" retentionClient={client} loadRetention={load} loadDeletions={async () => ({ deletions: [], truncated: false })} onNavigate={() => undefined} />
    </TabReturns.Provider>;
    let view!: ReturnType<typeof render>;
    await act(async () => { view = render(page(0, storage)); });
    openTool("Storage");
    expect(screen.getByRole("heading", { name: "Standard retention setting" })).toBeTruthy();
    // A later storage read fails: the setting stays, with whatever it was showing.
    await act(async () => { view.rerender(page(0, null)); });
    expect(screen.getByRole("heading", { name: "Standard retention setting" })).toBeTruthy();
    // After the tab was away, storage has to be read successfully again first.
    await act(async () => { view.rerender(page(1, null)); });
    expect(screen.queryByRole("heading", { name: "Standard retention setting" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Preview change" })).toBeNull();
    await act(async () => { view.rerender(page(1, storage)); });
    expect(screen.getByRole("heading", { name: "Standard retention setting" })).toBeTruthy();
  });

  it("offers the retention setting only in live mode, with storage read and a mutation client", async () => {
    const tools = parseToolsSnapshot(demoStatusRaw, demoCapabilitiesRaw);
    const storage = parseStorageOverview({
      as_of: "2026-09-25T12:00:00Z", quota_state: "current", database_bytes: 1048576, used_bytes: 1048576, reusable_bytes: 0, max_bytes: 100 * 1048576,
      filesystem_state: "current", filesystem_supported: true, filesystem_total_bytes: 1000 * 1048576, filesystem_available_bytes: 500 * 1048576,
      retention: [{ class: "ephemeral", duration_seconds: 86400 }, { class: "short", duration_seconds: 7 * 86400 },
        { class: "standard", duration_seconds: 30 * 86400 }, { class: "audit", duration_seconds: 180 * 86400 }],
      inventory: { batch_evidence_records: 0, other_observations: 0, identity_claims: 0, coverage_samples: 0, findings: 0, audit_events: 0, saved_check_selections: 0, labeled_devices: 0 },
      device_deletions: { pending: 0, stuck: 0, stuck_error_classes: [] }, retention_apply: { state: "idle" },
    });
    const load = vi.fn(async () => parseRetentionSettings(retentionSettingsFixture()));
    const client = { previewRetention: vi.fn(), applyRetention: vi.fn() };
    const demo = render(<ToolsPage tools={tools} storage={storage} mode="demo" retentionClient={client} loadRetention={load} onNavigate={() => undefined} />);
    expect(screen.queryByRole("heading", { name: "Standard retention setting" })).toBeNull();
    demo.unmount();
    // Without the storage overview, its unavailable notice stands alone.
    const unread = render(<ToolsPage tools={tools} storage={null} storageError="Storage information is temporarily unavailable." mode="live" retentionClient={client} loadRetention={load} onNavigate={() => undefined} />);
    expect(screen.queryByRole("heading", { name: "Standard retention setting" })).toBeNull();
    unread.unmount();
    expect(load).not.toHaveBeenCalled();
    await act(async () => { render(<ToolsPage tools={tools} storage={storage} mode="live" retentionClient={client} loadRetention={load} onNavigate={() => undefined} />); });
    openTool("Storage");
    expect(screen.getByRole("heading", { name: "Standard retention setting" })).toBeTruthy();
    expect(load).toHaveBeenCalledTimes(1);
    expect(client.previewRetention).not.toHaveBeenCalled();
  });

  it("keeps the retention control and its notice when the storage re-read after a change fails", async () => {
    const tools = parseToolsSnapshot(demoStatusRaw, demoCapabilitiesRaw);
    const storage = parseStorageOverview({
      as_of: "2026-09-25T12:00:00Z", quota_state: "current", database_bytes: 1048576, used_bytes: 1048576, reusable_bytes: 0, max_bytes: 100 * 1048576,
      filesystem_state: "current", filesystem_supported: true, filesystem_total_bytes: 1000 * 1048576, filesystem_available_bytes: 500 * 1048576,
      retention: [{ class: "ephemeral", duration_seconds: 86400 }, { class: "short", duration_seconds: 7 * 86400 },
        { class: "standard", duration_seconds: 30 * 86400 }, { class: "audit", duration_seconds: 180 * 86400 }],
      inventory: { batch_evidence_records: 0, other_observations: 0, identity_claims: 0, coverage_samples: 0, findings: 0, audit_events: 0, saved_check_selections: 0, labeled_devices: 0 },
      device_deletions: { pending: 0, stuck: 0, stuck_error_classes: [] }, retention_apply: { state: "idle" },
    });
    const load = vi.fn(async () => parseRetentionSettings(retentionSettingsFixture()));
    const client = {
      previewRetention: vi.fn(async (days: number) => parseRetentionPreview(retentionPreviewFixture(days), days)),
      applyRetention: vi.fn(async (_id: string, days: number) => parseRetentionApplyResult(retentionApplyFixture(days), days)),
    };
    const page = (overview: typeof storage | null, onRetryStorage: () => void) => <ToolsPage tools={tools} storage={overview}
      storageError={overview ? undefined : "Storage information is temporarily unavailable."} mode="live" retentionClient={client} loadRetention={load}
      onRetryStorage={onRetryStorage} onNavigate={() => undefined} />;
    let view!: ReturnType<typeof render>;
    // The re-read the change asks for fails: the overview is replaced by its notice.
    const onRetryStorage = vi.fn(() => { view.rerender(page(null, onRetryStorage)); });
    await act(async () => { view = render(page(storage, onRetryStorage)); });
    openTool("Storage");
    await act(async () => fireEvent.click(screen.getByRole("radio", { name: /^90 days/ })));
    await act(async () => fireEvent.click(screen.getByRole("button", { name: "Preview change" })));
    await act(async () => fireEvent.click(screen.getByRole("button", { name: "Set standard retention to 90 days" })));
    expect(onRetryStorage).toHaveBeenCalledTimes(1);
    expect(screen.getByText("Storage information is temporarily unavailable.")).toBeTruthy();
    expect(screen.getByRole("heading", { name: "Standard retention setting" })).toBeTruthy();
    expect(screen.getByText(/Standard retention is now 90 days \(was 30 days\)/)).toBeTruthy();
    expect(load).toHaveBeenCalledTimes(1);
  });
});
