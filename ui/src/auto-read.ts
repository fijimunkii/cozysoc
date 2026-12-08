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
  // Read again now. A read in flight is abandoned and its answer is not used.
  reload: () => void;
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

  const reload = useCallback(() => setRequest((value) => value + 1), []);
  const show = useCallback((data: T) => {
    abandon.current();
    setReading(false);
    setState({ kind: "ready", data });
  }, []);
  return { state, reading, reload, show };
}
