import { describe, expect, it } from "vitest";
import { controllerBuildLabel, parseBuildChannel, sidebarBuildLabel, uiBuildChannel } from "./build-channel";

describe("build channel", () => {
  it("reads only an exact release value as a release", () => {
    expect(parseBuildChannel("release")).toBe("release");
    for (const value of [undefined, "", "developer", "Release", "nightly", 1, null]) {
      expect(parseBuildChannel(value)).toBe("developer");
    }
  });

  it("labels each channel", () => {
    expect(sidebarBuildLabel("release")).toBe("Release build");
    expect(sidebarBuildLabel("developer")).toBe("Unsigned developer build");
    expect(controllerBuildLabel("release")).toBe("release build");
    expect(controllerBuildLabel("developer")).toBe("unsigned developer build");
  });

  it("is a developer build when the test build sets no channel", () => {
    expect(uiBuildChannel).toBe("developer");
  });
});
