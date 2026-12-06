import { describe, expect, it } from "vitest";
import { demoCapabilitiesRaw, demoStatusRaw } from "../demo/tools";
import { parseToolsSnapshot } from "./tools";

describe("parseToolsSnapshot", () => {
  it("reads a controller without a build channel, or with an unknown one, as a developer build", () => {
    const { build_channel: _omitted, ...older } = demoStatusRaw;
    expect(parseToolsSnapshot(older, demoCapabilitiesRaw).status.build_channel).toBe("developer");
    expect(parseToolsSnapshot({ ...demoStatusRaw, build_channel: "release" }, demoCapabilitiesRaw).status.build_channel).toBe("release");
    expect(parseToolsSnapshot({ ...demoStatusRaw, build_channel: "nightly" }, demoCapabilitiesRaw).status.build_channel).toBe("developer");
  });

  it("parses the bounded Device Watch tool projection", () => {
    const tools = parseToolsSnapshot(demoStatusRaw, demoCapabilitiesRaw);
    expect(tools.status.transport).toBe("unix");
    expect(tools.status.build_channel).toBe("developer");
    expect(tools.capabilities).toHaveLength(1);
    expect(tools.capabilities[0]?.state.process).toBe("not-applicable");
    expect(tools.capabilities[0]?.resources.measurement).toBe("unmeasured");
    expect(tools.capabilities[0]?.data_handling.stored).toContain("Observed IP and MAC addresses with source and time.");
  });

  it("rejects unsupported operating states and duplicate capability ids", () => {
    expect(() => parseToolsSnapshot(demoStatusRaw, {
      ...demoCapabilitiesRaw,
      capabilities: [{ ...demoCapabilitiesRaw.capabilities[0], state: { desired: "enabled", process: "magic", verification: "verified" } }],
    })).toThrow(/process state is unsupported/);
    expect(() => parseToolsSnapshot(demoStatusRaw, {
      ...demoCapabilitiesRaw,
      capabilities: [demoCapabilitiesRaw.capabilities[0], demoCapabilitiesRaw.capabilities[0]],
    })).toThrow(/duplicate capability id/);
  });

  it("rejects fake numeric budgets on an unmeasured resource profile", () => {
    expect(() => parseToolsSnapshot(demoStatusRaw, {
      ...demoCapabilitiesRaw,
      capabilities: [{ ...demoCapabilitiesRaw.capabilities[0], resources: { measurement: "unmeasured", profile: "desktop-base", max_ram_mib: 64 } }],
    })).toThrow(/unmeasured resources cannot declare measured limits/);
  });

  it("rejects malformed collection claims and unsupported catalog versions", () => {
    const capability = demoCapabilitiesRaw.capabilities[0]!;
    expect(() => parseToolsSnapshot(demoStatusRaw, { ...demoCapabilitiesRaw, capabilities: [{ ...capability, data_handling: { ...capability.data_handling, stored: ["private\npath"] } }] })).toThrow(/control characters/);
    expect(() => parseToolsSnapshot(demoStatusRaw, { ...demoCapabilitiesRaw, capabilities: [{ ...capability, data_handling: { ...capability.data_handling, sources: [] } }] })).toThrow(/incomplete/);
    expect(() => parseToolsSnapshot(demoStatusRaw, { catalog_schema_version: 1, capabilities: [capability] })).toThrow(/Unsupported capability catalog version/);
  });
});
