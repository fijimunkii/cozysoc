import { useEffect, useLayoutEffect, useRef, useState, type KeyboardEvent, type ReactNode } from "react";

import { useAutoRead } from "../auto-read";
import { GatewayChart, HTTPSChart, ResolverChart } from "./CheckCharts";
import { loadGatewayHistoryFromWeb, type GatewayHistory, type GatewayHistoryLoader } from "./gateway-history";
import { loadHTTPSHistoryFromWeb, type HTTPSHistory, type HTTPSHistoryLoader } from "./https-history";
import { loadResolverHistoryFromWeb, type ResolverHistory, type ResolverHistoryLoader } from "./resolver-history";
import "./network-page.css";

export type NetworkView = "status" | "run" | "targets" | "history";

const views: { id: NetworkView; label: string }[] = [
  { id: "status", label: "Status" },
  { id: "run", label: "Run a check" },
  { id: "targets", label: "Saved targets" },
  { id: "history", label: "History" },
];

// The Network page in four views, so the answer comes first and the forms
// and long saved lists are one click away instead of below it. Every view
// stays mounted and only the chosen one is shown, as closed cards on Tools
// are: each card reads, holds its doubts, and finishes what it started
// exactly as on one long page, whichever view is in front.
export function NetworkPage({ live, view: requested, onView, status, run, targets, history }: {
  live: boolean;
  view: NetworkView;
  onView: (view: NetworkView) => void;
  status: ReactNode;
  run: ReactNode;
  targets: ReactNode;
  history: ReactNode;
}) {
  // Saved targets are live settings; the demo has none to show.
  const shown = live ? views : views.filter((v) => v.id !== "targets");
  const view = shown.some((v) => v.id === requested) ? requested : "status";
  const tabs = useRef<Partial<Record<NetworkView, HTMLButtonElement | null>>>({});
  const previous = useRef(view);
  // Focus in a view that has just been hidden is lost to the page; it goes
  // to the chosen view's tab, as if that tab had been chosen from the list.
  useLayoutEffect(() => {
    if (previous.current === view) return;
    previous.current = view;
    const active = document.activeElement;
    if (active === null || active === document.body || active.closest("[role=tabpanel][hidden]")) tabs.current[view]?.focus();
  }, [view]);
  const onKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    const index = shown.findIndex((v) => v.id === view);
    const next = event.key === "ArrowRight" ? shown[(index + 1) % shown.length]
      : event.key === "ArrowLeft" ? shown[(index - 1 + shown.length) % shown.length]
      : event.key === "Home" ? shown[0]
      : event.key === "End" ? shown[shown.length - 1]
      : undefined;
    if (next === undefined) return;
    event.preventDefault();
    onView(next.id);
    tabs.current[next.id]?.focus();
  };
  const content: Record<NetworkView, ReactNode> = { status, run, targets, history };
  // A card in a hidden view can still raise an alert: a check whose outcome
  // is unknown says traffic may have been sent. Its tab then says so, and a
  // status region outside the views repeats each hidden alert in its own
  // words, so it is neither out of sight nor unannounced.
  const panels = useRef<Partial<Record<NetworkView, HTMLDivElement | null>>>({});
  const [alerts, setAlerts] = useState<Partial<Record<NetworkView, string[]>>>({});
  useEffect(() => {
    const collect = () => {
      const next: Partial<Record<NetworkView, string[]>> = {};
      for (const v of views) {
        const texts = [...(panels.current[v.id]?.querySelectorAll("[role=alert]") ?? [])].map((el) => el.textContent?.trim() ?? "").filter(Boolean);
        if (texts.length > 0) next[v.id] = texts;
      }
      setAlerts((current) => JSON.stringify(current) === JSON.stringify(next) ? current : next);
    };
    collect();
    const observer = new MutationObserver(collect);
    for (const panel of Object.values(panels.current)) if (panel) observer.observe(panel, { subtree: true, childList: true, characterData: true, attributes: true, attributeFilter: ["role"] });
    return () => observer.disconnect();
  }, [live]);
  const hiddenAlerts = shown.filter((v) => v.id !== view && alerts[v.id]);
  return <>
    <div className="network-views" role="tablist" aria-label="Network views" onKeyDown={onKeyDown}>
      {shown.map((v) => <button key={v.id} ref={(el) => { tabs.current[v.id] = el; }} type="button" role="tab" id={`network-tab-${v.id}`}
        aria-selected={view === v.id} aria-controls={`network-panel-${v.id}`} tabIndex={view === v.id ? 0 : -1}
        onClick={() => onView(v.id)}>{v.label}{v.id !== view && alerts[v.id] ? <span className="network-views__alert"><span aria-hidden="true" /><span className="visually-hidden">, has an alert</span></span> : null}</button>)}
    </div>
    <div className="visually-hidden" role="status">
      {hiddenAlerts.map((v) => <p key={v.id}>{v.label}: {alerts[v.id]!.join(" ")}</p>)}
    </div>
    {shown.map((v) => <div key={v.id} ref={(el) => { panels.current[v.id] = el; }} className={`network-panel network-panel--${v.id}`} role="tabpanel" id={`network-panel-${v.id}`}
      aria-labelledby={`network-tab-${v.id}`} tabIndex={0} hidden={view !== v.id}>
      {content[v.id]}
    </div>)}
  </>;
}

// The three saved-check charts side by side, read from the same saved
// history the History view lists. Each history is read on its own, so one
// that is slow or fails leaves the others drawn; a failed read is named and
// never turns into a flat or empty line.
export function NetworkCharts({ mode, loadGateway = loadGatewayHistoryFromWeb, loadResolver = loadResolverHistoryFromWeb, loadHTTPS = loadHTTPSHistoryFromWeb, onHistory }: {
  mode: "live" | "demo";
  loadGateway?: GatewayHistoryLoader;
  loadResolver?: ResolverHistoryLoader;
  loadHTTPS?: HTTPSHistoryLoader;
  onHistory: () => void;
}) {
  if (mode === "demo") return null;
  return <section className="product-card network-charts" aria-labelledby="network-charts-title">
    <div className="network-charts__head">
      <h2 id="network-charts-title">Saved checks over time</h2>
      <button type="button" className="text-action" onClick={onHistory}>Each check</button>
    </div>
    <div className="network-charts__grid">
      <ChartSlot name="gateway" load={loadGateway} chart={(data: GatewayHistory) => <GatewayChart data={data} />} />
      <ChartSlot name="DNS" load={loadResolver} chart={(data: ResolverHistory) => <ResolverChart data={data} />} />
      <ChartSlot name="HTTPS" load={loadHTTPS} chart={(data: HTTPSHistory) => <HTTPSChart data={data} />} />
    </div>
  </section>;
}

function ChartSlot<T extends { enrolled: boolean; runs: readonly unknown[]; scan_truncated: boolean }>({ name, load, chart }: { name: string; load: (signal: AbortSignal) => Promise<T>; chart: (data: T) => ReactNode }) {
  const { state, reading, reload } = useAutoRead(load);
  const slot = useRef<HTMLDivElement>(null);
  if (state.kind === "ready" && state.data.runs.length > 0) return <div ref={slot} className="network-charts__slot" tabIndex={-1} aria-busy={reading}>{chart(state.data)}</div>;
  return <div ref={slot} className="network-charts__slot network-charts__note" tabIndex={-1} aria-busy={reading}>
    {state.kind === "loading" ? <p role="status">Reading saved {name} checks…</p> : null}
    {/* Try again is replaced by the reading line, so focus stays on the slot. */}
    {state.kind === "error" ? <>
      <p role="alert">Saved {name} checks could not be read, so their chart is left out.</p>
      <button type="button" onClick={() => { slot.current?.focus(); reload(); }}>Try again</button>
    </> : null}
    {/* History is read only for the enrolled network, covers the last 24
        hours, and stops at a record limit: none of those empty lists means
        nothing is saved. */}
    {state.kind === "ready" ? <p>{!state.data.enrolled
      ? `No network is enrolled, so no saved ${name} checks are read. Checks of an earlier network may still be kept.`
      : state.data.scan_truncated
      ? `No ${name} check is among the saved records read; the read stopped at its limit, so more may be saved.`
      : `No ${name} checks are saved from the last 24 hours. That does not show the connection was down.`}</p> : null}
  </div>;
}
