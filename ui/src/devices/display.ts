import type { DevicePresence } from "./devices";

// How a device is named where the user has not named it. The stored
// identifier is a long hash that identifies nothing to a person, so it is
// shown only shortened, as a reference.
export function deviceName(device: Pick<DevicePresence, "user_label">): string {
  return device.user_label ?? "Unnamed device";
}

export function deviceSubtitle(device: Pick<DevicePresence, "id">): string {
  return `Ref ${shortDeviceRef(device.id)}`;
}

// The last eight characters of the identifier: enough to tell two unnamed
// devices apart on one screen. The full identifier stays in the evidence view.
export function shortDeviceRef(id: string): string {
  return id.length <= 8 ? id : id.slice(-8);
}
