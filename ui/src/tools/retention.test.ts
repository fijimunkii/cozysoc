import { afterEach, describe, expect, it, vi } from "vitest";
import { createWebSetupClient, SetupRequestError } from "../setup/setup";
import { formatRetentionSeconds, loadRetentionSettingsFromWeb, parseRetentionApplyResult, parseRetentionPreview, parseRetentionSettings } from "./retention";
import { retentionApplyFixture, retentionPreviewFixture, retentionSettingsFixture } from "./retention-fixtures.test-helper";

afterEach(() => { vi.unstubAllGlobals(); vi.restoreAllMocks(); });

const reviewID = "r".repeat(43);

describe("retention settings parsing", () => {
  it("accepts the web projection", () => {
    const settings = parseRetentionSettings(retentionSettingsFixture());
    expect(settings).toMatchObject({ standard_seconds: 30 * 86400, saved: false, default_days: 30, preset_days: [7, 14, 30, 60, 90], previous_seconds: null, changed_at: null });
    expect(settings.fixed.map((item) => item.class)).toEqual(["ephemeral", "short", "audit"]);
    expect(settings.apply).toEqual({ state: "idle" });
    const stuck = parseRetentionSettings(retentionSettingsFixture({ saved: true, standard_seconds: 7 * 86400, previous_seconds: 30 * 86400, changed_at: "2026-12-04T10:00:00Z",
      apply: { state: "stuck", phase: "batches", changed_at: "2026-12-04T10:00:00Z", attempts: 2, error_class: "work-budget", next_attempt_at: "2026-12-04T10:04:00Z" } }));
    expect(stuck.apply).toMatchObject({ state: "stuck", error_class: "work-budget" });
    expect(parseRetentionSettings(retentionSettingsFixture({ apply: { unavailable: true } })).apply).toEqual({ state: "unavailable" });
  });

  it("rejects settings the web process could not send", () => {
    for (const edit of [
      { preset_days: [] }, { preset_days: [7, 30, 14] }, { preset_days: [0, 7] }, { default_days: 45 }, { standard_seconds: 0 }, { standard_seconds: "30" },
      { fixed: [{ class: "short", duration_seconds: 604800 }, { class: "ephemeral", duration_seconds: 86400 }, { class: "audit", duration_seconds: 15552000 }] },
      { apply: { state: "sideways" } }, { changed_at: "yesterday" }, { extra: true }, { saved: "yes" },
    ]) {
      expect(() => parseRetentionSettings(retentionSettingsFixture(edit)), JSON.stringify(edit)).toThrow();
    }
  });

  it("matches a preview to the requested duration and its direction", () => {
    const shorter = parseRetentionPreview(retentionPreviewFixture(7), 7);
    expect(shorter.direction === "shorter" && shorter.expiring.identity_claims).toBe(3);
    const longer = parseRetentionPreview(retentionPreviewFixture(90), 90);
    expect(longer.direction === "longer" && longer.database.max_bytes).toBe(1 << 30);
    expect(parseRetentionPreview(retentionPreviewFixture(30), 30)).toMatchObject({ direction: "same" });
    expect(() => parseRetentionPreview(retentionPreviewFixture(7), 14)).toThrow();
    for (const edit of [{ direction: "longer" }, { review_id: "short" }, { expiring: undefined }, { database: { used_bytes: 1, max_bytes: 2, quota_state: "current" } },
      { expiring: { ...retentionPreviewFixture(7).expiring as object, findings: -1 } }, { expires_at: undefined }]) {
      expect(() => parseRetentionPreview({ ...retentionPreviewFixture(7), ...edit }, 7), JSON.stringify(edit)).toThrow();
    }
    expect(() => parseRetentionPreview({ ...retentionPreviewFixture(90), database: { used_bytes: 3, max_bytes: 2, quota_state: "current" } }, 90)).toThrow();
    expect(() => parseRetentionPreview({ ...retentionPreviewFixture(30), review_id: reviewID }, 30)).toThrow();
  });

  it("matches an apply result to the confirmed duration", () => {
    expect(parseRetentionApplyResult(retentionApplyFixture(7), 7)).toMatchObject({ outcome: "changed", standard_seconds: 7 * 86400, shortened: true });
    expect(() => parseRetentionApplyResult(retentionApplyFixture(7), 14)).toThrow();
    expect(() => parseRetentionApplyResult({ ...retentionApplyFixture(7), outcome: "maybe" }, 7)).toThrow();
    expect(() => parseRetentionApplyResult({ ...retentionApplyFixture(7), settings: retentionSettingsFixture() }, 7)).toThrow();
  });

  it("formats durations as the CLI does", () => {
    expect(formatRetentionSeconds(86400)).toBe("24 hours");
    expect(formatRetentionSeconds(7 * 86400)).toBe("7 days");
    expect(formatRetentionSeconds(180 * 86400)).toBe("180 days");
    expect(formatRetentionSeconds(3600)).toBe("1 hour");
  });
});

describe("retention web client", () => {
  it("reads the setting with a bounded no-store request", async () => {
    const fetchMock = vi.fn(async () => new Response(JSON.stringify(retentionSettingsFixture()), { headers: { "Content-Type": "application/json" } }));
    vi.stubGlobal("fetch", fetchMock);
    await expect(loadRetentionSettingsFromWeb(new AbortController().signal)).resolves.toMatchObject({ standard_seconds: 30 * 86400 });
    expect(fetchMock).toHaveBeenCalledWith("/api/storage/retention", expect.objectContaining({ method: "GET", credentials: "same-origin", cache: "no-store", redirect: "error" }));
    vi.stubGlobal("fetch", vi.fn(async () => new Response(JSON.stringify({ error: "unavailable", message: "/Users/someone" }), { status: 503, headers: { "Content-Type": "application/json" } })));
    await expect(loadRetentionSettingsFromWeb(new AbortController().signal)).rejects.toThrow("The retention setting is unavailable.");
  });

  it("previews and applies through the CSRF-protected mutation path", async () => {
    const calls: { path: string; init: RequestInit | undefined }[] = [];
    vi.stubGlobal("fetch", vi.fn(async (path: string, init?: RequestInit) => {
      calls.push({ path, init });
      if (path === "/api/session") return json({ csrf_token: "c".repeat(43) });
      if (path === "/api/storage/retention/preview") return json(retentionPreviewFixture(7));
      if (path === "/api/storage/retention/apply") return json(retentionApplyFixture(7));
      throw new Error(`unexpected ${path}`);
    }));
    const client = createWebSetupClient();
    const preview = await client.previewRetention(7);
    expect(preview.direction).toBe("shorter");
    await expect(client.applyRetention(reviewID, 7)).resolves.toMatchObject({ outcome: "changed" });
    const mutations = calls.filter((call) => call.path !== "/api/session");
    expect(mutations.map((call) => JSON.parse(String(call.init?.body)))).toEqual([{ standard_days: 7 }, { review_id: reviewID }]);
    for (const call of mutations) {
      expect(call.init?.method).toBe("POST");
      expect(new Headers(call.init?.headers).get("X-Cozy-CSRF")).toBe("c".repeat(43));
    }
  });

  it("reports an unreadable answer to a confirmation as invalid_response, not a refusal", async () => {
    vi.stubGlobal("fetch", vi.fn(async (path: string) => path === "/api/session" ? json({ csrf_token: "c".repeat(43) }) : json({ outcome: "changed" })));
    const client = createWebSetupClient();
    const error = await client.applyRetention(reviewID, 7).catch((e: unknown) => e);
    expect(error).toBeInstanceOf(SetupRequestError);
    expect((error as SetupRequestError).code).toBe("invalid_response");
    await expect(client.applyRetention("short", 7)).rejects.toMatchObject({ code: "invalid_request" });
    await expect(client.previewRetention(0)).rejects.toMatchObject({ code: "invalid_request" });
  });
});

function json(payload: unknown, status = 200): Response {
  return new Response(JSON.stringify(payload), { status, headers: { "Content-Type": "application/json" } });
}
