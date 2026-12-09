import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { RefreshTick } from "../auto-read";
import { SetupRequestError } from "../setup/setup";
import { ResolverSettingsPanel } from "./ResolverSettingsPanel";
import { HTTPSSettingsPanel } from "./HTTPSSettingsPanel";
import { httpsTargetsDoubt, resolverTargetsDoubt } from "./target-doubts";
import type { ResolverSelection } from "./resolver-check";
import type { HTTPSSelection } from "./https-check";

// A doubt left unsettled by one test must not lock the next one's card.
afterEach(() => { cleanup(); vi.restoreAllMocks(); resolverTargetsDoubt.settle(); httpsTargetsDoubt.settle(); });

const resolver: ResolverSelection = { selection_id: `selection.${"a".repeat(32)}`, settings: {
  endpoint: "192.168.50.53:53", name: "example.invalid.", family: "ipv4", transport: "udp", query_type: "A", expect: "answer", destination_scope: "exact-endpoint",
} };
const otherResolver: ResolverSelection = { selection_id: `selection.${"c".repeat(32)}`, settings: { ...resolver.settings, endpoint: "192.168.50.54:53" } };
const https: HTTPSSelection = { selection_id: `https-selection.${"b".repeat(32)}`, settings: {
  endpoint: "192.168.50.53:443", server_name: "private.example", request_target: "/check", family: "ipv4", method: "HEAD", expected_status: 204, destination_policy: "exact-endpoint",
} };
const resolverLabel = "192.168.50.53:53 · A example.invalid.";
const httpsLabel = "HEAD private.example/check via 192.168.50.53:443";
const resolverClient = () => ({ saveResolverSettings: vi.fn(async () => resolver), retireResolverSettings: vi.fn(async () => {}) });

// The panels read by themselves when they appear; this lets that read settle.
async function settle() { await act(async () => { await Promise.resolve(); }); }
async function press(name: string | RegExp) { await act(async () => { fireEvent.click(screen.getByRole("button", { name })); }); }
const saveButton = (noun: string) => screen.getByRole("button", { name: `Save ${noun} target` }) as HTMLButtonElement;
async function submitForm() { await act(async () => { fireEvent.submit(document.querySelector("details.saved-target-add form")!); }); }
const addForm = () => document.querySelector("details.saved-target-add") as HTMLDetailsElement;

function fillResolver() {
  fireEvent.change(screen.getByRole("textbox", { name: "Numeric resolver IP and port 53" }), { target: { value: resolver.settings.endpoint } });
  fireEvent.change(screen.getByRole("textbox", { name: "Fully qualified query name" }), { target: { value: resolver.settings.name } });
  fireEvent.change(screen.getByLabelText("Address family"), { target: { value: "ipv4" } });
  fireEvent.change(screen.getByLabelText("Transport"), { target: { value: "udp" } });
  fireEvent.change(screen.getByLabelText("Query type"), { target: { value: "A" } });
  fireEvent.change(screen.getByLabelText("Expected answer"), { target: { value: "answer" } });
  fireEvent.change(screen.getByLabelText("Destination policy"), { target: { value: "exact-endpoint" } });
}

function fillHTTPS(status = "204") {
  fireEvent.change(screen.getByRole("textbox", { name: "Numeric server IP and port 443" }), { target: { value: https.settings.endpoint } });
  fireEvent.change(screen.getByRole("textbox", { name: "TLS server name and HTTP Host" }), { target: { value: https.settings.server_name } });
  fireEvent.change(screen.getByRole("textbox", { name: "Exact path and optional query" }), { target: { value: https.settings.request_target } });
  fireEvent.change(screen.getByLabelText("Address family"), { target: { value: "ipv4" } });
  fireEvent.change(screen.getByLabelText("HTTP method"), { target: { value: "HEAD" } });
  fireEvent.change(screen.getByRole("spinbutton", { name: "Expected final HTTP status" }), { target: { value: status } });
  fireEvent.change(screen.getByLabelText("Destination policy"), { target: { value: "exact-endpoint" } });
}

describe("browser saved-target settings", () => {
  it("reads the saved DNS targets by itself once and folds the form away when one is saved", async () => {
    const load = vi.fn(async () => [resolver]);
    const client = resolverClient();
    render(<ResolverSettingsPanel client={client} loadSelections={load} />);
    expect(screen.getByRole("status").textContent).toBe("Reading saved DNS targets…");
    await settle();
    expect(load).toHaveBeenCalledTimes(1);
    expect(screen.getByRole("list", { name: "Saved DNS targets" }).textContent).toContain(resolverLabel);
    expect(screen.queryByRole("button", { name: /load/i })).toBeNull();
    expect(addForm().open).toBe(false);
    expect(screen.getByText(/It sends no DNS traffic and grants no check approval/)).toBeTruthy();
    expect(client.saveResolverSettings).not.toHaveBeenCalled();
  });

  it("keeps the form folded until asked for, even when no DNS target is saved", async () => {
    render(<ResolverSettingsPanel client={resolverClient()} loadSelections={async () => []} />);
    expect(addForm().open).toBe(false);
    await settle();
    expect(screen.getByText("No DNS target is saved for the enrolled network.")).toBeTruthy();
    expect(screen.queryByRole("list")).toBeNull();
    expect(addForm().open).toBe(false);
  });

  it("saves DNS settings without a check and requires a second retirement review", async () => {
    const client = resolverClient();
    const onChanged = vi.fn();
    render(<ResolverSettingsPanel client={client} loadSelections={async () => []} onChanged={onChanged} />);
    await settle();
    expect(client.saveResolverSettings).not.toHaveBeenCalled();
    fillResolver();
    await press("Save DNS target");
    expect(client.saveResolverSettings).toHaveBeenCalledExactlyOnceWith(resolver.settings);
    expect(screen.getByText(/did not send a query or approve a check/)).toBeTruthy();
    expect(screen.getByRole("list", { name: "Saved DNS targets" }).textContent).toContain(resolverLabel);
    expect((screen.getByRole("textbox", { name: "Numeric resolver IP and port 53" }) as HTMLInputElement).value).toBe("");
    expect(onChanged).toHaveBeenCalledTimes(1);
    await press(`Review retirement of ${resolverLabel}`);
    expect(client.retireResolverSettings).not.toHaveBeenCalled();
    expect(screen.getByRole("group", { name: "DNS target retirement review" }).textContent).toContain(`Retire ${resolverLabel}?`);
    await press("Retire this DNS target");
    expect(client.retireResolverSettings).toHaveBeenCalledExactlyOnceWith(resolver.selection_id);
    expect(screen.getByText("No DNS target is saved for the enrolled network.")).toBeTruthy();
    expect(screen.getByText(/DNS target retired/)).toBeTruthy();
    expect(onChanged).toHaveBeenCalledTimes(2);
  });

  it("lists a saved DNS target once when the list already holds it", async () => {
    render(<ResolverSettingsPanel client={resolverClient()} loadSelections={async () => [resolver, otherResolver]} />);
    await settle();
    fillResolver();
    await press("Save DNS target");
    expect(screen.getAllByRole("listitem")).toHaveLength(2);
  });

  it("can cancel a retirement review and reviews only the chosen target", async () => {
    const client = resolverClient();
    render(<ResolverSettingsPanel client={client} loadSelections={async () => [resolver, otherResolver]} />);
    await settle();
    await press("Review retirement of 192.168.50.54:53 · A example.invalid.");
    expect(screen.getByRole("group", { name: "DNS target retirement review" }).textContent).toContain("192.168.50.54:53");
    await press("Cancel");
    expect(screen.queryByRole("group", { name: "DNS target retirement review" })).toBeNull();
    expect(client.retireResolverSettings).not.toHaveBeenCalled();
  });

  it("holds an uncertain DNS save until the list has been read again, and never resends it", async () => {
    const client = { saveResolverSettings: vi.fn(async () => { throw new Error("private socket path"); }), retireResolverSettings: vi.fn(async () => {}) };
    let release!: (value: ResolverSelection[]) => void;
    const load = vi.fn<() => Promise<ResolverSelection[]>>().mockResolvedValueOnce([resolver]).mockReturnValueOnce(new Promise((resolve) => { release = resolve; }));
    const onChanged = vi.fn();
    render(<ResolverSettingsPanel client={client} loadSelections={load} onChanged={onChanged} />);
    await settle();
    fillResolver();
    await press("Save DNS target");
    expect(screen.getByRole("alert").textContent).toContain("could not be confirmed");
    expect(screen.getByRole("alert").textContent).toContain("Cozy SOC does not retry it");
    expect(screen.queryByText(/private socket path/)).toBeNull();
    expect(saveButton("DNS").disabled).toBe(true);
    // The list that was on screen may be wrong now, so it is not shown.
    expect(screen.queryByRole("listitem")).toBeNull();
    expect(screen.queryByRole("button", { name: /Review retirement/ })).toBeNull();
    expect(load).toHaveBeenCalledTimes(2);
    await act(async () => { release([resolver, otherResolver]); });
    expect(saveButton("DNS").disabled).toBe(false);
    expect(screen.getByRole("alert").textContent).toContain("were read again");
    expect(screen.getAllByRole("listitem")).toHaveLength(2);
    expect(client.saveResolverSettings).toHaveBeenCalledTimes(1);
    // The page is asked to read again once, so the check card's own copy of
    // the list does not keep offering a target that may have changed.
    expect(onChanged).toHaveBeenCalledTimes(1);
  });

  it("stays held after the person leaves and comes back, until a list read after the uncertain change succeeds", async () => {
    const client = { saveResolverSettings: vi.fn(async () => resolver), retireResolverSettings: vi.fn(async () => { throw new Error("lost"); }) };
    const first = render(<ResolverSettingsPanel client={client} loadSelections={vi.fn<() => Promise<ResolverSelection[]>>().mockResolvedValueOnce([resolver]).mockRejectedValue(new Error("down"))} />);
    await settle();
    await press(/Review retirement/);
    await press("Retire this DNS target");
    await settle();
    first.unmount();
    // Back on the page. Its list read is still in flight, then fails.
    let fail!: (error: Error) => void, answer!: (value: ResolverSelection[]) => void;
    const load = vi.fn<() => Promise<ResolverSelection[]>>().mockImplementationOnce(() => new Promise((_resolve, reject) => { fail = reject; })).mockImplementationOnce(() => new Promise((resolve) => { answer = resolve; }));
    render(<ResolverSettingsPanel client={client} loadSelections={load} />);
    expect(saveButton("DNS").disabled).toBe(true);
    await act(async () => { fail(new Error("down")); });
    expect(saveButton("DNS").disabled).toBe(true);
    await press("Try again");
    await act(async () => { answer([]); });
    expect(saveButton("DNS").disabled).toBe(false);
    expect(client.retireResolverSettings).toHaveBeenCalledTimes(1);
  });

  it("stays held when the read after an uncertain retirement fails, until a read succeeds", async () => {
    const client = { saveResolverSettings: vi.fn(async () => resolver), retireResolverSettings: vi.fn(async () => { throw new Error("lost"); }) };
    const load = vi.fn<() => Promise<ResolverSelection[]>>().mockResolvedValueOnce([resolver]).mockRejectedValueOnce(new Error("down")).mockResolvedValue([]);
    render(<ResolverSettingsPanel client={client} loadSelections={load} />);
    await settle();
    await press(/Review retirement/);
    await press("Retire this DNS target");
    await settle();
    expect(screen.getAllByRole("alert").map((alert) => alert.textContent).join(" ")).toContain("retirement outcome could not be confirmed");
    expect(saveButton("DNS").disabled).toBe(true);
    expect(screen.queryByRole("group", { name: "DNS target retirement review" })).toBeNull();
    await press("Try again");
    await settle();
    expect(load).toHaveBeenCalledTimes(3);
    expect(saveButton("DNS").disabled).toBe(false);
    expect(client.retireResolverSettings).toHaveBeenCalledTimes(1);
  });

  it("keeps settings the controller refuses as a correctable problem, not an unknown outcome", async () => {
    const client = { saveResolverSettings: vi.fn(async () => { throw new SetupRequestError("invalid_settings", "private detail", 400); }), retireResolverSettings: vi.fn(async () => {}) };
    const load = vi.fn(async () => []);
    render(<ResolverSettingsPanel client={client} loadSelections={load} />);
    await settle();
    // Submitted past the browser's own required-field check.
    await submitForm();
    expect(screen.getByRole("status").textContent).toBe("Complete every DNS setting before saving.");
    expect(client.saveResolverSettings).not.toHaveBeenCalled();
    fillResolver();
    await press("Save DNS target");
    expect(screen.getByRole("status").textContent).toContain("outside the supported profile");
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.queryByText(/private detail/)).toBeNull();
    expect(saveButton("DNS").disabled).toBe(false);
    expect(load).toHaveBeenCalledTimes(1);
  });

  it("reads the saved DNS targets again with the app's refresh", async () => {
    const load = vi.fn<() => Promise<ResolverSelection[]>>().mockResolvedValueOnce([resolver]).mockResolvedValueOnce([resolver, otherResolver]);
    const client = resolverClient();
    const { rerender } = render(<RefreshTick.Provider value={0}><ResolverSettingsPanel client={client} loadSelections={load} /></RefreshTick.Provider>);
    await settle();
    expect(screen.getAllByRole("listitem")).toHaveLength(1);
    rerender(<RefreshTick.Provider value={1}><ResolverSettingsPanel client={client} loadSelections={load} /></RefreshTick.Provider>);
    expect(screen.getAllByRole("listitem")).toHaveLength(1);
    await settle();
    expect(load).toHaveBeenCalledTimes(2);
    expect(screen.getAllByRole("listitem")).toHaveLength(2);
  });

  it("says plainly when the saved DNS targets cannot be read, retries on request, and still lets a target be saved", async () => {
    const load = vi.fn<() => Promise<ResolverSelection[]>>().mockRejectedValueOnce(new SetupRequestError("check_unavailable", "saved resolver selections are unavailable", 503)).mockResolvedValue([resolver]);
    render(<ResolverSettingsPanel client={resolverClient()} loadSelections={load} />);
    await settle();
    expect(screen.getByRole("alert").textContent).toContain("Saved DNS targets could not be read");
    expect(screen.queryByText(/saved resolver selections are unavailable/)).toBeNull();
    expect(screen.queryByRole("list")).toBeNull();
    expect(screen.queryByText("No DNS target is saved for the enrolled network.")).toBeNull();
    expect(addForm().open).toBe(false);
    expect(saveButton("DNS").disabled).toBe(false);
    await press("Try again");
    await settle();
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.getByRole("list", { name: "Saved DNS targets" }).textContent).toContain(resolverLabel);
  });

  it("reads the list instead of showing one saved target as the whole list when the list was unreadable", async () => {
    const load = vi.fn<() => Promise<ResolverSelection[]>>().mockRejectedValueOnce(new Error("down")).mockResolvedValue([otherResolver, resolver]);
    const client = resolverClient();
    render(<ResolverSettingsPanel client={client} loadSelections={load} />);
    await settle();
    fillResolver();
    await press("Save DNS target");
    await settle();
    expect(client.saveResolverSettings).toHaveBeenCalledTimes(1);
    expect(load).toHaveBeenCalledTimes(2);
    expect(screen.getAllByRole("listitem")).toHaveLength(2);
    expect(screen.getByText(/did not send a query or approve a check/)).toBeTruthy();
  });

  it("saves an explicit HTTPS request and retires only after review", async () => {
    const client = { saveHTTPSSettings: vi.fn(async () => https), retireHTTPSSettings: vi.fn(async () => {}) };
    const load = vi.fn(async () => []);
    const onChanged = vi.fn();
    render(<HTTPSSettingsPanel client={client} loadSelections={load} onChanged={onChanged} />);
    expect(screen.getByRole("status").textContent).toBe("Reading saved HTTPS targets…");
    await settle();
    expect(load).toHaveBeenCalledTimes(1);
    expect(addForm().open).toBe(false);
    await act(async () => { addForm().open = true; addForm().dispatchEvent(new Event("toggle")); });
    expect(addForm().open).toBe(true);
    fillHTTPS();
    await press("Save HTTPS target");
    expect(client.saveHTTPSSettings).toHaveBeenCalledExactlyOnceWith(https.settings);
    expect(screen.getByText(/did not send a request or approve a check/)).toBeTruthy();
    expect(screen.getByRole("list", { name: "Saved HTTPS targets" }).textContent).toContain(httpsLabel);
    await press(`Review retirement of ${httpsLabel}`);
    expect(client.retireHTTPSSettings).not.toHaveBeenCalled();
    await press("Retire this HTTPS target");
    expect(client.retireHTTPSSettings).toHaveBeenCalledExactlyOnceWith(https.selection_id);
    expect(onChanged).toHaveBeenCalledTimes(2);
  });

  it("refuses an HTTPS status outside 100 to 599 before sending anything", async () => {
    const client = { saveHTTPSSettings: vi.fn(async () => https), retireHTTPSSettings: vi.fn(async () => {}) };
    render(<HTTPSSettingsPanel client={client} loadSelections={async () => []} />);
    await settle();
    fillHTTPS("99");
    await submitForm();
    expect(screen.getByRole("status").textContent).toBe("Choose an HTTP status from 100 to 599.");
    expect(client.saveHTTPSSettings).not.toHaveBeenCalled();
  });

  it("holds an uncertain HTTPS save and says when the saved HTTPS targets cannot be read", async () => {
    const client = { saveHTTPSSettings: vi.fn(async () => { throw new Error("private socket path"); }), retireHTTPSSettings: vi.fn(async () => {}) };
    const load = vi.fn<() => Promise<HTTPSSelection[]>>().mockResolvedValueOnce([]).mockRejectedValueOnce(new Error("down")).mockResolvedValue([https]);
    render(<HTTPSSettingsPanel client={client} loadSelections={load} />);
    await settle();
    fillHTTPS();
    await press("Save HTTPS target");
    await settle();
    const alerts = screen.getAllByRole("alert").map((alert) => alert.textContent).join(" ");
    expect(alerts).toContain("save outcome could not be confirmed");
    expect(alerts).toContain("Saved HTTPS targets could not be read");
    expect(alerts).not.toContain("private socket path");
    expect(saveButton("HTTPS").disabled).toBe(true);
    await press("Try again");
    await settle();
    expect(saveButton("HTTPS").disabled).toBe(false);
    expect(screen.getByRole("list", { name: "Saved HTTPS targets" }).textContent).toContain(httpsLabel);
    expect(client.saveHTTPSSettings).toHaveBeenCalledTimes(1);
  });
});
