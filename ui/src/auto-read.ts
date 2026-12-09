import { createContext, useCallback, useContext, useEffect, useRef, useState, useSyncExternalStore } from "react";

// The app raises this each time its own live read succeeds. Every mounted
// panel that reads through useAutoRead reads again with it, so the page's one
// refresh control and its one-minute refresh cover every panel on screen.
export const RefreshTick = createContext(0);

// How many times a view kept on screen across a return to the tab has gone
// live again. The page keeps what it showed while it refreshes after a
// return, so a card is no longer started afresh just by being put back. A
// card that offers an action, or holds an open review or an answer about
// another service, is keyed by this instead: once the fresh read has landed
// it starts over, exactly as when it first appears, while cards that only
// show evidence stay where they are. During the refresh itself the old cards
// are still there, inert.
export const TabReturns = createContext(0);

export type AutoRead<T> = { kind: "loading" } | { kind: "error" } | { kind: "ready"; data: T };

// A doubt is raised when a change's outcome is unknown: the controller may or
// may not have applied it. Every card reading through a doubt then distrusts
// what it shows and reads again, whichever card the change was made from and
// whether or not that card is still on screen.
export interface Doubt {
  raise: () => void;
  subscribe: (listener: () => void) => () => void;
  count: () => number;
  // The doubt has been raised and no card has yet settled it. A card settles
  // it when a read that began after the raise has succeeded, so it outlives
  // the card that raised it: leaving a page and coming back does not end it.
  pending: () => boolean;
  // `answered` is the count the settling read began at or after; a raise
  // made since then stays pending.
  settle: (answered?: number) => void;
}

export function createDoubt(): Doubt {
  let raised = 0, settled = 0;
  const listeners = new Set<() => void>();
  const tell = () => { for (const listener of [...listeners]) listener(); };
  return {
    raise: () => { raised += 1; tell(); },
    subscribe: (listener) => { listeners.add(listener); return () => { listeners.delete(listener); }; },
    count: () => raised,
    pending: () => raised !== settled,
    settle: (answered = raised) => { if (answered === raised && settled !== raised) { settled = raised; tell(); } },
  };
}

const noDoubt: Doubt = { raise: () => undefined, subscribe: () => () => undefined, count: () => 0, pending: () => false, settle: () => undefined };

// Whether a doubt is still waiting for a successful read after it.
export function useDoubtPending(doubt: Doubt): boolean {
  return useSyncExternalStore(doubt.subscribe, doubt.pending);
}

export interface AutoReadResult<T> {
  state: AutoRead<T>;
  // A read is in flight. While a later read replaces data already shown, the
  // state stays "ready" and only this says so.
  reading: boolean;
  // What is shown may no longer hold, because a change ended with an unknown
  // outcome. True from that moment until a read that began after it settles.
  // A card offers no action, and shows no setting as current, while it is.
  doubted: boolean;
  // Read again now. A read in flight is abandoned at once, before the new one
  // starts, so its answer cannot arrive in between and be shown.
  reload: () => void;
  // Distrust what is shown and read again. Used after an unknown outcome.
  distrust: () => void;
  // How many times the shared doubt had been raised when the read whose
  // answer is shown began. A card settles the doubt with it, so a read cannot
  // settle a raise made after it started.
  answeredRaise: number;
  // Show data that an action of the panel's own just returned. A read in
  // flight is abandoned, so an answer from before the action cannot replace it.
  // While in doubt it changes nothing: one action's answer says nothing about
  // another change whose outcome is unknown, so the read after that still
  // has to settle.
  show: (data: T) => void;
}

export const autoReadTimeoutMS = 6000;

// useAutoRead reads once when the panel appears and again whenever the app
// refreshes, the loader changes, or the panel asks. These are local reads:
// what the controller has stored, or what this computer's operating system
// reports about its own interface. None of them sends network traffic or
// renews an approval, which is why they need no click.
//
// A failed or timed-out read replaces whatever was shown: an answer the
// controller no longer confirms is not left on screen as if it were current.
export function useAutoRead<T>(load: (signal: AbortSignal) => Promise<T>, options: { timeoutMS?: number; doubt?: Doubt } = {}): AutoReadResult<T> {
  const timeoutMS = options.timeoutMS ?? autoReadTimeoutMS;
  const doubt = options.doubt ?? noDoubt;
  const tick = useContext(RefreshTick);
  // What was read, and by which loader. A read can settle in the same moment
  // the loader changes; its answer is then never shown under the new one.
  const [held, setHeld] = useState<{ value: AutoRead<T>; from: unknown }>({ value: { kind: "loading" }, from: load });
  const state: AutoRead<T> = held.from === load ? held.value : { kind: "loading" };
  const setState = useCallback((next: AutoRead<T> | ((current: AutoRead<T>) => AutoRead<T>), from: unknown) => {
    setHeld((current) => ({ value: typeof next === "function" ? next(current.from === from ? current.value : { kind: "loading" }) : next, from }));
  }, []);
  const [reading, setReading] = useState(true);
  const [doubtedHere, setDoubtedHere] = useState(false);
  const [answeredRaise, setAnsweredRaise] = useState(-1);
  const inDoubt = useRef(false);
  const [request, setRequest] = useState(0);
  const lastLoad = useRef(load);
  const abandon = useRef<() => void>(() => undefined);
  // The refresh this card last began a read for. From the render that sees a
  // newer one, a read is owed: the card counts as reading at once, before
  // the effect below has started it, so nothing is offered from what is shown.
  const tickRead = useRef(tick);

  useEffect(() => {
    const controller = new AbortController();
    let settled = false;
    tickRead.current = tick;
    const beganAt = doubt.count();
    const sameLoader = lastLoad.current === load;
    lastLoad.current = load;
    setReading(true);
    // Data from another loader is never shown under this one.
    setState((current) => current.kind === "ready" && sameLoader ? current : { kind: "loading" }, load);
    const finish = (next: AutoRead<T>) => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      setState(next, load);
      setReading(false);
      setAnsweredRaise(beganAt);
      // Distrusting abandons the read in flight, so a read that settles
      // began after the doubt and ends it, whatever it found.
      setDoubtedHere(false);
    };
    const timer = setTimeout(() => { finish({ kind: "error" }); controller.abort(); }, timeoutMS);
    // The loader is called at once, so a read starts with the render that
    // asked for it. One that throws instead of rejecting fails the same way.
    let pending: Promise<T>;
    try { pending = load(controller.signal); } catch (error) { pending = Promise.reject(error); }
    pending.then((data) => finish({ kind: "ready", data }), () => finish({ kind: "error" }));
    const stop = () => {
      settled = true;
      clearTimeout(timer);
      controller.abort();
    };
    abandon.current = stop;
    return stop;
  }, [load, tick, request, timeoutMS, setState, doubt]);

  const reload = useCallback(() => {
    abandon.current();
    setReading(true);
    setRequest((value) => value + 1);
  }, []);
  const distrust = useCallback(() => {
    abandon.current();
    // At once, so an action's answer handled in the same moment is not shown.
    inDoubt.current = true;
    setDoubtedHere(true);
    setReading(true);
    setRequest((value) => value + 1);
  }, []);
  const show = useCallback((data: T) => {
    if (inDoubt.current) return;
    abandon.current();
    setReading(false);
    setState({ kind: "ready", data }, lastLoad.current);
  }, [setState]);

  // A doubt raised anywhere is this card's doubt too. It counts from the
  // render that sees it, before the effect below has asked for the new read.
  const raised = useSyncExternalStore(doubt.subscribe, doubt.count);
  const answered = useRef(raised);
  useEffect(() => {
    if (answered.current === raised) return;
    answered.current = raised;
    distrust();
  }, [raised, distrust]);

  const doubted = doubtedHere || answered.current !== raised;
  inDoubt.current = doubted;
  return { state, reading: reading || tickRead.current !== tick, doubted, reload, distrust, show, answeredRaise };
}

// Whether a connection to an external service is set up, as the capability
// list says. "unknown" when the list does not carry that capability.
export type ExternalConnection = "connected" | "not-connected" | "unknown";

export type AskedRead<T> = { kind: "idle" } | { kind: "loading" } | { kind: "error" } | { kind: "ready"; data: T; readAt: number };

export interface AskedReadResult<T> {
  state: AskedRead<T>;
  // A read is in flight. While it replaces an answer already shown, the state
  // stays "ready" and only this says so.
  reading: boolean;
  // Ask now. A read in flight is abandoned and its answer is not used.
  ask: () => void;
}

// useAskedRead is for a read that makes the controller contact another
// service, such as a connected router or resolver. Nothing is read until the
// user asks: not when the card appears, and not with the app's refresh. The
// answer lives only as long as the card is on screen: nothing is kept between
// visits, so an answer can never outlive the connection it was about.
//
// `connected` false means the capability list says there is no connection:
// a read in flight is abandoned and the answer shown is dropped.
export function useAskedRead<T>(load: (signal: AbortSignal) => Promise<T>, connected: boolean = true, timeoutMS: number = autoReadTimeoutMS): AskedReadResult<T> {
  const [state, setState] = useState<AskedRead<T>>({ kind: "idle" });
  const [reading, setReading] = useState(false);
  const abandon = useRef<() => void>(() => undefined);

  // Another loader's answer, or the answer about a connection that is gone,
  // is never shown, and a read is not left running for a card that has gone.
  useEffect(() => {
    abandon.current();
    setReading(false);
    setState({ kind: "idle" });
    return () => abandon.current();
  }, [load, connected]);

  const ask = useCallback(() => {
    abandon.current();
    const controller = new AbortController();
    let settled = false;
    const finish = (next: AskedRead<T>) => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      setState(next);
      setReading(false);
    };
    const timer = setTimeout(() => { finish({ kind: "error" }); controller.abort(); }, timeoutMS);
    abandon.current = () => { settled = true; clearTimeout(timer); controller.abort(); };
    setReading(true);
    setState((current) => current.kind === "ready" ? current : { kind: "loading" });
    let pending: Promise<T>;
    try { pending = load(controller.signal); } catch (error) { pending = Promise.reject(error); }
    pending.then((data) => finish({ kind: "ready", data, readAt: Date.now() }), () => finish({ kind: "error" }));
  }, [load, timeoutMS]);

  return { state, reading, ask };
}
