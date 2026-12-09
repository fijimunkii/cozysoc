import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { RefreshTick } from "../auto-read";
import { SetupRequestError } from "../setup/setup";
import { RetentionSettingsPanel, retentionDoubt } from "./RetentionSettingsPanel";
import { parseRetentionApplyResult, parseRetentionPreview, parseRetentionSettings, type RetentionSettingsClient, type RetentionSettings } from "./retention";
import { retentionApplyFixture, retentionPreviewFixture, retentionSettingsFixture } from "./retention-fixtures.test-helper";

afterEach(() => { cleanup(); vi.restoreAllMocks(); retentionDoubt.settle(); });

const idle = () => parseRetentionSettings(retentionSettingsFixture());
function client(overrides: Partial<RetentionSettingsClient> = {}): RetentionSettingsClient {
  return {
    previewRetention: vi.fn(async (days: number) => parseRetentionPreview(retentionPreviewFixture(days), days)),
    applyRetention: vi.fn(async (_id: string, days: number) => parseRetentionApplyResult(retentionApplyFixture(days), days)),
    ...overrides,
  };
}
async function renderPanel(c: RetentionSettingsClient, load: (signal: AbortSignal) => Promise<RetentionSettings> = vi.fn(async () => idle()), onChanged = vi.fn()) {
  await act(async () => { render(<RetentionSettingsPanel client={c} load={load} onChanged={onChanged} />); });
  return { load, onChanged };
}
async function click(name: string | RegExp) { await act(async () => fireEvent.click(screen.getByRole("button", { name }))); }
async function choose(days: number) { await act(async () => fireEvent.click(screen.getByRole("radio", { name: new RegExp(`^${days} days`) }))); }

describe("retention settings panel", () => {
  it("shows the setting, the presets and why the other classes are fixed", async () => {
    const c = client();
    await renderPanel(c);
    expect(screen.getByText(/Standard evidence is kept for 30 days/).parentElement?.textContent).toContain("(the default)");
    expect(screen.getByText("No change is being applied.")).toBeTruthy();
    expect(screen.getByRole("radio", { name: "30 days (current) (default)" })).toHaveProperty("checked", true);
    expect(screen.getAllByRole("radio")).toHaveLength(5);
    expect(screen.getByText(/router neighbor and DNS query views/)).toBeTruthy();
    expect(screen.getByText(/a weekend asleep into a false claim/)).toBeTruthy();
    expect(screen.getByText(/approvals, revocations and identity corrections/)).toBeTruthy();
    expect(screen.getByText(/Records already clamped to an earlier, shorter setting keep that shorter expiry/)).toBeTruthy();
    expect(screen.getByRole("button", { name: "Preview change" })).toHaveProperty("disabled", true);
    expect(c.previewRetention).not.toHaveBeenCalled();
  });

  it("previews a shortening and applies it only after an explicit confirmation", async () => {
    const c = client();
    const { onChanged } = await renderPanel(c);
    await choose(7);
    await click("Preview change");
    expect(c.previewRetention).toHaveBeenCalledWith(7);
    const group = screen.getByRole("group", { name: "Retention change preview" });
    expect(group.textContent).toContain("30 days → 7 days (shorter)");
    expect(group.textContent).toContain("applies to records already stored");
    expect(group.textContent).toContain("Device Watch observationsat least 12");
    expect(group.textContent).toContain("Other identity claims3");
    expect(group.textContent).toContain("keep that shorter expiry");
    const confirm = screen.getByRole("button", { name: "Set standard retention to 7 days" });
    expect(confirm).toHaveProperty("disabled", true);
    expect(screen.getByRole("group", { name: "Keep standard evidence for" })).toHaveProperty("disabled", true);
    await act(async () => fireEvent.click(screen.getByRole("checkbox", { name: /expire and cannot be brought back/ })));
    expect(c.applyRetention).not.toHaveBeenCalled();
    await click("Set standard retention to 7 days");
    expect(c.applyRetention).toHaveBeenCalledWith("r".repeat(43), 7);
    expect(screen.getByText(/Standard retention is now 7 days \(was 30 days\)/)).toBeTruthy();
    expect(screen.getByText("Applying…")).toBeTruthy();
    expect(screen.queryByRole("group", { name: "Retention change preview" })).toBeNull();
    expect(onChanged).toHaveBeenCalledTimes(1);
  });

  it("shows database use for a lengthening and needs no acknowledgement", async () => {
    const c = client();
    await renderPanel(c);
    await choose(90);
    await click("Preview change");
    const group = screen.getByRole("group", { name: "Retention change preview" });
    expect(group.textContent).toContain("applies only to records written from now on");
    expect(group.textContent).toMatch(/10 MiB used of the 1,024 MiB limit \(within quota\)/);
    expect(screen.queryByRole("checkbox")).toBeNull();
    await click("Set standard retention to 90 days");
    expect(c.applyRetention).toHaveBeenCalledWith("r".repeat(43), 90);
    expect(screen.getByText(/never given a later expiry/)).toBeTruthy();
  });

  it("cancels without sending anything", async () => {
    const c = client();
    await renderPanel(c);
    await choose(14);
    await click("Preview change");
    await click("Cancel");
    expect(c.applyRetention).not.toHaveBeenCalled();
    expect(screen.getByText("Cancelled. Nothing was changed.")).toBeTruthy();
  });

  it("renders a change being applied and a stuck change", async () => {
    const load = vi.fn()
      .mockResolvedValueOnce(parseRetentionSettings(retentionSettingsFixture({ saved: true, standard_seconds: 7 * 86400, previous_seconds: 30 * 86400, changed_at: "2026-12-04T10:00:00Z",
        apply: { state: "applying", phase: "batches", changed_at: "2026-12-04T10:00:00Z" } })))
      .mockResolvedValueOnce(parseRetentionSettings(retentionSettingsFixture({ saved: true, standard_seconds: 7 * 86400,
        apply: { state: "stuck", phase: "sweep", attempts: 3, error_class: "corrupt-evidence", next_attempt_at: "2026-12-04T10:08:00Z" } })))
      .mockResolvedValueOnce(parseRetentionSettings(retentionSettingsFixture({ apply: { unavailable: true } })));
    const c = client();
    // The card follows the page's refresh, so progress shows without a click.
    const at = (tick: number) => <RefreshTick.Provider value={tick}><RetentionSettingsPanel client={c} load={load} /></RefreshTick.Provider>;
    let view!: ReturnType<typeof render>;
    await act(async () => { view = render(at(0)); });
    expect(load).toHaveBeenCalledTimes(1);
    expect(screen.getByText("Applying…")).toBeTruthy();
    expect(screen.getByText(/previously 30 days/)).toBeTruthy();
    expect(screen.getByRole("radio", { name: "7 days (current)" })).toHaveProperty("checked", true);
    expect(screen.queryByRole("button", { name: /refresh|read/i })).toBeNull();
    await act(async () => { view.rerender(at(1)); });
    const stuck = screen.getByRole("alert");
    expect(stuck.textContent).toContain("Stopped, not complete");
    expect(stuck.textContent).toContain("corrupt evidence");
    expect(stuck.querySelector('time[datetime="2026-12-04T10:08:00Z"]')).toBeTruthy();
    await act(async () => { view.rerender(at(2)); });
    expect(screen.getByText("Whether a change is being applied is unavailable.")).toBeTruthy();
    expect(load).toHaveBeenCalledTimes(3);
  });

  it("keeps the person's choice and an open preview across the page's refresh", async () => {
    let resolveSecond: (value: RetentionSettings) => void = () => undefined;
    const load = vi.fn()
      .mockResolvedValueOnce(idle())
      .mockImplementationOnce(() => new Promise<RetentionSettings>((resolve) => { resolveSecond = resolve; }))
      .mockResolvedValue(idle());
    const c = client();
    const at = (tick: number) => <RefreshTick.Provider value={tick}><RetentionSettingsPanel client={c} load={load} /></RefreshTick.Provider>;
    let view!: ReturnType<typeof render>;
    await act(async () => { view = render(at(0)); });
    await choose(14);
    await act(async () => { view.rerender(at(1)); });
    // The setting stays on screen while the refresh is read, and the choice is kept.
    expect(screen.getByText(/Standard evidence is kept for 30 days/)).toBeTruthy();
    expect(screen.getByRole("radio", { name: /^14 days/ })).toHaveProperty("checked", true);
    await act(async () => { resolveSecond(idle()); });
    expect(screen.getByRole("radio", { name: /^14 days/ })).toHaveProperty("checked", true);
    await click("Preview change");
    await act(async () => { view.rerender(at(2)); });
    expect(screen.getByRole("group", { name: "Retention change preview" }).textContent).toContain("30 days → 14 days (shorter)");
    expect(c.previewRetention).toHaveBeenCalledTimes(1);
    expect(c.applyRetention).not.toHaveBeenCalled();
    expect(load).toHaveBeenCalledTimes(3);
  });

  it("selects the new current setting after a change", async () => {
    const c = client();
    await renderPanel(c);
    await choose(90);
    await click("Preview change");
    await click("Set standard retention to 90 days");
    expect(screen.getByRole("radio", { name: /^90 days \(current\)/ })).toHaveProperty("checked", true);
    expect(screen.getByRole("button", { name: "Preview change" })).toHaveProperty("disabled", true);
  });

  it("says a preview of a change being applied replaces it", async () => {
    const c = client({ previewRetention: vi.fn(async () => parseRetentionPreview(retentionPreviewFixture(14, { replaces_applying: true }), 14)) });
    await renderPanel(c);
    await choose(14);
    await click("Preview change");
    expect(screen.getByText(/This change replaces it, and the clamp starts again/)).toBeTruthy();
  });

  it("says a lengthening that replaces an apply still shortens stored records, and needs the acknowledgement", async () => {
    const replacing = parseRetentionApplyResult({ ...retentionApplyFixture(60), replaced: true, clamping: true,
      settings: retentionSettingsFixture({ saved: true, standard_seconds: 60 * 86400, apply: { state: "applying", phase: "observations" } }) }, 60);
    const c = client({
      previewRetention: vi.fn(async () => parseRetentionPreview(retentionPreviewFixture(60, { replaces_applying: true }), 60)),
      applyRetention: vi.fn(async () => replacing),
    });
    await renderPanel(c);
    await choose(60);
    await click("Preview change");
    const group = screen.getByRole("group", { name: "Retention change preview" });
    expect(group.textContent).toContain("stored standard records it has not reached yet will expire at the earlier of their current expiry and their own time plus 60 days, so they are still shortened, to the new duration");
    expect(group.textContent).not.toContain("applies only to records written from now on");
    expect(screen.getByRole("button", { name: "Set standard retention to 60 days" })).toHaveProperty("disabled", true);
    await act(async () => fireEvent.click(screen.getByRole("checkbox", { name: /expire and cannot be brought back/ })));
    await click("Set standard retention to 60 days");
    expect(c.applyRetention).toHaveBeenCalledWith("r".repeat(43), 60);
    expect(screen.getByText(/stored standard records not yet reached are being brought within the new duration/)).toBeTruthy();
    expect(screen.getByText(/Stored records are being brought within the setting/)).toBeTruthy();
    expect(screen.queryByText(/A shorter setting is being applied/)).toBeNull();
  });

  it("offers no change from a setting a refresh brought back while a change of unknown outcome was pending", async () => {
    let failApply!: (error: Error) => void, answerConfirming!: (value: RetentionSettings) => void;
    const c = client({ applyRetention: vi.fn(() => new Promise<never>((_resolve, reject) => { failApply = reject; })) });
    const load = vi.fn<(signal: AbortSignal) => Promise<RetentionSettings>>()
      .mockResolvedValueOnce(idle()).mockResolvedValueOnce(idle())
      .mockImplementationOnce(() => new Promise<RetentionSettings>((resolve) => { answerConfirming = resolve; }));
    const at = (tick: number) => <RefreshTick.Provider value={tick}><RetentionSettingsPanel client={c} load={load} /></RefreshTick.Provider>;
    let view!: ReturnType<typeof render>;
    await act(async () => { view = render(at(0)); });
    await choose(7);
    await click("Preview change");
    await act(async () => fireEvent.click(screen.getByRole("checkbox", { name: /expire and cannot be brought back/ })));
    await click("Set standard retention to 7 days");
    // The page refreshes while the change is pending and reads 30 days again.
    await act(async () => { view.rerender(at(1)); });
    expect(load).toHaveBeenCalledTimes(2);
    // The answer to the change is lost: it may or may not have been applied.
    await act(async () => { failApply(new TypeError("network")); });
    expect(load).toHaveBeenCalledTimes(3);
    expect(screen.getByRole("status").textContent).toContain("Reading the retention setting");
    expect(screen.queryByText(/Standard evidence is kept for/)).toBeNull();
    expect(screen.queryByRole("button", { name: "Preview change" })).toBeNull();
    expect(screen.queryByRole("radio")).toBeNull();
    // Only the read made after the lost answer brings a setting back.
    await act(async () => { answerConfirming(parseRetentionSettings(retentionSettingsFixture({ standard_seconds: 7 * 86400, saved: true, changed_at: "2026-12-04T10:00:00Z", previous_seconds: 30 * 86400 }))); });
    expect(screen.getByText(/Standard evidence is kept for 7 days/)).toBeTruthy();
    expect(screen.getByRole("button", { name: "Preview change" })).toBeTruthy();
  });

  it("withholds the setting in a card that appeared after a change was sent, when that change's answer is lost", async () => {
    let failApply!: (error: Error) => void, answerConfirming!: (value: RetentionSettings) => void;
    const c = client({ applyRetention: vi.fn(() => new Promise<never>((_resolve, reject) => { failApply = reject; })) });
    const onChanged = vi.fn();
    const first = render(<RetentionSettingsPanel client={c} load={async () => idle()} onChanged={onChanged} />);
    await act(async () => { await Promise.resolve(); });
    await choose(7);
    await click("Preview change");
    await act(async () => fireEvent.click(screen.getByRole("checkbox", { name: /expire and cannot be brought back/ })));
    await click("Set standard retention to 7 days");
    // The person leaves Tools and comes back while the change is pending.
    first.unmount();
    const load = vi.fn<(signal: AbortSignal) => Promise<RetentionSettings>>().mockResolvedValueOnce(idle())
      .mockImplementationOnce(() => new Promise<RetentionSettings>((resolve) => { answerConfirming = resolve; }));
    await act(async () => { render(<RetentionSettingsPanel client={c} load={load} />); });
    expect(screen.getByText(/Standard evidence is kept for 30 days/)).toBeTruthy();
    // The answer is lost. The card on screen never sent the change, but must not offer one.
    await act(async () => { failApply(new TypeError("network")); });
    expect(onChanged).toHaveBeenCalledTimes(1);
    expect(load).toHaveBeenCalledTimes(2);
    expect(screen.queryByText(/Standard evidence is kept for/)).toBeNull();
    expect(screen.queryByRole("button", { name: "Preview change" })).toBeNull();
    await act(async () => { answerConfirming(parseRetentionSettings(retentionSettingsFixture({ standard_seconds: 7 * 86400, saved: true, changed_at: "2026-12-04T10:00:00Z", previous_seconds: 30 * 86400 }))); });
    expect(screen.getByText(/Standard evidence is kept for 7 days/)).toBeTruthy();
  });

  it("closes a preview made from a setting that has come into doubt, so it cannot be confirmed", async () => {
    const c = client();
    await renderPanel(c, vi.fn<(signal: AbortSignal) => Promise<RetentionSettings>>().mockResolvedValueOnce(idle()).mockReturnValue(new Promise(() => undefined)));
    await choose(60);
    await click("Preview change");
    expect(screen.getByRole("group", { name: "Retention change preview" })).toBeTruthy();
    act(() => retentionDoubt.raise());
    expect(screen.queryByRole("group", { name: "Retention change preview" })).toBeNull();
    expect(screen.queryByRole("button", { name: /^Set standard retention/ })).toBeNull();
    expect(c.applyRetention).not.toHaveBeenCalled();
  });

  it("does not open a preview that answers after the setting came into doubt", async () => {
    let answerPreview!: (value: ReturnType<typeof parseRetentionPreview>) => void;
    const c = client({ previewRetention: vi.fn(() => new Promise<ReturnType<typeof parseRetentionPreview>>((resolve) => { answerPreview = resolve; })) });
    await renderPanel(c, vi.fn<(signal: AbortSignal) => Promise<RetentionSettings>>().mockResolvedValueOnce(idle()).mockReturnValue(new Promise(() => undefined)));
    await choose(60);
    fireEvent.click(screen.getByRole("button", { name: "Preview change" }));
    act(() => retentionDoubt.raise());
    await act(async () => { answerPreview(parseRetentionPreview(retentionPreviewFixture(60), 60)); });
    expect(screen.queryByRole("group", { name: "Retention change preview" })).toBeNull();
    expect(screen.queryByRole("button", { name: /^Set standard retention/ })).toBeNull();
    expect(c.applyRetention).not.toHaveBeenCalled();
  });

  it("treats only definite refusals as nothing changed", async () => {
    const refusal = new SetupRequestError("review_changed", "the retention setting or a change being applied changed since the preview; nothing was changed. Preview the change again", 409);
    const c = client({ applyRetention: vi.fn(async () => { throw refusal; }) });
    const { load, onChanged } = await renderPanel(c);
    await choose(60);
    await click("Preview change");
    await click("Set standard retention to 60 days");
    expect(screen.getByRole("alert").textContent).toBe(refusal.message);
    expect(load).toHaveBeenCalledTimes(2);
    expect(onChanged).not.toHaveBeenCalled();
  });

  for (const [name, error] of [
    ["status_unknown", new SetupRequestError("status_unknown", "read the retention setting to see whether it changed", 503)],
    ["lost connection", new SetupRequestError("controller_unavailable", "Unable to reach the local Cozy SOC web service.")],
    ["unreadable answer", new SetupRequestError("invalid_response", "The answer to the retention change was unreadable.")],
    ["thrown error", new TypeError("network")],
  ] as const) {
    it(`reports an unknown outcome and reads the setting again: ${name}`, async () => {
      let resolveSecond: (value: RetentionSettings) => void = () => undefined;
      const load = vi.fn()
        .mockResolvedValueOnce(idle())
        .mockImplementationOnce(() => new Promise<RetentionSettings>((resolve) => { resolveSecond = resolve; }));
      const c = client({ applyRetention: vi.fn(async () => { throw error; }) });
      const { onChanged } = await renderPanel(c, load);
      await choose(7);
      await click("Preview change");
      await act(async () => fireEvent.click(screen.getByRole("checkbox")));
      await click("Set standard retention to 7 days");
      const alert = screen.getByRole("alert").textContent ?? "";
      expect(alert).toContain("The result is unknown");
      expect(alert).not.toContain("Nothing was changed");
      // The setting shown before is gone until the new read answers.
      expect(screen.queryByText(/Standard evidence is kept for/)).toBeNull();
      expect(screen.getByText("Reading the retention setting…")).toBeTruthy();
      expect(load).toHaveBeenCalledTimes(2);
      expect(onChanged).toHaveBeenCalledTimes(1);
      await act(async () => { resolveSecond(parseRetentionSettings(retentionApplyFixture(7).settings)); });
      expect(screen.getByText(/Standard evidence is kept for 7 days/)).toBeTruthy();
    });
  }

  it("contains preview and read errors without leaking detail", async () => {
    const load = vi.fn().mockRejectedValueOnce(new Error("/Users/someone/state")).mockResolvedValueOnce(idle());
    const c = client({ previewRetention: vi.fn(async () => { throw new SetupRequestError("invalid_response", "/Users/someone"); }) });
    await renderPanel(c, load);
    expect(screen.getByRole("alert").textContent).not.toContain("someone");
    expect(screen.queryByRole("radio")).toBeNull();
    await click("Try again");
    await choose(7);
    await click("Preview change");
    expect(screen.getByRole("alert").textContent).toBe("The retention preview is unavailable. Nothing was changed.");
    expect(screen.queryByRole("group", { name: "Retention change preview" })).toBeNull();
  });
});
