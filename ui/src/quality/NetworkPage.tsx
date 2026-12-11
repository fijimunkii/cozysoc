import { useCallback, useRef, type KeyboardEvent, type ReactNode } from "react";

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
// and long saved lists are one click away instead of below it. Only the
// shown view is mounted: each card reads what it shows when it appears, as
// it did on the single long page.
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
  const tabs = useRef<Record<string, HTMLButtonElement | null>>({});
  const select = (next: NetworkView, focus: boolean) => {
    onView(next);
    if (focus) tabs.current[next]?.focus();
  };
  const onKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    const index = shown.findIndex((v) => v.id === view);
    const next = event.key === "ArrowRight" ? shown[(index + 1) % shown.length]
      : event.key === "ArrowLeft" ? shown[(index - 1 + shown.length) % shown.length]
      : event.key === "Home" ? shown[0]
      : event.key === "End" ? shown[shown.length - 1]
      : undefined;
    if (next === undefined) return;
    event.preventDefault();
    select(next.id, true);
  };
  const content = view === "status" ? status : view === "run" ? run : view === "targets" ? targets : history;
  return <>
    <div className="network-views" role="tablist" aria-label="Network views" onKeyDown={onKeyDown}>
      {shown.map((v) => <button key={v.id} ref={(el) => { tabs.current[v.id] = el; }} type="button" role="tab" id={`network-tab-${v.id}`}
        aria-selected={view === v.id} aria-controls={`network-panel-${v.id}`} tabIndex={view === v.id ? 0 : -1}
        onClick={() => select(v.id, false)}>{v.label}</button>)}
    </div>
    <div className={`network-panel network-panel--${view}`} role="tabpanel" id={`network-panel-${view}`} aria-labelledby={`network-tab-${view}`}>
      {content}
    </div>
  </>;
}

interface ChartData {
  gateway: GatewayHistory | null;
  resolver: ResolverHistory | null;
  https: HTTPSHistory | null;
}

// The three saved-check charts side by side, read from the same saved
// history the History view lists. A failed read leaves that chart out and
// says so; it never turns into a flat or empty line.
export function NetworkCharts({ mode, loadGateway = loadGatewayHistoryFromWeb, loadResolver = loadResolverHistoryFromWeb, loadHTTPS = loadHTTPSHistoryFromWeb, onHistory }: {
  mode: "live" | "demo";
  loadGateway?: GatewayHistoryLoader;
  loadResolver?: ResolverHistoryLoader;
  loadHTTPS?: HTTPSHistoryLoader;
  onHistory: () => void;
}) {
  if (mode === "demo") return null;
  return <LiveCharts loadGateway={loadGateway} loadResolver={loadResolver} loadHTTPS={loadHTTPS} onHistory={onHistory} />;
}

function LiveCharts({ loadGateway, loadResolver, loadHTTPS, onHistory }: { loadGateway: GatewayHistoryLoader; loadResolver: ResolverHistoryLoader; loadHTTPS: HTTPSHistoryLoader; onHistory: () => void }) {
  const load = useCallback(async (signal: AbortSignal): Promise<ChartData> => {
    const [gateway, resolver, https] = await Promise.all([
      loadGateway(signal).catch(() => null),
      loadResolver(signal).catch(() => null),
      loadHTTPS(signal).catch(() => null),
    ]);
    return { gateway, resolver, https };
  }, [loadGateway, loadResolver, loadHTTPS]);
  const { state, reading } = useAutoRead(load);
  const data = state.kind === "ready" ? state.data : undefined;
  const failed = data ? [data.gateway === null ? "gateway" : "", data.resolver === null ? "DNS" : "", data.https === null ? "HTTPS" : ""].filter(Boolean) : [];
  const charts = data ? [
    data.gateway && data.gateway.runs.length > 0 ? <GatewayChart key="gateway" data={data.gateway} /> : null,
    data.resolver && data.resolver.runs.length > 0 ? <ResolverChart key="resolver" data={data.resolver} /> : null,
    data.https && data.https.runs.length > 0 ? <HTTPSChart key="https" data={data.https} /> : null,
  ].filter(Boolean) : [];
  return <section className="product-card network-charts" aria-labelledby="network-charts-title" aria-busy={reading}>
    <div className="network-charts__head">
      <h2 id="network-charts-title">Saved checks over time</h2>
      <button type="button" className="text-action" onClick={onHistory}>Each check</button>
    </div>
    {state.kind === "loading" ? <p role="status">Reading saved checks…</p> : null}
    {state.kind === "error" ? <p role="alert">Saved checks could not be read. They are read again with the next refresh.</p> : null}
    {data && charts.length === 0 && failed.length === 0 ? <p>No checks are saved from the last 24 hours. A missing check does not prove the connection was down.</p> : null}
    {charts.length > 0 ? <div className="network-charts__grid">{charts}</div> : null}
    {failed.length > 0 ? <p role="alert">Saved {failed.join(", ")} checks could not be read, so {failed.length === 1 ? "that chart is" : "those charts are"} left out.</p> : null}
  </section>;
}
