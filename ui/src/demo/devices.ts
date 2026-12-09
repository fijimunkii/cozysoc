export const demoDevicesRaw = {
  configured: true,
  scope_id: "scope.synthetic-home",
  as_of: "2026-09-09T23:21:00Z",
  devices: [
    // Addresses are from the documentation ranges, with locally administered
    // example hardware addresses: none belongs to a real device.
    { id: "device.demo-tv", user_label: "Living Room TV", first_seen: "2026-09-07T18:10:00Z", last_seen: "2026-09-09T23:20:00Z", state: "visible", ip_addresses: ["192.0.2.21"], hardware_addresses: ["02:00:5e:00:53:21"] },
    { id: "device.demo-laptop", user_label: "Work Laptop", first_seen: "2026-09-08T13:15:00Z", last_seen: "2026-09-09T23:18:00Z", state: "visible", ip_addresses: ["192.0.2.34", "2001:db8::34"], hardware_addresses: ["02:00:5e:00:53:34"] },
    { id: "device.demo-speaker", first_seen: "2026-09-08T19:42:00Z", last_seen: "2026-09-09T21:03:00Z", state: "uncertain", ip_addresses: ["192.0.2.47"], hardware_addresses: ["02:00:5e:00:53:47"], router_name: { name: "Kitchen-Speaker", learned_at: "2026-09-09T20:40:00Z" } },
  ],
  truncated: false,
};
