import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { useState, type ReactNode } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { NetworkCharts, NetworkPage, type NetworkView } from "./NetworkPage";
import { historyFixture } from "./history-fixtures.test-helper";
import { httpsHistoryFixture } from "./https-history-fixtures.test-helper";
import { resolverHistoryFixture } from "./resolver-history-fixtures.test-helper";

afterEach(cleanup);

function Page({ live, initial = "status" }: { live: boolean; initial?: NetworkView }) {
  const [view, setView] = useState<NetworkView>(initial);
  return <NetworkPage live={live} view={view} onView={setView}
    status={<p>status view</p>} run={<p>run view</p>} targets={<p>targets view</p>} history={<p>history view</p>} />;
}

describe("NetworkPage", () => {
  it("shows one view at a time as a tab list that follows the arrow keys", () => {
    render(<Page live />);
    expect(screen.getAllByRole("tab").map((tab) => tab.textContent)).toEqual(["Status", "Run a check", "Saved targets", "History"]);
    expect(screen.getByRole("tabpanel").textContent).toBe("status view");
    expect(screen.getByRole("tabpanel").getAttribute("aria-labelledby")).toBe("network-tab-status");
    // Every view stays mounted, hidden while not chosen, so each tab names a
    // panel that exists and cards keep reading and finishing what they started.
    for (const tab of screen.getAllByRole("tab")) expect(document.getElementById(tab.getAttribute("aria-controls")!)).not.toBeNull();
    expect(screen.getByText("history view").closest("[role=tabpanel]")!.hasAttribute("hidden")).toBe(true);
    expect(screen.getByRole("tabpanel").tabIndex).toBe(0);
    fireEvent.keyDown(screen.getByRole("tab", { name: "Status" }), { key: "ArrowLeft" });
    expect(document.activeElement).toBe(screen.getByRole("tab", { name: "History" }));
    expect(screen.getByRole("tabpanel").textContent).toBe("history view");
    fireEvent.click(screen.getByRole("tab", { name: "Run a check" }));
    expect(screen.getByRole("tabpanel").textContent).toBe("run view");
    // Only the selected tab is in the tab order.
    expect(screen.getAllByRole("tab").map((tab) => tab.tabIndex)).toEqual([-1, 0, -1, -1]);
  });

  it("marks a hidden view that holds an alert and repeats the alert outside it", async () => {
    function Alerting() {
      const [view, setView] = useState<NetworkView>("history");
      const [raised, setRaised] = useState(false);
      return <>
        <button type="button" onClick={() => setRaised(true)}>raise</button>
        <NetworkPage live view={view} onView={setView} status={<p>status view</p>} targets={<p>targets view</p>} history={<p>history view</p>}
          run={raised ? <p role="alert">Traffic may have been sent.</p> : <p>run view</p>} />
      </>;
    }
    render(<Alerting />);
    expect(screen.getByRole("tab", { name: "Run a check" })).toBeTruthy();
    await act(async () => { fireEvent.click(screen.getByRole("button", { name: "raise" })); });
    expect(await screen.findByRole("tab", { name: "Run a check, has an alert" })).toBeTruthy();
    expect(screen.getByRole("status").textContent).toBe("Run a check: Traffic may have been sent.");
    // Once the view is shown, its own alert speaks for itself.
    await act(async () => { fireEvent.click(screen.getByRole("tab", { name: "Run a check, has an alert" })); });
    expect(screen.getByRole("tab", { name: "Run a check" }).getAttribute("aria-selected")).toBe("true");
    expect(screen.getByRole("status").textContent).toBe("");
  });

  it("repeats a read failure in a hidden view once, and not again while it only flickers through its reading line", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "Date"] });
    try {
      function Flicker() {
        const [view, setView] = useState<NetworkView>("status");
        const [run, setRun] = useState<ReactNode>(<p>run view</p>);
        return <>
          <button type="button" onClick={() => setRun(<p role="alert">Saved DNS targets could not be read.</p>)}>finish</button>
          <button type="button" onClick={() => setRun(<p role="status">Reading…</p>)}>flicker</button>
          <NetworkPage live view={view} onView={setView} status={<p>status view</p>} targets={<p>targets view</p>} history={<p>history view</p>}
            run={<section aria-labelledby="dns-check-title"><h2 id="dns-check-title">DNS</h2>{run}</section>} />
        </>;
      }
      render(<Flicker />);
      await act(async () => { fireEvent.click(screen.getByRole("button", { name: "finish" })); });
      const region = screen.getAllByRole("status").find((el) => el.classList.contains("visually-hidden"))!;
      expect(region.textContent).toBe("Run a check: Saved DNS targets could not be read.");
      const shown = region.firstChild;
      // A refresh shows "Reading…" for a moment: the notice stays as it was.
      await act(async () => { fireEvent.click(screen.getByRole("button", { name: "flicker" })); });
      await act(async () => { fireEvent.click(screen.getByRole("button", { name: "finish" })); });
      expect(region.textContent).toBe("Run a check: Saved DNS targets could not be read.");
      expect(region.firstChild).toBe(shown);
      // A notice that comes back after a long quiet spell in between (the
      // next minute's refresh) is still the same one.
      await act(async () => { vi.advanceTimersByTime(60_000); });
      await act(async () => { fireEvent.click(screen.getByRole("button", { name: "flicker" })); });
      await act(async () => { vi.advanceTimersByTime(50); });
      await act(async () => { fireEvent.click(screen.getByRole("button", { name: "finish" })); });
      expect(region.firstChild).toBe(shown);
      // Gone for longer than the grace period, it is gone.
      await act(async () => { fireEvent.click(screen.getByRole("button", { name: "flicker" })); });
      await act(async () => { vi.advanceTimersByTime(11_000); });
      expect(region.textContent).toBe("");
      expect(screen.getByRole("tab", { name: "Run a check" })).toBeTruthy();
    } finally {
      vi.useRealTimers();
    }
  });

  it("does not repeat a notice the person saw with its view in front, and clears one once its view is shown", async () => {
    function Seen() {
      const [view, setView] = useState<NetworkView>("run");
      const [run, setRun] = useState<ReactNode>(<p>run view</p>);
      return <>
        <button type="button" onClick={() => setRun(<p role="status" data-network-event>Check outcome: completed.</p>)}>finish</button>
        <NetworkPage live view={view} onView={setView} status={<p>status view</p>} targets={<p>targets view</p>} history={<p>history view</p>} run={run} />
      </>;
    }
    render(<Seen />);
    await act(async () => { fireEvent.click(screen.getByRole("button", { name: "finish" })); });
    await act(async () => { fireEvent.click(screen.getByRole("tab", { name: "History" })); });
    const region = screen.getAllByRole("status").find((el) => el.classList.contains("visually-hidden"))!;
    expect(region.textContent).toBe("");
    expect(screen.getByRole("tab", { name: "Run a check" })).toBeTruthy();
  });

  it("does not count a notice as seen when its view was shown while it was between reads", async () => {
    function Retry() {
      const [view, setView] = useState<NetworkView>("status");
      const [history, setHistory] = useState<ReactNode>(<p>history view</p>);
      return <>
        <button type="button" onClick={() => setHistory(<p role="alert">Saved gateway checks could not be read.</p>)}>fail</button>
        <button type="button" onClick={() => setHistory(<p role="status">Reading…</p>)}>retry</button>
        <NetworkPage live view={view} onView={setView} status={<p>status view</p>} targets={<p>targets view</p>} run={<p>run view</p>} history={history} />
      </>;
    }
    render(<Retry />);
    await act(async () => { fireEvent.click(screen.getByRole("button", { name: "fail" })); });
    expect(screen.getByRole("tab", { name: "History, has an alert" })).toBeTruthy();
    const region = screen.getAllByRole("status").find((el) => el.classList.contains("visually-hidden"))!;
    expect(region.getAttribute("aria-atomic")).toBe("false");
    const line = region.firstChild;
    await act(async () => { fireEvent.click(screen.getByRole("button", { name: "retry" })); });
    await act(async () => { fireEvent.click(screen.getByRole("tab", { name: "History, has an alert" })); });
    await act(async () => { fireEvent.click(screen.getByRole("tab", { name: "Status" })); });
    // Visiting between reads neither saw it nor took it out to put back.
    expect(region.firstChild).toBe(line);
    await act(async () => { fireEvent.click(screen.getByRole("button", { name: "fail" })); });
    expect(screen.getByRole("tab", { name: "History, has an alert" })).toBeTruthy();
  });

  it("treats the same words from another card as a new notice", async () => {
    function TwoCards() {
      const [view, setView] = useState<NetworkView>("run");
      const [dns, setDNS] = useState(false);
      return <>
        <button type="button" onClick={() => setDNS(true)}>dns fails</button>
        <NetworkPage live view={view} onView={setView} status={<p>status view</p>} targets={<p>targets view</p>} history={<p>history view</p>}
          run={<>
            <section className="product-card"><p role="alert">No route to the target.</p></section>
            <section className="product-card">{dns ? <p role="alert">No route to the target.</p> : <p>dns check</p>}</section>
          </>} />
      </>;
    }
    render(<TwoCards />);
    // The gateway card's alert was seen with its view in front.
    await act(async () => { fireEvent.click(screen.getByRole("tab", { name: "History" })); });
    expect(screen.getByRole("tab", { name: "Run a check" })).toBeTruthy();
    await act(async () => { fireEvent.click(screen.getByRole("button", { name: "dns fails" })); });
    expect(screen.getByRole("tab", { name: "Run a check, has an alert" })).toBeTruthy();
    const region = screen.getAllByRole("status").find((el) => el.classList.contains("visually-hidden"))!;
    expect(region.textContent).toBe("Run a check: No route to the target.");
  });

  it("announces each event as new, even in the same words from the same card", async () => {
    function Twice() {
      const [view, setView] = useState<NetworkView>("run");
      const [round, setRound] = useState(0);
      return <>
        <button type="button" onClick={() => setRound((n) => n + 1)}>review</button>
        <NetworkPage live view={view} onView={setView} status={<p>status view</p>} targets={<p>targets view</p>} history={<p>history view</p>}
          run={<section aria-labelledby="gateway-check-title"><h2 id="gateway-check-title">Gateway</h2>
            {round % 2 === 1 ? <p key={round} role="alert" data-network-event>No route to the target. No check was approved.</p> : <p>Reviewing…</p>}</section>} />
      </>;
    }
    render(<Twice />);
    // The first failure is seen with Run a check in front.
    await act(async () => { fireEvent.click(screen.getByRole("button", { name: "review" })); });
    await act(async () => { fireEvent.click(screen.getByRole("button", { name: "review" })); });
    await act(async () => { fireEvent.click(screen.getByRole("tab", { name: "Status" })); });
    // A second review fails in the same words while Run a check is hidden.
    await act(async () => { fireEvent.click(screen.getByRole("button", { name: "review" })); });
    expect(screen.getByRole("tab", { name: "Run a check, has an alert" })).toBeTruthy();
  });

  it("announces a second completion in the same words from an element React reused", async () => {
    function Retire() {
      const [view, setView] = useState<NetworkView>("targets");
      const [text, setText] = useState("");
      return <>
        <button type="button" onClick={() => setText("Retiring the target…")}>start</button>
        <button type="button" onClick={() => setText("Target retired.")}>done</button>
        <NetworkPage live view={view} onView={setView} status={<p>status view</p>} run={<p>run view</p>} history={<p>history view</p>}
          targets={<section aria-labelledby="https-targets-title"><h2 id="https-targets-title">HTTPS check targets</h2>
            {/* One element throughout, as React keeps it. */}
            <p role="status" data-network-event>{text}</p></section>} />
      </>;
    }
    render(<Retire />);
    await act(async () => { fireEvent.click(screen.getByRole("button", { name: "start" })); });
    await act(async () => { fireEvent.click(screen.getByRole("button", { name: "done" })); });
    // The first retirement was seen. The second is finished out of sight.
    await act(async () => { fireEvent.click(screen.getByRole("button", { name: "start" })); });
    await act(async () => { fireEvent.click(screen.getByRole("tab", { name: "Status" })); });
    await act(async () => { fireEvent.click(screen.getByRole("button", { name: "done" })); });
    const region = screen.getAllByRole("status").find((el) => el.classList.contains("visually-hidden"))!;
    expect(region.textContent).toContain("Saved targets: Target retired.");
    expect(screen.getByRole("tab", { name: "Saved targets, has an alert" })).toBeTruthy();
  });

  it("drops an event's tab mark as soon as the event is gone from its card", async () => {
    function Reset() {
      const [view, setView] = useState<NetworkView>("status");
      const [warned, setWarned] = useState(false);
      return <>
        <button type="button" onClick={() => setWarned(true)}>fail</button>
        <button type="button" onClick={() => setWarned(false)}>remount</button>
        <NetworkPage live view={view} onView={setView} status={<p>status view</p>} targets={<p>targets view</p>} history={<p>history view</p>}
          run={<section aria-labelledby="https-check-title"><h2 id="https-check-title">Check a selected HTTPS target</h2>
            {warned ? <p role="alert" data-network-event>HTTPS traffic may have been sent.</p> : <p>ready</p>}</section>} />
      </>;
    }
    render(<Reset />);
    await act(async () => { fireEvent.click(screen.getByRole("button", { name: "fail" })); });
    expect(screen.getByRole("tab", { name: "Run a check, has an alert" })).toBeTruthy();
    await act(async () => { fireEvent.click(screen.getByRole("button", { name: "remount" })); });
    expect(screen.getByRole("tab", { name: "Run a check" })).toBeTruthy();
  });

  it("does not count a notice as seen while the page is inert", async () => {
    function Inert() {
      const [view, setView] = useState<NetworkView>("run");
      const [inert, setInert] = useState(true);
      const [failed, setFailed] = useState(false);
      return <>
        <button type="button" onClick={() => setFailed(true)}>fail</button>
        <button type="button" onClick={() => setInert(false)}>live</button>
        <div inert={inert}>
          <NetworkPage live view={view} onView={setView} status={<p>status view</p>} targets={<p>targets view</p>} history={<p>history view</p>}
            run={<section aria-labelledby="dns-check-title"><h2 id="dns-check-title">Check a selected DNS resolver</h2>
              {failed ? <p role="alert">Saved DNS targets could not be read.</p> : <p>Reading…</p>}</section>} />
        </div>
      </>;
    }
    render(<Inert />);
    await act(async () => { fireEvent.click(screen.getByRole("button", { name: "fail" })); });
    const region = document.querySelector(".visually-hidden[role=status]")!;
    // In front but unreadable: still unseen, and not yet read out.
    expect(region.textContent).toBe("");
    await act(async () => { fireEvent.click(screen.getByRole("tab", { name: "Status" })); });
    await act(async () => { fireEvent.click(screen.getByRole("button", { name: "live" })); });
    // Live again, the region reads out what was never seen.
    expect(region.textContent).toBe("Run a check: Saved DNS targets could not be read.");
    expect(screen.getByRole("tab", { name: /^Run a check/ }).textContent).toContain("has an alert");
  });

  it("does not repeat a read failure when its card is put back, with a new heading id, after a return to the tab", async () => {
    function Remount() {
      const [view, setView] = useState<NetworkView>("status");
      const [mount, setMount] = useState(0);
      return <>
        <button type="button" onClick={() => setMount((n) => n + 1)}>remount</button>
        <NetworkPage live view={view} onView={setView} status={<p>status view</p>} targets={<p>targets view</p>} history={<p>history view</p>}
          run={<section key={mount} aria-labelledby={`dns-check-${mount}`}><h2 id={`dns-check-${mount}`}>Check a selected DNS resolver</h2><p role="alert">Saved DNS targets could not be read.</p></section>} />
      </>;
    }
    render(<Remount />);
    const region = screen.getAllByRole("status").find((el) => el.classList.contains("visually-hidden"))!;
    expect(region.textContent).toBe("Run a check: Saved DNS targets could not be read.");
    await act(async () => { fireEvent.click(screen.getByRole("button", { name: "remount" })); });
    expect(region.textContent).toBe("Run a check: Saved DNS targets could not be read.");
  });

  it("knows a kept check outcome by its id: seen once, it stays seen, and it is read out once across visits", async () => {
    function Visits() {
      const [view, setView] = useState<NetworkView>("status");
      const [open, setOpen] = useState(true);
      const [mount, setMount] = useState(0);
      return <>
        <button type="button" onClick={() => setOpen((value) => !value)}>toggle page</button>
        <button type="button" onClick={() => setMount((n) => n + 1)}>remount</button>
        {open ? <NetworkPage live view={view} onView={setView} status={<p>status view</p>} targets={<p>targets view</p>} history={<p>history view</p>}
          run={<p key={mount} role="alert" data-network-event="outcome-test-1">Traffic may have been sent.</p>} /> : null}
      </>;
    }
    render(<Visits />);
    const region = () => document.querySelector(".visually-hidden[role=status]")!;
    expect(region().textContent).toBe("Run a check: Traffic may have been sent.");
    // Left before it could be heard, it is read out again on the next visit.
    await act(async () => { fireEvent.click(screen.getByRole("button", { name: "toggle page" })); });
    await act(async () => { fireEvent.click(screen.getByRole("button", { name: "toggle page" })); });
    expect(region().textContent).toBe("Run a check: Traffic may have been sent.");
    await act(async () => { await new Promise((resolve) => setTimeout(resolve, 2100)); });
    // Heard, opening the page again marks the tab, but does not read it out again.
    await act(async () => { fireEvent.click(screen.getByRole("button", { name: "toggle page" })); });
    await act(async () => { fireEvent.click(screen.getByRole("button", { name: "toggle page" })); });
    expect(screen.getByRole("tab", { name: /^Run a check/ }).textContent).toContain("has an alert");
    expect(region().textContent).toBe("");
    await act(async () => { fireEvent.click(screen.getByRole("tab", { name: /^Run a check/ })); });
    // Seen once it has had its time to be read out in the region.
    await act(async () => { await new Promise((resolve) => setTimeout(resolve, 2100)); });
    await act(async () => { fireEvent.click(screen.getByRole("tab", { name: "Status" })); });
    // Seen, it marks nothing when its card is put back, or on another visit.
    await act(async () => { fireEvent.click(screen.getByRole("button", { name: "remount" })); });
    expect(screen.getByRole("tab", { name: "Run a check" }).textContent).toBe("Run a check");
    await act(async () => { fireEvent.click(screen.getByRole("button", { name: "toggle page" })); });
    await act(async () => { fireEvent.click(screen.getByRole("button", { name: "toggle page" })); });
    expect(screen.getByRole("tab", { name: "Run a check" }).textContent).toBe("Run a check");
  });

  it("keeps what its region listed through a hidden browser tab, so it is not read out again on return", async () => {
    const visibility = vi.spyOn(document, "visibilityState", "get").mockReturnValue("visible");
    try {
      render(<NetworkPage live view="status" onView={() => undefined} status={<p>status view</p>} targets={<p>targets view</p>} history={<p>history view</p>}
        run={<p role="alert" data-network-event="outcome-test-5">Traffic may have been sent.</p>} />);
      await act(async () => { await Promise.resolve(); });
      const entry = screen.getByText("Run a check: Traffic may have been sent.");
      await act(async () => { await new Promise((resolve) => setTimeout(resolve, 2100)); });
      visibility.mockReturnValue("hidden");
      await act(async () => { fireEvent(document, new Event("visibilitychange")); });
      visibility.mockReturnValue("visible");
      await act(async () => { fireEvent(document, new Event("visibilitychange")); });
      expect(screen.getByText("Run a check: Traffic may have been sent.")).toBe(entry);
    } finally {
      visibility.mockRestore();
    }
  });

  it("reads out again on return an outcome hidden before it could be heard", async () => {
    const visibility = vi.spyOn(document, "visibilityState", "get").mockReturnValue("visible");
    try {
      render(<NetworkPage live view="status" onView={() => undefined} status={<p>status view</p>} targets={<p>targets view</p>} history={<p>history view</p>}
        run={<p role="alert" data-network-event="outcome-test-6">Traffic may have been sent.</p>} />);
      await act(async () => { await Promise.resolve(); });
      const entry = screen.getByText("Run a check: Traffic may have been sent.");
      visibility.mockReturnValue("hidden");
      await act(async () => { fireEvent(document, new Event("visibilitychange")); });
      expect(screen.queryByText("Run a check: Traffic may have been sent.")).toBeNull();
      visibility.mockReturnValue("visible");
      await act(async () => { fireEvent(document, new Event("visibilitychange")); });
      const again = screen.getByText("Run a check: Traffic may have been sent.");
      expect(again).not.toBe(entry);
    } finally {
      visibility.mockRestore();
    }
  });

  it("does not count an outcome as read out while the page is inert", async () => {
    function InertVisit() {
      const [view, setView] = useState<NetworkView>("status");
      const [open, setOpen] = useState(true);
      const [inert, setInert] = useState(true);
      return <>
        <button type="button" onClick={() => { setOpen((value) => !value); setInert(false); }}>toggle page</button>
        <div inert={inert}>
          {open ? <NetworkPage live view={view} onView={setView} status={<p>status view</p>} targets={<p>targets view</p>} history={<p>history view</p>}
            run={<p role="alert" data-network-event="outcome-test-3">No check was approved.</p>} /> : null}
        </div>
      </>;
    }
    render(<InertVisit />);
    await act(async () => { fireEvent.click(screen.getByRole("button", { name: "toggle page" })); });
    await act(async () => { fireEvent.click(screen.getByRole("button", { name: "toggle page" })); });
    // The first page could not be read, so this one reads it out.
    expect(document.querySelector(".visually-hidden[role=status]")!.textContent).toBe("Run a check: No check was approved.");
  });

  it("sees nothing, and reads nothing out, while the app waits for the read after a return", async () => {
    let returning = true;
    function Returning() {
      const [view, setView] = useState<NetworkView>("run");
      return <NetworkPage live returning={() => returning} view={view} onView={setView} status={<p>status view</p>} targets={<p>targets view</p>} history={<p>history view</p>}
        run={<p role="alert" data-network-event={`outcome-test-4`}>Traffic may have been sent.</p>} />;
    }
    render(<Returning />);
    const region = document.querySelector(".visually-hidden[role=status]")!;
    expect(region.textContent).toBe("");
    await act(async () => { fireEvent.click(screen.getByRole("tab", { name: "Status" })); });
    returning = false;
    await act(async () => { fireEvent(document, new Event("visibilitychange")); });
    expect(region.textContent).toBe("Run a check: Traffic may have been sent.");
    expect(screen.getByRole("tab", { name: /^Run a check/ }).textContent).toContain("has an alert");
  });

  it("does not count a notice as seen while the browser tab is hidden", async () => {
    const visibility = vi.spyOn(document, "visibilityState", "get").mockReturnValue("hidden");
    try {
      function Hidden() {
        const [view, setView] = useState<NetworkView>("run");
        const [failed, setFailed] = useState(false);
        return <>
          <button type="button" onClick={() => setFailed(true)}>fail</button>
          <NetworkPage live view={view} onView={setView} status={<p>status view</p>} targets={<p>targets view</p>} history={<p>history view</p>}
            run={failed ? <p role="alert" data-network-event="outcome-test-2">Traffic may have been sent.</p> : <p>run view</p>} />
        </>;
      }
      render(<Hidden />);
      await act(async () => { fireEvent.click(screen.getByRole("button", { name: "fail" })); });
      const region = document.querySelector(".visually-hidden[role=status]")!;
      // Nothing can be read out while the browser tab is hidden.
      expect(region.textContent).toBe("");
      await act(async () => { fireEvent.click(screen.getByRole("tab", { name: "Status" })); });
      visibility.mockReturnValue("visible");
      await act(async () => { fireEvent(document, new Event("visibilitychange")); });
      // It was in front only while hidden, so it was never seen.
      expect(region.textContent).toBe("Run a check: Traffic may have been sent.");
      expect(screen.getByRole("tab", { name: /^Run a check/ }).textContent).toContain("has an alert");
    } finally {
      visibility.mockRestore();
    }
  });

  it("has no saved targets view in the demo, and falls back to Status from it", () => {
    render(<Page live={false} initial="targets" />);
    expect(screen.getAllByRole("tab").map((tab) => tab.textContent)).toEqual(["Status", "Run a check", "History"]);
    expect(screen.getByRole("tabpanel").textContent).toBe("status view");
  });
});

describe("NetworkCharts", () => {
  it("draws each saved check's chart", async () => {
    render(<NetworkCharts mode="live" loadGateway={async () => historyFixture()} loadResolver={async () => resolverHistoryFixture()} loadHTTPS={async () => httpsHistoryFixture()} />);
    expect((await screen.findAllByText(/^Round-trip time to/)).length).toBeGreaterThan(0);
    expect(screen.getAllByText(/^DNS response time/).length).toBeGreaterThan(0);
    expect(screen.getAllByText(/^HTTPS response time/).length).toBeGreaterThan(0);
    // Each chart says when it was read, since each card reads on its own.
    expect(screen.getAllByText(/^Read /)).toHaveLength(3);
    // It links to no list: each card reads on its own and says when.
    expect(screen.queryByRole("button", { name: "Each check" })).toBeNull();
  });

  it("leaves out a chart whose read failed and says so, without drawing it empty", async () => {
    render(<NetworkCharts mode="live" loadGateway={async () => historyFixture()} loadResolver={async () => { throw new Error("private detail"); }} loadHTTPS={async () => httpsHistoryFixture()} />);
    expect((await screen.findByRole("alert")).textContent).toBe("Saved DNS checks could not be read, so their chart is left out.");
    expect((await screen.findAllByText(/^Round-trip time to/)).length).toBeGreaterThan(0);
    expect(screen.getAllByText(/^HTTPS response time/).length).toBeGreaterThan(0);
    expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
    expect(screen.queryByText(/^DNS response time/)).toBeNull();
    expect(document.body.textContent).not.toContain("private detail");
  });

  it("says which checks are not saved rather than drawing empty charts", async () => {
    const empty = <T extends { runs: unknown[] }>(history: T): T => ({ ...history, runs: [] });
    render(<NetworkCharts mode="live" loadGateway={async () => empty(historyFixture())} loadResolver={async () => empty(resolverHistoryFixture())} loadHTTPS={async () => empty(httpsHistoryFixture())} />);
    expect(await screen.findByText(/^No gateway checks are saved from the last 24 hours/)).toBeTruthy();
    // An empty answer is dated too: it is what that read found.
    expect(screen.getAllByText(/^Read /)).toHaveLength(3);
    expect(screen.getByText(/^No DNS checks are saved/)).toBeTruthy();
  });

  it("does not call the lists empty when no network is enrolled", async () => {
    const none = { ...historyFixture(), enrolled: false, runs: [] };
    render(<NetworkCharts mode="live" loadGateway={async () => none} loadResolver={async () => resolverHistoryFixture()} loadHTTPS={async () => httpsHistoryFixture()} />);
    expect(await screen.findByText("No network is enrolled, so no saved gateway checks are read. Checks of an earlier network may still be kept.")).toBeTruthy();
  });

  it("keeps focus in the chart's place when Try again is pressed", async () => {
    let fail = true;
    const loadHTTPS = vi.fn(() => fail ? Promise.reject(new Error("x")) : new Promise<never>(() => undefined));
    render(<NetworkCharts mode="live" loadGateway={async () => historyFixture()} loadResolver={async () => resolverHistoryFixture()} loadHTTPS={loadHTTPS} />);
    const retry = await screen.findByRole("button", { name: "Try again" });
    retry.focus();
    fail = false;
    await act(async () => { fireEvent.click(retry); });
    expect(await screen.findByText("Reading saved HTTPS checks…")).toBeTruthy();
    expect(document.activeElement).toBe(screen.getByText("Reading saved HTTPS checks…").parentElement);
  });

  it("does not call a list that stopped at its record limit empty", async () => {
    const stopped = { ...historyFixture(), runs: [], scan_truncated: true };
    render(<NetworkCharts mode="live" loadGateway={async () => stopped} loadResolver={async () => resolverHistoryFixture()} loadHTTPS={async () => httpsHistoryFixture()} />);
    expect(await screen.findByText(/^No gateway check is among the saved records read; the read stopped at its limit, so more may be saved\.$/)).toBeTruthy();
    expect(screen.queryByText(/No gateway checks are saved/)).toBeNull();
  });

  it("draws the charts that answered while another read is still out", async () => {
    render(<NetworkCharts mode="live" loadGateway={async () => historyFixture()} loadResolver={async () => resolverHistoryFixture()} loadHTTPS={() => new Promise(() => undefined)} />);
    expect((await screen.findAllByText(/^Round-trip time to/)).length).toBeGreaterThan(0);
    expect(screen.getAllByText(/^DNS response time/).length).toBeGreaterThan(0);
    expect(screen.getByRole("status").textContent).toBe("Reading saved HTTPS checks…");
  });

  it("shows nothing in the demo, which has no saved checks", () => {
    const { container } = render(<NetworkCharts mode="demo" />);
    expect(container.textContent).toBe("");
  });
});
