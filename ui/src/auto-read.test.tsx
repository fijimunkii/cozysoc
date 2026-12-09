import { act, cleanup, render, screen } from "@testing-library/react";
import { useState } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { RefreshTick, createDoubt, useAutoRead, useAskedRead } from "./auto-read";

type Loader = (signal: AbortSignal) => Promise<string>;
let controls: { reload: () => void; show: (data: string) => void; setTick: (value: number) => void; setLoad: (load: Loader) => void };

function Probe({ load }: { load: Loader }) {
  const { state, reading, reload, show } = useAutoRead(load);
  controls.reload = reload; controls.show = show;
  return <p data-testid="probe">{state.kind === "ready" ? state.data : state.kind}{reading ? " (reading)" : ""}</p>;
}
function Host({ initial }: { initial: Loader }) {
  const [tick, setTick] = useState(0);
  const [load, setLoad] = useState<Loader>(() => initial);
  controls.setTick = setTick; controls.setLoad = (next) => setLoad(() => next);
  return <RefreshTick.Provider value={tick}><Probe load={load} /></RefreshTick.Provider>;
}
const text = () => screen.getByTestId("probe").textContent;
const flush = () => act(async () => { await Promise.resolve(); });
function deferred() {
  let resolve!: (value: string) => void, reject!: (error: Error) => void;
  const promise = new Promise<string>((res, rej) => { resolve = res; reject = rej; });
  return { promise, resolve, reject };
}

beforeEach(() => { vi.useFakeTimers(); controls = {} as typeof controls; });
afterEach(() => { cleanup(); vi.useRealTimers(); });

describe("useAutoRead", () => {
  it("reads when the panel appears, without a click", async () => {
    const load = vi.fn(async () => "first");
    render(<Host initial={load} />);
    expect(text()).toBe("loading (reading)");
    await flush();
    expect(text()).toBe("first");
    expect(load).toHaveBeenCalledTimes(1);
  });

  it("reads again when the app refreshes and keeps the shown data meanwhile", async () => {
    const second = deferred();
    const load = vi.fn<Loader>().mockResolvedValueOnce("first").mockReturnValueOnce(second.promise);
    render(<Host initial={load} />);
    await flush();
    act(() => controls.setTick(1));
    expect(text()).toBe("first (reading)");
    await act(async () => { second.resolve("second"); });
    expect(text()).toBe("second");
  });

  it("counts as reading from the very render that sees the app's refresh, before the read has started", async () => {
    const load = vi.fn<Loader>().mockResolvedValueOnce("first").mockReturnValueOnce(new Promise(() => undefined));
    const seen: string[] = [];
    function Recorder({ tick }: { tick: number }) {
      const { state, reading } = useAutoRead(load);
      seen.push(`${tick}:${state.kind === "ready" ? state.data : state.kind}:${reading ? "reading" : "idle"}`);
      return null;
    }
    const tree = (tick: number) => <RefreshTick.Provider value={tick}><Recorder tick={tick} /></RefreshTick.Provider>;
    const { rerender } = render(tree(0));
    await flush();
    expect(seen[seen.length - 1]).toBe("0:first:idle");
    rerender(tree(1));
    // No render under the new refresh ever shows the old data as settled.
    expect(seen.filter((entry) => entry.startsWith("1:"))).not.toContain("1:first:idle");
    expect(seen[seen.length - 1]).toBe("1:first:reading");
  });

  it("does not read on its own between refreshes", async () => {
    const load = vi.fn(async () => "first");
    render(<Host initial={load} />);
    await flush();
    act(() => { vi.advanceTimersByTime(600_000); window.dispatchEvent(new Event("focus")); });
    expect(load).toHaveBeenCalledTimes(1);
  });

  it("replaces shown data with an error when a later read fails", async () => {
    const load = vi.fn<Loader>().mockResolvedValueOnce("first").mockRejectedValueOnce(new Error("gone"));
    render(<Host initial={load} />);
    await flush();
    act(() => controls.reload());
    await flush();
    expect(text()).toBe("error");
  });

  it("fails a read that does not answer in time, aborts it and ignores a late answer", async () => {
    const slow = deferred();
    let signal: AbortSignal | undefined;
    render(<Host initial={(s) => { signal = s; return slow.promise; }} />);
    await flush();
    act(() => { vi.advanceTimersByTime(6000); });
    expect(text()).toBe("error");
    expect(signal?.aborted).toBe(true);
    await act(async () => { slow.resolve("late"); });
    expect(text()).toBe("error");
  });

  it("uses only the newest read when one supersedes another", async () => {
    const first = deferred(), second = deferred();
    const load = vi.fn<Loader>().mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise);
    render(<Host initial={load} />);
    await flush();
    act(() => controls.reload());
    await act(async () => { first.resolve("stale"); });
    expect(text()).toBe("loading (reading)");
    await act(async () => { second.resolve("fresh"); });
    expect(text()).toBe("fresh");
  });

  it("abandons the read in flight the moment another is asked for, before the new one starts", async () => {
    const first = deferred(), second = deferred();
    const load = vi.fn<Loader>().mockResolvedValueOnce("shown").mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise);
    const seen: (string | null)[] = [];
    function Recorder() {
      const { state, reload } = useAutoRead(load);
      controls.reload = reload;
      seen.push(state.kind === "ready" ? state.data : state.kind);
      return null;
    }
    render(<Recorder />);
    await flush();
    act(() => controls.reload());
    // The older read answers after the new one was asked for but before the
    // page has started it. Its answer must not be shown, even for a moment.
    await act(async () => { controls.reload(); first.resolve("older"); await Promise.resolve(); await Promise.resolve(); });
    await act(async () => { second.resolve("newest"); });
    expect(seen).not.toContain("older");
    expect(seen[seen.length - 1]).toBe("newest");
  });

  it("is in doubt from the moment it is distrusted until a read that began afterwards settles", async () => {
    let distrust!: () => void;
    const before = deferred(), after = deferred();
    const load = vi.fn<Loader>().mockResolvedValueOnce("first").mockReturnValueOnce(before.promise).mockReturnValueOnce(after.promise);
    const seen: string[] = [];
    function Card() {
      const { state, doubted, reload, distrust: d } = useAutoRead(load);
      controls.reload = reload; distrust = d;
      seen.push(`${state.kind === "ready" ? state.data : state.kind}${doubted ? "?" : ""}`);
      return <p data-testid="probe">{state.kind === "ready" ? state.data : state.kind}{doubted ? " (doubted)" : ""}</p>;
    }
    render(<Card />);
    await flush();
    expect(text()).toBe("first");
    // A read is in flight when a change ends with an unknown outcome, and it
    // answers in the same moment. Its answer is from before the change.
    act(() => controls.reload());
    await act(async () => { before.resolve("before the change"); distrust(); await Promise.resolve(); await Promise.resolve(); });
    expect(text()).toContain("(doubted)");
    expect(seen.some((entry) => entry === "before the change")).toBe(false);
    await act(async () => { after.resolve("after the change"); });
    expect(text()).toBe("after the change");
  });

  it("ends the doubt when the read after it fails, but not when an action's own answer is offered meanwhile", async () => {
    let distrust!: () => void;
    const load = vi.fn<Loader>().mockResolvedValueOnce("first").mockRejectedValueOnce(new Error("gone")).mockReturnValue(new Promise(() => undefined));
    function Card() {
      const { state, doubted, distrust: d, show } = useAutoRead(load);
      distrust = d; controls.show = show;
      return <p data-testid="probe">{state.kind === "ready" ? state.data : state.kind}{doubted ? " (doubted)" : ""}</p>;
    }
    render(<Card />);
    await flush();
    act(() => distrust());
    expect(text()).toBe("first (doubted)");
    await flush();
    expect(text()).toBe("error");
    act(() => distrust());
    expect(text()).toContain("(doubted)");
    // Another action's answer says nothing about the change in doubt: the
    // read after that change still has to settle.
    act(() => controls.show("from action"));
    expect(text()).toContain("(doubted)");
    expect(text()).not.toContain("from action");
    expect(load).toHaveBeenCalledTimes(3);
  });

  it("never shows a read under a loader other than the one that made it", async () => {
    const late = deferred();
    const first: Loader = () => late.promise;
    const second: Loader = () => new Promise(() => undefined);
    render(<Host initial={first} />);
    // The first loader's read settles in the same moment the loader changes.
    await act(async () => { late.resolve("from the first loader"); controls.setLoad(second); await Promise.resolve(); });
    expect(text()).toBe("loading (reading)");
  });

  it("shares a doubt between cards: raising it puts each in doubt at once and makes each read again", async () => {
    const doubt = createDoubt();
    const answers = { a: [deferred(), deferred()], b: [deferred(), deferred()] };
    const loads = { a: vi.fn<Loader>().mockReturnValueOnce(answers.a[0]!.promise).mockReturnValueOnce(answers.a[1]!.promise), b: vi.fn<Loader>().mockReturnValueOnce(answers.b[0]!.promise).mockReturnValueOnce(answers.b[1]!.promise) };
    function Card({ name }: { name: "a" | "b" }) {
      const { state, doubted } = useAutoRead(loads[name], { doubt });
      return <p data-testid={name}>{state.kind === "ready" ? state.data : state.kind}{doubted ? " (doubted)" : ""}</p>;
    }
    const shown = (name: string) => screen.getByTestId(name).textContent;
    render(<><Card name="a" /><Card name="b" /></>);
    await act(async () => { answers.a[0]!.resolve("a1"); answers.b[0]!.resolve("b1"); });
    expect([shown("a"), shown("b")]).toEqual(["a1", "b1"]);
    act(() => doubt.raise());
    expect([shown("a"), shown("b")]).toEqual(["a1 (doubted)", "b1 (doubted)"]);
    expect(loads.a).toHaveBeenCalledTimes(2);
    expect(loads.b).toHaveBeenCalledTimes(2);
    await act(async () => { answers.a[1]!.resolve("a2"); });
    expect([shown("a"), shown("b")]).toEqual(["a2", "b1 (doubted)"]);
    await act(async () => { answers.b[1]!.resolve("b2"); });
    expect(shown("b")).toBe("b2");
    // A card that appears after the doubt was raised reads afresh and is not in doubt.
    const late = vi.fn<Loader>().mockResolvedValue("late");
    function Late() { const { state, doubted } = useAutoRead(late, { doubt }); return <p data-testid="late">{state.kind === "ready" ? state.data : state.kind}{doubted ? " (doubted)" : ""}</p>; }
    render(<Late />);
    await flush();
    expect(shown("late")).toBe("late");
    expect(late).toHaveBeenCalledTimes(1);
  });

  it("never shows one loader's data under another", async () => {
    const next = deferred();
    render(<Host initial={async () => "first"} />);
    await flush();
    act(() => controls.setLoad(() => next.promise));
    expect(text()).toBe("loading (reading)");
    await act(async () => { next.resolve("other"); });
    expect(text()).toBe("other");
  });

  it("shows an action's result and drops a read that started before it", async () => {
    const pending = deferred();
    const load = vi.fn<Loader>().mockResolvedValueOnce("first").mockReturnValueOnce(pending.promise);
    render(<Host initial={load} />);
    await flush();
    act(() => controls.reload());
    act(() => controls.show("from action"));
    expect(text()).toBe("from action");
    await act(async () => { pending.resolve("older read"); });
    expect(text()).toBe("from action");
  });

  it("stops a read when the panel goes away", async () => {
    let signal: AbortSignal | undefined;
    const { unmount } = render(<Host initial={(s) => { signal = s; return new Promise<string>(() => undefined); }} />);
    await flush();
    unmount();
    expect(signal?.aborted).toBe(true);
  });
});

describe("createDoubt", () => {
  it("is settled only by a read that began after its latest raise", () => {
    const doubt = createDoubt();
    expect(doubt.pending()).toBe(false);
    doubt.raise();
    const firstReadBeganAt = doubt.count();
    // A second change becomes uncertain before the first reread is settled.
    doubt.raise();
    doubt.settle(firstReadBeganAt);
    expect(doubt.pending()).toBe(true);
    doubt.settle(doubt.count());
    expect(doubt.pending()).toBe(false);
  });

  it("tells its subscribers when it is raised and when it is settled, and no longer after they leave", () => {
    const doubt = createDoubt();
    const heard = vi.fn();
    const leave = doubt.subscribe(heard);
    doubt.raise();
    doubt.settle();
    doubt.settle();
    expect(heard).toHaveBeenCalledTimes(2);
    leave();
    doubt.raise();
    expect(heard).toHaveBeenCalledTimes(2);
  });
});

describe("useAskedRead", () => {
  type Status = { connected: boolean; version: string };
  let ask: () => void;
  function Card({ load, connected = true }: { load: (signal: AbortSignal) => Promise<Status>; connected?: boolean }) {
    const { state, reading, ask: asked } = useAskedRead(load, connected);
    ask = asked;
    return <p data-testid="card">{state.kind === "ready" ? `${state.data.connected ? state.data.version : "not connected"} @${state.readAt}` : state.kind}{reading ? " (reading)" : ""}</p>;
  }
  const card = () => screen.getByTestId("card").textContent;
  const mount = (load: (signal: AbortSignal) => Promise<Status>, tick = 0) => render(<RefreshTick.Provider value={tick}><Card load={load} /></RefreshTick.Provider>);

  it("contacts nothing when the card appears or the page refreshes, only when asked", async () => {
    vi.setSystemTime(new Date("2026-09-10T12:00:00Z"));
    const load = vi.fn(async (): Promise<Status> => ({ connected: true, version: "v1" }));
    const view = mount(load);
    await flush();
    view.rerender(<RefreshTick.Provider value={1}><Card load={load} /></RefreshTick.Provider>);
    act(() => { vi.advanceTimersByTime(3_600_000); });
    await flush();
    expect(load).not.toHaveBeenCalled();
    expect(card()).toBe("idle");
    act(() => ask());
    expect(card()).toBe("loading (reading)");
    await flush();
    expect(load).toHaveBeenCalledTimes(1);
    expect(card()).toBe(`v1 @${Date.now()}`);
    // Asking again keeps the answer on screen while the new one is read.
    act(() => ask());
    expect(card()).toContain("v1");
    expect(card()).toContain("(reading)");
  });

  it("keeps nothing between visits: a card that comes back has to be asked again", async () => {
    const load = vi.fn(async (): Promise<Status> => ({ connected: true, version: "v1" }));
    const first = mount(load);
    act(() => ask());
    await flush();
    expect(card()).toContain("v1");
    first.unmount();
    mount(load);
    await flush();
    expect(card()).toBe("idle");
    expect(load).toHaveBeenCalledTimes(1);
  });

  it("drops the answer, and a read in flight, when the connection goes away or the loader changes", async () => {
    const hang = deferred() as unknown as { promise: Promise<Status>; resolve: (value: Status) => void };
    let signal: AbortSignal | undefined;
    const load = vi.fn<(signal: AbortSignal) => Promise<Status>>().mockResolvedValueOnce({ connected: true, version: "v1" }).mockImplementationOnce((s) => { signal = s; return hang.promise; });
    const view = render(<Card load={load} />);
    act(() => ask());
    await flush();
    expect(card()).toContain("v1");
    act(() => ask());
    view.rerender(<Card load={load} connected={false} />);
    expect(card()).toBe("idle");
    expect(signal?.aborted).toBe(true);
    await act(async () => { hang.resolve({ connected: true, version: "late" }); });
    expect(card()).toBe("idle");
    // Connected again, perhaps to another service: nothing of the old answer returns.
    view.rerender(<Card load={load} />);
    expect(card()).toBe("idle");
    // A read in flight for one loader is not shown under another.
    const slow = deferred() as unknown as { promise: Promise<Status>; resolve: (value: Status) => void };
    const pending = vi.fn(() => slow.promise);
    view.rerender(<Card load={pending} />);
    act(() => ask());
    const other = vi.fn(async (): Promise<Status> => ({ connected: true, version: "other" }));
    view.rerender(<Card load={other} />);
    await act(async () => { slow.resolve({ connected: true, version: "from the old loader" }); });
    expect(card()).toBe("idle");
  });

  it("fails a read that does not answer in time or is refused, without keeping anything", async () => {
    let signal: AbortSignal | undefined;
    const load = vi.fn<(signal: AbortSignal) => Promise<Status>>().mockRejectedValueOnce(new Error("gone")).mockImplementationOnce((s) => { signal = s; return new Promise(() => undefined); });
    mount(load);
    act(() => ask());
    await flush();
    expect(card()).toBe("error");
    act(() => ask());
    act(() => { vi.advanceTimersByTime(6000); });
    expect(card()).toBe("error");
    expect(signal?.aborted).toBe(true);
  });

  it("uses only the newest answer when one read supersedes another", async () => {
    const first = deferred() as unknown as { promise: Promise<Status>; resolve: (value: Status) => void };
    const load = vi.fn<(signal: AbortSignal) => Promise<Status>>().mockReturnValueOnce(first.promise).mockResolvedValueOnce({ connected: true, version: "v2" });
    mount(load);
    act(() => ask());
    act(() => ask());
    await flush();
    expect(card()).toContain("v2");
    await act(async () => { first.resolve({ connected: true, version: "v1" }); });
    expect(card()).toContain("v2");
  });
});
