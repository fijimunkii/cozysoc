import { act, cleanup, render, screen } from "@testing-library/react";
import { useState } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { RefreshTick, useAutoRead } from "./auto-read";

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
