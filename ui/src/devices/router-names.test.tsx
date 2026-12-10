import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { AutomaticChecksPanel, automaticDoubt } from "../quality/AutomaticChecksPanel";
import { parseAutomaticReview, parseAutomaticStatus, type AutomaticControlClient, type AutomaticReview, type AutomaticStatus } from "../quality/automatic-checks";
import { parseDevicePresence, parseDetailDevicePresence } from "./devices";
import { DeviceNamesSettingPanel, deviceNamesDoubt } from "../tools/DeviceNamesSettingPanel";
import type { DeviceNamesClient, DeviceNamesSetting } from "../quality/device-names";
import { deviceName, deviceOptionLabel, namedByRouter } from "./display";

const row = { id: "device.a", first_seen: "2026-12-09T10:00:00Z", last_seen: "2026-12-09T11:00:00Z", state: "visible", ip_addresses: ["192.168.1.161"] };

describe("router names on device rows", () => {
  it("accepts one host label with its time, only on list rows", () => {
    const device = parseDevicePresence({ ...row, router_name: { name: "Living-Room", learned_at: "2026-12-09T11:30:00Z" } });
    expect(device.router_name).toEqual({ name: "Living-Room", learned_at: "2026-12-09T11:30:00Z" });
    expect(parseDetailDevicePresence({ ...row, ip_addresses: undefined, router_name: { name: "x" } }).router_name).toBeUndefined();
    for (const bad of [{ name: "has space", learned_at: "2026-12-09T11:30:00Z" }, { name: "<b>", learned_at: "2026-12-09T11:30:00Z" }, { name: "localhost", learned_at: "2026-12-09T11:30:00Z" },
      { name: "x".repeat(64), learned_at: "2026-12-09T11:30:00Z" }, { name: "tv" }, { name: "tv", learned_at: "2026-12-09T11:30:00Z", extra: 1 }, "tv", null]) {
      expect(() => parseDevicePresence({ ...row, router_name: bad })).toThrow();
    }
  });
  it("names a device by its label, then the router's name, and marks the router's", () => {
    const routerNamed = { router_name: { name: "Living-Room", learned_at: "2026-12-09T11:30:00Z" } };
    expect(deviceName(routerNamed)).toBe("Living-Room");
    expect(namedByRouter(routerNamed)).toBe(true);
    expect(deviceName({ ...routerNamed, user_label: "TV" })).toBe("TV");
    expect(namedByRouter({ ...routerNamed, user_label: "TV" })).toBe(false);
    expect(deviceName({})).toBe("Unnamed device");
    expect(deviceOptionLabel({ id: "device.abcdefgh12345678", ...routerNamed })).toBe("Living-Room (name from router) · Ref 12345678");
  });
});

describe("router names in automatic checks", () => {
  const cycle = { gateway: "ran", resolver: "not-included", names: { result: "ran", asked: 3, named: 2, no_name: 1, no_answer: 0 } };
  const on = { state: "on", gateway: "192.168.1.1", resolver_included: false, names_included: true, last_cycle_at: "2026-12-09T11:00:00Z", last_cycle: cycle };
  it("parses the names layer only for an approval that includes it", () => {
    expect(parseAutomaticStatus(structuredClone(on))).toEqual(on);
    expect(parseAutomaticStatus({ ...on, last_cycle: { ...cycle, names: { result: "skipped" } } }).last_cycle?.names).toEqual({ result: "skipped" });
    for (const bad of [
      { ...on, names_included: false },
      { ...on, names_included: undefined },
      { ...on, last_cycle: { gateway: "ran", resolver: "not-included" } },
      { ...on, last_cycle: { ...cycle, names: { result: "ran" } } },
      { ...on, last_cycle: { ...cycle, names: { ...cycle.names, named: 4 } } },
      { ...on, last_cycle: { ...cycle, names: { ...cycle.names, asked: 9 } } },
      { ...on, last_cycle: { ...cycle, names: { result: "ran", asked: 1, named: 0, no_name: 0 } } },
      { state: "off", resolver_included: false, names_included: true },
    ]) {
      expect(() => parseAutomaticStatus(JSON.parse(JSON.stringify(bad)))).toThrow();
    }
  });
  it("parses a replacing review with the DNS check it keeps", () => {
    const review = { review_id: "r".repeat(43), expires_at: "2026-12-09T12:00:00Z", gateway: "192.168.1.1", interface_name: "en0", prefixes: ["192.168.1.0/24"], interval_minutes: 15,
      router_names: true, replaces: true, resolver: { endpoint: "192.168.1.1:53", name: "example.com.", query_type: "A", outside_enrolled_prefixes: false, may_forward_upstream: true } };
    expect(parseAutomaticReview(structuredClone(review))).toEqual(review);
    expect(() => parseAutomaticReview({ ...review, replaces: false })).toThrow();
    expect(() => parseAutomaticReview({ ...review, router_names: undefined })).toThrow();
  });
});

describe("automatic checks card offers router names", () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => { cleanup(); vi.useRealTimers(); vi.restoreAllMocks(); automaticDoubt.settle(); });
  async function read() { await act(async () => { await Promise.resolve(); }); }
  async function click(name: string) { await act(async () => fireEvent.click(screen.getByRole("button", { name }))); }
  const base: AutomaticReview = { review_id: "r".repeat(43), expires_at: "2026-12-09T12:00:00Z", gateway: "192.168.1.1", interface_name: "en0", prefixes: ["192.168.1.0/24"], interval_minutes: 15, router_names: true, replaces: false };
  const control = (review: AutomaticReview, status: AutomaticStatus): AutomaticControlClient => ({
    reviewAutomatic: vi.fn(async () => review), decideAutomatic: vi.fn(async () => ({ outcome: "approved" as const, status })), turnOffAutomatic: vi.fn(async () => status),
  });

  it("reviews a new approval as the setting says and shows what device names send", async () => {
    const off: AutomaticStatus = { state: "off", resolver_included: false };
    const c = control(base, { state: "on", gateway: "192.168.1.1", resolver_included: false, names_included: true });
    render(<AutomaticChecksPanel mode="live" load={async () => off} control={c} />);
    await read();
    expect(screen.queryByRole("checkbox")).toBeNull();
    await click("Review automatic checks");
    expect(c.reviewAutomatic).toHaveBeenCalledWith(undefined);
    const shown = screen.getByRole("group", { name: "Automatic-check review" }).textContent ?? "";
    expect(shown).toContain("up to 8 DNS questions to the router 192.168.1.1");
    expect(shown).toContain("may forward a question it cannot answer");
    await click("Turn on automatic checks");
    expect(screen.getByText(/Automatic checks are on, with device names/)).toBeTruthy();
  });

  it("offers no device-names buttons on a card whose checks are on", async () => {
    const on: AutomaticStatus = { state: "on", gateway: "192.168.1.1", resolver_included: false, names_included: true,
      last_cycle_at: "2026-12-09T11:00:00Z", last_cycle: { gateway: "ran", resolver: "not-included", names: { result: "ran", asked: 2, named: 1, no_name: 1, no_answer: 0 } } };
    render(<AutomaticChecksPanel mode="live" load={async () => on} control={control(base, on)} />);
    await read();
    expect(screen.queryByRole("button", { name: /device names/ })).toBeNull();
    expect(screen.getByText(/Names: asked about 2 devices, 1 named/)).toBeTruthy();
  });
});

describe("device-names setting", () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => { cleanup(); vi.useRealTimers(); vi.restoreAllMocks(); deviceNamesDoubt.settle(); automaticDoubt.settle(); });
  async function read() { await act(async () => { await Promise.resolve(); }); }
  const review: AutomaticReview = { review_id: "r".repeat(43), expires_at: "2026-12-09T12:00:00Z", gateway: "192.168.1.1", interface_name: "en0", prefixes: ["192.168.1.0/24"], interval_minutes: 15, router_names: true, replaces: true };
  const automatic = (): AutomaticControlClient => ({
    reviewAutomatic: vi.fn(async () => review), decideAutomatic: vi.fn(async () => ({ outcome: "approved" as const, status: { state: "on" as const, gateway: "192.168.1.1", resolver_included: false, names_included: true as const } })),
    turnOffAutomatic: vi.fn(),
  });

  it("is on by default and turns off at once, without a review", async () => {
    let setting: DeviceNamesSetting = { enabled: true, approval_on: true, included: true };
    const client: DeviceNamesClient = { setDeviceNames: vi.fn(async (enabled: boolean) => (setting = { ...setting, enabled })) };
    const c = automatic();
    render(<DeviceNamesSettingPanel load={async () => setting} client={client} control={c} />);
    await read();
    const box = screen.getByRole("checkbox", { name: "Find device names automatically" }) as HTMLInputElement;
    expect(box.checked).toBe(true);
    await act(async () => fireEvent.click(box));
    expect(client.setDeviceNames).toHaveBeenCalledWith(false);
    expect((screen.getByRole("checkbox", { name: "Find device names automatically" }) as HTMLInputElement).checked).toBe(false);
    expect(c.reviewAutomatic).not.toHaveBeenCalled();
  });

  it("asks for one review when the approval predates device names", async () => {
    let setting: DeviceNamesSetting = { enabled: true, approval_on: true, included: false };
    const load = vi.fn(async () => setting);
    const c = automatic();
    render(<DeviceNamesSettingPanel load={load} client={{ setDeviceNames: vi.fn() }} control={c} />);
    await read();
    expect(screen.getByText(/was made before device names/)).toBeTruthy();
    await act(async () => fireEvent.click(screen.getByRole("button", { name: "Review to include device names" })));
    expect(c.reviewAutomatic).toHaveBeenCalledWith(true);
    expect(screen.getByRole("group", { name: "Automatic-check review" }).textContent).toContain("Approving replaces the automatic checks that are on now");
    setting = { ...setting, included: true };
    await act(async () => fireEvent.click(screen.getByRole("button", { name: "Approve" })));
    await read();
    expect(c.decideAutomatic).toHaveBeenCalledWith("r".repeat(43), true);
    expect(screen.getByText(/Device names are included/)).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Review to include device names" })).toBeNull();
  });
});

describe("device-names answers", () => {
  it("refuses repeated keys and contradictory answers", async () => {
    const { parseDeviceNamesSettingText } = await import("../quality/device-names");
    expect(parseDeviceNamesSettingText('{"enabled":true,"approval_on":false,"included":false}')).toEqual({ enabled: true, approval_on: false, included: false });
    expect(() => parseDeviceNamesSettingText('{"enabled":true,"approval_on":false,"included":false,"enabled":false}')).toThrow();
    expect(() => parseDeviceNamesSettingText('{"enabled":true,"approval_on":false,"included":true}')).toThrow();
  });
});
