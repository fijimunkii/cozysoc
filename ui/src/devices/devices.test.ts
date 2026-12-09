import { describe, expect, it } from "vitest";

import { parseDeviceList } from "./devices";

const valid = {
  configured: true,
  scope_id: "scope.home",
  as_of: "2026-09-10T01:00:00Z",
  devices: [
    {
      id: "device.one",
      user_label: "Living Room TV",
      first_seen: "2026-09-09T20:00:00Z",
      last_seen: "2026-09-10T00:59:00Z",
      state: "visible",
    },
  ],
  truncated: false,
};

describe("parseDeviceList", () => {
  it("reconstructs the bounded device read model", () => {
    const parsed = parseDeviceList({ ...valid, ignored: "not-authoritative" });
    expect(parsed.devices[0]?.user_label).toBe("Living Room TV");
    expect(parsed).not.toHaveProperty("ignored");
  });

  it("rejects duplicate device identities", () => {
    expect(() => parseDeviceList({ ...valid, devices: [valid.devices[0], valid.devices[0]] })).toThrow(/duplicate device/);
  });

  it("rejects IDs outside the controller domain grammar", () => {
    expect(() => parseDeviceList({ ...valid, scope_id: "Scope.Home" })).toThrow(/scope_id is invalid/);
    expect(() => parseDeviceList({ ...valid, devices: [{ ...valid.devices[0], id: "Device.One" }] })).toThrow(/device id is invalid/);
  });

  it("rejects unsupported presence states", () => {
    expect(() => parseDeviceList({ ...valid, devices: [{ ...valid.devices[0], state: "offline" }] })).toThrow(/presence state/);
  });

  it("keeps unconfigured distinct from an empty configured network", () => {
    expect(parseDeviceList({ configured: false, as_of: valid.as_of, devices: [], truncated: false }).configured).toBe(false);
    expect(() => parseDeviceList({ configured: false, as_of: valid.as_of, devices: valid.devices, truncated: false })).toThrow(/cannot carry devices/);
  });

  it("keeps a row's addresses in the controller's order", () => {
    const parsed = parseDeviceList({ ...valid, devices: [{
      ...valid.devices[0],
      ip_addresses: ["192.0.2.10", "fe80::1", "2001:db8:0:1::10", "::ffff:192.0.2.1"],
      hardware_addresses: ["02:00:00:00:00:0a", "02:00:00:00:00:0b:0c:0d"],
    }] });
    expect(parsed.devices[0]?.ip_addresses).toEqual(["192.0.2.10", "fe80::1", "2001:db8:0:1::10", "::ffff:192.0.2.1"]);
    expect(parsed.devices[0]?.hardware_addresses).toEqual(["02:00:00:00:00:0a", "02:00:00:00:00:0b:0c:0d"]);
  });

  it("accepts a row without addresses, as an earlier controller sends it", () => {
    const device = parseDeviceList(valid).devices[0]!;
    expect(device).not.toHaveProperty("ip_addresses");
    expect(device).not.toHaveProperty("hardware_addresses");
    const onlyHardware = parseDeviceList({ ...valid, devices: [{ ...valid.devices[0], hardware_addresses: ["02:00:00:00:00:0a"] }] }).devices[0]!;
    expect(onlyHardware).not.toHaveProperty("ip_addresses");
    expect(onlyHardware.hardware_addresses).toEqual(["02:00:00:00:00:0a"]);
  });

  it("accepts the unusual canonical IPv6 forms", () => {
    for (const address of ["::", "::1", "1::", "2001:db8::", "1:2:3:4:5:6:7:8", "1:2:3:4:5:6:7:0", "0:2:3:4:5:6:7:8", "1:0:3:4:5:6:7:8", "1::4:0:0:7:8", "1:0:0:4::8", "ff02::fb",
      "fe80::1c69:7aff:fea7:ab52", "::fffe:c000:201", "::ffff:0.0.0.1", "0.0.0.0", "255.255.255.255", "12:34:56:78:9a:bc:de:f0"]) {
      expect(parseDeviceList({ ...valid, devices: [{ ...valid.devices[0], ip_addresses: [address] }] }).devices[0]?.ip_addresses).toEqual([address]);
    }
  });

  it("rejects IP addresses outside the bounded canonical shape", () => {
    const withIPs = (ip_addresses: unknown) => () => parseDeviceList({ ...valid, devices: [{ ...valid.devices[0], ip_addresses }] });
    for (const bad of [
      null, "192.0.2.10", {}, [],
      ["192.0.2.1", "192.0.2.2", "192.0.2.3", "192.0.2.4", "192.0.2.5"],
      ["192.0.2.1", "192.0.2.1"],
      [7], [null], [""], ["router.example"], ["192.0.2.1:80"], ["192.0.02.1"], ["192.0.2"], ["192.0.2.256"], ["192.0.2.1 "],
      ["fe80::1%en0"], ["[fe80::1]"], ["FE80::1"], ["fe80::0001"], ["fe80:::1"], ["1::2::3"], ["1:2:3:4:5:6:7"], ["1:2:3:4:5:6:7:8:9"],
      ["1:2:3:4:5:6:7:8::"], ["::1.2.3.4"], ["::ffff:1.2.3"], ["12345::"], ["fe80::g"], ["<script>"], ["fe80::1\u0000"],
      // One address has one spelling: zero runs are compressed, only the first
      // longest one, never a single group, and a mapped address is dotted.
      ["2001:db8:0:0:0:0:0:1"], ["2001:db8::0:1"], ["1:2:3:4:5:6:7::"], ["::2:3:4:5:6:7:8"], ["1:0:0:4:0:0:0:8"], ["1::4:0:0:0:8"], ["1:0:0:4:0:0:7:8"],
      ["0:0:0:0:0:0:0:0"], ["::ffff:c000:201"], ["0::1"], ["::ffff:192.0.2.1", "::ffff:c000:201"],
      ["2001:db8:" + "a:".repeat(20) + "1"],
    ]) {
      expect(withIPs(bad), JSON.stringify(bad)).toThrow(/ip_addresses is invalid/);
    }
  });

  it("accepts one text as both an IPv6 and a hardware address of a row", () => {
    const text = "12:34:56:78:9a:bc:de:f0";
    const device = parseDeviceList({ ...valid, devices: [{ ...valid.devices[0], ip_addresses: [text], hardware_addresses: [text] }] }).devices[0]!;
    expect(device.ip_addresses).toEqual([text]);
    expect(device.hardware_addresses).toEqual([text]);
  });

  it("rejects hardware addresses outside the bounded canonical shape", () => {
    const withHardware = (hardware_addresses: unknown) => () => parseDeviceList({ ...valid, devices: [{ ...valid.devices[0], hardware_addresses }] });
    for (const bad of [
      null, "02:00:00:00:00:0a", [],
      ["02:00:00:00:00:01", "02:00:00:00:00:02", "02:00:00:00:00:03", "02:00:00:00:00:04", "02:00:00:00:00:05"],
      ["02:00:00:00:00:0a", "02:00:00:00:00:0a"],
      [7], [""], ["02:00:00:00:00:0A"], ["02-00-00-00-00-0a"], ["0200.0000.000a"], ["02:00:00:00:0a"], ["02:00:00:00:00:0a:"],
      ["02:00:00:00:00:0a\n"], ["02:00:00:00:00:0g"], [Array(21).fill("02").join(":")],
    ]) {
      expect(withHardware(bad), JSON.stringify(bad)).toThrow(/hardware_addresses is invalid/);
    }
  });

  it("rejects contradictory temporal evidence", () => {
    expect(() => parseDeviceList({
      ...valid,
      devices: [{ ...valid.devices[0], first_seen: "2026-09-10T01:01:00Z" }],
    })).toThrow(/after last_seen/);
  });
});
