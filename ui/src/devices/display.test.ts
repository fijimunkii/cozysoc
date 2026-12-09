import { describe, expect, it } from "vitest";

import { parseDeviceActivity } from "../activity/activity";
import { addressHints, deviceName, deviceOptionLabel, deviceSubtitle, isPrivateHardwareAddress, shortDeviceRef } from "./display";

const item = (id: string, device: string, at: string, family: "ipv4" | "ipv6", address: string, mac: string) => ({
  id, kind: "observed", at, device_id: device, address_family: family, address, hardware_address: mac,
  source: { observation_id: id, sensor_id: "sensor.device-watch", kind: "device-neighbor-seen", source_stream: "device-watch-neighbors", ingested_at: at, attribution: family === "ipv4" ? "device-watch:arp-cache" : "device-watch:ndp-cache" },
});
const activity = (items: unknown[]) => parseDeviceActivity({ configured: true, scope_id: "scope.home", since: "2026-09-09T01:00:00Z", as_of: "2026-09-10T01:00:00Z", items, truncated: false });

describe("device display", () => {
  it("uses the user's name, and a plain placeholder where there is none", () => {
    expect(deviceName({ user_label: "Living Room TV" })).toBe("Living Room TV");
    expect(deviceName({})).toBe("Unnamed device");
  });

  it("shortens the stored identifier to a reference when no address is known", () => {
    expect(shortDeviceRef("device.dw.02f8768afc57ba7f12edcd8fea23c4c9")).toBe("ea23c4c9");
    expect(shortDeviceRef("device.1")).toBe("device.1");
    expect(deviceSubtitle({ id: "device.dw.02f8768afc57ba7f12edcd8fea23c4c9" })).toBe("Ref ea23c4c9");
    expect(deviceSubtitle({ id: "device.dw.02f8768afc57ba7f12edcd8fea23c4c9" }, new Map())).toBe("Ref ea23c4c9");
  });

  it("shows the addresses a device was last seen with, and marks a private hardware address", () => {
    const hints = addressHints(activity([
      item("obs.b", "device.phone", "2026-09-10T00:20:00Z", "ipv4", "192.0.2.20", "ba:af:9e:53:1a:ad"),
      item("obs.a", "device.tv", "2026-09-10T00:10:00Z", "ipv4", "192.0.2.10", "00:11:22:33:44:55"),
    ]));
    expect(deviceSubtitle({ id: "device.tv" }, hints)).toBe("192.0.2.10 · 00:11:22:33:44:55");
    expect(deviceSubtitle({ id: "device.phone" }, hints)).toBe("192.0.2.20 · ba:af:9e:53:1a:ad (private address)");
    expect(deviceSubtitle({ id: "device.other" }, hints)).toBe("Ref ce.other");
  });

  it("prefers the newest IPv4 address over any IPv6 one, and the newest IPv6 when that is all there is", () => {
    const hints = addressHints(activity([
      item("obs.e", "device.two", "2026-09-10T00:40:00Z", "ipv6", "fe80::3", "00:11:22:33:44:66"),
      item("obs.a", "device.one", "2026-09-10T00:30:00Z", "ipv6", "fe80::1", "00:11:22:33:44:55"),
      item("obs.c", "device.one", "2026-09-10T00:20:00Z", "ipv4", "192.0.2.11", "00:11:22:33:44:55"),
      item("obs.b", "device.one", "2026-09-10T00:10:00Z", "ipv4", "192.0.2.10", "00:11:22:33:44:55"),
      item("obs.d", "device.two", "2026-09-10T00:05:00Z", "ipv6", "fe80::2", "00:11:22:33:44:66"),
    ]));
    expect(hints.get("device.one")).toEqual({ address: "192.0.2.11", hardware_address: "00:11:22:33:44:55" });
    expect(hints.get("device.two")).toEqual({ address: "fe80::3", hardware_address: "00:11:22:33:44:66" });
    expect(addressHints(null).size).toBe(0);
    expect(addressHints(undefined).size).toBe(0);
  });

  it("shows the controller's own addresses for a device: its newest IPv4 one, or its newest IPv6 one when it has no IPv4", () => {
    const hints = new Map([["device.tv", { address: "198.51.100.9", hardware_address: "02:00:00:00:00:09" }]]);
    // Newest first, as the controller lists them: IPv6 seen last, IPv4 before it.
    expect(deviceSubtitle({ id: "device.tv", ip_addresses: ["fe80::1", "192.0.2.10", "192.0.2.9"], hardware_addresses: ["00:11:22:33:44:55", "00:11:22:33:44:66"] }, hints))
      .toBe("192.0.2.10 · 00:11:22:33:44:55");
    expect(deviceSubtitle({ id: "device.tv", ip_addresses: ["fe80::2", "2001:db8::34"], hardware_addresses: ["ba:af:9e:53:1a:ad"] }))
      .toBe("fe80::2 · ba:af:9e:53:1a:ad (private address)");
    // Only one kind is listed.
    expect(deviceSubtitle({ id: "device.tv", ip_addresses: ["192.0.2.10"] })).toBe("192.0.2.10");
    expect(deviceSubtitle({ id: "device.tv", hardware_addresses: ["00:11:22:33:44:55"] })).toBe("00:11:22:33:44:55");
  });

  it("falls back to the activity window only for a device the controller lists no addresses for, then to the reference", () => {
    const hints = new Map([["device.tv", { address: "198.51.100.9", hardware_address: "02:00:00:00:00:09" }]]);
    expect(deviceSubtitle({ id: "device.tv" }, hints)).toBe("198.51.100.9 · 02:00:00:00:00:09 (private address)");
    expect(deviceSubtitle({ id: "device.tv", ip_addresses: ["192.0.2.10"], hardware_addresses: ["00:11:22:33:44:55"] }, hints)).toBe("192.0.2.10 · 00:11:22:33:44:55");
    // What the list carries is never paired with an address from the
    // activity window: a listed hardware address alone is shown alone.
    expect(deviceSubtitle({ id: "device.tv", hardware_addresses: ["00:11:22:33:44:55"] }, hints)).toBe("00:11:22:33:44:55");
    expect(deviceSubtitle({ id: "device.other" }, hints)).toBe("Ref ce.other");
    expect(deviceOptionLabel({ id: "device.dw.aaaa11111111", ip_addresses: ["fe80::1", "192.0.2.10"], hardware_addresses: ["ba:af:9e:53:1a:ad"] })).toBe("Unnamed device · 192.0.2.10 · ba:af:9e:53:1a:ad · Ref 11111111");
  });

  it("keeps two records apart in a list to choose from, even when they share an address and a hardware address", () => {
    // One device was separated into two records: both were last seen the same way.
    const hints = new Map([
      ["device.dw.aaaaaaaaaaaaaaaaaaaaaaaa11111111", { address: "192.0.2.10", hardware_address: "00:11:22:33:44:55" }],
      ["device.dw.aaaaaaaaaaaaaaaaaaaaaaaa22222222", { address: "192.0.2.10", hardware_address: "00:11:22:33:44:55" }],
    ]);
    const first = deviceOptionLabel({ id: "device.dw.aaaaaaaaaaaaaaaaaaaaaaaa11111111" }, hints);
    const second = deviceOptionLabel({ id: "device.dw.aaaaaaaaaaaaaaaaaaaaaaaa22222222" }, hints);
    expect(first).toBe("Unnamed device · 192.0.2.10 · 00:11:22:33:44:55 · Ref 11111111");
    expect(second).not.toBe(first);
    expect(deviceOptionLabel({ id: "device.dw.aaaaaaaaaaaaaaaaaaaaaaaa11111111", user_label: "TV" })).toBe("TV · Ref 11111111");
  });

  it("tells a locally administered hardware address from a maker-assigned one", () => {
    for (const mac of ["02:00:00:00:00:01", "ba:af:9e:53:1a:ad", "0a:3c:46:7c:1e:ff", "fe:2c:7f:45:2a:aa", "46:e3:71:13:8d:b6"]) expect(isPrivateHardwareAddress(mac)).toBe(true);
    for (const mac of ["48:e1:e9:b8:8c:ac", "34:19:4d:2f:27:8a", "00:11:22:33:44:55", "1c:69:7a:a7:ab:52"]) expect(isPrivateHardwareAddress(mac)).toBe(false);
    expect(isPrivateHardwareAddress("zz:00")).toBe(false);
  });
});
