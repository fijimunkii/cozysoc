import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import type { AppData } from "../app-data";
import { parseDeviceActivity } from "../activity/activity";
import { parseCoverageBundle } from "../coverage/bundle";
import { parseDeviceList } from "../devices/devices";
import { demoCoverageRaw } from "../demo/coverage";
import { SetupPanel } from "./SetupPanel";
import type { DeviceWatchControlResult, NetworkInterface, SetupClient } from "./setup";
import { parseNetworkList, SetupRequestError } from "./setup";

const candidate: NetworkInterface = { interface_name: "en0", interface_index: 4, prefixes: ["192.168.1.0/24"] };
const otherCandidate: NetworkInterface = { interface_name: "en1", interface_index: 5, prefixes: ["10.0.0.0/24"] };
const unconfiguredCoverage = {
  capability_id: "device-watch",
  configured: false,
  state: "unconfigured",
  reason: "not-configured",
  observation_points: [],
  next_step: "Authorize a home network and enable Device Watch when ready.",
};

function data(options: { enrolled?: boolean; enabled?: boolean; networkError?: string; candidates?: NetworkInterface[] } = {}): AppData {
  const enabled = options.enabled ?? false;
  const enrolled = options.enrolled ?? enabled;
  return {
    coverage: parseCoverageBundle({
      as_of: "2026-09-10T02:00:00Z",
      reports: [enabled ? demoCoverageRaw : unconfiguredCoverage],
    }),
    activity: parseDeviceActivity(enabled ? { configured: true, scope_id: "scope.home", since: "2026-09-09T02:00:00Z", as_of: "2026-09-10T02:00:00Z", items: [], truncated: false } : { configured: false, since: "2026-09-09T02:00:00Z", as_of: "2026-09-10T02:00:00Z", items: [], truncated: false }),
    tools: null,
    devices: parseDeviceList(enabled ? {
      configured: true,
      scope_id: "scope.home",
      as_of: "2026-09-10T02:00:00Z",
      devices: [],
      truncated: false,
    } : {
      configured: false,
      as_of: "2026-09-10T02:00:00Z",
      devices: [],
      truncated: false,
    }),
    networks: parseNetworkList({
      candidates: options.candidates ?? [candidate, otherCandidate],
      candidates_truncated: false,
      ...(enrolled ? {
        enrolled: {
          scope_id: "scope.home",
          enrolled_at: "2026-09-10T01:00:00Z",
          interface: candidate,
        },
      } : {}),
    }),
    ...(options.networkError ? { network_error: options.networkError } : {}),
  };
}

function enabledDataWithCoverage(state: "missing" | "unverified" | "degraded"): AppData {
  const current = data({ enabled: true });
  if (state === "missing") {
    return { ...current, coverage: { ...current.coverage, reports: [] } };
  }
  const report = current.coverage.reports[0]!;
  const point = report.observation_points[0]!;
  const waiting = state === "unverified";
  const nextStep = waiting ? "Wait for the first collection." : "Review ingestion health.";
  return {
    ...current,
    coverage: {
      ...current.coverage,
      reports: [{
        ...report,
        state,
        reason: waiting ? "awaiting-evidence" : "ingestion-lag",
        next_step: nextStep,
        observation_points: [{
          ...point,
          state,
          reason: waiting ? "awaiting-evidence" : "ingestion-lag",
          next_step: nextStep,
          scope: waiting ? { ...point.scope, verified: [], expected_unverified: point.scope.configured } : point.scope,
          sources: waiting ? point.sources.map((source) => ({ ...source, state: "expected-unverified" as const, observed: false, next_step: nextStep })) : point.sources,
          window: waiting ? { has_evidence: false } : point.window,
        }],
      }],
    },
  };
}

function control(active: boolean): DeviceWatchControlResult {
  return {
    scope_id: "scope.home",
    changed: true,
    active,
    state: {
      desired: active ? "enabled" : "disabled",
      process: "not-applicable",
      verification: "unverified",
    },
  };
}

function client(overrides: Partial<SetupClient> = {}): SetupClient {
  return {
    enrollNetwork: vi.fn(async () => ({
      scope_id: "scope.home",
      enrolled_at: "2026-09-10T02:00:00Z",
      interface: candidate,
      changed: true,
    })),
    retireNetwork: vi.fn(async (scopeID: string) => ({ scope_id: scopeID, changed: true })),
    enableDeviceWatch: vi.fn(async () => control(true)),
    disableDeviceWatch: vi.fn(async () => control(false)),
    ...overrides,
  };
}

describe("SetupPanel", () => {
  it("reviews retirement only after monitoring stops and then reloads enrollment", async () => {
    const setup = client();
    const changed = vi.fn();
    const reviewCoverage = vi.fn();
    const { rerender } = render(<SetupPanel data={data({ enabled: true })} client={setup} onChanged={changed} onReviewCoverage={reviewCoverage} />);
    expect(screen.queryByRole("button", { name: "Change home network" })).toBeNull();
    rerender(<SetupPanel data={data({ enrolled: true })} client={setup} onChanged={changed} onReviewCoverage={reviewCoverage} />);
    fireEvent.click(screen.getByRole("button", { name: "Change home network" }));
    expect(document.activeElement).toBe(screen.getByRole("heading", { name: "Retire this network authorization?" }));
    expect(screen.getByText(/Historical evidence remains/)).toBeTruthy();
    expect(setup.retireNetwork).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "Retire this authorization" }));
    await waitFor(() => expect(setup.retireNetwork).toHaveBeenCalledWith("scope.home"));
    await waitFor(() => expect(changed).toHaveBeenCalledTimes(1));
    rerender(<SetupPanel data={data()} client={setup} onChanged={changed} onReviewCoverage={reviewCoverage} />);
    expect(screen.getByRole("heading", { name: "Choose the home network to authorize" })).toBeTruthy();
  });
  it("requires an explicit network choice and review before enrollment", async () => {
    const setup = client();
    const changed = vi.fn();
    render(<SetupPanel data={data()} client={setup} onChanged={changed} onReviewCoverage={() => undefined} />);

    const review = screen.getByRole("button", { name: "Review selection" });
    expect(review.hasAttribute("disabled")).toBe(true);

    fireEvent.click(screen.getByRole("radio", { name: /en0/i }));
    expect(review.hasAttribute("disabled")).toBe(false);
    fireEvent.click(review);
    expect(screen.getByRole("heading", { name: "Authorize en0?" })).toBeTruthy();
    expect(document.activeElement).toBe(screen.getByRole("heading", { name: "Authorize en0?" }));
    expect(screen.getByText(/asks each device for its own name about once a day with one short Bonjour question; you can turn that off/i)).toBeTruthy();
    expect(setup.enrollNetwork).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "Back" }));
    expect(document.activeElement).toBe(screen.getByRole("button", { name: "Review selection" }));
    fireEvent.click(screen.getByRole("button", { name: "Review selection" }));

    fireEvent.click(screen.getByRole("button", { name: "Authorize only" }));
    await waitFor(() => expect(setup.enrollNetwork).toHaveBeenCalledWith(candidate));
    expect(changed).toHaveBeenCalledTimes(1);
  });

  it.each([
    { change: "prefixes change", candidates: [{ ...candidate, prefixes: ["192.168.0.0/16"] }, otherCandidate] },
    { change: "the interface index changes", candidates: [{ ...candidate, interface_index: 9 }, otherCandidate] },
    { change: "the candidate disappears", candidates: [otherCandidate] },
  ])("invalidates the frozen authorization review when $change", ({ candidates }) => {
    const setup = client();
    const changed = vi.fn();
    const reviewCoverage = vi.fn();
    const { rerender } = render(<SetupPanel data={data()} client={setup} onChanged={changed} onReviewCoverage={reviewCoverage} />);
    fireEvent.click(screen.getByRole("radio", { name: /en0/i }));
    fireEvent.click(screen.getByRole("button", { name: "Review selection" }));

    rerender(<SetupPanel data={data({ candidates })} client={setup} onChanged={changed} onReviewCoverage={reviewCoverage} />);
    expect(screen.getByText("192.168.1.0/24")).toBeTruthy();
    expect(screen.getByRole("alert").textContent).toMatch(/review the current network/i);
    const authorize = screen.getByRole("button", { name: "Authorize only" });
    expect(authorize.hasAttribute("disabled")).toBe(true);
    fireEvent.click(authorize);
    expect(setup.enrollNetwork).not.toHaveBeenCalled();

    rerender(<SetupPanel data={data()} client={setup} onChanged={changed} onReviewCoverage={reviewCoverage} />);
    expect(screen.getByRole("button", { name: "Authorize only" }).hasAttribute("disabled")).toBe(true);
  });

  it("requires a fresh review of changed local prefixes before enrollment", async () => {
    const setup = client();
    const changed = vi.fn();
    const reviewCoverage = vi.fn();
    const updated = data({ candidates: [{ ...candidate, prefixes: ["192.168.0.0/16"] }, otherCandidate] });
    const { rerender } = render(<SetupPanel data={data()} client={setup} onChanged={changed} onReviewCoverage={reviewCoverage} />);
    fireEvent.click(screen.getByRole("radio", { name: /en0/i }));
    fireEvent.click(screen.getByRole("button", { name: "Review selection" }));
    rerender(<SetupPanel data={updated} client={setup} onChanged={changed} onReviewCoverage={reviewCoverage} />);

    fireEvent.click(screen.getByRole("button", { name: "Back" }));
    expect(screen.getByText("192.168.0.0/16")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Review selection" }));
    expect(screen.getByText("192.168.0.0/16")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Authorize only" }));
    await waitFor(() => expect(setup.enrollNetwork).toHaveBeenCalledWith({ ...candidate, prefixes: ["192.168.0.0/16"] }));
    expect(changed).toHaveBeenCalledTimes(1);
  });

  it("keeps network enrollment and Device Watch enablement as separate steps", async () => {
    const setup = client();
    const changed = vi.fn();
    render(<SetupPanel data={data({ enrolled: true })} client={setup} onChanged={changed} onReviewCoverage={() => undefined} />);

    expect(screen.getByText(/authorized, but monitoring is still off/i)).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Enable Device Watch" }));
    await waitFor(() => expect(setup.enableDeviceWatch).toHaveBeenCalledTimes(1));
    expect(changed).toHaveBeenCalledTimes(1);
  });

  it("moves focus to the next setup step after a successful change without stealing it on ordinary refresh", async () => {
    const setup = client();
    const changed = vi.fn();
    const reviewCoverage = vi.fn();
    const { rerender } = render(<SetupPanel data={data()} client={setup} onChanged={changed} onReviewCoverage={reviewCoverage} />);
    expect(document.activeElement).not.toBe(screen.getByRole("heading", { name: "Choose the home network to authorize" }));

    fireEvent.click(screen.getByRole("radio", { name: /en0/i }));
    fireEvent.click(screen.getByRole("button", { name: "Review selection" }));
    fireEvent.click(screen.getByRole("button", { name: "Authorize only" }));
    await waitFor(() => expect(changed).toHaveBeenCalledTimes(1));
    rerender(<SetupPanel data={data({ enrolled: true })} client={setup} onChanged={changed} onReviewCoverage={reviewCoverage} />);
    expect(document.activeElement).toBe(screen.getByRole("heading", { name: "Enable Device Watch when you are ready" }));

    fireEvent.click(screen.getByRole("button", { name: "Enable Device Watch" }));
    await waitFor(() => expect(changed).toHaveBeenCalledTimes(2));
    rerender(<SetupPanel data={data({ enabled: true })} client={setup} onChanged={changed} onReviewCoverage={reviewCoverage} />);
    expect(document.activeElement).toBe(screen.getByRole("heading", { name: "Watching your home network" }));

    const pause = screen.getByRole("button", { name: "Pause Device Watch" });
    pause.focus();
    rerender(<SetupPanel data={data({ enabled: true })} client={setup} onChanged={changed} onReviewCoverage={reviewCoverage} />);
    expect(document.activeElement).toBe(pause);

    fireEvent.click(pause);
    fireEvent.click(screen.getByRole("button", { name: "Disable Device Watch" }));
    await waitFor(() => expect(changed).toHaveBeenCalledTimes(3));
    rerender(<SetupPanel data={data({ enrolled: true })} client={setup} onChanged={changed} onReviewCoverage={reviewCoverage} />);
    expect(document.activeElement).toBe(screen.getByRole("heading", { name: "Enable Device Watch when you are ready" }));
  });

  it("keeps the disable review's controls, and keyboard focus on them, when coverage becomes verified under it", () => {
    const setup = client();
    const { rerender } = render(<SetupPanel data={enabledDataWithCoverage("unverified")} client={setup} onChanged={() => undefined} onReviewCoverage={() => undefined} />);
    fireEvent.click(screen.getByRole("button", { name: "Pause Device Watch" }));
    const back = screen.getByRole("button", { name: "Back" });
    back.focus();
    // The next refresh reports verified coverage while the review is open.
    rerender(<SetupPanel data={data({ enabled: true })} client={setup} onChanged={() => undefined} onReviewCoverage={() => undefined} />);
    expect(screen.getByRole("button", { name: "Back" })).toBe(back);
    expect(document.activeElement).toBe(back);
    expect(setup.disableDeviceWatch).not.toHaveBeenCalled();
    // Closing the review shows the layout for the coverage as it now is.
    fireEvent.click(back);
    expect(screen.getByRole("heading", { name: "Watching your home network" })).toBeTruthy();
  });

  it("stops saying it is watching when coverage stops being verified under an open disable review, and keeps focus", () => {
    const setup = client();
    const { rerender } = render(<SetupPanel data={data({ enabled: true })} client={setup} onChanged={() => undefined} onReviewCoverage={() => undefined} />);
    fireEvent.click(screen.getByRole("button", { name: "Pause Device Watch" }));
    const back = screen.getByRole("button", { name: "Back" });
    back.focus();
    rerender(<SetupPanel data={enabledDataWithCoverage("degraded")} client={setup} onChanged={() => undefined} onReviewCoverage={() => undefined} />);
    expect(document.activeElement).toBe(back);
    expect(screen.queryByRole("heading", { name: "Watching your home network" })).toBeNull();
    expect(screen.getByRole("heading", { name: "Device Watch is on" })).toBeTruthy();
    expect(screen.getByText(/What it can see is not confirmed yet/)).toBeTruthy();
    expect(screen.queryByText(/lists the devices this Mac can hear/)).toBeNull();
  });

  it("selects the only eligible interface, and none when there is a choice to make", () => {
    const { unmount } = render(<SetupPanel data={data({ candidates: [candidate] })} client={client()} onChanged={() => undefined} onReviewCoverage={() => undefined} />);
    expect((screen.getByRole("radio", { name: /en0/i }) as HTMLInputElement).checked).toBe(true);
    expect(screen.getByRole("button", { name: "Review selection" }).hasAttribute("disabled")).toBe(false);
    expect(screen.queryByRole("heading", { name: "Authorize en0?" })).toBeNull();
    unmount();
    render(<SetupPanel data={data()} client={client()} onChanged={() => undefined} onReviewCoverage={() => undefined} />);
    for (const radio of screen.getAllByRole("radio")) expect((radio as HTMLInputElement).checked).toBe(false);
    expect(screen.getByRole("button", { name: "Review selection" }).hasAttribute("disabled")).toBe(true);
  });

  it("lets the selection follow the list: a sole interface that gains a rival is no longer selected, and one that is replaced gives way", () => {
    const setup = client();
    const { rerender } = render(<SetupPanel data={data({ candidates: [candidate] })} client={setup} onChanged={() => undefined} onReviewCoverage={() => undefined} />);
    expect((screen.getByRole("radio", { name: /en0/i }) as HTMLInputElement).checked).toBe(true);
    // A second interface appears: there is now a choice, and none was made.
    rerender(<SetupPanel data={data({ candidates: [candidate, otherCandidate] })} client={setup} onChanged={() => undefined} onReviewCoverage={() => undefined} />);
    for (const radio of screen.getAllByRole("radio")) expect((radio as HTMLInputElement).checked).toBe(false);
    expect(screen.getByRole("button", { name: "Review selection" }).hasAttribute("disabled")).toBe(true);
    // The person's own pick stands while it is listed.
    fireEvent.click(screen.getByRole("radio", { name: /en1/i }));
    rerender(<SetupPanel data={data({ candidates: [otherCandidate, candidate] })} client={setup} onChanged={() => undefined} onReviewCoverage={() => undefined} />);
    expect((screen.getByRole("radio", { name: /en1/i }) as HTMLInputElement).checked).toBe(true);
    // The only interface is replaced by another: that one is selected.
    rerender(<SetupPanel data={data({ candidates: [candidate] })} client={setup} onChanged={() => undefined} onReviewCoverage={() => undefined} />);
    expect((screen.getByRole("radio", { name: /en0/i }) as HTMLInputElement).checked).toBe(true);
    expect(screen.getByRole("button", { name: "Review selection" }).hasAttribute("disabled")).toBe(false);
    expect(setup.enrollNetwork).not.toHaveBeenCalled();
  });

  it("keeps a review usable when another interface appears while it is open, since what was reviewed has not changed", () => {
    const setup = client();
    const { rerender } = render(<SetupPanel data={data({ candidates: [candidate] })} client={setup} onChanged={() => undefined} onReviewCoverage={() => undefined} />);
    fireEvent.click(screen.getByRole("button", { name: "Review selection" }));
    rerender(<SetupPanel data={data({ candidates: [candidate, otherCandidate] })} client={setup} onChanged={() => undefined} onReviewCoverage={() => undefined} />);
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.getByRole("button", { name: "Authorize and start Device Watch" }).hasAttribute("disabled")).toBe(false);
    expect(screen.getByRole("button", { name: "Authorize only" }).hasAttribute("disabled")).toBe(false);
    // Going back, the reviewed interface is still the selection, and focus has somewhere to land.
    fireEvent.click(screen.getByRole("button", { name: "Back" }));
    expect((screen.getByRole("radio", { name: /en0/i }) as HTMLInputElement).checked).toBe(true);
    expect(document.activeElement).toBe(screen.getByRole("button", { name: "Review selection" }));
  });

  it("does not move focus on a refresh that changes nothing while the start is pending, and still moves it when the refused start answers", async () => {
    let refuse!: (error: Error) => void;
    const setup = client({ enableDeviceWatch: vi.fn(() => new Promise<never>((_resolve, reject) => { refuse = reject; })) });
    const changed = vi.fn();
    const tree = (state: Parameters<typeof data>[0]) => <><button type="button">Elsewhere</button><SetupPanel data={data(state)} client={setup} onChanged={changed} onReviewCoverage={() => undefined} /></>;
    const { rerender } = render(tree({ candidates: [candidate] }));
    fireEvent.click(screen.getByRole("button", { name: "Review selection" }));
    fireEvent.click(screen.getByRole("button", { name: "Authorize and start Device Watch" }));
    await waitFor(() => expect(setup.enableDeviceWatch).toHaveBeenCalledTimes(1));
    const elsewhere = screen.getByRole("button", { name: "Elsewhere" });
    elsewhere.focus();
    // A refresh read before the authorization, then one that shows it: neither is the person's doing.
    rerender(tree({ candidates: [candidate] }));
    expect(document.activeElement).toBe(elsewhere);
    rerender(tree({ enrolled: true, candidates: [candidate] }));
    expect(document.activeElement).toBe(elsewhere);
    // The start is refused: the refresh that follows moves focus to the step it left them on.
    await act(async () => { refuse(new SetupRequestError("precondition_failed", "required prerequisites are not satisfied", 412)); });
    rerender(tree({ enrolled: true, candidates: [candidate] }));
    expect(document.activeElement).toBe(screen.getByRole("heading", { name: "Enable Device Watch when you are ready" }));
  });

  it("moves focus to the next step once a refused start has answered, even though a refresh showed that step first", async () => {
    let refuse!: (error: Error) => void;
    const setup = client({ enableDeviceWatch: vi.fn(() => new Promise<never>((_resolve, reject) => { refuse = reject; })) });
    const changed = vi.fn();
    const { rerender } = render(<SetupPanel data={data({ candidates: [candidate] })} client={setup} onChanged={changed} onReviewCoverage={() => undefined} />);
    fireEvent.click(screen.getByRole("button", { name: "Review selection" }));
    fireEvent.click(screen.getByRole("button", { name: "Authorize and start Device Watch" }));
    await waitFor(() => expect(setup.enableDeviceWatch).toHaveBeenCalledTimes(1));
    rerender(<SetupPanel data={data({ enrolled: true, candidates: [candidate] })} client={setup} onChanged={changed} onReviewCoverage={() => undefined} />);
    await act(async () => { refuse(new SetupRequestError("precondition_failed", "required prerequisites are not satisfied", 412)); });
    expect(changed).toHaveBeenCalledTimes(1);
    rerender(<SetupPanel data={data({ enrolled: true, candidates: [candidate] })} client={setup} onChanged={changed} onReviewCoverage={() => undefined} />);
    expect(document.activeElement).toBe(screen.getByRole("heading", { name: "Enable Device Watch when you are ready" }));
    expect(screen.getByRole("alert").textContent).toContain("monitoring was not enabled");
  });

  it("authorizes and starts Device Watch in one reviewed step, as two requests in order", async () => {
    const calls: string[] = [];
    const setup = client({
      enrollNetwork: vi.fn(async () => { calls.push("enroll"); return undefined as never; }),
      enableDeviceWatch: vi.fn(async () => { calls.push("enable"); return undefined as never; }),
    });
    const changed = vi.fn();
    const { rerender } = render(<SetupPanel data={data({ candidates: [candidate] })} client={setup} onChanged={changed} onReviewCoverage={() => undefined} />);
    expect(calls).toEqual([]);
    fireEvent.click(screen.getByRole("button", { name: "Review selection" }));
    expect(calls).toEqual([]);
    fireEvent.click(screen.getByRole("button", { name: "Authorize and start Device Watch" }));
    await waitFor(() => expect(changed).toHaveBeenCalledTimes(1));
    expect(calls).toEqual(["enroll", "enable"]);
    expect(setup.enrollNetwork).toHaveBeenCalledWith(candidate);
    rerender(<SetupPanel data={data({ enabled: true })} client={setup} onChanged={changed} onReviewCoverage={() => undefined} />);
    expect(document.activeElement).toBe(screen.getByRole("heading", { name: "Watching your home network" }));
  });

  it("starts nothing when authorization fails, and says monitoring is off when only the start fails", async () => {
    const refused = client({ enrollNetwork: vi.fn(async () => { throw new SetupRequestError("controller_unavailable", "unavailable", 503); }) });
    const changed = vi.fn();
    const first = render(<SetupPanel data={data({ candidates: [candidate] })} client={refused} onChanged={changed} onReviewCoverage={() => undefined} />);
    fireEvent.click(screen.getByRole("button", { name: "Review selection" }));
    fireEvent.click(screen.getByRole("button", { name: "Authorize and start Device Watch" }));
    expect((await screen.findByRole("alert")).textContent).toContain("could not complete this change");
    expect(refused.enableDeviceWatch).not.toHaveBeenCalled();
    expect(changed).not.toHaveBeenCalled();
    first.unmount();

    const half = client({ enableDeviceWatch: vi.fn(async () => { throw new SetupRequestError("precondition_failed", "required prerequisites are not satisfied", 412); }) });
    const { rerender } = render(<SetupPanel data={data({ candidates: [candidate] })} client={half} onChanged={changed} onReviewCoverage={() => undefined} />);
    fireEvent.click(screen.getByRole("button", { name: "Review selection" }));
    fireEvent.click(screen.getByRole("button", { name: "Authorize and start Device Watch" }));
    await waitFor(() => expect(changed).toHaveBeenCalledTimes(1));
    expect(half.enrollNetwork).toHaveBeenCalledTimes(1);
    rerender(<SetupPanel data={data({ enrolled: true, candidates: [candidate] })} client={half} onChanged={changed} onReviewCoverage={() => undefined} />);
    expect(screen.getByRole("heading", { name: "Enable Device Watch when you are ready" })).toBeTruthy();
    expect(screen.getByRole("alert").textContent).toContain("The network remains authorized, but monitoring was not enabled");
    expect(screen.getByRole("button", { name: "Enable Device Watch" })).toBeTruthy();
  });

  it("does not start Device Watch when the reviewed network changed before authorization", async () => {
    const setup = client({ enrollNetwork: vi.fn(async () => { throw new SetupRequestError("precondition_failed", "scope changed", 412); }) });
    const changed = vi.fn();
    render(<SetupPanel data={data({ candidates: [candidate] })} client={setup} onChanged={changed} onReviewCoverage={() => undefined} />);
    fireEvent.click(screen.getByRole("button", { name: "Review selection" }));
    fireEvent.click(screen.getByRole("button", { name: "Authorize and start Device Watch" }));
    await waitFor(() => expect(changed).toHaveBeenCalledTimes(1));
    expect(setup.enableDeviceWatch).not.toHaveBeenCalled();
    expect(screen.getByRole("button", { name: "Authorize and start Device Watch" }).hasAttribute("disabled")).toBe(true);
    expect(screen.getByRole("button", { name: "Authorize only" }).hasAttribute("disabled")).toBe(true);
    expect(screen.getAllByRole("alert").some((alert) => /No authorization was recorded/.test(alert.textContent ?? ""))).toBe(true);
  });

  it("does not move focus when a setup step changes outside a user mutation", () => {
    const setup = client();
    const changed = vi.fn();
    const reviewCoverage = vi.fn();
    const { rerender } = render(<><button type="button">Outside setup</button><SetupPanel data={data({ enrolled: true })} client={setup} onChanged={changed} onReviewCoverage={reviewCoverage} /></>);
    const outside = screen.getByRole("button", { name: "Outside setup" });
    outside.focus();
    rerender(<><button type="button">Outside setup</button><SetupPanel data={data({ enabled: true })} client={setup} onChanged={changed} onReviewCoverage={reviewCoverage} /></>);
    expect(document.activeElement).toBe(outside);
  });

  it("explains prerequisite failure without implying monitoring started", async () => {
    const setup = client({
      enableDeviceWatch: vi.fn(async () => {
        throw new SetupRequestError("precondition_failed", "required prerequisites are not satisfied", 412);
      }),
    });
    render(<SetupPanel data={data({ enrolled: true })} client={setup} onChanged={() => undefined} onReviewCoverage={() => undefined} />);

    fireEvent.click(screen.getByRole("button", { name: "Enable Device Watch" }));
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toMatch(/network remains authorized/i);
    expect(alert.textContent).toMatch(/monitoring was not enabled/i);
  });

  it("explains a changed controller binding without claiming enrollment succeeded", async () => {
    const setup = client({
      enrollNetwork: vi.fn(async () => {
        throw new SetupRequestError("precondition_failed", "reviewed binding changed", 412);
      }),
    });
    const changed = vi.fn();
    render(<SetupPanel data={data()} client={setup} onChanged={changed} onReviewCoverage={() => undefined} />);
    fireEvent.click(screen.getByRole("radio", { name: /en0/i }));
    fireEvent.click(screen.getByRole("button", { name: "Review selection" }));
    fireEvent.click(screen.getByRole("button", { name: "Authorize only" }));
    const failure = await screen.findByText(/local scope changed before enrollment/i);
    expect(failure.textContent).toMatch(/no authorization was recorded/i);
    expect(changed).toHaveBeenCalledTimes(1);
    expect(screen.getByRole("button", { name: "Authorize only" }).hasAttribute("disabled")).toBe(true);
  });

  it("requires confirmation before disabling and keeps network authorization explicit", async () => {
    const setup = client();
    const changed = vi.fn();
    render(<SetupPanel data={data({ enabled: true })} client={setup} onChanged={changed} onReviewCoverage={() => undefined} />);

    fireEvent.click(screen.getByRole("button", { name: "Pause Device Watch" }));
    expect(screen.getByText(/keeps the network authorization/i)).toBeTruthy();
    expect(document.activeElement).toBe(screen.getByRole("heading", { name: "Disable Device Watch?" }));
    fireEvent.click(screen.getByRole("button", { name: "Back" }));
    expect(document.activeElement).toBe(screen.getByRole("button", { name: "Pause Device Watch" }));
    fireEvent.click(screen.getByRole("button", { name: "Pause Device Watch" }));
    fireEvent.click(screen.getByRole("button", { name: "Disable Device Watch" }));
    await waitFor(() => expect(setup.disableDeviceWatch).toHaveBeenCalledTimes(1));
    expect(changed).toHaveBeenCalledTimes(1);
  });

  it("supports a session-only pause and resume path", () => {
    render(<SetupPanel data={data()} client={client()} onChanged={() => undefined} onReviewCoverage={() => undefined} />);
    fireEvent.click(screen.getByRole("button", { name: "Not now" }));
    expect(screen.getByRole("heading", { name: "Continue when you are ready" })).toBeTruthy();
    expect(document.activeElement).toBe(screen.getByRole("heading", { name: "Continue when you are ready" }));
    fireEvent.click(screen.getByRole("button", { name: "Resume setup" }));
    expect(screen.getByRole("heading", { name: "Choose the home network to authorize" })).toBeTruthy();
    expect(document.activeElement).toBe(screen.getByRole("heading", { name: "Choose the home network to authorize" }));
  });

  it("keeps evidence usable when setup-specific network enumeration fails", () => {
    const changed = vi.fn();
    render(<SetupPanel data={data({ networkError: "network list unavailable" })} client={client()} onChanged={changed} onReviewCoverage={() => undefined} />);
    expect(screen.getByRole("heading", { name: "Network setup information is unavailable" })).toBeTruthy();
    expect(screen.getByText(/existing device and coverage evidence remains available/i)).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Retry setup information" }));
    expect(changed).toHaveBeenCalledTimes(1);
  });

  it("pauses setup when current Device Watch state is unavailable", () => {
    const setup = client();
    render(<SetupPanel data={{ ...data({ enabled: true }), devices: null }} client={setup} onChanged={() => undefined} onReviewCoverage={() => undefined} />);
    expect(screen.getByRole("heading", { name: "Device status is unavailable" })).toBeTruthy();
    expect(screen.getByText(/monitoring intent is not guessed/)).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Pause Device Watch" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Enable Device Watch" })).toBeNull();
    expect(setup.disableDeviceWatch).not.toHaveBeenCalled();
  });

  it("shrinks to one line once current limited coverage is verified, and keeps the limit in it", () => {
    render(<SetupPanel data={data({ enabled: true })} client={client()} onChanged={() => undefined} onReviewCoverage={() => undefined} />);
    expect(screen.getByRole("heading", { name: "Watching your home network" })).toBeTruthy();
    expect(screen.getByText(/lists the devices this Mac can hear on your home network/)).toBeTruthy();
    // The interface and its addresses are one click away, not in the line.
    expect(screen.getByText("Network details")).toBeTruthy();
    expect(screen.getByText(/Interface en0 · addresses 192\.168\.1\.0\/24/)).toBeTruthy();
    expect(screen.queryByText(/Step \d of 3/)).toBeNull();
    expect(screen.queryByRole("button", { name: "Review coverage evidence" })).toBeNull();
    expect(screen.getByRole("button", { name: "Pause Device Watch" })).toBeTruthy();
  });

  it.each(["missing", "unverified"] as const)("waits for evidence when coverage is %s", (state) => {
    const changed = vi.fn();
    const reviewCoverage = vi.fn();
    render(<SetupPanel data={enabledDataWithCoverage(state)} client={client()} onChanged={changed} onReviewCoverage={reviewCoverage} />);
    expect(screen.getByText("Starting")).toBeTruthy();
    expect(screen.getByText("Waiting for current coverage evidence")).toBeTruthy();
    expect(screen.queryByRole("heading", { name: "Watching your home network" })).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Refresh evidence" }));
    expect(changed).toHaveBeenCalledTimes(1);
    fireEvent.click(screen.getByRole("button", { name: "Review coverage evidence" }));
    expect(reviewCoverage).toHaveBeenCalledTimes(1);
  });

  it("keeps degraded coverage marked for review after Device Watch was enabled", () => {
    render(<SetupPanel data={enabledDataWithCoverage("degraded")} client={client()} onChanged={() => undefined} onReviewCoverage={() => undefined} />);
    expect(screen.getByText("Coverage needs review")).toBeTruthy();
    expect(screen.getByText("Review ingestion health.")).toBeTruthy();
    expect(screen.queryByRole("heading", { name: "Watching your home network" })).toBeNull();
  });
});
