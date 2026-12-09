import { readBoundedWebJSON } from "../web-json";

const maxDevices = 4096;
const maxIdentifierLength = 128;
const maxLabelLength = 160;
const maxTimestampLength = 64;
// The controller lists at most this many addresses of each kind on a row.
export const maxDeviceListAddresses = 4;
const maxIPAddressLength = 45;
const ipv4Pattern = /^(?:25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)(?:\.(?:25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)){3}$/;
const ipv6GroupPattern = /^(?:0|[1-9a-f][0-9a-f]{0,3})$/;
const hardwareAddressPattern = /^[0-9a-f]{2}(?::[0-9a-f]{2}){5,19}$/;
const controlCharacters = /[\u0000-\u001f\u007f]/;
const identifierPattern = /^[a-z][a-z0-9._:-]{0,127}$/;

export type DevicePresenceState = "visible" | "uncertain";

export interface DevicePresence {
  id: string;
  user_label?: string;
  first_seen: string;
  last_seen: string;
  state: DevicePresenceState;
  // Addresses the device's retained identity evidence carries, most recently
  // observed first and at most maxDeviceListAddresses of each. They say where
  // the device was seen, not where it is now. Absent when the device has no
  // address evidence or the controller predates these fields.
  ip_addresses?: string[];
  hardware_addresses?: string[];
}

export interface DeviceList {
  configured: boolean;
  scope_id?: string;
  as_of: string;
  devices: DevicePresence[];
  truncated: boolean;
}

export class DeviceLoadError extends Error {
  constructor(message: string) {
    super(message);
    this.name = "DeviceLoadError";
  }
}

export function parseDeviceList(input: unknown): DeviceList {
  const value = objectValue(input, "device response");
  if (typeof value.configured !== "boolean") throw new DeviceLoadError("device response has an invalid configured flag");
  if (typeof value.truncated !== "boolean") throw new DeviceLoadError("device response has an invalid truncated flag");
  const asOf = timestampValue(value.as_of, "device response as_of");
  if (!Array.isArray(value.devices) || value.devices.length > maxDevices) {
    throw new DeviceLoadError("device response has an invalid device collection");
  }

  const scopeID = optionalIdentifier(value.scope_id, "scope_id");
  if (value.configured && scopeID === undefined) throw new DeviceLoadError("configured device response is missing scope_id");
  if (!value.configured && scopeID !== undefined) throw new DeviceLoadError("unconfigured device response cannot carry scope_id");

  const devices = value.devices.map(parseDevicePresence);
  if (!value.configured && devices.length !== 0) throw new DeviceLoadError("unconfigured device response cannot carry devices");
  const seen = new Set<string>();
  for (const device of devices) {
    if (seen.has(device.id)) throw new DeviceLoadError(`duplicate device ${device.id}`);
    seen.add(device.id);
  }

  const result: DeviceList = {
    configured: value.configured,
    as_of: asOf,
    devices,
    truncated: value.truncated,
  };
  if (scopeID !== undefined) result.scope_id = scopeID;
  return result;
}

export async function loadDevicesFromWeb(): Promise<DeviceList> {
  let response: Response;
  try {
    response = await fetch("/api/devices", {
      method: "GET",
      headers: { Accept: "application/json" },
      credentials: "same-origin",
      cache: "no-store",
    });
  } catch {
    throw new DeviceLoadError("Unable to reach the local Cozy SOC web service.");
  }
  if (response.status === 401) {
    throw new DeviceLoadError("Open the authenticated local URL printed by `cozysoc web`, then retry.");
  }
  if (!response.ok) throw new DeviceLoadError(`Live device request failed with status ${response.status}.`);
  let payload: unknown;
  try {
    payload = await readBoundedWebJSON(response);
  } catch {
    throw new DeviceLoadError("Live device response was invalid or too large.");
  }
  return parseDeviceList(payload);
}

export function parseDevicePresence(input: unknown): DevicePresence {
  const value = objectValue(input, "device");
  const id = identifierValue(value.id, "device id");
  const firstSeen = timestampValue(value.first_seen, `device ${id} first_seen`);
  const lastSeen = timestampValue(value.last_seen, `device ${id} last_seen`);
  if (Date.parse(firstSeen) > Date.parse(lastSeen)) throw new DeviceLoadError(`device ${id} first_seen is after last_seen`);
  if (value.state !== "visible" && value.state !== "uncertain") throw new DeviceLoadError(`device ${id} has an invalid presence state`);
  const label = optionalText(value.user_label, `device ${id} user_label`, maxLabelLength);
  const ipAddresses = optionalAddresses(value.ip_addresses, `device ${id} ip_addresses`, isListedIPAddress);
  const hardwareAddresses = optionalAddresses(value.hardware_addresses, `device ${id} hardware_addresses`, (text) => hardwareAddressPattern.test(text));
  const device: DevicePresence = { id, first_seen: firstSeen, last_seen: lastSeen, state: value.state };
  if (label !== undefined) device.user_label = label;
  if (ipAddresses !== undefined) device.ip_addresses = ipAddresses;
  if (hardwareAddresses !== undefined) device.hardware_addresses = hardwareAddresses;
  return device;
}

// An absent field is a device without that kind of address evidence, or an
// answer from a controller that predates the field. A present one must be the
// exact bounded shape the controller documents: anything else is rejected,
// never trimmed or repaired.
function optionalAddresses(input: unknown, field: string, valid: (text: string) => boolean): string[] | undefined {
  if (input === undefined) return undefined;
  if (!Array.isArray(input) || input.length === 0 || input.length > maxDeviceListAddresses) throw new DeviceLoadError(`${field} is invalid`);
  const seen = new Set<string>();
  for (const item of input) {
    if (typeof item !== "string" || !valid(item) || seen.has(item)) throw new DeviceLoadError(`${field} is invalid`);
    seen.add(item);
  }
  return [...(input as string[])];
}

// Lowercase IPv4 or IPv6 text without a zone, a port, brackets, or leading
// zeros. An IPv4 tail is accepted only in the IPv4-mapped form ::ffff:a.b.c.d.
function isListedIPAddress(text: string): boolean {
  if (text.length === 0 || text.length > maxIPAddressLength) return false;
  if (!text.includes(":")) return ipv4Pattern.test(text);
  const mapped = "::ffff:";
  if (text.includes(".")) return text.startsWith(mapped) && ipv4Pattern.test(text.slice(mapped.length));
  // At most one "::", which stands for one or more zero groups.
  const halves = text.split("::");
  if (halves.length > 2) return false;
  const groups = halves.flatMap((part) => part === "" ? [] : part.split(":"));
  if (!groups.every((group) => ipv6GroupPattern.test(group))) return false;
  return halves.length === 2 ? groups.length <= 7 : groups.length === 8;
}

function objectValue(input: unknown, field: string): Record<string, unknown> {
  if (typeof input !== "object" || input === null || Array.isArray(input)) throw new DeviceLoadError(`${field} must be an object`);
  return input as Record<string, unknown>;
}

function identifierValue(input: unknown, field: string): string {
  if (typeof input !== "string" || input.length === 0 || input.length > maxIdentifierLength || !identifierPattern.test(input)) {
    throw new DeviceLoadError(`${field} is invalid`);
  }
  return input;
}

function optionalIdentifier(input: unknown, field: string): string | undefined {
  if (input === undefined) return undefined;
  return identifierValue(input, field);
}

function textValue(input: unknown, field: string, maxLength: number): string {
  if (typeof input !== "string" || input.length === 0 || input.length > maxLength || controlCharacters.test(input)) {
    throw new DeviceLoadError(`${field} is invalid`);
  }
  return input;
}

function optionalText(input: unknown, field: string, maxLength: number): string | undefined {
  if (input === undefined) return undefined;
  return textValue(input, field, maxLength);
}

function timestampValue(input: unknown, field: string): string {
  if (typeof input !== "string" || input.length === 0 || input.length > maxTimestampLength || Number.isNaN(Date.parse(input))) {
    throw new DeviceLoadError(`${field} is invalid`);
  }
  return input;
}
