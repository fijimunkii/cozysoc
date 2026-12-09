import { createContext, useCallback, useContext, useEffect, useRef, useState } from "react";

// The app raises this each time its own live read succeeds. Every mounted
// panel that reads through useAutoRead reads again with it, so the page's one
// refresh control and its one-minute refresh cover every panel on screen.
export const RefreshTick = createContext(0);

export type AutoRead<T> = { kind: "loading" } | { kind: "error" } | { kind: "ready"; data: T };

export interface AutoReadResult<T> {
  state: AutoRead<T>;
  // A read is in flight. While a later read replaces data already shown, the
  // state stays "ready" and only this says so.
  reading: boolean;
  // Read again now. A read in flight is abandoned at once, before the new one
  // starts, so its answer cannot arrive in between and be shown.
  reload: () => void;
  // Change the data shown, if any is, without touching a read in flight. For
  // marking a row after an action; a later read still has the last word.
  update: (change: (data: T) => T) => void;
  // Show data that an action of the panel's own just returned. A read in
  // flight is abandoned, so an answer from before the action cannot replace it.
  show: (data: T) => void;
}

export const autoReadTimeoutMS = 6000;

// useAutoRead reads once when the panel appears and again whenever the app
// refreshes, the loader changes, or the panel asks. These are reads of what
// the local controller has stored: none of them sends network traffic or
// renews an approval, which is why they need no click.
//
// A failed or timed-out read replaces whatever was shown: an answer the
// controller no longer confirms is not left on screen as if it were current.
export function useAutoRead<T>(load: (signal: AbortSignal) => Promise<T>, timeoutMS: number = autoReadTimeoutMS): AutoReadResult<T> {
  const tick = useContext(RefreshTick);
  const [state, setState] = useState<AutoRead<T>>({ kind: "loading" });
  const [reading, setReading] = useState(true);
  const [request, setRequest] = useState(0);
  const lastLoad = useRef(load);
  const abandon = useRef<() => void>(() => undefined);

  useEffect(() => {
    const controller = new AbortController();
    let settled = false;
    const sameLoader = lastLoad.current === load;
    lastLoad.current = load;
    setReading(true);
    // Data from another loader is never shown under this one.
    setState((current) => current.kind === "ready" && sameLoader ? current : { kind: "loading" });
    const finish = (next: AutoRead<T>) => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      setState(next);
      setReading(false);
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
  }, [load, tick, request, timeoutMS]);

  const reload = useCallback(() => {
    abandon.current();
    setReading(true);
    setRequest((value) => value + 1);
  }, []);
  const update = useCallback((change: (data: T) => T) => {
    setState((current) => current.kind === "ready" ? { kind: "ready", data: change(current.data) } : current);
  }, []);
  const show = useCallback((data: T) => {
    abandon.current();
    setReading(false);
    setState({ kind: "ready", data });
  }, []);
  return { state, reading, reload, show, update };
}

// The last answer of each asked-for loader and when it arrived, kept for the
// life of the page so it outlives the card that asked.
const askedAnswers = new WeakMap<object, { at: number; data: unknown }>();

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
// last answer is remembered for the life of the page and shown again, with
// the time it was read, when the card comes back. Only an answer for which
// `contacted` is true is remembered: one the controller gave without
// contacting anything must not hide a connection made a moment later.
export function useAskedRead<T>(load: (signal: AbortSignal) => Promise<T>, contacted: (data: T) => boolean, timeoutMS: number = autoReadTimeoutMS): AskedReadResult<T> {
  const remembered = (): AskedRead<T> => {
    const kept = askedAnswers.get(load) as { at: number; data: T } | undefined;
    return kept === undefined ? { kind: "idle" } : { kind: "ready", data: kept.data, readAt: kept.at };
  };
  const [state, setState] = useState<AskedRead<T>>(remembered);
  const [reading, setReading] = useState(false);
  const abandon = useRef<() => void>(() => undefined);
  // Read through a ref, so a caller that passes a new function on every
  // render changes nothing here.
  const keep = useRef(contacted);
  keep.current = contacted;
  const lastLoad = useRef(load);

  // Another loader's answer is never shown under this one, and a read is not
  // left running for a card that has gone.
  useEffect(() => {
    if (lastLoad.current !== load) {
      lastLoad.current = load;
      abandon.current();
      setReading(false);
      setState(remembered());
    }
    return () => abandon.current();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [load]);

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
    const timer = setTimeout(() => { askedAnswers.delete(load); finish({ kind: "error" }); controller.abort(); }, timeoutMS);
    abandon.current = () => { settled = true; clearTimeout(timer); controller.abort(); };
    setReading(true);
    setState((current) => current.kind === "ready" ? current : { kind: "loading" });
    let pending: Promise<T>;
    try { pending = load(controller.signal); } catch (error) { pending = Promise.reject(error); }
    // An abandoned read changes nothing that is remembered: its answer may be
    // older than the one a later read already stored.
    pending.then((data) => {
      if (settled) return;
      const at = Date.now();
      if (keep.current(data)) askedAnswers.set(load, { at, data });
      else askedAnswers.delete(load);
      finish({ kind: "ready", data, readAt: at });
    }, () => {
      if (settled) return;
      // An answer the service no longer confirms is not shown again later.
      askedAnswers.delete(load);
      finish({ kind: "error" });
    });
  }, [load, timeoutMS]);

  return { state, reading, ask };
}
