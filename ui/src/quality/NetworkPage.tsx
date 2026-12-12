import { useEffect, useLayoutEffect, useRef, useState, type KeyboardEvent, type ReactNode } from "react";

import { useAutoRead } from "../auto-read";
import { GatewayChart, HTTPSChart, ResolverChart } from "./CheckCharts";
import { shortTime } from "./ConnectionSummary";
import { loadGatewayHistoryFromWeb, type GatewayHistory, type GatewayHistoryLoader } from "./gateway-history";
import { loadHTTPSHistoryFromWeb, type HTTPSHistory, type HTTPSHistoryLoader } from "./https-history";
import { loadResolverHistoryFromWeb, type ResolverHistory, type ResolverHistoryLoader } from "./resolver-history";
import { canBeHeard, noteAnnounced, readOutIn, regionReadMS, revokeUnheard, wasAnnounced } from "./check-outcome";
import "./network-page.css";

export type NetworkView = "status" | "run" | "targets" | "history";

// Two kinds of notice, told apart by how they repeat. An event (a check's
// outcome, a review that failed or ended, what a change did) is marked
// data-network-event, and each one is a new notice, even in the same words as
// the last: React may reuse one element for a card's notices, so an event is
// that element in one stretch of unchanged text, and any change of its text
// (such as a progress line in between) starts a new one. Anything else is a
// card saying it could not read something: it is rendered afresh on every
// refresh, and is the same notice for as long as the same card says the same
// words. A card is named by its heading's words, which stay the same when it
// is put back on a return to the tab (its heading's id may not). The
// outcome of a check the person decided on is kept by the app and named by
// its own id (see CheckOutcome), so it is the same notice wherever and
// however often its card is put back: once seen it stays seen, and once read
// out it is not read out again when the page is opened again.
const elementIDs = new WeakMap<Element, number>();
const eventTexts = new WeakMap<Element, { text: string; generation: number }>();
let nextElementID = 0;
function elementID(el: Element): number {
  let id = elementIDs.get(el);
  if (id === undefined) { id = ++nextElementID; elementIDs.set(el, id); }
  return id;
}
// Outcome notices seen on any Network page so far, by id.
const seenOutcomes = new Set<string>();
function outcomeOf(key: string): string | undefined {
  const identity = key.split("\u0000")[1]!;
  return identity.startsWith("event:outcome-") ? identity : undefined;
}
function noticeIdentity(el: Element, text: string): string {
  const outcome = el.getAttribute("data-network-event");
  if (outcome?.startsWith("outcome-")) return `event:${outcome}`;
  if (el.hasAttribute("data-network-event")) {
    const last = eventTexts.get(el);
    const generation = last === undefined ? 0 : last.text === text ? last.generation : last.generation + 1;
    eventTexts.set(el, { text, generation });
    return `event:${elementID(el)}:${generation}`;
  }
  const card = el.closest("[aria-labelledby]:not([role=tabpanel])");
  const heading = card ? document.getElementById(card.getAttribute("aria-labelledby") ?? "")?.textContent?.trim() : undefined;
  return heading ? `card:${heading}` : `element:${elementID(el.closest(".product-card") ?? el)}`;
}

/** Records an event element's text even while it shows no notice, so the
    same words after something else in between count as a new event. */
function noteEventText(el: Element) {
  const text = el.textContent?.trim() ?? "";
  const last = eventTexts.get(el);
  if (last !== undefined && last.text !== text) eventTexts.set(el, { text, generation: last.generation + 1 });
}

// How long a notice can be gone from a hidden view and come back as the same one.
const noticeGraceMS = 10_000;

const notReturning = () => false;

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
export function NetworkPage({ live, returning = notReturning, view: requested, onView, status, run, targets, history }: {
  live: boolean;
  // Whether the browser tab has been shown again and the read that follows
  // has not yet made the page live; see App.
  returning?: () => boolean;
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
  // A card in a hidden view can still raise an alert, or finish a check the
  // person started: a check whose outcome is unknown says traffic may have
  // been sent. A notice that appears while its view is hidden marks that
  // view's tab, and a status region outside the views repeats it in its own
  // words, once. It stays until its view is shown or it has been gone for
  // ten seconds straight: a read that fails again on each refresh shows
  // "Reading…" for a moment in between, and comes back as the same notice,
  // not a new one. A notice first seen with its view in front was seen.
  const panels = useRef<Partial<Record<NetworkView, HTMLDivElement | null>>>({});
  const notices = useRef(new Map<string, { view: NetworkView; text: string; seen: boolean; goneSince?: number }>());
  const front = useRef(view);
  front.current = view;
  const collectRef = useRef<() => void>(() => undefined);
  const [alerts, setAlerts] = useState<Partial<Record<NetworkView, { key: string; text: string }[]>>>({});
  // Whether the status region can be read out now.
  const [readable, setReadable] = useState(false);
  const region = useRef<HTMLDivElement>(null);
  // When the region last stopped being readable.
  const unreadableSince = useRef<number | undefined>(undefined);
  const returningRef = useRef(returning);
  returningRef.current = returning;
  useEffect(() => {
    let timer: ReturnType<typeof setTimeout> | undefined;
    const collect = () => {
      const now = Date.now();
      const present = new Set<string>();
      for (const v of views) {
        for (const el of panels.current[v.id]?.querySelectorAll("[role=alert], [data-network-event]") ?? []) {
          const text = el.textContent?.trim();
          if (!text) { if (el.hasAttribute("data-network-event")) noteEventText(el); continue; }
          const key = `${v.id}\u0000${noticeIdentity(el, text)}\u0000${text}`;
          present.add(key);
          const known = notices.current.get(key);
          // Whether it is seen is decided below, with the page's state.
          if (known === undefined) notices.current.set(key, { view: v.id, text, seen: seenOutcomes.has(outcomeOf(key)?.slice("event:".length) ?? "") });
          else delete known.goneSince;
        }
      }
      let soonest = Infinity;
      for (const [key, notice] of notices.current) {
        // Only a notice on screen with its view in front has been seen; one
        // between reads ("Reading…") has not, and comes back unseen.
        // A page made inert while it refreshes cannot be read, so nothing on
        // it is seen until it is live again.
        // Nor is anything seen while the browser tab is hidden, or once it
        // is shown again, before the read that follows has made the page
        // live: until then the page is about to be made inert.
        // An outcome is seen only once it has been read out, by its card or
        // by the region below, so one put back in front is read out first,
        // and has stayed in the region long enough to be heard.
        const outcome = outcomeOf(key)?.slice("event:".length);
        const visible = notice.view === front.current && present.has(key) && !returningRef.current() && canBeHeard(panels.current[notice.view] ?? null);
        const wait = outcome === undefined ? 0 : readOutIn(outcome, now);
        // Shown before it has had its time in the region: look again then.
        if (visible && wait > 0 && wait !== Infinity) soonest = Math.min(soonest, wait);
        if (visible && wait === 0) {
          notice.seen = true;
          if (outcome !== undefined) seenOutcomes.add(outcome);
        }
        if (present.has(key)) continue;
        // An event never comes back once its element is gone (its card was
        // put back, or moved on), so it leaves at once with its tab mark.
        if (key.split("\u0000")[1]!.startsWith("event:")) { notices.current.delete(key); continue; }
        notice.goneSince ??= now;
        const left = notice.goneSince + noticeGraceMS - now;
        if (left <= 0) notices.current.delete(key);
        else soonest = Math.min(soonest, left);
      }
      const next: Partial<Record<NetworkView, { key: string; text: string }[]>> = {};
      for (const [key, notice] of notices.current) if (!notice.seen) (next[notice.view] ??= []).push({ key, text: notice.text });
      setAlerts((current) => JSON.stringify(current) === JSON.stringify(next) ? current : next);
      const canRead = !returningRef.current() && canBeHeard(region.current);
      if (!canRead) unreadableSince.current ??= now; else unreadableSince.current = undefined;
      setReadable(canRead);
      clearTimeout(timer);
      if (soonest !== Infinity) timer = setTimeout(collect, soonest + 1);
    };
    collectRef.current = collect;
    collect();
    const observer = new MutationObserver(collect);
    for (const panel of Object.values(panels.current)) if (panel) observer.observe(panel, { subtree: true, childList: true, characterData: true, attributes: true, attributeFilter: ["role"] });
    // The page becoming live again is when the chosen view's notices are seen.
    observer.observe(document.body, { subtree: true, attributes: true, attributeFilter: ["inert"] });
    // A browser tab hidden or shown again changes what can be read out.
    document.addEventListener("visibilitychange", collect);
    return () => { observer.disconnect(); clearTimeout(timer); document.removeEventListener("visibilitychange", collect); };
  }, [live]);
  // Showing a view is seeing its notices.
  useEffect(() => { collectRef.current(); }, [view]);
  // Every unseen notice stays in the region, the chosen view's too: one
  // between reads while its view is in front is still unseen, and taking it
  // out and putting it back would announce it again.
  // The region lists them only while it can be read out, so a notice that
  // came while the page was inert or the browser tab hidden is added, and
  // read out, once it can be. An outcome already read out elsewhere, or on an
  // earlier visit, is left out: it still marks its tab until it is seen.
  // What this region has listed stays listed while it is unseen, even while
  // the region cannot be read out, so it is not read out again on return.
  const unseen = shown.filter((v) => alerts[v.id]);
  const listedHere = useRef(new Set<string>());
  const seeLater = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  const [, relist] = useState(0);
  // Taken down before what it listed could be heard, it takes its
  // announcements back, so a page put up again reads them out.
  useEffect(() => () => {
    clearTimeout(seeLater.current);
    for (const key of listedHere.current) {
      const outcome = outcomeOf(key)?.slice("event:".length);
      if (outcome !== undefined) revokeUnheard(outcome, "region", unreadableSince.current ?? Date.now());
    }
  }, []);
  const listed = unseen.flatMap((v) => alerts[v.id]!.filter((notice) => {
    if (listedHere.current.has(notice.key)) return true;
    const outcome = outcomeOf(notice.key)?.slice("event:".length);
    return readable && (outcome === undefined || !wasAnnounced(outcome));
  }).map((notice) => ({ view: v, notice })));
  useEffect(() => {
    // A notice that has left the region is listed afresh if it comes back.
    const current = new Set(listed.map(({ notice }) => notice.key));
    for (const key of [...listedHere.current]) if (!current.has(key)) listedHere.current.delete(key);
    // No longer readable before an outcome it listed could be heard: take
    // it out and back, so it is listed, and read out, once readable again.
    if (!readable) {
      let taken = false;
      for (const key of [...listedHere.current]) {
        const outcome = outcomeOf(key)?.slice("event:".length);
        // Measured from when it stopped being readable, not from now: a
        // hidden tab's work can run long after.
        if (outcome === undefined) continue;
        if (revokeUnheard(outcome, "region", unreadableSince.current ?? Date.now()) || !wasAnnounced(outcome)) { listedHere.current.delete(key); taken = true; }
      }
      if (taken) relist((n) => n + 1);
      return;
    }
    let fresh = false;
    for (const { notice } of listed) {
      if (listedHere.current.has(notice.key)) continue;
      listedHere.current.add(notice.key);
      const outcome = outcomeOf(notice.key)?.slice("event:".length);
      if (outcome !== undefined) { noteAnnounced(outcome, "region"); fresh = true; }
    }
    // An outcome read out here with its view in front is seen once it has
    // had a moment to be read, and then leaves the region.
    if (!fresh) return;
    clearTimeout(seeLater.current);
    seeLater.current = setTimeout(() => collectRef.current(), regionReadMS + 1);
  });
  return <>
    <div className="network-views" role="tablist" aria-label="Network views" onKeyDown={onKeyDown}>
      {shown.map((v) => <button key={v.id} ref={(el) => { tabs.current[v.id] = el; }} type="button" role="tab" id={`network-tab-${v.id}`}
        aria-selected={view === v.id} aria-controls={`network-panel-${v.id}`} tabIndex={view === v.id ? 0 : -1}
        onClick={() => onView(v.id)}>{v.label}{v.id !== view && alerts[v.id] ? <span className="network-views__alert"><span aria-hidden="true" /><span className="visually-hidden">, has an alert</span></span> : null}</button>)}
    </div>
    {/* One paragraph per notice, so a new one is added on its own and an
        earlier one is not read out again with it. */}
    <div ref={region} className="visually-hidden" role="status" aria-atomic="false">
      {listed.map(({ view: v, notice }) => <p key={notice.key}>{v.label}: {notice.text}</p>)}
    </div>
    {shown.map((v) => <div key={v.id} ref={(el) => { panels.current[v.id] = el; }} className={`network-panel network-panel--${v.id}`} role="tabpanel" id={`network-panel-${v.id}`}
      aria-labelledby={`network-tab-${v.id}`} tabIndex={0} hidden={view !== v.id}>
      {content[v.id]}
    </div>)}
  </>;
}

// The three saved-check charts side by side, read from the same saved
// history the History view lists. Each card reads on its own and says when,
// so this card links to no list it might not match. Each history is read on its own, so one
// that is slow or fails leaves the others drawn; a failed read is named and
// never turns into a flat or empty line.
export function NetworkCharts({ mode, loadGateway = loadGatewayHistoryFromWeb, loadResolver = loadResolverHistoryFromWeb, loadHTTPS = loadHTTPSHistoryFromWeb }: {
  mode: "live" | "demo";
  loadGateway?: GatewayHistoryLoader;
  loadResolver?: ResolverHistoryLoader;
  loadHTTPS?: HTTPSHistoryLoader;
}) {
  if (mode === "demo") return null;
  return <section className="product-card network-charts" aria-labelledby="network-charts-title">
    <h2 id="network-charts-title">Saved checks over time</h2>
    <div className="network-charts__grid">
      <ChartSlot name="gateway" load={loadGateway} chart={(data: GatewayHistory) => <GatewayChart data={data} />} />
      <ChartSlot name="DNS" load={loadResolver} chart={(data: ResolverHistory) => <ResolverChart data={data} />} />
      <ChartSlot name="HTTPS" load={loadHTTPS} chart={(data: HTTPSHistory) => <HTTPSChart data={data} />} />
    </div>
  </section>;
}

function ChartSlot<T extends { enrolled: boolean; as_of: string; runs: readonly unknown[]; scan_truncated: boolean }>({ name, load, chart }: { name: string; load: (signal: AbortSignal) => Promise<T>; chart: (data: T) => ReactNode }) {
  const { state, reading, reload } = useAutoRead(load);
  const slot = useRef<HTMLDivElement>(null);
  // A refresh can replace the control that has focus here (Try again gives
  // way to the reading line); focus then stays on this slot, not the page.
  const holding = useRef(false);
  useLayoutEffect(() => {
    if (holding.current && (document.activeElement === null || document.activeElement === document.body)) slot.current?.focus();
  });
  // Removing the focused element fires no blur, so focus still counts as
  // here; a blur means it went somewhere else on purpose.
  const track = { onFocus: () => { holding.current = true; }, onBlur: () => { holding.current = false; } };
  // Each card reads on its own, so each chart says when it was read.
  if (state.kind === "ready" && state.data.runs.length > 0) return <div ref={slot} className="network-charts__slot" tabIndex={-1} aria-busy={reading} {...track}>
    {chart(state.data)}
    <p className="network-charts__read">Read {shortTime(state.data.as_of)}</p>
  </div>;
  return <div ref={slot} className="network-charts__slot network-charts__note" tabIndex={-1} aria-busy={reading} {...track}>
    {state.kind === "loading" ? <p role="status">Reading saved {name} checks…</p> : null}
    {/* Try again is replaced by the reading line, so focus stays on the slot. */}
    {state.kind === "error" ? <>
      <p role="alert">Saved {name} checks could not be read, so their chart is left out.</p>
      <button type="button" onClick={() => { slot.current?.focus(); reload(); }}>Try again</button>
    </> : null}
    {/* History is read only for the enrolled network, covers the last 24
        hours, and stops at a record limit: none of those empty lists means
        nothing is saved. */}
    {state.kind === "ready" ? <p className="network-charts__read">Read {shortTime(state.data.as_of)}</p> : null}
    {state.kind === "ready" ? <p>{!state.data.enrolled
      ? `No network is enrolled, so no saved ${name} checks are read. Checks of an earlier network may still be kept.`
      : state.data.scan_truncated
      ? `No ${name} check is among the saved records read; the read stopped at its limit, so more may be saved.`
      : `No ${name} checks are saved from the last 24 hours. That does not show the connection was down.`}</p> : null}
  </div>;
}
