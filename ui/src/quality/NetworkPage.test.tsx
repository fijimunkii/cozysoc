import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { useState } from "react";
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

  it("has no saved targets view in the demo, and falls back to Status from it", () => {
    render(<Page live={false} initial="targets" />);
    expect(screen.getAllByRole("tab").map((tab) => tab.textContent)).toEqual(["Status", "Run a check", "History"]);
    expect(screen.getByRole("tabpanel").textContent).toBe("status view");
  });
});

describe("NetworkCharts", () => {
  it("draws each saved check's chart and opens the history from its link", async () => {
    const onHistory = vi.fn();
    render(<NetworkCharts mode="live" loadGateway={async () => historyFixture()} loadResolver={async () => resolverHistoryFixture()} loadHTTPS={async () => httpsHistoryFixture()} onHistory={onHistory} />);
    expect((await screen.findAllByText(/^Round-trip time to/)).length).toBeGreaterThan(0);
    expect(screen.getAllByText(/^DNS response time/).length).toBeGreaterThan(0);
    expect(screen.getAllByText(/^HTTPS response time/).length).toBeGreaterThan(0);
    fireEvent.click(screen.getByRole("button", { name: "Each check" }));
    expect(onHistory).toHaveBeenCalledTimes(1);
  });

  it("leaves out a chart whose read failed and says so, without drawing it empty", async () => {
    render(<NetworkCharts mode="live" loadGateway={async () => historyFixture()} loadResolver={async () => { throw new Error("private detail"); }} loadHTTPS={async () => httpsHistoryFixture()} onHistory={() => undefined} />);
    expect((await screen.findByRole("alert")).textContent).toBe("Saved DNS checks could not be read, so their chart is left out.");
    expect((await screen.findAllByText(/^Round-trip time to/)).length).toBeGreaterThan(0);
    expect(screen.getAllByText(/^HTTPS response time/).length).toBeGreaterThan(0);
    expect(screen.getByRole("button", { name: "Try again" })).toBeTruthy();
    expect(screen.queryByText(/^DNS response time/)).toBeNull();
    expect(document.body.textContent).not.toContain("private detail");
  });

  it("says which checks are not saved rather than drawing empty charts", async () => {
    const empty = <T extends { runs: unknown[] }>(history: T): T => ({ ...history, runs: [] });
    render(<NetworkCharts mode="live" loadGateway={async () => empty(historyFixture())} loadResolver={async () => empty(resolverHistoryFixture())} loadHTTPS={async () => empty(httpsHistoryFixture())} onHistory={() => undefined} />);
    expect(await screen.findByText(/^No gateway checks are saved from the last 24 hours/)).toBeTruthy();
    expect(screen.getByText(/^No DNS checks are saved/)).toBeTruthy();
  });

  it("does not call a list that stopped at its record limit empty", async () => {
    const stopped = { ...historyFixture(), runs: [], scan_truncated: true };
    render(<NetworkCharts mode="live" loadGateway={async () => stopped} loadResolver={async () => resolverHistoryFixture()} loadHTTPS={async () => httpsHistoryFixture()} onHistory={() => undefined} />);
    expect(await screen.findByText(/^No gateway check is among the saved records read; the read stopped at its limit, so more may be saved\.$/)).toBeTruthy();
    expect(screen.queryByText(/No gateway checks are saved/)).toBeNull();
  });

  it("draws the charts that answered while another read is still out", async () => {
    render(<NetworkCharts mode="live" loadGateway={async () => historyFixture()} loadResolver={async () => resolverHistoryFixture()} loadHTTPS={() => new Promise(() => undefined)} onHistory={() => undefined} />);
    expect((await screen.findAllByText(/^Round-trip time to/)).length).toBeGreaterThan(0);
    expect(screen.getAllByText(/^DNS response time/).length).toBeGreaterThan(0);
    expect(screen.getByRole("status").textContent).toBe("Reading saved HTTPS checks…");
  });

  it("shows nothing in the demo, which has no saved checks", () => {
    const { container } = render(<NetworkCharts mode="demo" onHistory={() => undefined} />);
    expect(container.textContent).toBe("");
  });
});
