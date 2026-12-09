import { afterEach, describe, expect, it, vi } from "vitest";
import { loadAutomaticStatusFromWeb, parseAutomaticDecision, parseAutomaticReview, parseAutomaticStatus, type AutomaticReview, type AutomaticStatus } from "./automatic-checks";

function automaticFixture(): AutomaticStatus {
  return { state: "on", gateway: "192.168.1.1", resolver_included: false, last_cycle_at: "2026-12-03T21:54:09.665314Z", last_cycle: { gateway: "ran", resolver: "not-included" } };
}
afterEach(() => vi.unstubAllGlobals());
describe("automatic-check status browser contract", () => {
  it("accepts every state the controller reports", () => {
    const cases: AutomaticStatus[] = [
      automaticFixture(),
      { state: "off", resolver_included: false },
      { state: "off", reason: "unavailable", resolver_included: false },
      { ...automaticFixture(), state: "paused", reason: "not-attached" },
      { state: "paused", reason: "storage-unavailable", resolver_included: false },
      { ...automaticFixture(), state: "stopped", reason: "stop-incomplete" },
      { state: "on", gateway: "192.168.1.1", resolver_included: true },
      { ...automaticFixture(), resolver_included: true, last_cycle: { gateway: "skipped", resolver: "skipped" } },
      { ...automaticFixture(), state: "paused", reason: "storage-unavailable" },
      { ...automaticFixture(), state: "paused", reason: "clock-unavailable" },
      { ...automaticFixture(), last_cycle: { gateway: "disabled", resolver: "not-included" } },
      { ...automaticFixture(), resolver_included: true, last_cycle: { gateway: "ran", resolver: "ran" } },
      { ...automaticFixture(), resolver_included: true, last_cycle: { gateway: "ran", resolver: "disabled" } },
    ];
    for (const raw of cases) expect(parseAutomaticStatus(structuredClone(raw))).toEqual(raw);
  });
  const edits: Record<string, (v: Record<string, unknown>) => void> = {
    "unknown state": (v) => { v.state = "healthy"; },
    "reason while on": (v) => { v.reason = "not-attached"; },
    "pause without reason": (v) => { v.state = "paused"; },
    "unknown reason": (v) => { v.state = "paused"; v.reason = "<script>"; },
    "off with details": (v) => { v.state = "off"; },
    "public gateway": (v) => { v.gateway = "8.8.8.8"; },
    "missing gateway": (v) => { delete v.gateway; },
    "approval material": (v) => { v.authorization_id = "automatic-checks.0123"; },
    "time without cycle": (v) => { delete v.last_cycle; },
    "unknown layer result": (v) => { v.last_cycle = { gateway: "healthy", resolver: "not-included" }; },
    "extra layer": (v) => { v.last_cycle = { gateway: "ran", resolver: "not-included", https: "ran" }; },
    "resolver ran without approval": (v) => { v.last_cycle = { gateway: "ran", resolver: "ran" }; },
    "bad time": (v) => { v.last_cycle_at = "2026-02-30T12:00:00Z"; },
    "non-boolean flag": (v) => { v.resolver_included = "no"; },
    "stopped without gateway": (v) => { v.state = "stopped"; v.reason = "stop-incomplete"; delete v.gateway; delete v.last_cycle; delete v.last_cycle_at; },
    "stop reason while on": (v) => { v.reason = "stop-incomplete"; },
    "off with a DNS check": (v) => { for (const k of Object.keys(v)) delete v[k]; Object.assign(v, { state: "off", resolver_included: true }); },
    "unreadable storage with a DNS check": (v) => { for (const k of Object.keys(v)) delete v[k]; Object.assign(v, { state: "paused", reason: "storage-unavailable", resolver_included: true }); },
    "non-private gateway": (v) => { v.gateway = "172.32.0.1"; },
    "cycle without time": (v) => { delete v.last_cycle_at; },
  };
  for (const [name, edit] of Object.entries(edits)) it(`rejects ${name}`, () => {
    const v = structuredClone(automaticFixture()) as unknown as Record<string, unknown>; edit(v);
    expect(() => parseAutomaticStatus(v)).toThrow();
  });
  it("makes only a bounded authenticated read", async () => {
    const fetchMock = vi.fn(async () => new Response(JSON.stringify(automaticFixture()), { headers: { "Content-Type": "application/json" } }));
    vi.stubGlobal("fetch", fetchMock);
    await expect(loadAutomaticStatusFromWeb(new AbortController().signal)).resolves.toEqual(automaticFixture());
    expect(fetchMock).toHaveBeenCalledWith("/api/network-quality/automatic", expect.objectContaining({ method: "GET", credentials: "same-origin", cache: "no-store", redirect: "error" }));
  });
  it("rejects unavailable, oversized and wrong-content responses", async () => {
    for (const response of [new Response("{}", { status: 503, headers: { "Content-Type": "application/json" } }),
      new Response(JSON.stringify({ ...automaticFixture(), pad: "x".repeat(5000) }), { headers: { "Content-Type": "application/json" } }),
      new Response(JSON.stringify(automaticFixture()), { headers: { "Content-Type": "text/html" } })]) {
      vi.stubGlobal("fetch", vi.fn(async () => response));
      await expect(loadAutomaticStatusFromWeb(new AbortController().signal)).rejects.toThrow();
    }
  });
});

describe("automatic-check approval contract", () => {
  const review: AutomaticReview = { review_id: "r".repeat(43), expires_at: "2026-12-03T22:00:00Z", gateway: "192.168.1.1", interface_name: "en0", prefixes: ["192.168.1.0/24", "fe80::/64"], interval_minutes: 15, router_names: false, replaces: false };
  it("accepts a review and both decisions", () => {
    expect(parseAutomaticReview(structuredClone(review))).toEqual(review);
    expect(parseAutomaticDecision({ outcome: "declined" })).toEqual({ outcome: "declined" });
    expect(parseAutomaticDecision({ outcome: "approved", status: automaticFixture() })).toEqual({ outcome: "approved", status: automaticFixture() });
  });
  const edits: Record<string, (v: Record<string, unknown>) => void> = {
    "a token": (v) => { v.token = "0".repeat(64); },
    "short review ID": (v) => { v.review_id = "short"; },
    "other interval": (v) => { v.interval_minutes = 1; },
    "public gateway": (v) => { v.gateway = "8.8.8.8"; },
    "no prefixes": (v) => { v.prefixes = []; },
    "hostile prefix": (v) => { v.prefixes = ["<img>"]; },
    "hostile interface": (v) => { v.interface_name = "<script>"; },
  };
  for (const [name, edit] of Object.entries(edits)) it(`rejects a review with ${name}`, () => {
    const v = structuredClone(review) as unknown as Record<string, unknown>; edit(v);
    expect(() => parseAutomaticReview(v)).toThrow();
  });
  it("rejects contradictory decisions", () => {
    for (const raw of [{ outcome: "declined", status: automaticFixture() }, { outcome: "approved" }, { outcome: "on" }, { outcome: "approved", status: { state: "on" } }]) {
      expect(() => parseAutomaticDecision(raw)).toThrow();
    }
  });
});
