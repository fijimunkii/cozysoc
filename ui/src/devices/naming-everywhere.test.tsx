import { act, cleanup, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { ActivityPage } from "../activity/ActivityPage";
import { parseDeviceActivity } from "../activity/activity";
import { ArrivalFindingsPage, findingsDoubt } from "../findings/ArrivalFindingsPage";
import { parseArrivalFindings } from "../findings/arrivals";
import { parseDevicePresence, type DevicePresence } from "./devices";
import { deviceName, devicesByID, namedByRouter } from "./display";

afterEach(() => { cleanup(); findingsDoubt.settle(); });

const source = (id: string) => ({ observation_id: id, sensor_id: "sensor.dw", kind: "device-neighbor-seen", source_stream: "device-watch-neighbors", ingested_at: "2026-12-09T16:00:01Z", attribution: "device-watch:arp-cache" });
const row = (extra: Record<string, unknown>): DevicePresence => parseDevicePresence({ first_seen: "2026-12-08T10:00:00Z", last_seen: "2026-12-09T16:00:00Z", state: "visible", ...extra });
const server = row({ id: "device.server", ip_addresses: ["192.168.1.230"], hardware_addresses: ["c8:e2:65:d9:25:1a"], router_name: { name: "garfield-server", learned_at: "2026-12-09T15:00:00Z" } });
const mac = row({ id: "device.mac", ip_addresses: ["192.168.1.218"], hardware_addresses: ["da:62:06:ea:7f:2d"], this_mac: true, router_name: { name: "Harrisons-MBA", learned_at: "2026-12-09T15:00:00Z" } });
const devices = devicesByID([server, mac]);

describe("one name for a device on every page", () => {
  it("names this Mac for itself unless the user named it", () => {
    expect(deviceName(mac)).toBe("This Mac");
    expect(namedByRouter(mac)).toBe(false);
    expect(deviceName({ ...mac, user_label: "Work laptop" })).toBe("Work laptop");
    expect(() => parseDevicePresence({ id: "device.x", first_seen: "2026-12-08T10:00:00Z", last_seen: "2026-12-09T16:00:00Z", state: "visible", this_mac: false })).toThrow();
  });

  it("names activity items as the device list does", () => {
    const activity = parseDeviceActivity({ configured: true, scope_id: "scope.home", since: "2026-12-08T17:00:00Z", as_of: "2026-12-09T17:00:00Z", truncated: false, items: [
      { id: "obs.a", kind: "first-observed", at: "2026-12-09T16:00:00Z", device_id: "device.server", address_family: "ipv4", address: "192.168.1.230", hardware_address: "c8:e2:65:d9:25:1a", source: source("obs.a") },
      { id: "obs.b", kind: "observed", at: "2026-12-09T16:00:00Z", device_id: "device.mac", address_family: "ipv4", address: "192.168.1.218", hardware_address: "da:62:06:ea:7f:2d", source: source("obs.b") },
      { id: "obs.c", kind: "observed", at: "2026-12-09T16:00:00Z", device_id: "device.gone", address_family: "ipv4", address: "192.168.1.9", hardware_address: "02:00:00:00:00:09", source: source("obs.c") },
    ] });
    render(<ActivityPage activity={activity} mode="live" devices={devices} />);
    expect(screen.getByRole("heading", { name: "garfield-server" })).toBeTruthy();
    expect(screen.getByText(/Name from your router/)).toBeTruthy();
    expect(screen.getByRole("heading", { name: "This Mac" })).toBeTruthy();
    // A device the list does not have keeps the activity's own naming.
    expect(screen.getByRole("heading", { name: "Unnamed device" })).toBeTruthy();
  });

  it("names a finding by its device even when its first sighting is older than the activity window", async () => {
    const list = parseArrivalFindings({ as_of: "2026-12-09T17:00:00Z", truncated: false, items: [
      { id: "finding.1", scope_id: "scope.home", observed_at: "2026-12-08T15:32:00Z", recorded_at: "2026-12-08T15:32:30Z", evidence_observation_id: "obs.old", evidence_retained: true, device_id: "device.server" },
      { id: "finding.2", scope_id: "scope.home", observed_at: "2026-12-08T12:54:00Z", recorded_at: "2026-12-08T12:54:30Z", evidence_observation_id: "obs.older", evidence_retained: true },
    ] });
    const { unmount } = render(<ArrivalFindingsPage mode="live" onNavigate={() => undefined} devices={devices} devicesScope="scope.home" load={vi.fn(async () => list)} acknowledge={vi.fn()} />);
    await act(async () => { await Promise.resolve(); await Promise.resolve(); });
    expect(screen.getByRole("heading", { name: "garfield-server" })).toBeTruthy();
    // Where it is now is said as now, with the router's name marked.
    expect(screen.getByText(/Now: Name from your router · 192\.168\.1\.230 · c8:e2:65:d9:25:1a/)).toBeTruthy();
    expect(screen.getByRole("heading", { name: "New device" })).toBeTruthy();
    // A device list read for another scope names nothing.
    unmount();
    render(<ArrivalFindingsPage mode="live" onNavigate={() => undefined} devices={devices} devicesScope="scope.other" load={vi.fn(async () => list)} acknowledge={vi.fn()} />);
    await act(async () => { await Promise.resolve(); await Promise.resolve(); });
    expect(screen.queryByRole("heading", { name: "garfield-server" })).toBeNull();
    expect(() => parseArrivalFindings({ as_of: "2026-12-09T17:00:00Z", truncated: false, items: [{ id: "finding.1", scope_id: "scope.home", observed_at: "2026-12-08T15:32:00Z", recorded_at: "2026-12-08T15:32:30Z", evidence_observation_id: "obs.old", evidence_retained: true, device_id: "not an id!" }] })).toThrow();
  });
});

describe("names a device announced for itself", () => {
  it("come before the router's name and are marked", async () => {
    const { nameSourcePrefix, deviceOptionLabel } = await import("./display");
    const plug = row({ id: "device.plug", ip_addresses: ["192.168.1.171"], announced_name: { name: "Meross Smart Plug-2", learned_at: "2026-12-09T15:00:00Z" } });
    expect(deviceName(plug)).toBe("Meross Smart Plug-2");
    expect(nameSourcePrefix(plug)).toBe("Name from the device · ");
    expect(deviceOptionLabel(plug)).toContain("Meross Smart Plug-2 (name from the device)");
    const both = { ...plug, router_name: { name: "plug-6703", learned_at: "2026-12-09T15:00:00Z" } };
    expect(deviceName(both)).toBe("Meross Smart Plug-2");
    expect(nameSourcePrefix(both)).toBe("Name from the device · ");
    const { announced_name: _, ...routerOnly } = both;
    expect(deviceName(routerOnly)).toBe("plug-6703");
    expect(nameSourcePrefix(routerOnly)).toBe("Name from your router · ");
    expect(deviceName({ ...plug, user_label: "Lamp" })).toBe("Lamp");
    expect(nameSourcePrefix({ ...plug, user_label: "Lamp" })).toBe("");
  });
  it("are refused unless they are readable text of at most 63 bytes", () => {
    const at = "2026-12-09T15:00:00Z";
    expect(row({ id: "device.a", announced_name: { name: "Harrison’s iPhone", learned_at: at } }).announced_name?.name).toBe("Harrison’s iPhone");
    for (const name of ["", " ", "tab\there", "rtl‮override", "back\\slash", "x".repeat(64), "é".repeat(32), "localhost"]) {
      expect(() => row({ id: "device.a", announced_name: { name, learned_at: at } })).toThrow();
    }
  });
});
