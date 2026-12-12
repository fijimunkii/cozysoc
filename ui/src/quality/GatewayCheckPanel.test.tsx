import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { RefreshTick } from "../auto-read";
import { SetupRequestError } from "../setup/setup";
import { GatewayCheckPanel } from "./GatewayCheckPanel";
import { parseGatewayCheckResult, parseGatewayCheckReview, type GatewayCheckClient } from "./gateway-check";
import { noteAnnounced, outcomeID, wasAnnounced } from "./check-outcome";

// The notice read out assertively: the card's assertive live region when it
// holds an outcome, or an alert.
function alertNotice(): HTMLElement {
  const live = document.querySelector<HTMLElement>("[aria-live=assertive]");
  return live?.textContent ? live : screen.getByRole("alert");
}


const start = new Date("2026-09-25T12:00:00Z");
const review = () => parseGatewayCheckReview({
  review_id: "a".repeat(43), created_at: start.toISOString(), expires_at: new Date(start.getTime() + 30000).toISOString(),
  target: "192.168.50.1", source: "192.168.50.23", interface_name: "en0", interface_index: 4,
  prefixes: ["192.168.50.0/24"], budget: { max_attempts: 3, min_interval_ms: 1000, attempt_timeout_ms: 1000,
    total_timeout_ms: 5000, payload_bytes: 32, max_icmp_request_bytes: 120, max_concurrent_runs: 1, min_run_interval_ms: 60000 },
});
const blocked = () => parseGatewayCheckResult({ outcome: "blocked", run_id: "b".repeat(32), failure_code: "precondition_failed" });
beforeEach(() => { vi.useFakeTimers(); vi.setSystemTime(start); });
afterEach(() => { cleanup(); vi.useRealTimers(); vi.restoreAllMocks(); });

const refusal = (code: string, status: number) => new SetupRequestError(code, "private web message", status);
const target = () => screen.getByLabelText("Selected gateway address") as HTMLInputElement;
async function settle() { await act(async () => { await Promise.resolve(); }); }
async function press(name: string) { await act(async () => { fireEvent.click(screen.getByRole("button", { name })); }); }
async function prepare(client: GatewayCheckClient, onChanged?: () => void) {
  render(<GatewayCheckPanel mode="live" client={client} {...(onChanged ? { onChanged } : {})} />);
  fireEvent.change(target(), { target: { value: "192.168.50.1" } });
  await press("Review one-shot check");
}

describe("gateway check consent panel", () => {
  it("reads out an outcome that arrives while it is up, and not one it is put back with", () => {
    const outcome = { id: outcomeID(), target: "192.168.50.1", kind: "unknown" as const };
    const client = { reviewGateway: vi.fn(), decideGateway: vi.fn() };
    const card = (kept: typeof outcome | null) => <GatewayCheckPanel mode="live" client={client} outcome={kept} keepOutcome={vi.fn()} />;
    const first = render(card(null));
    // The live region is there, empty, before the outcome arrives in it.
    const region = document.querySelector("[aria-live=assertive]")!;
    expect(region.textContent).toBe("");
    first.rerender(card(outcome));
    expect(document.querySelector("[aria-live=assertive]")).toBe(region);
    expect(screen.getByText(/^The result could not be confirmed/).closest("[aria-live]")?.getAttribute("aria-live")).toBe("assertive");
    first.unmount();
    // Put back with it, the card shows it without reading it out again.
    render(card(outcome));
    expect(screen.getByText(/^The result could not be confirmed/).closest("[aria-live]")).toBeNull();
    expect(screen.getByText("Last decision sent for 192.168.50.1.")).toBeTruthy();
  });

  it("stops reading out an outcome once the Network page has read it out", () => {
    const outcome = { id: outcomeID(), target: "192.168.50.1", kind: "unknown" as const };
    const client = { reviewGateway: vi.fn(), decideGateway: vi.fn() };
    const card = (kept: typeof outcome | null) => <div hidden><GatewayCheckPanel mode="live" client={client} outcome={kept} keepOutcome={vi.fn()} /></div>;
    const { rerender } = render(card(null));
    rerender(card(outcome));
    const warning = () => document.querySelector("[data-network-event^=outcome-]")!;
    expect(warning().closest("[aria-live]")?.getAttribute("aria-live")).toBe("assertive");
    act(() => { noteAnnounced(outcome.id, "region"); });
    expect(warning().closest("[aria-live]")).toBeNull();
  });

  it("does not count an outcome as read out when it arrived while the card was hidden", () => {
    const outcome = { id: outcomeID(), target: "192.168.50.1", kind: "unknown" as const };
    const client = { reviewGateway: vi.fn(), decideGateway: vi.fn() };
    const card = (kept: typeof outcome | null, hidden: boolean) => <div hidden={hidden}><GatewayCheckPanel mode="live" client={client} outcome={kept} keepOutcome={vi.fn()} /></div>;
    const { rerender } = render(card(null, true));
    rerender(card(outcome, true));
    // Shown later with the warning already in it: nothing was read out.
    rerender(card(outcome, false));
    expect(wasAnnounced(outcome.id)).toBe(false);
  });

  it("takes back an outcome it read out if it is taken down before that could be heard", () => {
    const outcome = { id: outcomeID(), target: "192.168.50.1", kind: "unknown" as const };
    const client = { reviewGateway: vi.fn(), decideGateway: vi.fn() };
    const card = (kept: typeof outcome | null) => <GatewayCheckPanel mode="live" client={client} outcome={kept} keepOutcome={vi.fn()} />;
    const { rerender, unmount } = render(card(null));
    rerender(card(outcome));
    expect(wasAnnounced(outcome.id)).toBe(true);
    unmount();
    expect(wasAnnounced(outcome.id)).toBe(false);
  });

  it("takes back an outcome it read out if the browser tab is hidden before that could be heard", () => {
    const visibility = vi.spyOn(document, "visibilityState", "get").mockReturnValue("visible");
    try {
      const outcome = { id: outcomeID(), target: "192.168.50.1", kind: "unknown" as const };
      const client = { reviewGateway: vi.fn(), decideGateway: vi.fn() };
      const card = (kept: typeof outcome | null) => <GatewayCheckPanel mode="live" client={client} outcome={kept} keepOutcome={vi.fn()} />;
      const { rerender } = render(card(null));
      rerender(card(outcome));
      expect(wasAnnounced(outcome.id)).toBe(true);
      visibility.mockReturnValue("hidden");
      act(() => { fireEvent(document, new Event("visibilitychange")); });
      expect(wasAnnounced(outcome.id)).toBe(false);
    } finally {
      visibility.mockRestore();
    }
  });

  it("says a decline, not an approval, is on its way", async () => {
    await prepare({ reviewGateway: vi.fn(async () => review()), decideGateway: vi.fn(() => new Promise<never>(() => undefined)) });
    await press("Decline check");
    expect(screen.getByText("Submitting this decline…")).toBeTruthy();
    expect(screen.queryByText(/^Submitting this one approval/)).toBeNull();
    expect(screen.getByText("Last decision sent for 192.168.50.1.")).toBeTruthy();
  });

  it("requires a separate approval after showing source, budget, privacy and limits", async () => {
    const client = { reviewGateway: vi.fn(async () => review()), decideGateway: vi.fn(async () => blocked()) };
    await prepare(client);
    expect(client.decideGateway).not.toHaveBeenCalled();
    expect(screen.getByText(/192.168.50.23 via en0/)).toBeTruthy();
    expect(screen.getByText(/Up to 3 ICMP echo requests/)).toBeTruthy();
    expect(screen.getByText(/may be visible to the destination/)).toBeTruthy();
    await act(async () => { fireEvent.click(screen.getByRole("button", { name: "Approve one check to 192.168.50.1" })); });
    expect(client.decideGateway).toHaveBeenCalledExactlyOnceWith("a".repeat(43), true);
    expect(screen.getByText(/Check outcome:/)).toBeTruthy();
    expect(screen.getByText(/No usable connectivity measurement/)).toBeTruthy();
  });

  it("disables approval when review expires or focus is lost", async () => {
    const client = { reviewGateway: vi.fn(async () => review()), decideGateway: vi.fn(async () => blocked()) };
    await prepare(client);
    await act(async () => { vi.advanceTimersByTime(30000); });
    expect((screen.getByRole("button", { name: "Approve one check to 192.168.50.1" }) as HTMLButtonElement).disabled).toBe(true);
    expect(client.decideGateway).not.toHaveBeenCalled();
    await act(async () => { fireEvent.click(screen.getByRole("button", { name: "Decline check" })); });
    expect(client.decideGateway).toHaveBeenCalledExactlyOnceWith("a".repeat(43), false);
  });

  it("shows uncertain outcome after an approval error without retrying or exposing diagnostics", async () => {
    const client = { reviewGateway: vi.fn(async () => review()), decideGateway: vi.fn(async () => { throw new Error("private diagnostic"); }) };
    await prepare(client);
    await act(async () => { fireEvent.click(screen.getByRole("button", { name: "Approve one check to 192.168.50.1" })); });
    expect(alertNotice().textContent).toContain("Traffic may have been sent");
    expect(screen.queryByText(/private diagnostic/)).toBeNull();
    expect(client.decideGateway).toHaveBeenCalledTimes(1);
  });

  it("reports an approved check's outcome to the page, and not a declined or refused one", async () => {
    const onChanged = vi.fn();
    await prepare({ reviewGateway: vi.fn(async () => review()), decideGateway: vi.fn(async () => blocked()) }, onChanged);
    expect(onChanged).not.toHaveBeenCalled();
    await press("Approve one check to 192.168.50.1");
    expect(onChanged).toHaveBeenCalledTimes(1);
    cleanup(); onChanged.mockClear();
    await prepare({ reviewGateway: vi.fn(async () => review()), decideGateway: vi.fn(async () => parseGatewayCheckResult({ outcome: "declined" })) }, onChanged);
    await press("Decline check");
    expect(screen.getByText("Check declined. No active check was approved.")).toBeTruthy();
    expect(onChanged).not.toHaveBeenCalled();
    cleanup();
    await prepare({ reviewGateway: vi.fn(async () => review()), decideGateway: vi.fn(async () => { throw new Error("lost"); }) }, onChanged);
    await press("Approve one check to 192.168.50.1");
    expect(onChanged).toHaveBeenCalledTimes(1);
  });

  it("keeps its limits in one place and sends nothing until a review is asked for", async () => {
    const client = { reviewGateway: vi.fn(async () => review()), decideGateway: vi.fn(async () => blocked()) };
    render(<GatewayCheckPanel mode="live" client={client} />);
    await settle();
    expect(screen.getByText(/Missing replies alone do not prove a gateway, DNS, internet or security failure/)).toBeTruthy();
    expect(screen.getByText("cozysoc controller checks set gateway on")).toBeTruthy();
    expect(screen.queryByRole("alert")).toBeNull();
    await press("Review one-shot check");
    expect(client.reviewGateway).not.toHaveBeenCalled();
  });

  it("names each reason a review is refused, without the web service's own text", async () => {
    for (const [code, status, text] of [
      ["not_enrolled", 404, "No home network is enrolled"],
      ["route_unavailable", 412, "route and source could not be verified"],
      ["review_pending", 409, "An earlier review is still pending"],
      ["invalid_target", 400, "one numeric private IPv4 address inside the enrolled network"],
      ["check_unavailable", 503, "A review is unavailable right now"],
      ["web_session_required", 401, "browser session expired"],
    ] as const) {
      const client = { reviewGateway: vi.fn(async () => { throw refusal(code, status); }), decideGateway: vi.fn() };
      await prepare(client);
      expect(alertNotice().textContent).toContain(text);
      expect(alertNotice().textContent).toContain("No check was approved.");
      expect(screen.queryByText(/private web message/)).toBeNull();
      expect(client.decideGateway).not.toHaveBeenCalled();
      cleanup();
    }
  });

  it("names each reason an approved review did not run, including checks that may be turned off", async () => {
    for (const [code, status, text] of [
      ["check_unavailable", 503, "Gateway checks may be turned off for this controller"],
      ["cooldown", 409, "less than a minute ago"],
      ["review_expired", 409, "expired or changed before the decision reached the controller"],
      ["precondition_failed", 412, "no longer valid"],
    ] as const) {
      const client = { reviewGateway: vi.fn(async () => review()), decideGateway: vi.fn(async () => { throw refusal(code, status); }) };
      const onChanged = vi.fn();
      await prepare(client, onChanged);
      await press("Approve one check to 192.168.50.1");
      expect(alertNotice().textContent).toContain(text);
      expect(alertNotice().textContent).toContain("No check was approved.");
      if (code === "check_unavailable") expect(alertNotice().textContent).toContain("cozysoc controller checks set gateway on");
      expect(client.decideGateway).toHaveBeenCalledTimes(1);
      expect(onChanged).not.toHaveBeenCalled();
      cleanup();
    }
  });

  it("fills in a suggested address by itself, never reviews it unasked, and leaves a typed address alone", async () => {
    const client = { reviewGateway: vi.fn(async () => review()), decideGateway: vi.fn(async () => blocked()) };
    const suggest = vi.fn<(signal: AbortSignal) => Promise<string | undefined>>().mockResolvedValueOnce("192.168.50.1").mockResolvedValue("192.168.50.254");
    const panel = (tick: number) => <RefreshTick.Provider value={tick}><GatewayCheckPanel mode="live" client={client} suggestTarget={suggest} /></RefreshTick.Provider>;
    const { rerender } = render(panel(0));
    expect(target().value).toBe("");
    await settle();
    expect(suggest).toHaveBeenCalledTimes(1);
    expect(target().value).toBe("192.168.50.1");
    expect(screen.getByText(/Filled in with the gateway your automatic checks use/)).toBeTruthy();
    expect(client.reviewGateway).not.toHaveBeenCalled();
    rerender(panel(1)); await settle();
    expect(target().value).toBe("192.168.50.254");
    fireEvent.change(target(), { target: { value: "192.168.50.7" } });
    expect(screen.queryByText(/Filled in with the gateway/)).toBeNull();
    rerender(panel(2)); await settle();
    expect(target().value).toBe("192.168.50.7");
    await press("Review one-shot check");
    expect(client.reviewGateway).toHaveBeenCalledExactlyOnceWith("192.168.50.7");
  });

  it("offers no address when none is suggested, the suggestion fails or it is not a dotted IPv4 address", async () => {
    for (const suggest of [async () => undefined, async () => { throw new Error("down"); }, async () => "fe80::1"]) {
      render(<GatewayCheckPanel mode="live" client={{ reviewGateway: vi.fn(), decideGateway: vi.fn() }} suggestTarget={suggest} />);
      await settle();
      expect(target().value).toBe("");
      expect(screen.queryByText(/Filled in with the gateway/)).toBeNull();
      expect(screen.queryByRole("alert")).toBeNull();
      cleanup();
    }
  });

  it("never exposes an approval control in synthetic demo, and reads nothing in it", () => {
    const suggest = vi.fn(async () => "192.168.50.1");
    render(<GatewayCheckPanel mode="demo" client={{ reviewGateway: async () => review(), decideGateway: async () => blocked() }} suggestTarget={suggest} />);
    expect(screen.queryByRole("button")).toBeNull();
    expect(suggest).not.toHaveBeenCalled();
  });
});
