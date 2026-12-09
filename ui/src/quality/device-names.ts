// The device-names setting (ADR 0013 §1): on unless the user turns it off.
// `included` says whether the active automatic-checks approval covers router
// names; turning them on for one that does not still needs a review.
export interface DeviceNamesSetting { enabled: boolean; approval_on: boolean; included: boolean }
export type DeviceNamesSettingLoader = (signal: AbortSignal) => Promise<DeviceNamesSetting>;
export interface DeviceNamesClient { setDeviceNames(enabled: boolean): Promise<DeviceNamesSetting> }

function invalid(): never { throw new Error("The device-names setting is invalid."); }

export function parseDeviceNamesSetting(raw: unknown): DeviceNamesSetting {
  if (raw === null || typeof raw !== "object" || Array.isArray(raw)) return invalid();
  const v = raw as Record<string, unknown>;
  const keys = ["enabled", "approval_on", "included"];
  if (Object.keys(v).length !== keys.length || keys.some((key) => typeof v[key] !== "boolean")) return invalid();
  if (v.included === true && v.approval_on !== true) return invalid();
  return { enabled: v.enabled as boolean, approval_on: v.approval_on as boolean, included: v.included as boolean };
}

// JSON.parse keeps the last of repeated keys; a reply that repeats one is
// refused rather than read either way.
// The web process writes this answer in one canonical form; any other
// spelling, such as a repeated or escaped key, is refused.
export function parseDeviceNamesSettingText(text: string): DeviceNamesSetting {
  const setting = parseDeviceNamesSetting(JSON.parse(text) as unknown);
  if (text.trim() !== JSON.stringify({ enabled: setting.enabled, approval_on: setting.approval_on, included: setting.included })) return invalid();
  return setting;
}

export const loadDeviceNamesSettingFromWeb: DeviceNamesSettingLoader = async (signal) => {
  const response = await fetch("/api/settings/device-names", { method: "GET", credentials: "same-origin", cache: "no-store", redirect: "error", signal, headers: { Accept: "application/json" } });
  if (!response.ok || response.headers.get("Content-Type")?.split(";")[0]?.trim().toLowerCase() !== "application/json") {
    await response.body?.cancel();
    throw new Error("The device-names setting is unavailable.");
  }
  const text = await response.text();
  if (text.length > 1024) return invalid();
  return parseDeviceNamesSettingText(text);
};
