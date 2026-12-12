import {act,cleanup,fireEvent,render,screen} from "@testing-library/react";
import {afterEach,beforeEach,describe,expect,it,vi} from "vitest";
import {RefreshTick} from "../auto-read";
import {SetupRequestError} from "../setup/setup";
import {HTTPSCheckPanel} from "./HTTPSCheckPanel";
import {parseHTTPSReview,type HTTPSCheckClient,type HTTPSSelection} from "./https-check";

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

const start=new Date("2026-09-25T12:00:00Z");
const selection:HTTPSSelection={selection_id:`https-selection.${"a".repeat(32)}`,settings:{endpoint:"192.168.50.53:443",server_name:"private.example",request_target:"/check?test=1",family:"ipv4",method:"HEAD",expected_status:204,destination_policy:"exact-endpoint"}};
const second:HTTPSSelection={selection_id:`https-selection.${"c".repeat(32)}`,settings:{...selection.settings,endpoint:"192.168.50.54:443"}};
const request="HEAD /check?test=1 HTTP/1.1\r\nHost: private.example\r\n\r\n";
const policy={alpn:"http/1.1",trust_store:"system",client_authentication:false,http_version:"HTTP/1.1",min_tls_version:"TLS 1.2",max_tls_version:"TLS 1.3",verify_server_identity:true,fresh_connection:true,session_resumption:false,early_data:false,use_proxy:false,resolve_names:false,follow_redirects:false,read_response_body:false};
const budget={max_connections:1,max_requests:1,max_retries:0,max_request_bytes:new TextEncoder().encode(request).length,max_response_header_bytes:16384,max_transport_read_bytes:131072,max_transport_write_bytes:32768,max_transport_read_calls:512,max_transport_write_calls:64,connect_timeout_ms:2000,tls_handshake_timeout_ms:3000,response_header_timeout_ms:2000,total_timeout_ms:8000,max_concurrent_runs:1,min_run_interval_ms:60000};
const review=()=>parseHTTPSReview({review_id:"b".repeat(43),...selection,created_at:start.toISOString(),expires_at:new Date(start.getTime()+30000).toISOString(),source:"192.168.50.23",interface_name:"en0",interface_index:4,prefixes:["192.168.50.0/24"],outside_enrolled_prefixes:false,route_observed_at:start.toISOString(),route_fresh_until:new Date(start.getTime()+30000).toISOString(),policy,request_bytes:request,privacy:["Operator sees request","TLS name visible","Byte counts exclude IP overhead","Route is not guaranteed"],budget});
const blocked={outcome:"blocked" as const,run_id:"d".repeat(32),failure_code:"precondition_failed"};
const refusal=(code:string,status:number)=>new SetupRequestError(code,"private web message",status);
beforeEach(()=>{vi.useFakeTimers();vi.setSystemTime(start)});
afterEach(()=>{cleanup();vi.useRealTimers();vi.restoreAllMocks()});
// The panel reads the saved targets by itself when it appears; this lets that read settle.
async function settle(){await act(async()=>{await Promise.resolve()})}
async function press(name:string){await act(async()=>{fireEvent.click(screen.getByRole("button",{name}))})}
async function prepare(client:HTTPSCheckClient,onChanged?:()=>void){
 render(<HTTPSCheckPanel mode="live" client={client} loadSelections={async()=>[selection]} {...(onChanged?{onChanged}:{})}/>);
 await settle();await press("Review one-shot HTTPS check");
}
describe("HTTPS check consent panel",()=>{
 it("reads the saved targets by itself once and creates no review until asked",async()=>{
  const client={reviewHTTPS:vi.fn(async()=>review()),decideHTTPS:vi.fn(async()=>blocked)};
  const load=vi.fn(async()=>[selection,second]);
  render(<HTTPSCheckPanel mode="live" client={client} loadSelections={load}/>);
  expect(statusNotice().textContent).toBe("Reading saved HTTPS targets…");
  await settle();
  expect(load).toHaveBeenCalledTimes(1);
  expect(screen.queryByRole("button",{name:/load/i})).toBeNull();
  expect((screen.getByLabelText("Saved HTTPS target") as HTMLSelectElement).value).toBe(selection.selection_id);
  act(()=>{vi.advanceTimersByTime(120000);window.dispatchEvent(new Event("focus"))});
  expect(load).toHaveBeenCalledTimes(1);
  expect(client.reviewHTTPS).not.toHaveBeenCalled();expect(client.decideHTTPS).not.toHaveBeenCalled();
  expect(screen.getByText(/does not prove internet health, security or full network coverage/)).toBeTruthy();
  expect(screen.getByText("cozysoc controller checks set https on")).toBeTruthy();
 });
 it("reads the saved targets again with the app's refresh",async()=>{
  const client={reviewHTTPS:vi.fn(async()=>review()),decideHTTPS:vi.fn(async()=>blocked)};
  const load=vi.fn<()=>Promise<HTTPSSelection[]>>().mockResolvedValueOnce([selection]).mockResolvedValueOnce([second]);
  const panel=(tick:number)=><RefreshTick.Provider value={tick}><HTTPSCheckPanel mode="live" client={client} loadSelections={load}/></RefreshTick.Provider>;
  const {rerender}=render(panel(0));await settle();
  rerender(panel(1));await settle();
  expect(load).toHaveBeenCalledTimes(2);
  expect((screen.getByLabelText("Saved HTTPS target") as HTMLSelectElement).value).toBe(second.selection_id);
 });
 it("points to the saved-targets card instead of an empty choice when none is saved",async()=>{
  render(<HTTPSCheckPanel mode="live" client={{reviewHTTPS:vi.fn(),decideHTTPS:vi.fn()}} loadSelections={async()=>[]}/>);
  await settle();
  expect(screen.getByText(/No HTTPS target is saved for the enrolled network. Add one under “HTTPS check targets” first./)).toBeTruthy();
  expect(screen.queryByRole("combobox")).toBeNull();
  expect(screen.queryByRole("button",{name:"Review one-shot HTTPS check"})).toBeNull();
 });
 it("says plainly when the saved targets cannot be read and reads again only on request",async()=>{
  const load=vi.fn<()=>Promise<HTTPSSelection[]>>().mockRejectedValueOnce(refusal("check_unavailable",503)).mockResolvedValue([selection]);
  render(<HTTPSCheckPanel mode="live" client={{reviewHTTPS:vi.fn(),decideHTTPS:vi.fn()}} loadSelections={load}/>);
  await settle();
  expect(alertNotice().textContent).toContain("Saved HTTPS targets could not be read");
  expect(screen.queryByText(/private web message/)).toBeNull();
  await press("Try again");await settle();
  expect(load).toHaveBeenCalledTimes(2);
  expect(screen.queryByRole("alert")).toBeNull();
  expect(screen.getByRole("button",{name:"Review one-shot HTTPS check"})).toBeTruthy();
 });
 it("shows exact request, TLS policy, budget and privacy before approval",async()=>{
  const client={reviewHTTPS:vi.fn(async()=>review()),decideHTTPS:vi.fn(async()=>blocked)};
  const onChanged=vi.fn();
  await prepare(client,onChanged);expect(client.decideHTTPS).not.toHaveBeenCalled();
  expect(client.reviewHTTPS).toHaveBeenCalledExactlyOnceWith(selection.selection_id);
  expect(document.querySelector(".https-check-request code")?.textContent).toBe(JSON.stringify(request));
  expect(screen.getByText(/TLS 1.2–TLS 1.3/)).toBeTruthy();
  expect(screen.getByText(/131072 transport read bytes/)).toBeTruthy();
  expect(screen.getByText(/Operator sees request/)).toBeTruthy();
  await press("Approve one HTTPS check");
  expect(client.decideHTTPS).toHaveBeenCalledExactlyOnceWith("b".repeat(43),true);
  expect(screen.getByText(/Run reference:/)).toBeTruthy();
  expect(onChanged).toHaveBeenCalledTimes(1);
 });
 it("disables approval after expiry and allows decline",async()=>{
  const client={reviewHTTPS:vi.fn(async()=>review()),decideHTTPS:vi.fn(async()=>({outcome:"declined" as const}))};
  const onChanged=vi.fn();
  await prepare(client,onChanged);await act(async()=>{vi.advanceTimersByTime(30000)});
  expect((screen.getByRole("button",{name:"Approve one HTTPS check"}) as HTMLButtonElement).disabled).toBe(true);
  await press("Decline check");expect(client.decideHTTPS).toHaveBeenCalledExactlyOnceWith("b".repeat(43),false);
  expect(onChanged).not.toHaveBeenCalled();
 });
 it("disables approval when route evidence expires first",async()=>{
  const client={reviewHTTPS:vi.fn(async()=>({...review(),route_observed_at:new Date(start.getTime()-29000).toISOString(),route_fresh_until:new Date(start.getTime()+1000).toISOString()})),decideHTTPS:vi.fn(async()=>({outcome:"declined" as const}))};
  await prepare(client);await act(async()=>{vi.advanceTimersByTime(1000)});
  expect((screen.getByRole("button",{name:"Approve one HTTPS check"}) as HTMLButtonElement).disabled).toBe(true);
  expect(client.decideHTTPS).not.toHaveBeenCalled();
 });
 it("never retries an uncertain approval or exposes private errors",async()=>{
  const client={reviewHTTPS:vi.fn(async()=>review()),decideHTTPS:vi.fn(async()=>{throw new Error("private path")})};
  const onChanged=vi.fn();
  await prepare(client,onChanged);await press("Approve one HTTPS check");
  expect(alertNotice().textContent).toContain("HTTPS traffic may have been sent");expect(alertNotice().textContent).toContain("do not automatically retry");
  expect(screen.queryByText(/private path/)).toBeNull();expect(client.decideHTTPS).toHaveBeenCalledTimes(1);
  expect(onChanged).toHaveBeenCalledTimes(1);
 });
 it("names each reason a review is refused or an approved review did not run",async()=>{
  for(const [code,status,text] of [["review_pending",409,"An earlier review is still pending"],["review_unavailable",412,"route and source could not be verified"],["check_unavailable",503,"A review is unavailable right now"]] as const){
   const client={reviewHTTPS:vi.fn(async()=>{throw refusal(code,status)}),decideHTTPS:vi.fn()};
   await prepare(client);
   expect(alertNotice().textContent).toContain(text);expect(alertNotice().textContent).toContain("No check was approved.");
   expect(screen.queryByText(/private web message/)).toBeNull();expect(client.decideHTTPS).not.toHaveBeenCalled();
   cleanup();
  }
  for(const [code,status,text] of [["check_unavailable",503,"HTTPS checks may be turned off for this controller"],["cooldown",409,"less than a minute ago"],["review_expired",409,"expired or changed"],["precondition_failed",412,"no longer valid"]] as const){
   const client={reviewHTTPS:vi.fn(async()=>review()),decideHTTPS:vi.fn(async()=>{throw refusal(code,status)})};
   await prepare(client);await press("Approve one HTTPS check");
   expect(alertNotice().textContent).toContain(text);expect(alertNotice().textContent).toContain("No check was approved.");
   if(code==="check_unavailable")expect(alertNotice().textContent).toContain("cozysoc controller checks set https on");
   expect(client.decideHTTPS).toHaveBeenCalledTimes(1);
   cleanup();
  }
 });
 it("reads the saved targets again when the chosen one is gone",async()=>{
  const load=vi.fn<()=>Promise<HTTPSSelection[]>>().mockResolvedValueOnce([selection]).mockResolvedValue([second]);
  const client={reviewHTTPS:vi.fn(async()=>{throw refusal("invalid_selection",400)}),decideHTTPS:vi.fn()};
  render(<HTTPSCheckPanel mode="live" client={client} loadSelections={load}/>);
  await settle();await press("Review one-shot HTTPS check");await settle();
  expect(alertNotice().textContent).toContain("no longer available");
  expect(load).toHaveBeenCalledTimes(2);
  expect((screen.getByLabelText("Saved HTTPS target") as HTMLSelectElement).value).toBe(second.selection_id);
 });
 it("keeps demo inert and reads nothing in it",()=>{
  const load=vi.fn(async()=>[selection]);
  render(<HTTPSCheckPanel mode="demo" client={{reviewHTTPS:async()=>review(),decideHTTPS:async()=>({outcome:"declined"})}} loadSelections={load}/>);
  expect(screen.queryByRole("button")).toBeNull();expect(load).not.toHaveBeenCalled();
 });
});
