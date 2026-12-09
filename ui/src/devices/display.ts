import type { DeviceActivityList } from "../activity/activity";
import type { DevicePresence } from "./devices";

// The addresses a device was last seen with, taken from the activity window.
export interface AddressHint { address: string; hardware_address: string }
export type AddressHints = ReadonlyMap<string, AddressHint>;

// How a device is named where the user has not named it. The stored
// identifier is a long hash that identifies nothing to a person, so it is
// shown only shortened, as a reference.
export function deviceName(device: Pick<DevicePresence, "user_label">): string {
  return device.user_label ?? "Unnamed device";
}

// What tells one device from another on a row: the addresses it was last seen
// with, when the activity window has them, otherwise a short reference.
export function deviceSubtitle(device: Pick<DevicePresence, "id">, hints?: AddressHints): string {
  const hint = hints?.get(device.id);
  if (hint === undefined) return `Ref ${shortDeviceRef(device.id)}`;
  return `${hint.address} · ${hint.hardware_address}${isPrivateHardwareAddress(hint.hardware_address) ? " (private address)" : ""}`;
}

// How a device is named in a list to choose from. Two records can share an
// address and a hardware address, which is exactly when someone is choosing
// between them, so the short reference is always part of the option.
export function deviceOptionLabel(device: Pick<DevicePresence, "id" | "user_label">, hints?: AddressHints): string {
  const hint = hints?.get(device.id);
  const addresses = hint === undefined ? "" : ` · ${hint.address} · ${hint.hardware_address}`;
  return `${deviceName(device)}${addresses} · Ref ${shortDeviceRef(device.id)}`;
}

// The last eight characters of the identifier: enough to tell two unnamed
// devices apart on one screen. The full identifier stays in the evidence view.
export function shortDeviceRef(id: string): string {
  return id.length <= 8 ? id : id.slice(-8);
}

// A locally administered hardware address is one the device or its system
// chose, not one its maker assigned. Phones and laptops use them per network
// and may rotate them, which is the usual reason a known device shows up as a
// new one.
export function isPrivateHardwareAddress(mac: string): boolean {
  const first = Number.parseInt(mac.slice(0, 2), 16);
  return Number.isFinite(first) && (first & 0b10) !== 0;
}

// Each device's most recent addresses in the activity window. An IPv4 address
// is preferred over an IPv6 one seen at any time in the window, because it is
// the one a person recognizes from a router page. A device with no item in
// the window has no hint.
export function addressHints(activity: DeviceActivityList | null | undefined): AddressHints {
  const hints = new Map<string, AddressHint & { at: number; ipv4: boolean }>();
  for (const item of activity?.items ?? []) {
    const at = Date.parse(item.at), ipv4 = item.address_family === "ipv4";
    const current = hints.get(item.device_id);
    if (current === undefined || (ipv4 && !current.ipv4) || (ipv4 === current.ipv4 && at > current.at)) {
      hints.set(item.device_id, { address: item.address, hardware_address: item.hardware_address, at, ipv4 });
    }
  }
  return new Map([...hints].map(([id, { address, hardware_address }]) => [id, { address, hardware_address }]));
}
