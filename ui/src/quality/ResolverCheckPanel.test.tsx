import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { RefreshTick } from "../auto-read";
import { SetupRequestError } from "../setup/setup";
import { ResolverCheckPanel } from "./ResolverCheckPanel";
import { ResolverSettingsPanel } from "./ResolverSettingsPanel";
import { resolverTargetsDoubt } from "./target-doubts";
import { parseResolverReview, type ResolverCheckClient, type ResolverSelection } from "./resolver-check";

// The notice read out assertively: the card's assertive live region when it
// holds an outcome, or an alert.
function alertNotice(): HTMLElement {
  const live = document.querySelector<HTMLElement>("[aria-live=assertive]");
  return live?.textContent ? live : screen.getByRole("alert");
}
// The notice read out politely: the card's polite live region when it holds
// an outcome, or a status.
function statusNotice(): HTMLElement {
  const live = document.querySelector<HTMLElement>("[aria-live=polite]");
  return live?.textContent ? live : screen.getByRole("status");
}


const start = new Date("2026-09-25T12:00:00Z");
const selection: ResolverSelection = { selection_id:`selection.${"a".repeat(32)}`, settings:{ endpoint:"192.168.50.53:53", name:"example.invalid.", family:"ipv4", transport:"udp", query_type:"A", expect:"answer", destination_scope:"enrolled-prefix" } };
const second: ResolverSelection = { selection_id:`selection.${"c".repeat(32)}`, settings:{ ...selection.settings, endpoint:"192.168.50.54:53" } };
const review=()=>parseResolverReview({ review_id:"b".repeat(43), ...selection, created_at:start.toISOString(), expires_at:new Date(start.getTime()+30000).toISOString(),
  source:"192.168.50.23",interface_name:"en0",interface_index:4,prefixes:["192.168.50.0/24"],outside_enrolled_prefixes:false,may_forward_upstream:true,
  budget:{max_send_calls:1,max_request_bytes:33,max_reply_bytes:512,max_received_datagrams:16,max_receive_calls:512,exchange_timeout_ms:2000,total_timeout_ms:5000,max_concurrent_runs:1,min_run_interval_ms:60000} });
const completed = { outcome:"failed" as const, run_id:"d".repeat(32), failure_code:"execution_failed" };
const refusal = (code: string, status: number) => new SetupRequestError(code, "private web message", status);
beforeEach(()=>{vi.useFakeTimers();vi.setSystemTime(start)});
afterEach(()=>{cleanup();vi.useRealTimers();vi.restoreAllMocks();resolverTargetsDoubt.settle()});
// The panel reads the saved targets by itself when it appears; this lets that read settle.
async function settle() { await act(async()=>{ await Promise.resolve(); }); }
async function press(name: string) { await act(async()=>{fireEvent.click(screen.getByRole("button",{name}))}); }
async function prepare(client: ResolverCheckClient, onChanged?: () => void) {
  render(<ResolverCheckPanel mode="live" client={client} loadSelections={async()=>[selection]} {...(onChanged ? { onChanged } : {})}/>);
  await settle();
  await press("Review one-shot DNS check");
}
describe("resolver check consent panel",()=>{
  it("does not let a review that answers after the saved targets came into doubt be approved",async()=>{
    let answerReview!: (value: ReturnType<typeof review>) => void;
    const client={reviewResolver:vi.fn(()=>new Promise<ReturnType<typeof review>>((resolve)=>{answerReview=resolve;})),decideResolver:vi.fn(async()=>completed)};
    const load=vi.fn<()=>Promise<ResolverSelection[]>>().mockResolvedValueOnce([selection]).mockResolvedValue([]);
    render(<ResolverCheckPanel mode="live" client={client} loadSelections={load}/>);
    await settle();
    fireEvent.click(screen.getByRole("button",{name:"Review one-shot DNS check"}));
    // A retirement elsewhere ends with an unknown outcome while the review is
    // being made, and the list read after it no longer has the target.
    await act(async()=>{resolverTargetsDoubt.raise();await Promise.resolve();});
    expect(load).toHaveBeenCalledTimes(2);
    await act(async()=>{answerReview(review());});
    const approve=screen.getByRole("button",{name:"Approve one DNS check"}) as HTMLButtonElement;
    expect(approve.disabled).toBe(true);
    fireEvent.click(approve);
    expect(client.decideResolver).not.toHaveBeenCalled();
    expect(screen.getByText(/the saved targets may have changed\. Approval is disabled/)).toBeTruthy();
  });
  it("offers nothing from its list, and cannot approve an open review, once a retirement in the targets card ends with an unknown outcome",async()=>{
    const client={reviewResolver:vi.fn(async()=>review()),decideResolver:vi.fn(async()=>completed)};
    let release!: (value: ResolverSelection[]) => void;
    const load=vi.fn<()=>Promise<ResolverSelection[]>>().mockResolvedValueOnce([selection]).mockImplementationOnce(()=>new Promise((resolve)=>{release=resolve;}));
    const settings={saveResolverSettings:vi.fn(async()=>selection),retireResolverSettings:vi.fn(async()=>{throw new Error("lost");})};
    render(<><ResolverSettingsPanel client={settings} loadSelections={async()=>[selection]}/><ResolverCheckPanel mode="live" client={client} loadSelections={load}/></>);
    await settle();
    await press("Review one-shot DNS check");
    const approve=()=>screen.getByRole("button",{name:"Approve one DNS check"}) as HTMLButtonElement;
    expect(approve().disabled).toBe(false);
    await act(async()=>{fireEvent.click(screen.getByRole("button",{name:/Review retirement/}))});
    await act(async()=>{fireEvent.click(screen.getByRole("button",{name:"Retire this DNS target"}))});
    // The check card distrusts its own copy at once and reads it again.
    expect(load).toHaveBeenCalledTimes(2);
    expect(approve().disabled).toBe(true);
    fireEvent.click(approve());
    expect(client.decideResolver).not.toHaveBeenCalled();
    expect(screen.getByText(/the saved targets may have changed\. Approval is disabled/)).toBeTruthy();
    // The read after it finds the target gone. The stale review stays unapprovable.
    await act(async()=>{release([]);});
    expect(approve().disabled).toBe(true);
    expect(client.decideResolver).not.toHaveBeenCalled();
  });

  it("reads the saved targets by itself once and creates no review until asked",async()=>{
    const client={reviewResolver:vi.fn(async()=>review()),decideResolver:vi.fn(async()=>completed)};
    const load=vi.fn(async()=>[selection, second]);
    render(<ResolverCheckPanel mode="live" client={client} loadSelections={load}/>);
    expect(statusNotice().textContent).toBe("Reading saved DNS targets…");
    await settle();
    expect(load).toHaveBeenCalledTimes(1);
    expect(screen.queryByRole("button",{name:/load/i})).toBeNull();
    expect((screen.getByLabelText("Saved DNS target") as HTMLSelectElement).value).toBe(selection.selection_id);
    act(()=>{vi.advanceTimersByTime(120000);window.dispatchEvent(new Event("focus"))});
    expect(load).toHaveBeenCalledTimes(1);
    expect(client.reviewResolver).not.toHaveBeenCalled();
    expect(client.decideResolver).not.toHaveBeenCalled();
    expect(screen.getByText(/does not prove internet health, security, or full network coverage/)).toBeTruthy();
    expect(screen.getByText("cozysoc controller checks set resolver on")).toBeTruthy();
  });
  it("reads the saved targets again with the app's refresh and keeps a choice that is still saved",async()=>{
    const client={reviewResolver:vi.fn(async()=>review()),decideResolver:vi.fn(async()=>completed)};
    const load=vi.fn<()=>Promise<ResolverSelection[]>>().mockResolvedValueOnce([selection, second]).mockResolvedValueOnce([second]).mockResolvedValueOnce([selection]);
    const panel=(tick:number)=><RefreshTick.Provider value={tick}><ResolverCheckPanel mode="live" client={client} loadSelections={load}/></RefreshTick.Provider>;
    const {rerender}=render(panel(0));
    await settle();
    fireEvent.change(screen.getByLabelText("Saved DNS target"),{target:{value:second.selection_id}});
    rerender(panel(1)); await settle();
    expect(load).toHaveBeenCalledTimes(2);
    expect((screen.getByLabelText("Saved DNS target") as HTMLSelectElement).value).toBe(second.selection_id);
    rerender(panel(2)); await settle();
    expect((screen.getByLabelText("Saved DNS target") as HTMLSelectElement).value).toBe(selection.selection_id);
    await press("Review one-shot DNS check");
    expect(client.reviewResolver).toHaveBeenCalledExactlyOnceWith(selection.selection_id);
  });
  it("points to the saved-targets card instead of an empty choice when none is saved",async()=>{
    render(<ResolverCheckPanel mode="live" client={{reviewResolver:vi.fn(),decideResolver:vi.fn()}} loadSelections={async()=>[]}/>);
    await settle();
    expect(screen.getByText(/No DNS target is saved for the enrolled network. Add one under “DNS check targets” first./)).toBeTruthy();
    expect(screen.queryByRole("combobox")).toBeNull();
    expect(screen.queryByRole("button",{name:"Review one-shot DNS check"})).toBeNull();
  });
  it("says plainly when the saved targets cannot be read and reads again only on request",async()=>{
    const load=vi.fn<()=>Promise<ResolverSelection[]>>().mockRejectedValueOnce(refusal("check_unavailable",503)).mockResolvedValue([selection]);
    render(<ResolverCheckPanel mode="live" client={{reviewResolver:vi.fn(),decideResolver:vi.fn()}} loadSelections={load}/>);
    await settle();
    expect(alertNotice().textContent).toContain("Saved DNS targets could not be read");
    expect(screen.queryByText(/private web message/)).toBeNull();
    expect(screen.queryByRole("button",{name:"Review one-shot DNS check"})).toBeNull();
    await press("Try again"); await settle();
    expect(load).toHaveBeenCalledTimes(2);
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.getByRole("button",{name:"Review one-shot DNS check"})).toBeTruthy();
  });
  it("shows the exact question, source, budget and forwarding caveat before separate approval",async()=>{
    const client={reviewResolver:vi.fn(async()=>review()),decideResolver:vi.fn(async()=>completed)};
    const onChanged=vi.fn();
    await prepare(client,onChanged);
    expect(client.reviewResolver).toHaveBeenCalledExactlyOnceWith(selection.selection_id);
    expect(client.decideResolver).not.toHaveBeenCalled();
    expect(screen.getByText(/A example.invalid.; expected answer/)).toBeTruthy();
    expect(screen.getByText(/192.168.50.23 via en0/)).toBeTruthy();
    expect(screen.getByText(/may forward this exact query upstream/)).toBeTruthy();
    expect(screen.getByText(/At most 1 UDP DNS question/)).toBeTruthy();
    expect(onChanged).not.toHaveBeenCalled();
    await press("Approve one DNS check");
    expect(client.decideResolver).toHaveBeenCalledExactlyOnceWith("b".repeat(43),true);
    expect(screen.getByText(/Run reference:/)).toBeTruthy();
    expect(onChanged).toHaveBeenCalledTimes(1);
  });
  it("disables stale approval and allows a decline",async()=>{
    const client={reviewResolver:vi.fn(async()=>review()),decideResolver:vi.fn(async()=>({outcome:"declined" as const}))};
    const onChanged=vi.fn();
    await prepare(client,onChanged);
    await act(async()=>{vi.advanceTimersByTime(30000)});
    expect((screen.getByRole("button",{name:"Approve one DNS check"}) as HTMLButtonElement).disabled).toBe(true);
    await press("Decline check");
    expect(client.decideResolver).toHaveBeenCalledExactlyOnceWith("b".repeat(43),false);
    expect(screen.getByText("Check declined. No DNS question was approved.")).toBeTruthy();
    expect(onChanged).not.toHaveBeenCalled();
  });
  it("never retries an uncertain approval or exposes private errors",async()=>{
    const client={reviewResolver:vi.fn(async()=>review()),decideResolver:vi.fn(async()=>{throw new Error("private path")})};
    const onChanged=vi.fn();
    await prepare(client,onChanged);
    await press("Approve one DNS check");
    expect(alertNotice().textContent).toContain("DNS traffic may have been sent");
    expect(alertNotice().textContent).toContain("do not automatically retry");
    expect(screen.queryByText(/private path/)).toBeNull();
    expect(client.decideResolver).toHaveBeenCalledTimes(1);
    expect(onChanged).toHaveBeenCalledTimes(1);
  });
  it("treats an unrecognized answer after approval as unknown, not as unavailable",async()=>{
    const client={reviewResolver:vi.fn(async()=>review()),decideResolver:vi.fn(async()=>{throw refusal("outcome_unknown",503)})};
    await prepare(client);
    await press("Approve one DNS check");
    expect(alertNotice().textContent).toContain("DNS traffic may have been sent");
  });
  it("names each reason a review is refused, without the web service's own text",async()=>{
    for (const [code,status,text] of [
      ["review_pending",409,"An earlier review is still pending"],
      ["review_unavailable",412,"route and source could not be verified"],
      ["check_unavailable",503,"A review is unavailable right now"],
      ["web_session_required",401,"browser session expired"],
      ["controller_unavailable",0,"web service could not be reached"],
    ] as const) {
      const client={reviewResolver:vi.fn(async()=>{throw refusal(code,status)}),decideResolver:vi.fn()};
      await prepare(client);
      expect(alertNotice().textContent).toContain(text);
      expect(alertNotice().textContent).toContain("No check was approved.");
      expect(screen.queryByText(/private web message/)).toBeNull();
      expect(client.decideResolver).not.toHaveBeenCalled();
      cleanup();
    }
  });
  it("reads the saved targets again when the chosen one is gone",async()=>{
    const load=vi.fn<()=>Promise<ResolverSelection[]>>().mockResolvedValueOnce([selection]).mockResolvedValue([second]);
    const client={reviewResolver:vi.fn(async()=>{throw refusal("invalid_selection",400)}),decideResolver:vi.fn()};
    render(<ResolverCheckPanel mode="live" client={client} loadSelections={load}/>);
    await settle();
    await press("Review one-shot DNS check"); await settle();
    expect(alertNotice().textContent).toContain("no longer available");
    expect(load).toHaveBeenCalledTimes(2);
    expect((screen.getByLabelText("Saved DNS target") as HTMLSelectElement).value).toBe(second.selection_id);
  });
  it("names each reason an approved review did not run, including checks that may be turned off",async()=>{
    for (const [code,status,text] of [
      ["check_unavailable",503,"DNS checks may be turned off for this controller"],
      ["cooldown",409,"less than a minute ago"],
      ["busy",409,"Another check is running"],
      ["review_expired",409,"expired or changed before the decision reached the controller"],
      ["review_changed",409,"expired or changed before the decision reached the controller"],
      ["precondition_failed",412,"no longer valid"],
    ] as const) {
      const client={reviewResolver:vi.fn(async()=>review()),decideResolver:vi.fn(async()=>{throw refusal(code,status)})};
      const onChanged=vi.fn();
      await prepare(client,onChanged);
      await press("Approve one DNS check");
      expect(alertNotice().textContent).toContain(text);
      expect(alertNotice().textContent).toContain("No check was approved.");
      if (code==="check_unavailable") expect(alertNotice().textContent).toContain("cozysoc controller checks set resolver on");
      expect(screen.queryByText(/private web message/)).toBeNull();
      expect(client.decideResolver).toHaveBeenCalledTimes(1);
      expect(onChanged).not.toHaveBeenCalled();
      cleanup();
    }
  });
  it("keeps demo inert and reads nothing in it",()=>{
    const load=vi.fn(async()=>[selection]);
    render(<ResolverCheckPanel mode="demo" client={{reviewResolver:async()=>review(),decideResolver:async()=>({outcome:"declined"})}} loadSelections={load}/>);
    expect(screen.queryByRole("button")).toBeNull();
    expect(load).not.toHaveBeenCalled();
  });
});
