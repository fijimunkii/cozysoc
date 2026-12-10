import type { DeviceActivityList } from "../activity/activity";
import type { DevicePresence } from "./devices";

// The addresses a device was last seen with, taken from the activity window.
// Used only for a device the controller lists no addresses for.
export interface AddressHint { address: string; hardware_address: string }
export type AddressHints = ReadonlyMap<string, AddressHint>;

// How a device is named where the user has not named it. The stored
// identifier is a long hash that identifies nothing to a person, so it is
// shown only shortened, as a reference.
// A label the user set comes first, then the name the router reported
// (ADR 0013), which is the router's word, not a verified identity.
type Named = Pick<DevicePresence, "user_label" | "router_name" | "this_mac" | "announced_name">;

// A device's name: the user's label; This Mac for the Mac's own row; the
// name the device gave for itself over Bonjour, announced or asked for
// (ADR 0014, ADR 0015); the name the router reported (ADR 0013), often a
// generic one such as "iPhone"; otherwise none.
export function deviceName(device: Named): string {
  return device.user_label ?? (device.this_mac ? "This Mac" : undefined) ?? device.announced_name?.name ?? device.router_name?.name ?? "Unnamed device";
}

// Where a shown name came from, when it is a report rather than the user's
// or this Mac's: such a name is always marked.
export function nameSource(device: Named): "router" | "announced" | undefined {
  if (device.user_label !== undefined || device.this_mac) return undefined;
  if (device.announced_name !== undefined) return "announced";
  return device.router_name !== undefined ? "router" : undefined;
}

// Whether the shown name is the router's.
export function namedByRouter(device: Named): boolean {
  return nameSource(device) === "router";
}

// The words that mark a reported name, ready to lead a line of text.
export function nameSourcePrefix(device: Named): string {
  const source = nameSource(device);
  return source === "router" ? "Name from your router · " : source === "announced" ? "Name from the device · " : "";
}

// Devices by ID, for pages that refer to a device and name it as the device
// list does.
export function devicesByID(devices: readonly DevicePresence[] | undefined): ReadonlyMap<string, DevicePresence> {
  return new Map((devices ?? []).map((device) => [device.id, device]));
}

type Addressed = Pick<DevicePresence, "id" | "ip_addresses" | "hardware_addresses">;

// The one address and one hardware address a row shows for a device. The
// controller lists a device's own addresses, newest first: the newest IPv4
// one is shown if it has any, because that is the one a person recognizes
// from a router page, otherwise the newest IPv6 one. A controller that does
// not list addresses leaves the activity window as the only source, and a
// device with neither has none.
function shownAddresses(device: Addressed, hints?: AddressHints): { address?: string; hardware?: string } {
  const listed = device.ip_addresses ?? [];
  const address = listed.find((ip) => !ip.includes(":")) ?? listed[0];
  const hardware = device.hardware_addresses?.[0];
  if (address !== undefined || hardware !== undefined) {
    return { ...(address === undefined ? {} : { address }), ...(hardware === undefined ? {} : { hardware }) };
  }
  const hint = hints?.get(device.id);
  return hint === undefined ? {} : { address: hint.address, hardware: hint.hardware_address };
}

function addressText({ address, hardware }: { address?: string; hardware?: string }, markPrivate: boolean): string | undefined {
  const parts: string[] = [];
  if (address !== undefined) parts.push(address);
  if (hardware !== undefined) parts.push(`${hardware}${markPrivate && isPrivateHardwareAddress(hardware) ? " (private address)" : ""}`);
  return parts.length === 0 ? undefined : parts.join(" · ");
}

// What tells one device from another on a row: the addresses it was last seen
// with, otherwise a short reference.
export function deviceSubtitle(device: Addressed, hints?: AddressHints): string {
  return addressText(shownAddresses(device, hints), true) ?? `Ref ${shortDeviceRef(device.id)}`;
}

// How a device is named in a list to choose from. Two records can share an
// address and a hardware address, which is exactly when someone is choosing
// between them, so the short reference is always part of the option.
export function deviceOptionLabel(device: Addressed & Named, hints?: AddressHints): string {
  const addresses = addressText(shownAddresses(device, hints), false);
  // A name from the router is the router's word: an identity correction
  // chosen by it says whose name it is.
  const source = nameSource(device);
  const name = source === "router" ? `${deviceName(device)} (name from router)` : source === "announced" ? `${deviceName(device)} (name from the device)` : deviceName(device);
  return `${name}${addresses === undefined ? "" : ` · ${addresses}`} · Ref ${shortDeviceRef(device.id)}`;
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
