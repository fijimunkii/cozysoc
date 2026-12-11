import { act, cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { parseDeviceActivity } from "../activity/activity";
import { RefreshTick } from "../auto-read";
import { ArrivalFindingsPage, findingsDoubt } from "./ArrivalFindingsPage";
import type { ArrivalFindingItem, ArrivalFindingList } from "./arrivals";

// A doubt left unsettled by one test must not lock the next one's page.
afterEach(() => { cleanup(); vi.unstubAllGlobals(); findingsDoubt.settle(); });
const settle = () => act(async () => { await Promise.resolve(); await Promise.resolve(); });
const finding = (n: number, extra: Partial<ArrivalFindingItem> = {}): ArrivalFindingItem => ({ id: `finding.${n}`, scope_id: "scope.home", observed_at: `2026-09-26T16:0${n}:00Z`, recorded_at: `2026-09-26T16:0${n}:30Z`, evidence_observation_id: `obs.${n}`, evidence_retained: true, ...extra });
const list = (items: ArrivalFindingItem[], truncated = false): ArrivalFindingList => ({ as_of: "2026-09-26T17:00:00Z", truncated, items });
// A controller that records each acknowledgement, so a later read shows it.
function controller(items: ArrivalFindingItem[]) {
  let current = items;
  const load = vi.fn(async () => list(current));
  const acknowledge = vi.fn(async (id: string) => { current = current.map((item) => item.id === id ? { ...item, acknowledged_at: "2026-09-26T17:05:00Z" } : item); return "2026-09-26T17:05:00Z"; });
  return { load, acknowledge, add: (item: ArrivalFindingItem) => { current = [item, ...current]; } };
}
const activity = parseDeviceActivity({ configured: true, scope_id: "scope.home", since: "2026-09-25T17:00:00Z", as_of: "2026-09-26T17:00:00Z", truncated: false, items: [
  { id: "obs.2", kind: "first-observed", at: "2026-09-26T16:02:00Z", device_id: "device.phone", address_family: "ipv4", address: "192.0.2.20", hardware_address: "ba:af:9e:53:1a:ad",
    source: { observation_id: "obs.2", sensor_id: "sensor.dw", kind: "device-neighbor-seen", source_stream: "device-watch-neighbors", ingested_at: "2026-09-26T16:02:01Z", attribution: "device-watch:arp-cache" } },
  { id: "obs.1", kind: "first-observed", at: "2026-09-26T16:01:00Z", device_id: "device.tv", user_label: "Living Room TV", address_family: "ipv4", address: "192.0.2.10", hardware_address: "00:11:22:33:44:55",
    source: { observation_id: "obs.1", sensor_id: "sensor.dw", kind: "device-neighbor-seen", source_stream: "device-watch-neighbors", ingested_at: "2026-09-26T16:01:01Z", attribution: "device-watch:arp-cache" } },
] });

describe("arrival findings page", () => {
  it("marks an entry reviewed in place during the visit, keeping its open reference and focus", async () => {
    const { load, acknowledge } = controller([finding(2), finding(1)]);
    render(<ArrivalFindingsPage mode="live" onNavigate={() => undefined} load={load} acknowledge={acknowledge} />);
    await settle();
    const toReview = screen.getByRole("region", { name: "To review 2" });
    const reference = within(toReview).getAllByText("Reference")[0]!.closest("details")!;
    reference.open = true;
    reference.querySelector("summary")!.focus();
    await act(async () => fireEvent.click(screen.getByRole("button", { name: "Mark all 2 as reviewed" })));
    await settle();
    // Both are reviewed now, and both are still where they were.
    expect(screen.queryByRole("region", { name: /Already reviewed/ })).toBeNull();
    const group = screen.getByRole("region", { name: "To review 0" });
    expect(within(group).getAllByText(/^Reviewed/)).toHaveLength(2);
    expect(reference.isConnected).toBe(true);
    expect(reference.open).toBe(true);
  });

  it("puts focus on the review time when the button that was used goes away", async () => {
    const { load, acknowledge } = controller([finding(1)]);
    render(<ArrivalFindingsPage mode="live" onNavigate={() => undefined} load={load} acknowledge={acknowledge} />);
    await settle();
    const button = screen.getByRole("button", { name: /^Mark as reviewed/ });
    button.focus();
    await act(async () => fireEvent.click(button));
    await settle();
    expect(document.activeElement?.textContent).toMatch(/^Reviewed/);
  });

  it("puts focus on the To review heading after marking several", async () => {
    const { load, acknowledge } = controller([finding(2), finding(1)]);
    render(<ArrivalFindingsPage mode="live" onNavigate={() => undefined} load={load} acknowledge={acknowledge} />);
    await settle();
    const button = screen.getByRole("button", { name: "Mark all 2 as reviewed" });
    button.focus();
    await act(async () => fireEvent.click(button));
    await settle();
    expect(document.activeElement).toBe(screen.getByRole("heading", { name: "To review 0" }));
  });

  it("puts focus on the card heading when a review run stops on an unconfirmed request", async () => {
    let calls = 0;
    const acknowledge = vi.fn(async () => { if (++calls === 2) throw new Error("lost"); return "2026-09-26T17:05:00Z"; });
    const load = vi.fn(async () => list([finding(2), finding(1)]));
    render(<ArrivalFindingsPage mode="live" onNavigate={() => undefined} load={load} acknowledge={acknowledge} />);
    await settle();
    const button = screen.getByRole("button", { name: "Mark all 2 as reviewed" });
    button.focus();
    await act(async () => fireEvent.click(button));
    await settle();
    await settle();
    expect(document.activeElement).toBe(screen.getByRole("heading", { name: "New devices" }));
  });

  it("waits for the list to come back before restoring focus after a review", async () => {
    let answer!: (at: string) => void;
    const acknowledge = vi.fn(() => new Promise<string>((resolve) => { answer = resolve; }));
    const load = vi.fn<() => Promise<ArrivalFindingList>>().mockResolvedValueOnce(list([finding(1)])).mockRejectedValueOnce(new Error("down"))
      .mockResolvedValue(list([finding(1, { acknowledged_at: "2026-09-26T17:05:00Z" })]));
    const { rerender } = render(<RefreshTick.Provider value={0}><ArrivalFindingsPage mode="live" onNavigate={() => undefined} load={load} acknowledge={acknowledge} /></RefreshTick.Provider>);
    await settle();
    const button = screen.getByRole("button", { name: /^Mark as reviewed/ });
    button.focus();
    fireEvent.click(button);
    // A refresh fails while the review is pending, so the list goes away.
    rerender(<RefreshTick.Provider value={1}><ArrivalFindingsPage mode="live" onNavigate={() => undefined} load={load} acknowledge={acknowledge} /></RefreshTick.Provider>);
    await settle();
    expect(screen.getByRole("heading", { name: "Findings are temporarily unavailable" })).toBeTruthy();
    await act(async () => { answer("2026-09-26T17:05:00Z"); });
    await settle();
    await settle();
    expect(document.activeElement?.textContent).toMatch(/^Reviewed/);
  });

  it("moves an entry whose review is no longer recorded back to To review", async () => {
    const load = vi.fn<() => Promise<ArrivalFindingList>>().mockResolvedValueOnce(list([finding(2), finding(1, { acknowledged_at: "2026-09-26T16:30:00Z" })])).mockResolvedValue(list([finding(2), finding(1)]));
    const { rerender } = render(<RefreshTick.Provider value={0}><ArrivalFindingsPage mode="live" onNavigate={() => undefined} load={load} /></RefreshTick.Provider>);
    await settle();
    expect(screen.getByRole("region", { name: "Already reviewed 1" })).toBeTruthy();
    rerender(<RefreshTick.Provider value={1}><ArrivalFindingsPage mode="live" onNavigate={() => undefined} load={load} /></RefreshTick.Provider>);
    await settle();
    expect(screen.queryByRole("region", { name: /Already reviewed/ })).toBeNull();
    expect(within(screen.getByRole("region", { name: "To review 2" })).getAllByRole("button", { name: /^Mark as reviewed/ })).toHaveLength(2);
  });

  it("lists entries still to review before reviewed ones, each group counted", async () => {
    const load = vi.fn(async () => list([finding(1, { acknowledged_at: "2026-09-26T16:30:00Z" }), finding(2), finding(3, { acknowledged_at: "2026-09-26T16:31:00Z" }), finding(4)]));
    render(<ArrivalFindingsPage mode="live" onNavigate={() => undefined} load={load} />);
    await settle();
    const toReview = screen.getByRole("region", { name: "To review 2" });
    const reviewed = screen.getByRole("region", { name: "Already reviewed 2" });
    expect(toReview.compareDocumentPosition(reviewed) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(within(toReview).getAllByRole("button", { name: /^Mark as reviewed/ })).toHaveLength(2);
    expect(within(reviewed).queryByRole("button", { name: /^Mark as reviewed/ })).toBeNull();
    expect(within(reviewed).getAllByText(/^Reviewed/)).toHaveLength(2);
  });

  it("reads by itself and names each new device by what is known about it", async () => {
    const load = vi.fn(async () => list([finding(1), finding(2), finding(3), finding(4, { evidence_retained: false })]));
    render(<ArrivalFindingsPage mode="live" onNavigate={() => undefined} activity={activity} load={load} />);
    expect(screen.getByRole("status").textContent).toContain("Reading retained findings");
    await settle();
    expect(load).toHaveBeenCalledTimes(1);
    expect(screen.getByRole("heading", { name: "Living Room TV · 192.0.2.10" })).toBeTruthy();
    expect(screen.getByRole("heading", { name: "Unnamed device · 192.0.2.20" })).toBeTruthy();
    expect(screen.getByText(/\(private address\)/)).toBeTruthy();
    expect(screen.getAllByRole("heading", { name: "New device" })).toHaveLength(2);
    expect(screen.getByText(/is not in the activity this page has read/)).toBeTruthy();
    expect(document.body.textContent).not.toMatch(/no longer in/);
    expect(screen.getByText(/source observation has expired or is unavailable/i)).toBeTruthy();
    expect(screen.getByText(/not security verdicts or desktop notifications/i)).toBeTruthy();
    expect(screen.getByText(/arrival alone calls for no network action/i)).toBeTruthy();
    expect(screen.getByText("obs.3")).toBeTruthy();
  });

  it("marks one entry reviewed and says what that does not mean", async () => {
    const { load, acknowledge } = controller([finding(1)]);
    render(<ArrivalFindingsPage mode="live" onNavigate={() => undefined} activity={activity} load={load} acknowledge={acknowledge} />);
    await settle();
    expect(screen.queryByRole("button", { name: /Mark all/ })).toBeNull();
    await act(async () => fireEvent.click(screen.getByRole("button", { name: /^Mark as reviewed/ })));
    await settle();
    expect(acknowledge).toHaveBeenCalledWith("finding.1");
    // The list is read again afterwards: what stays is the controller's record.
    expect(load).toHaveBeenCalledTimes(2);
    expect(screen.getByText(/^Reviewed/)).toBeTruthy();
    expect(screen.queryByRole("button", { name: /^Mark as reviewed/ })).toBeNull();
    expect(screen.getByText(/records review only; it does not verify identity or suppress later findings/)).toBeTruthy();
  });

  it("marks every unreviewed entry in one action, one request each, in order", async () => {
    const { load, acknowledge } = controller([finding(1), finding(2, { acknowledged_at: "2026-09-26T16:30:00Z" }), finding(3)]);
    render(<ArrivalFindingsPage mode="live" onNavigate={() => undefined} load={load} acknowledge={acknowledge} />);
    await settle();
    await act(async () => fireEvent.click(screen.getByRole("button", { name: "Mark all 2 as reviewed" })));
    await settle();
    expect(acknowledge.mock.calls).toEqual([["finding.1"], ["finding.3"]]);
    expect(load).toHaveBeenCalledTimes(2);
    expect(screen.getAllByText(/^Reviewed/)).toHaveLength(3);
    expect(screen.queryByRole("button", { name: /reviewed/i })).toBeNull();
  });

  it("marks a confirmed review in the list on screen by then, not in the one that was there at the click", async () => {
    const backend = controller([finding(1)]);
    let release!: (at: string) => void;
    const acknowledge = vi.fn((id: string) => new Promise<string>((resolve) => { release = (at) => { void backend.acknowledge(id); resolve(at); }; }));
    const tree = (tick: number) => <RefreshTick.Provider value={tick}><ArrivalFindingsPage mode="live" onNavigate={() => undefined} load={backend.load} acknowledge={acknowledge} /></RefreshTick.Provider>;
    const { rerender } = render(tree(0));
    await settle();
    fireEvent.click(screen.getByRole("button", { name: /^Mark as reviewed/ }));
    // While the acknowledgement is pending, a refresh brings a newer finding.
    backend.add(finding(2));
    rerender(tree(1));
    await settle();
    expect(screen.getAllByRole("heading", { name: "New device" })).toHaveLength(2);
    await act(async () => { release("2026-09-26T17:05:00Z"); });
    await settle();
    // The newer finding is still there, and only the reviewed one is marked.
    expect(screen.getAllByRole("heading", { name: "New device" })).toHaveLength(2);
    expect(screen.getAllByText(/^Reviewed/)).toHaveLength(1);
    expect(screen.getAllByRole("button", { name: /^Mark as reviewed/ })).toHaveLength(1);
  });

  it("keeps a confirmed review marked when a list read before it committed arrives afterwards, even if the next review fails", async () => {
    let confirmFirst!: (at: string) => void;
    const acknowledge = vi.fn<(id: string) => Promise<string>>().mockImplementationOnce(() => new Promise((resolve) => { confirmFirst = resolve; })).mockRejectedValueOnce(new Error("lost"));
    let early!: (value: ArrivalFindingList) => void, late!: (value: ArrivalFindingList) => void;
    const load = vi.fn<() => Promise<ArrivalFindingList>>().mockResolvedValueOnce(list([finding(1), finding(2)]))
      .mockImplementationOnce(() => new Promise((resolve) => { early = resolve; }))
      .mockImplementationOnce(() => new Promise((resolve) => { late = resolve; }));
    const tree = (tick: number) => <RefreshTick.Provider value={tick}><ArrivalFindingsPage mode="live" onNavigate={() => undefined} load={load} acknowledge={acknowledge} /></RefreshTick.Provider>;
    const { rerender } = render(tree(0));
    await settle();
    fireEvent.click(screen.getByRole("button", { name: "Mark all 2 as reviewed" }));
    // A refresh starts reading while the first review is pending; its answer
    // will be from before either review.
    rerender(tree(1));
    expect(load).toHaveBeenCalledTimes(2);
    await act(async () => { confirmFirst("2026-09-26T17:05:00Z"); });
    await settle();
    expect(acknowledge).toHaveBeenCalledTimes(2);
    // The second review's reply was lost, so the list is in doubt and read
    // again. The early answer is abandoned; the read after it is from before
    // the first review committed, and the confirmed review still shows.
    expect(screen.getByRole("alert").textContent).toContain("could not be confirmed");
    await act(async () => { early(list([finding(1), finding(2)])); });
    expect(screen.queryByRole("listitem")).toBeNull();
    await act(async () => { late(list([finding(1), finding(2)])); });
    expect(screen.getAllByText(/^Reviewed/)).toHaveLength(1);
    expect(screen.getAllByRole("button", { name: /^Mark as reviewed/ })).toHaveLength(1);
  });

  it("does not put an old list back over a failed refresh when a review is confirmed", async () => {
    let release!: (at: string) => void;
    const acknowledge = vi.fn(() => new Promise<string>((resolve) => { release = resolve; }));
    const load = vi.fn<() => Promise<ArrivalFindingList>>().mockResolvedValueOnce(list([finding(1)])).mockRejectedValueOnce(new Error("gone")).mockRejectedValue(new Error("gone"));
    const tree = (tick: number) => <RefreshTick.Provider value={tick}><ArrivalFindingsPage mode="live" onNavigate={() => undefined} load={load} acknowledge={acknowledge} /></RefreshTick.Provider>;
    const { rerender } = render(tree(0));
    await settle();
    fireEvent.click(screen.getByRole("button", { name: /^Mark as reviewed/ }));
    rerender(tree(1));
    await settle();
    expect(screen.getByRole("heading", { name: "Findings are temporarily unavailable" })).toBeTruthy();
    await act(async () => { release("2026-09-26T17:05:00Z"); });
    await settle();
    expect(screen.getByRole("heading", { name: "Findings are temporarily unavailable" })).toBeTruthy();
    expect(screen.queryByRole("heading", { name: "New device" })).toBeNull();
  });

  it("shows no device from an older activity read for a finding whose source has expired, and says nothing has aged out when it has not", async () => {
    render(<ArrivalFindingsPage mode="live" onNavigate={() => undefined} activity={activity} load={async () => list([finding(1, { evidence_retained: false }), finding(5)])} />);
    await settle();
    expect(screen.queryByRole("heading", { name: "Living Room TV · 192.0.2.10" })).toBeNull();
    expect(screen.getAllByRole("heading", { name: "New device" })).toHaveLength(2);
    expect(screen.getByText(/source observation has expired or is unavailable/i)).toBeTruthy();
    // finding 5 was recorded after this activity read: nothing claims it aged out.
    expect(screen.getByText(/is not in the activity this page has read/)).toBeTruthy();
  });

  it("stops at the first unconfirmed review, sends nothing more, and reads the list again by itself", async () => {
    const acknowledge = vi.fn<(id: string) => Promise<string>>().mockResolvedValueOnce("2026-09-26T17:05:00Z").mockRejectedValueOnce(new Error("private-detail"));
    let confirming!: (value: ArrivalFindingList) => void;
    const load = vi.fn<() => Promise<ArrivalFindingList>>().mockResolvedValueOnce(list([finding(1), finding(2), finding(3)]))
      .mockImplementationOnce(() => new Promise((resolve) => { confirming = resolve; }));
    render(<ArrivalFindingsPage mode="live" onNavigate={() => undefined} load={load} acknowledge={acknowledge} />);
    await settle();
    await act(async () => fireEvent.click(screen.getByRole("button", { name: "Mark all 3 as reviewed" })));
    expect(acknowledge).toHaveBeenCalledTimes(2);
    expect(screen.getByRole("alert").textContent).toContain("could not be confirmed");
    expect(document.body.textContent).not.toContain("private-detail");
    // The list is in doubt: it is not shown, nothing can be sent, and it is read again.
    expect(load).toHaveBeenCalledTimes(2);
    expect(screen.queryByRole("button", { name: /reviewed/i })).toBeNull();
    expect(screen.queryByRole("listitem")).toBeNull();
    await act(async () => { confirming(list([finding(1, { acknowledged_at: "2026-09-26T17:05:00Z" }), finding(2, { acknowledged_at: "2026-09-26T17:05:01Z" }), finding(3)])); });
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.getByText(/could not be confirmed, so findings were read again/)).toBeTruthy();
    expect(screen.getAllByText(/^Reviewed/)).toHaveLength(2);
    expect((screen.getByRole("button", { name: /^Mark as reviewed/ }) as HTMLButtonElement).disabled).toBe(false);
    expect(acknowledge).toHaveBeenCalledTimes(2);
  });

  it("keeps the lock when the person leaves Findings and comes back before the list has been read again", async () => {
    const acknowledge = vi.fn<(id: string) => Promise<string>>().mockRejectedValue(new Error("lost"));
    const stalled = vi.fn<() => Promise<ArrivalFindingList>>().mockResolvedValueOnce(list([finding(1)])).mockRejectedValue(new Error("down"));
    const first = render(<ArrivalFindingsPage mode="live" onNavigate={() => undefined} load={stalled} acknowledge={acknowledge} />);
    await settle();
    await act(async () => fireEvent.click(screen.getByRole("button", { name: /^Mark as reviewed/ })));
    await settle();
    first.unmount();
    // Back on the page: its first read fails, so the outcome is still unknown.
    let answer!: (value: ArrivalFindingList) => void;
    const load = vi.fn<() => Promise<ArrivalFindingList>>().mockRejectedValueOnce(new Error("down")).mockImplementationOnce(() => new Promise((resolve) => { answer = resolve; }));
    render(<ArrivalFindingsPage mode="live" onNavigate={() => undefined} load={load} acknowledge={acknowledge} />);
    await settle();
    expect(screen.getAllByRole("alert").map((alert) => alert.textContent).join(" ")).toContain("could not be confirmed");
    await act(async () => fireEvent.click(screen.getByRole("button", { name: "Retry findings" })));
    await act(async () => { answer(list([finding(1)])); });
    expect((screen.getByRole("button", { name: /^Mark as reviewed/ }) as HTMLButtonElement).disabled).toBe(false);
    expect(acknowledge).toHaveBeenCalledTimes(1);
  });

  it("reads again with the app's refresh, contains a failed read, and retries it", async () => {
    const load = vi.fn<() => Promise<ArrivalFindingList>>().mockResolvedValueOnce(list([], true)).mockRejectedValueOnce(new Error("private-detail")).mockResolvedValue(list([finding(1)]));
    const tree = (tick: number) => <RefreshTick.Provider value={tick}><ArrivalFindingsPage mode="live" onNavigate={() => undefined} load={load} /></RefreshTick.Provider>;
    const { rerender } = render(tree(0));
    await settle();
    expect(screen.getByText(/No retained arrival findings. This does not prove that no devices joined/)).toBeTruthy();
    expect(screen.getByText("Older arrival findings are outside this bounded view.")).toBeTruthy();
    rerender(tree(1));
    await settle();
    expect(screen.getByRole("heading", { name: "Findings are temporarily unavailable" })).toBeTruthy();
    expect(document.body.textContent).not.toContain("private-detail");
    await act(async () => fireEvent.click(screen.getByRole("button", { name: "Retry findings" })));
    await settle();
    expect(screen.getByRole("heading", { name: "New device" })).toBeTruthy();
  });

  it("links to devices and activity, and reads nothing in the demo", async () => {
    const navigate = vi.fn();
    const load = vi.fn(async () => list([]));
    render(<ArrivalFindingsPage mode="live" onNavigate={navigate} load={load} />);
    await settle();
    fireEvent.click(screen.getByRole("button", { name: "Review devices" }));
    fireEvent.click(screen.getByRole("button", { name: "Review activity" }));
    expect(navigate.mock.calls).toEqual([["devices"], ["activity"]]);
    cleanup();
    const unread = vi.fn(async () => list([finding(1)]));
    render(<ArrivalFindingsPage mode="demo" onNavigate={navigate} load={unread} />);
    expect(screen.getByRole("heading", { name: "Arrival findings are live evidence only" })).toBeTruthy();
    expect(unread).not.toHaveBeenCalled();
  });

  it("records a reviewed state through the CSRF-protected route", async () => {
    const calls: string[] = [];
    vi.stubGlobal("fetch", vi.fn((input: string, init?: RequestInit) => {
      calls.push(input);
      const value = input === "/api/session" ? { csrf_token: "c".repeat(43) } : input.endsWith("/acknowledge")
        ? { finding_id: "finding.one", acknowledged_at: "2026-09-26T17:05:00Z", changed: true }
        : { as_of: "2026-09-26T17:00:00Z", truncated: false, items: [{ id: "finding.one", scope_id: "scope.home", observed_at: "2026-09-26T16:00:00Z", recorded_at: "2026-09-26T16:01:00Z", evidence_observation_id: "obs.one", evidence_retained: true }] };
      if (input.endsWith("/acknowledge")) expect(new Headers(init?.headers).get("X-Cozy-CSRF")).toBe("c".repeat(43));
      return Promise.resolve(new Response(JSON.stringify(value), { headers: { "Content-Type": "application/json" } }));
    }));
    render(<ArrivalFindingsPage mode="live" onNavigate={() => undefined} />);
    fireEvent.click(await screen.findByRole("button", { name: /^Mark as reviewed/ }));
    expect(await screen.findByText(/^Reviewed/)).toBeTruthy();
    expect(calls.slice(0, 3)).toEqual(["/api/findings/arrivals", "/api/session", "/api/findings/arrivals/acknowledge"]);
  });
});
