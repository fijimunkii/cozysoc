import { describe, expect, it } from "vitest";

import { deviceName, deviceSubtitle, shortDeviceRef } from "./display";

describe("device display", () => {
  it("uses the user's name, and a plain placeholder where there is none", () => {
    expect(deviceName({ user_label: "Living Room TV" })).toBe("Living Room TV");
    expect(deviceName({})).toBe("Unnamed device");
  });
  it("shortens the stored identifier to a reference", () => {
    expect(shortDeviceRef("device.dw.02f8768afc57ba7f12edcd8fea23c4c9")).toBe("ea23c4c9");
    expect(shortDeviceRef("device.1")).toBe("device.1");
    expect(deviceSubtitle({ id: "device.dw.02f8768afc57ba7f12edcd8fea23c4c9" })).toBe("Ref ea23c4c9");
  });
});
