import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { TabReturns } from "../auto-read";
import { SetupRequestError, type DeviceCorrectionClient, type DeviceLabelClient } from "../setup/setup";
import { compactTime, DevicesPage } from "./DevicesPage";
import { parseDeviceDetail } from "./detail";
import { parseDeviceList } from "./devices";

const devices = parseDeviceList({
  configured: true,
  scope_id: "scope.home",
  as_of: "2026-09-10T12:00:00Z",
  devices: [{ id: "device.one", user_label: "Living Room TV", first_seen: "2026-09-09T20:00:00Z", last_seen: "2026-09-10T11:59:00Z", state: "visible" }],
  truncated: false,
});

function client(labelDevice: DeviceLabelClient["labelDevice"]): DeviceLabelClient {
  return { labelDevice };
}

describe("DevicesPage on a return to the tab", () => {
  it("starts an open label edit and an open record fix over, and keeps the list itself", async () => {
    const loadMerges = vi.fn(async () => ({ configured: true as const, scope_id: "scope.home", merges: [] }));
    const correction = { mergeDevices: vi.fn(), unmergeDevices: vi.fn() } as unknown as DeviceCorrectionClient;
    const page = (returns: number) => <TabReturns.Provider value={returns}>
      <DevicesPage devices={devices} labelClient={client(vi.fn())} correctionClient={correction} loadMerges={loadMerges} onChanged={() => undefined} />
    </TabReturns.Provider>;
    const { rerender } = render(page(0));
    // Corrections are read only when a record's fix is opened.
    expect(loadMerges).not.toHaveBeenCalled();
    const table = screen.getByRole("table");
    fireEvent.click(screen.getByRole("button", { name: /^More actions for Living Room TV/ }));
    fireEvent.click(screen.getByRole("menuitem", { name: "Group with another record…" }));
    expect(screen.getByRole("dialog", { name: "Group duplicate devices" })).toBeTruthy();
    await waitFor(() => expect(loadMerges).toHaveBeenCalledTimes(1));
    rerender(page(1));
    // The open fix is gone after a return to the tab.
    expect(screen.queryByRole("dialog")).toBeNull();
    openRename();
    expect(document.activeElement).toBe(screen.getByLabelText("Device label for Living Room TV"));
    rerender(page(2));
    // The half-made edit is gone.
    expect(screen.queryByLabelText("Device label for Living Room TV")).toBeNull();
    expect(screen.getByRole("button", { name: /^More actions for Living Room TV/ })).toBeTruthy();
    expect(screen.getByRole("table")).toBe(table);
  });
});

describe("DevicesPage record menu", () => {
  const correction = { mergeDevices: vi.fn(), unmergeDevices: vi.fn() } as unknown as DeviceCorrectionClient;
  const loadMerges = async () => ({ configured: true as const, scope_id: "scope.home", merges: [] });

  it("opens from the ⋯ button or a right-click, moves with arrow keys and closes with Escape", () => {
    render(<DevicesPage devices={devices} labelClient={client(vi.fn())} correctionClient={correction} loadMerges={loadMerges} onChanged={vi.fn()} />);
    const trigger = screen.getByRole("button", { name: /^More actions for Living Room TV/ });
    expect(trigger.getAttribute("aria-expanded")).toBe("false");
    fireEvent.contextMenu(screen.getByText("Living Room TV").closest("tr")!);
    const items = screen.getAllByRole("menuitem");
    expect(items.map((item) => item.textContent)).toEqual(["Rename…", "Clear label", "Group with another record…"]);
    expect(document.activeElement).toBe(items[0]);
    fireEvent.keyDown(items[0]!, { key: "ArrowDown" });
    expect(document.activeElement).toBe(items[1]);
    fireEvent.keyDown(items[1]!, { key: "End" });
    expect(document.activeElement).toBe(items[2]);
    fireEvent.keyDown(items[2]!, { key: "ArrowDown" });
    expect(document.activeElement).toBe(items[0]);
    fireEvent.keyDown(items[0]!, { key: "Escape" });
    expect(screen.queryByRole("menu")).toBeNull();
    expect(document.activeElement).toBe(trigger);
  });

  it("opens a record's fix in a dialog with that record chosen, and returns focus when closed", async () => {
    render(<DevicesPage devices={devices} labelClient={client(vi.fn())} correctionClient={correction} loadMerges={loadMerges} onChanged={vi.fn()} />);
    const trigger = screen.getByRole("button", { name: /^More actions for Living Room TV/ });
    fireEvent.click(trigger);
    fireEvent.click(screen.getByRole("menuitem", { name: "Group with another record…" }));
    const dialog = screen.getByRole("dialog", { name: "Group duplicate devices" });
    expect(dialog.getAttribute("aria-modal")).toBe("true");
    await waitFor(() => expect((screen.getByLabelText("Earlier device to group") as HTMLSelectElement).value).toBe("device.one"));
    fireEvent.keyDown(dialog, { key: "Escape" });
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(document.activeElement).toBe(trigger);
  });

  it("returns focus to the menu button when a resize closes the menu", () => {
    render(<DevicesPage devices={devices} labelClient={client(vi.fn())} correctionClient={correction} loadMerges={loadMerges} onChanged={vi.fn()} />);
    const trigger = screen.getByRole("button", { name: /^More actions for Living Room TV/ });
    fireEvent.click(trigger);
    expect(document.activeElement?.getAttribute("role")).toBe("menuitem");
    fireEvent(window, new Event("resize"));
    expect(screen.queryByRole("menu")).toBeNull();
    expect(document.activeElement).toBe(trigger);
  });

  it("has no menu when nothing can be changed", () => {
    render(<DevicesPage devices={devices} />);
    expect(screen.queryByRole("button", { name: /^More actions/ })).toBeNull();
  });
});

function openRename(): void {
  fireEvent.click(screen.getByRole("button", { name: /^More actions for Living Room TV/ }));
  fireEvent.click(screen.getByRole("menuitem", { name: "Rename…" }));
}

function openClearLabel(): void {
  fireEvent.click(screen.getByRole("button", { name: /^More actions for/ }));
  fireEvent.click(screen.getByRole("menuitem", { name: "Clear label" }));
}

describe("DevicesPage labels", () => {
  it("renames a device and asks the parent to reload live state", async () => {
    const labelDevice = vi.fn(async (deviceID: string, label: string) => ({ device_id: deviceID, user_label: label, changed: true }));
    const onChanged = vi.fn();
    render(<DevicesPage devices={devices} labelClient={client(labelDevice)} onChanged={onChanged} />);
    openRename();
    fireEvent.change(screen.getByLabelText("Device label for Living Room TV"), { target: { value: "Kitchen TV" } });
    fireEvent.click(screen.getByRole("button", { name: "Save label" }));
    await waitFor(() => expect(labelDevice).toHaveBeenCalledWith("device.one", "Kitchen TV"));
    expect(onChanged).toHaveBeenCalledTimes(1);
  });

  it("clears only the label and reloads live state", async () => {
    const labelDevice = vi.fn(async (deviceID: string, label: string) => ({ device_id: deviceID, user_label: label, changed: true }));
    const onChanged = vi.fn();
    render(<DevicesPage devices={devices} labelClient={client(labelDevice)} onChanged={onChanged} />);
    openClearLabel();
    expect(labelDevice).not.toHaveBeenCalled();
    expect(screen.getByRole("group", { name: "Clear label review" }).textContent).toContain("older audit entries may still contain past label text");
    fireEvent.click(screen.getByRole("button", { name: "Keep label" }));
    expect(labelDevice).not.toHaveBeenCalled();
    openClearLabel();
    fireEvent.click(screen.getByRole("button", { name: "Confirm clear label" }));
    await waitFor(() => expect(labelDevice).toHaveBeenCalledWith("device.one", ""));
    expect(onChanged).toHaveBeenCalledTimes(1);
  });

  it("rejects a stale clear review after the label changes", () => {
    const labelDevice = vi.fn();
    const { rerender } = render(<DevicesPage devices={devices} labelClient={client(labelDevice)} onChanged={vi.fn()} />);
    openClearLabel();
    const changed = parseDeviceList({ ...devices, devices: [{ ...devices.devices[0]!, user_label: "Kitchen TV" }] });
    rerender(<DevicesPage devices={changed} labelClient={client(labelDevice)} onChanged={vi.fn()} />);
    fireEvent.click(screen.getByRole("button", { name: "Confirm clear label" }));
    expect(labelDevice).not.toHaveBeenCalled();
    expect(screen.getByRole("alert").textContent).toContain("The label changed");
  });

  it("keeps a scoped not-found error local to the row", async () => {
    const labelDevice = vi.fn(async () => { throw new SetupRequestError("not_found", "not found", 404); });
    render(<DevicesPage devices={devices} labelClient={client(labelDevice)} onChanged={vi.fn()} />);
    openRename();
    fireEvent.change(screen.getByLabelText("Device label for Living Room TV"), { target: { value: "Kitchen TV" } });
    fireEvent.click(screen.getByRole("button", { name: "Save label" }));
    expect((await screen.findByRole("alert")).textContent).toContain("no longer available in the current authorized scope");
  });

  it("blocks untrimmed labels before submission", () => {
    const labelDevice = vi.fn();
    render(<DevicesPage devices={devices} labelClient={client(labelDevice)} onChanged={vi.fn()} />);
    openRename();
    fireEvent.change(screen.getByLabelText("Device label for Living Room TV"), { target: { value: " Kitchen TV " } });
    expect(screen.getByText("Device labels cannot start or end with whitespace.")).toBeTruthy();
    expect((screen.getByRole("button", { name: "Save label" }) as HTMLButtonElement).disabled).toBe(true);
  });

  it("renders hostile label text as text and keeps demo/read-only rows non-mutating", () => {
    const hostile = parseDeviceList({
      configured: true,
      scope_id: "scope.home",
      as_of: "2026-09-10T12:00:00Z",
      devices: [{ id: "device.hostile", user_label: `<img src=x onerror="alert(1)">`, first_seen: "2026-09-09T20:00:00Z", last_seen: "2026-09-10T11:59:00Z", state: "visible" }],
      truncated: false,
    });
    const { container } = render(<DevicesPage devices={hostile} />);
    expect(screen.getByText(`<img src=x onerror="alert(1)">`)).toBeTruthy();
    expect(container.querySelector("img")).toBeNull();
    expect(screen.queryByRole("button", { name: /Rename|Name|Clear label/ })).toBeNull();
    expect(screen.queryByRole("heading", { name: "Group duplicate devices" })).toBeNull();
  });
});

describe("DevicesPage corrections without a record", () => {
  it("reviews the corrections in effect, with their undo, even when no device is listed", async () => {
    const empty = parseDeviceList({ configured: true, scope_id: "scope.home", as_of: "2026-09-10T12:00:00Z", devices: [], truncated: false });
    const loadMerges = vi.fn(async () => ({ configured: true as const, scope_id: "scope.home", merges: [{ source_device_id: "device.old", target_device_id: "device.new", created_at: "2026-09-10T11:00:00Z" }] }));
    const correction = { mergeDevices: vi.fn(), unmergeDevice: vi.fn() } as unknown as DeviceCorrectionClient;
    render(<DevicesPage devices={empty} correctionClient={correction} loadMerges={loadMerges} onChanged={vi.fn()} />);
    fireEvent.click(screen.getByRole("button", { name: "Review corrections" }));
    expect(screen.getByRole("dialog", { name: "Group duplicate devices" })).toBeTruthy();
    expect(await screen.findByRole("button", { name: "Review undo" })).toBeTruthy();
  });

  it("drops an open fix when the network changes", () => {
    const correction = { mergeDevices: vi.fn(), unmergeDevice: vi.fn() } as unknown as DeviceCorrectionClient;
    const loadMerges = async () => ({ configured: true as const, scope_id: "scope.home", merges: [] });
    const { rerender } = render(<DevicesPage devices={devices} correctionClient={correction} loadMerges={loadMerges} onChanged={vi.fn()} />);
    fireEvent.click(screen.getByRole("button", { name: "Review corrections" }));
    expect(screen.getByRole("dialog")).toBeTruthy();
    const moved = parseDeviceList({ ...devices, scope_id: "scope.other" });
    rerender(<DevicesPage devices={moved} correctionClient={correction} loadMerges={loadMerges} onChanged={vi.fn()} />);
    expect(screen.queryByRole("dialog")).toBeNull();
  });
});

describe("DevicesPage fix dialog while applying", () => {
  it("cannot be closed while a merge is applied, and shows its failure", async () => {
    const two = parseDeviceList({ ...devices, devices: [...devices.devices, { id: "device.two", first_seen: "2026-09-09T20:00:00Z", last_seen: "2026-09-10T11:58:00Z", state: "visible" }] });
    let fail: (reason: unknown) => void = () => undefined;
    const mergeDevices = vi.fn(() => new Promise((_, reject) => { fail = reject; }));
    const correction = { mergeDevices, unmergeDevice: vi.fn() } as unknown as DeviceCorrectionClient;
    const loadMerges = async () => ({ configured: true as const, scope_id: "scope.home", merges: [] });
    render(<DevicesPage devices={two} correctionClient={correction} loadMerges={loadMerges} onChanged={vi.fn()} />);
    fireEvent.click(screen.getByRole("button", { name: /^More actions for Living Room TV/ }));
    fireEvent.click(screen.getByRole("menuitem", { name: "Group with another record…" }));
    await waitFor(() => expect((screen.getByLabelText("Earlier device to group") as HTMLSelectElement).value).toBe("device.one"));
    fireEvent.change(screen.getByLabelText("Device to keep"), { target: { value: "device.two" } });
    fireEvent.click(screen.getByRole("button", { name: "Review merge" }));
    fireEvent.click(screen.getByRole("button", { name: "Confirm merge" }));
    await waitFor(() => expect(mergeDevices).toHaveBeenCalled());
    const dialog = screen.getByRole("dialog");
    fireEvent.keyDown(dialog, { key: "Escape" });
    expect((screen.getByRole("button", { name: "Close" }) as HTMLButtonElement).disabled).toBe(true);
    expect(screen.getByRole("dialog")).toBe(dialog);
    fail(new SetupRequestError("conflict", "conflict"));
    expect(await screen.findByText(/conflicts with a current merge/)).toBeTruthy();
    expect((screen.getByRole("button", { name: "Close" }) as HTMLButtonElement).disabled).toBe(false);
  });

  it("stays open through scrolls that leave its button in place, and closes once the button moves", () => {
    const correction = { mergeDevices: vi.fn(), unmergeDevice: vi.fn() } as unknown as DeviceCorrectionClient;
    render(<DevicesPage devices={devices} labelClient={client(vi.fn())} correctionClient={correction} loadMerges={async () => ({ configured: true as const, scope_id: "scope.home", merges: [] })} onChanged={vi.fn()} />);
    const trigger = screen.getByRole("button", { name: /^More actions for Living Room TV/ });
    fireEvent.click(trigger);
    fireEvent.scroll(screen.getByRole("menu"));
    // A scroll that does not move the button, as when focus reveals the menu.
    fireEvent.scroll(window);
    expect(screen.getByRole("menu")).toBeTruthy();
    trigger.getBoundingClientRect = () => ({ top: 120, right: 300, bottom: 150, left: 270, width: 30, height: 30, x: 270, y: 120, toJSON: () => ({}) });
    fireEvent.scroll(window);
    expect(screen.queryByRole("menu")).toBeNull();
  });
});

describe("DevicesPage fix dialog across a tab return", () => {
  it("stays open while a change is applied, and shows its outcome", async () => {
    const two = parseDeviceList({ ...devices, devices: [...devices.devices, { id: "device.two", first_seen: "2026-09-09T20:00:00Z", last_seen: "2026-09-10T11:58:00Z", state: "visible" }] });
    let fail: (reason: unknown) => void = () => undefined;
    const mergeDevices = vi.fn(() => new Promise((_, reject) => { fail = reject; }));
    const correction = { mergeDevices, unmergeDevice: vi.fn() } as unknown as DeviceCorrectionClient;
    const loadMerges = async () => ({ configured: true as const, scope_id: "scope.home", merges: [] });
    const page = (returns: number) => <TabReturns.Provider value={returns}><DevicesPage devices={two} correctionClient={correction} loadMerges={loadMerges} onChanged={vi.fn()} /></TabReturns.Provider>;
    const { rerender } = render(page(0));
    fireEvent.click(screen.getByRole("button", { name: /^More actions for Living Room TV/ }));
    fireEvent.click(screen.getByRole("menuitem", { name: "Group with another record…" }));
    await waitFor(() => expect((screen.getByLabelText("Earlier device to group") as HTMLSelectElement).value).toBe("device.one"));
    fireEvent.change(screen.getByLabelText("Device to keep"), { target: { value: "device.two" } });
    fireEvent.click(screen.getByRole("button", { name: "Review merge" }));
    fireEvent.click(screen.getByRole("button", { name: "Confirm merge" }));
    await waitFor(() => expect(mergeDevices).toHaveBeenCalled());
    rerender(page(1));
    expect(screen.getByRole("dialog")).toBeTruthy();
    fail(new SetupRequestError("conflict", "conflict"));
    expect(await screen.findByText(/conflicts with a current merge/)).toBeTruthy();
    expect(screen.getByRole("dialog")).toBeTruthy();
  });
});

describe("DevicesPage filters and search", () => {
  const many = parseDeviceList({
    configured: true,
    scope_id: "scope.home",
    as_of: "2026-09-10T12:00:00Z",
    devices: [
      { id: "device.tv", user_label: "Living Room TV", first_seen: "2026-09-09T20:00:00Z", last_seen: "2026-09-10T11:59:00Z", state: "visible", ip_addresses: ["192.168.1.20"], hardware_addresses: ["aa:bb:cc:00:00:01"] },
      { id: "device.plug", first_seen: "2026-09-09T20:00:00Z", last_seen: "2026-09-10T11:58:00Z", state: "visible", router_name: { name: "Smart-Plug", learned_at: "2026-09-10T11:00:00Z" }, ip_addresses: ["192.168.1.31"] },
      { id: "device.phone", first_seen: "2026-09-08T20:00:00Z", last_seen: "2026-09-09T08:00:00Z", state: "uncertain", hardware_addresses: ["de:ad:be:ef:00:02"] },
    ],
    truncated: false,
  });
  const names = () => screen.getAllByRole("row").slice(1).map((row) => row.querySelector("strong")?.textContent);

  it("filters the list by the count tiles, which say which list is shown", () => {
    render(<DevicesPage devices={many} />);
    const all = screen.getByRole("button", { name: /^All devices\s*3$/ });
    expect(all.getAttribute("aria-pressed")).toBe("true");
    expect(names()).toEqual(["Living Room TV", "Smart-Plug", "Unnamed device"]);
    fireEvent.click(screen.getByRole("button", { name: /^Not seen recently\s*1$/ }));
    expect(names()).toEqual(["Unnamed device"]);
    expect(screen.getByRole("status").textContent).toBe("Showing 1 of 3");
    expect(all.getAttribute("aria-pressed")).toBe("false");
    fireEvent.click(screen.getByRole("button", { name: /^Visible now\s*2$/ }));
    expect(names()).toEqual(["Living Room TV", "Smart-Plug"]);
    fireEvent.click(all);
    expect(names()).toHaveLength(3);
    // Back to everything, the count still says so, for screen readers.
    expect(screen.getByRole("status").textContent).toBe("Showing all 3 devices");
    fireEvent.click(screen.getByRole("button", { name: /^Visible now/ }));
    fireEvent.click(screen.getByRole("button", { name: /^Visible now/ }));
    expect(screen.getByRole("status").textContent).toBe("Showing 2 of 3");
  });

  it("searches names and every listed address, and offers a way back when nothing matches", () => {
    render(<DevicesPage devices={many} />);
    const search = screen.getByRole("searchbox", { name: "Search devices" });
    fireEvent.change(search, { target: { value: "plug" } });
    expect(names()).toEqual(["Smart-Plug"]);
    fireEvent.change(search, { target: { value: "DE:AD" } });
    expect(names()).toEqual(["Unnamed device"]);
    fireEvent.change(search, { target: { value: "192.168.1.20" } });
    expect(names()).toEqual(["Living Room TV"]);
    fireEvent.click(screen.getByRole("button", { name: /^Not seen recently/ }));
    expect(screen.getByText("No devices match")).toBeTruthy();
    expect(screen.queryByRole("button", { description: "Opens this device's evidence." })).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Show all devices" }));
    expect(names()).toHaveLength(3);
    expect((search as HTMLInputElement).value).toBe("");
    expect(document.activeElement).toBe(search);
    fireEvent.change(search, { target: { value: "name from your router" } });
    expect(names()).toEqual(["Smart-Plug"]);
  });

  it("opens evidence from the device's name or its menu", () => {
    const loadDetail = vi.fn(() => new Promise<never>(() => undefined));
    render(<DevicesPage devices={many} loadDetail={loadDetail} />);
    fireEvent.click(screen.getAllByRole("button", { description: "Opens this device's evidence." })[1]!);
    expect(loadDetail).toHaveBeenCalledWith("device.plug");
  });

  it("returns focus to the row's menu button when a rename is cancelled", () => {
    render(<DevicesPage devices={devices} labelClient={client(vi.fn())} onChanged={vi.fn()} />);
    const trigger = screen.getByRole("button", { name: /^More actions for Living Room TV/ });
    fireEvent.click(trigger);
    fireEvent.click(screen.getByRole("menuitem", { name: "Rename…" }));
    expect(document.activeElement).toBe(screen.getByLabelText("Device label for Living Room TV"));
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    expect(document.activeElement).toBe(screen.getByRole("button", { name: /^More actions for Living Room TV/ }));
  });

  it("shows column dates compactly and reads out the full time", () => {
    const now = new Date(2026, 8, 10, 12, 0);
    const format = (date: Date, options: Intl.DateTimeFormatOptions) => new Intl.DateTimeFormat(undefined, options).format(date);
    const today = new Date(2026, 8, 10, 9, 5), earlier = new Date(2026, 8, 8, 9, 5), lastYear = new Date(2025, 11, 30, 9, 5);
    expect(compactTime(today.toISOString(), true, now)).toBe(format(today, { timeStyle: "short" }));
    expect(compactTime(earlier.toISOString(), false, now)).toBe(format(earlier, { month: "short", day: "numeric" }));
    expect(compactTime(earlier.toISOString(), true, now)).toBe(format(earlier, { month: "short", day: "numeric", hour: "numeric", minute: "2-digit" }));
    expect(compactTime(lastYear.toISOString(), false, now)).toBe(format(lastYear, { month: "short", day: "numeric", year: "numeric" }));
    render(<DevicesPage devices={devices} />);
    const first = screen.getAllByRole("cell")[3]!.querySelector("time")!;
    expect(first.getAttribute("title")).toBe(new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "long" }).format(new Date("2026-09-09T20:00:00Z")));
    expect(first.querySelector(".visually-hidden")?.textContent).toBe(first.getAttribute("title"));
  });
});

describe("DevicesPage focus when the list changes", () => {
  const two = (secondState: "visible" | "uncertain") => parseDeviceList({
    configured: true, scope_id: "scope.home", as_of: secondState === "visible" ? "2026-09-10T12:00:00Z" : "2026-09-10T12:01:00Z", truncated: false,
    devices: [
      { id: "device.tv", user_label: "Living Room TV", first_seen: "2026-09-09T20:00:00Z", last_seen: "2026-09-10T11:59:00Z", state: "visible" },
      { id: "device.lamp", user_label: "Lamp", first_seen: "2026-09-09T20:00:00Z", last_seen: "2026-09-10T11:58:00Z", state: secondState },
    ],
  });

  it("moves focus to the list heading when a refresh filters out the focused row", () => {
    const { rerender } = render(<DevicesPage devices={two("visible")} labelClient={client(vi.fn())} onChanged={vi.fn()} />);
    fireEvent.click(screen.getByRole("button", { name: /^Visible now/ }));
    const trigger = screen.getByRole("button", { name: /^More actions for Lamp/ });
    trigger.focus();
    fireEvent.click(trigger);
    expect(screen.getByRole("menu")).toBeTruthy();
    rerender(<DevicesPage devices={two("uncertain")} labelClient={client(vi.fn())} onChanged={vi.fn()} />);
    expect(screen.queryByRole("button", { name: /^More actions for Lamp/ })).toBeNull();
    expect(document.activeElement).toBe(screen.getByRole("heading", { name: "Devices on your network" }));
  });

  it("keeps a rename in progress through a filter that hides its row", async () => {
    let finish: () => void = () => undefined;
    const labelDevice = vi.fn(() => new Promise<{ device_id: string; user_label: string; changed: boolean }>((resolve) => { finish = () => resolve({ device_id: "device.tv", user_label: "TV", changed: true }); }));
    render(<DevicesPage devices={two("visible")} labelClient={client(labelDevice)} onChanged={vi.fn()} />);
    fireEvent.click(screen.getByRole("button", { name: /^More actions for Living Room TV/ }));
    fireEvent.click(screen.getByRole("menuitem", { name: "Rename…" }));
    fireEvent.change(screen.getByLabelText("Device label for Living Room TV"), { target: { value: "TV" } });
    fireEvent.click(screen.getByRole("button", { name: "Save label" }));
    fireEvent.click(screen.getByRole("button", { name: /^Not seen recently/ }));
    fireEvent.click(screen.getByRole("button", { name: /^All devices/ }));
    // The same edit is still saving: no second rename can start.
    expect((screen.getByLabelText("Device label for Living Room TV") as HTMLInputElement).disabled).toBe(true);
    expect(screen.getByRole("button", { name: "Saving…" })).toBeTruthy();
    finish();
    await waitFor(() => expect(screen.queryByLabelText("Device label for Living Room TV")).toBeNull());
    expect(labelDevice).toHaveBeenCalledTimes(1);
  });

  it("returns focus to the row's menu button when a saved rename refreshes the list", async () => {
    const labelDevice = vi.fn(async () => ({ device_id: "device.tv", user_label: "TV", changed: true }));
    const page = (list: ReturnType<typeof two>, onChanged: () => void) => <DevicesPage devices={list} labelClient={client(labelDevice)} onChanged={onChanged} />;
    const { rerender } = render(page(two("visible"), () => undefined));
    const refreshed = parseDeviceList({ ...two("visible"), as_of: "2026-09-10T12:05:00Z", devices: two("visible").devices.map((device) => device.id === "device.tv" ? { ...device, user_label: "TV" } : device) });
    rerender(page(two("visible"), () => rerender(page(refreshed, () => undefined))));
    fireEvent.click(screen.getByRole("button", { name: /^More actions for Living Room TV/ }));
    fireEvent.click(screen.getByRole("menuitem", { name: "Rename…" }));
    fireEvent.change(screen.getByLabelText("Device label for Living Room TV"), { target: { value: "TV" } });
    fireEvent.click(screen.getByRole("button", { name: "Save label" }));
    await waitFor(() => expect(screen.queryByLabelText("Device label for Living Room TV")).toBeNull());
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole("button", { name: /^More actions for TV/ })));
  });

  it("does not chase focus the user left by clicking elsewhere", () => {
    const { rerender } = render(<DevicesPage devices={two("visible")} labelClient={client(vi.fn())} onChanged={vi.fn()} />);
    fireEvent.click(screen.getByRole("button", { name: /^Visible now/ }));
    screen.getByRole("button", { name: /^More actions for Lamp/ }).focus();
    fireEvent.mouseDown(document.body);
    (document.activeElement as HTMLElement).blur();
    rerender(<DevicesPage devices={two("uncertain")} labelClient={client(vi.fn())} onChanged={vi.fn()} />);
    expect(document.activeElement).toBe(document.body);
  });

  it("offers no evidence link while a label clear is being saved", () => {
    const labelDevice = vi.fn(() => new Promise<never>(() => undefined));
    const loadDetail = vi.fn(() => new Promise<never>(() => undefined));
    render(<DevicesPage devices={two("visible")} labelClient={client(labelDevice)} onChanged={vi.fn()} loadDetail={loadDetail} />);
    expect(screen.getAllByRole("button", { description: "Opens this device's evidence." })).toHaveLength(2);
    fireEvent.click(screen.getByRole("button", { name: /^More actions for Living Room TV/ }));
    fireEvent.click(screen.getByRole("menuitem", { name: "Clear label" }));
    expect(screen.getAllByRole("button", { description: "Opens this device's evidence." })).toHaveLength(1);
    fireEvent.click(screen.getByRole("button", { name: "Confirm clear label" }));
    expect(screen.getAllByRole("button", { description: "Opens this device's evidence." })).toHaveLength(1);
    expect(loadDetail).not.toHaveBeenCalled();
  });

  it("does not take focus back after a rename when the user clicked elsewhere meanwhile", async () => {
    let finish: () => void = () => undefined;
    const labelDevice = vi.fn(() => new Promise<{ device_id: string; user_label: string; changed: boolean }>((resolve) => { finish = () => resolve({ device_id: "device.tv", user_label: "TV", changed: true }); }));
    render(<DevicesPage devices={two("visible")} labelClient={client(labelDevice)} onChanged={vi.fn()} />);
    fireEvent.click(screen.getByRole("button", { name: /^More actions for Living Room TV/ }));
    fireEvent.click(screen.getByRole("menuitem", { name: "Rename…" }));
    fireEvent.change(screen.getByLabelText("Device label for Living Room TV"), { target: { value: "TV" } });
    fireEvent.click(screen.getByRole("button", { name: "Save label" }));
    fireEvent.mouseDown(document.body);
    (document.activeElement as HTMLElement).blur();
    finish();
    await waitFor(() => expect(screen.queryByLabelText("Device label for Living Room TV")).toBeNull());
    expect(document.activeElement).toBe(document.body);
  });

  it("closes a fix dialog to the list heading when its row was hidden meanwhile", async () => {
    const correction = { mergeDevices: vi.fn(), unmergeDevices: vi.fn() } as unknown as DeviceCorrectionClient;
    const loadMerges = async () => ({ configured: true as const, scope_id: "scope.home", merges: [] });
    const page = (list: ReturnType<typeof two>) => <DevicesPage devices={list} labelClient={client(vi.fn())} correctionClient={correction} loadMerges={loadMerges} onChanged={vi.fn()} />;
    const { rerender } = render(page(two("visible")));
    fireEvent.click(screen.getByRole("button", { name: /^Visible now/ }));
    fireEvent.click(screen.getByRole("button", { name: /^More actions for Lamp/ }));
    fireEvent.click(screen.getByRole("menuitem", { name: "Group with another record…" }));
    const dialog = screen.getByRole("dialog", { name: "Group duplicate devices" });
    rerender(page(two("uncertain")));
    fireEvent.keyDown(dialog, { key: "Escape" });
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(document.activeElement).toBe(screen.getByRole("heading", { name: "Devices on your network" }));
  });

  it("keeps a way to clear filters when the list empties", () => {
    const { rerender } = render(<DevicesPage devices={two("visible")} />);
    fireEvent.click(screen.getByRole("button", { name: /^Visible now/ }));
    rerender(<DevicesPage devices={parseDeviceList({ configured: true, scope_id: "scope.home", as_of: "2026-09-10T12:09:00Z", truncated: false, devices: [] })} />);
    fireEvent.click(screen.getByRole("button", { name: "Clear filters" }));
    expect(screen.getByRole("button", { name: /^All devices/ }).getAttribute("aria-pressed")).toBe("true");
    expect(document.activeElement).toBe(screen.getByRole("heading", { name: "Devices on your network" }));
  });

  it("keeps a label change's guard while another device's evidence is open", async () => {
    let finish: () => void = () => undefined;
    const labelDevice = vi.fn(() => new Promise<{ device_id: string; user_label: string; changed: boolean }>((resolve) => { finish = () => resolve({ device_id: "device.tv", user_label: "", changed: true }); }));
    const lamp = parseDeviceDetail({ scope_id: "scope.home", as_of: "2026-09-10T12:00:00Z", truncated: false, device: two("visible").devices[1], evidence: [] });
    render(<DevicesPage devices={two("visible")} labelClient={client(labelDevice)} onChanged={vi.fn()} loadDetail={vi.fn(async () => lamp)} />);
    fireEvent.click(screen.getByRole("button", { name: /^More actions for Living Room TV/ }));
    fireEvent.click(screen.getByRole("menuitem", { name: "Clear label" }));
    fireEvent.click(screen.getByRole("button", { name: "Confirm clear label" }));
    fireEvent.click(screen.getByRole("button", { name: /^Lamp/ }));
    fireEvent.click(await screen.findByRole("button", { name: "Back to devices" }));
    expect(screen.getByText("Saving a label change…")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: /^More actions for Living Room TV/ }));
    expect(screen.queryByRole("menuitem", { name: "Rename…" })).toBeNull();
    expect(screen.queryByRole("menuitem", { name: "Clear label" })).toBeNull();
    finish();
    await waitFor(() => expect(screen.queryByText("Saving a label change…")).toBeNull());
    expect(labelDevice).toHaveBeenCalledTimes(1);
  });

  it("does not move focus to the heading after a click on the page while a rename saved", async () => {
    let finish: () => void = () => undefined;
    const labelDevice = vi.fn(() => new Promise<{ device_id: string; user_label: string; changed: boolean }>((resolve) => { finish = () => resolve({ device_id: "device.tv", user_label: "TV", changed: true }); }));
    render(<DevicesPage devices={two("visible")} labelClient={client(labelDevice)} onChanged={vi.fn()} />);
    fireEvent.click(screen.getByRole("button", { name: /^More actions for Living Room TV/ }));
    fireEvent.click(screen.getByRole("menuitem", { name: "Rename…" }));
    fireEvent.change(screen.getByLabelText("Device label for Living Room TV"), { target: { value: "TV" } });
    screen.getByRole("button", { name: "Save label" }).focus();
    fireEvent.click(screen.getByRole("button", { name: "Save label" }));
    const text = screen.getByText(/is not treated as offline/);
    fireEvent.mouseDown(text);
    (document.activeElement as HTMLElement).blur();
    finish();
    await waitFor(() => expect(screen.queryByLabelText("Device label for Living Room TV")).toBeNull());
    expect(document.activeElement).not.toBe(screen.getByRole("heading", { name: "Devices on your network" }));
  });

  it("returns focus to the menu button after a failed save when the user came back to the form", async () => {
    let fail: () => void = () => undefined;
    const labelDevice = vi.fn(() => new Promise<never>((_, reject) => { fail = () => reject(new SetupRequestError("controller_unavailable", "down", 503)); }));
    render(<DevicesPage devices={two("visible")} labelClient={client(labelDevice)} onChanged={vi.fn()} />);
    fireEvent.click(screen.getByRole("button", { name: /^More actions for Living Room TV/ }));
    fireEvent.click(screen.getByRole("menuitem", { name: "Rename…" }));
    fireEvent.change(screen.getByLabelText("Device label for Living Room TV"), { target: { value: "TV" } });
    fireEvent.click(screen.getByRole("button", { name: "Save label" }));
    screen.getByRole("searchbox", { name: "Search devices" }).focus();
    fail();
    await screen.findByRole("alert");
    const cancel = screen.getByRole("button", { name: "Cancel" });
    cancel.focus();
    fireEvent.click(cancel);
    expect(document.activeElement).toBe(screen.getByRole("button", { name: /^More actions for Living Room TV/ }));
  });

  it("reports a label write that fails after its row was shown again", async () => {
    let fail: () => void = () => undefined;
    const labelDevice = vi.fn(() => new Promise<never>((_, reject) => { fail = () => reject(new SetupRequestError("controller_unavailable", "down", 503)); }));
    const lamp = parseDeviceDetail({ scope_id: "scope.home", as_of: "2026-09-10T12:00:00Z", truncated: false, device: two("visible").devices[1], evidence: [] });
    render(<DevicesPage devices={two("visible")} labelClient={client(labelDevice)} onChanged={vi.fn()} loadDetail={vi.fn(async () => lamp)} />);
    fireEvent.click(screen.getByRole("button", { name: /^More actions for Living Room TV/ }));
    fireEvent.click(screen.getByRole("menuitem", { name: "Clear label" }));
    fireEvent.click(screen.getByRole("button", { name: "Confirm clear label" }));
    fireEvent.click(screen.getByRole("button", { name: /^Lamp/ }));
    fireEvent.click(await screen.findByRole("button", { name: "Back to devices" }));
    fail();
    expect((await screen.findByRole("alert")).textContent).toContain("could not update this label");
  });

  it("forgets the remembered control after a click while focus was on the page body", async () => {
    let finish: () => void = () => undefined;
    const labelDevice = vi.fn(() => new Promise<{ device_id: string; user_label: string; changed: boolean }>((resolve) => { finish = () => resolve({ device_id: "device.tv", user_label: "TV", changed: true }); }));
    render(<DevicesPage devices={two("visible")} labelClient={client(labelDevice)} onChanged={vi.fn()} />);
    fireEvent.click(screen.getByRole("button", { name: /^More actions for Living Room TV/ }));
    fireEvent.click(screen.getByRole("menuitem", { name: "Rename…" }));
    fireEvent.change(screen.getByLabelText("Device label for Living Room TV"), { target: { value: "TV" } });
    screen.getByRole("button", { name: "Save label" }).focus();
    fireEvent.click(screen.getByRole("button", { name: "Save label" }));
    // A browser moves focus from the now-disabled button to the page body;
    // jsdom keeps it there, so the page body is stood in for it.
    const onBody = vi.spyOn(document, "activeElement", "get").mockReturnValue(document.body);
    fireEvent.mouseDown(document.body);
    onBody.mockRestore();
    const heading = screen.getByRole("heading", { name: "Devices on your network" });
    const headingFocus = vi.spyOn(heading, "focus");
    finish();
    await waitFor(() => expect(screen.queryByLabelText("Device label for Living Room TV")).toBeNull());
    expect(headingFocus).not.toHaveBeenCalled();
  });

  it("matches names however their accents are encoded", () => {
    render(<DevicesPage devices={parseDeviceList({ configured: true, scope_id: "scope.home", as_of: "2026-09-10T12:00:00Z", truncated: false,
      devices: [{ id: "device.cafe", user_label: "Cafe\u0301 Speaker", first_seen: "2026-09-09T20:00:00Z", last_seen: "2026-09-10T11:59:00Z", state: "visible" }] })} />);
    fireEvent.change(screen.getByRole("searchbox", { name: "Search devices" }), { target: { value: "caf\u00e9" } });
    expect(screen.getAllByRole("row")).toHaveLength(2);
  });

  it("matches a Greek prefix that ends in sigma", () => {
    render(<DevicesPage devices={parseDeviceList({ configured: true, scope_id: "scope.home", as_of: "2026-09-10T12:00:00Z", truncated: false,
      devices: [{ id: "device.oskar", user_label: "ΟΣΚΑΡ", first_seen: "2026-09-09T20:00:00Z", last_seen: "2026-09-10T11:59:00Z", state: "visible" }] })} />);
    fireEvent.change(screen.getByRole("searchbox", { name: "Search devices" }), { target: { value: "ΟΣ" } });
    expect(screen.getAllByRole("row")).toHaveLength(2);
    // A name that ends in sigma matches a query typed with the medial form.
    fireEvent.change(screen.getByRole("searchbox", { name: "Search devices" }), { target: { value: "σκαρ" } });
    expect(screen.getAllByRole("row")).toHaveLength(2);
  });

  it("still moves focus to the heading after a click on the field that had it", () => {
    const { rerender } = render(<DevicesPage devices={two("visible")} labelClient={client(vi.fn())} onChanged={vi.fn()} />);
    fireEvent.click(screen.getByRole("button", { name: /^Visible now/ }));
    fireEvent.click(screen.getByRole("button", { name: /^More actions for Lamp/ }));
    fireEvent.click(screen.getByRole("menuitem", { name: "Rename…" }));
    const field = screen.getByLabelText("Device label for Lamp");
    expect(document.activeElement).toBe(field);
    fireEvent.mouseDown(field);
    rerender(<DevicesPage devices={two("uncertain")} labelClient={client(vi.fn())} onChanged={vi.fn()} />);
    expect(document.activeElement).toBe(screen.getByRole("heading", { name: "Devices on your network" }));
  });

  it("keeps the clear review and its progress when labels are the only action", () => {
    render(<DevicesPage devices={two("visible")} labelClient={client(vi.fn(() => new Promise<never>(() => undefined)))} onChanged={vi.fn()} />);
    fireEvent.click(screen.getByRole("button", { name: /^More actions for Living Room TV/ }));
    fireEvent.click(screen.getByRole("menuitem", { name: "Clear label" }));
    fireEvent.click(screen.getByRole("button", { name: "Confirm clear label" }));
    expect(screen.getByRole("button", { name: "Clearing…" })).toBeTruthy();
  });

  it("leaves focus where the user moved it when a rename settles later", async () => {
    let finish: () => void = () => undefined;
    const labelDevice = vi.fn(() => new Promise<{ device_id: string; user_label: string; changed: boolean }>((resolve) => { finish = () => resolve({ device_id: "device.tv", user_label: "TV", changed: true }); }));
    render(<DevicesPage devices={two("visible")} labelClient={client(labelDevice)} onChanged={vi.fn()} />);
    fireEvent.click(screen.getByRole("button", { name: /^More actions for Living Room TV/ }));
    fireEvent.click(screen.getByRole("menuitem", { name: "Rename…" }));
    fireEvent.change(screen.getByLabelText("Device label for Living Room TV"), { target: { value: "TV" } });
    fireEvent.click(screen.getByRole("button", { name: "Save label" }));
    const search = screen.getByRole("searchbox", { name: "Search devices" });
    search.focus();
    finish();
    await waitFor(() => expect(screen.queryByLabelText("Device label for Living Room TV")).toBeNull());
    expect(document.activeElement).toBe(search);
  });
});
