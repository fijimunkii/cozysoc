import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { TabReturns } from "../auto-read";
import { DevicesPage } from "./DevicesPage";
import { parseDeviceDetail } from "./detail";
import { parseDeviceList } from "./devices";

const devices = parseDeviceList({ configured: true, scope_id: "scope.home", as_of: "2026-09-10T13:00:00Z", truncated: false, devices: [{ id: "device.one", user_label: "Speaker", first_seen: "2026-09-10T12:00:00Z", last_seen: "2026-09-10T12:59:00Z", state: "visible" }] });
const detail = parseDeviceDetail({ scope_id: "scope.home", as_of: "2026-09-10T13:00:00Z", truncated: false, device: devices.devices[0], evidence: [] });
const otherScope = parseDeviceList({ configured: true, scope_id: "scope.other", as_of: "2026-09-10T13:01:00Z", truncated: false, devices: [{ ...devices.devices[0]!, user_label: "New scope device" }] });

describe("Devices evidence navigation", () => {
  it("goes back to the list after the tab was away, instead of showing evidence read before it", async () => {
    const loadDetail = vi.fn(async () => detail);
    const page = (returns: number) => <TabReturns.Provider value={returns}><DevicesPage devices={devices} loadDetail={loadDetail} /></TabReturns.Provider>;
    const { rerender } = render(page(0));
    fireEvent.click(screen.getByRole("button", { description: "Opens this device's evidence." }));
    await screen.findByRole("heading", { name: "Speaker" });
    rerender(page(1));
    expect(screen.queryByRole("button", { name: "Back to devices" })).toBeNull();
    expect(screen.getByRole("heading", { name: "Devices on your network" })).toBeTruthy();
    // Nothing is read again until the person opens the evidence.
    expect(loadDetail).toHaveBeenCalledTimes(1);
    // Opening it right away works: the old view being set aside does not undo it.
    fireEvent.click(screen.getByRole("button", { description: "Opens this device's evidence." }));
    expect(await screen.findByRole("heading", { name: "Speaker" })).toBeTruthy();
    expect(loadDetail).toHaveBeenCalledTimes(2);
  });

  it("loads device detail only when explicitly opened and returns to the list", async () => {
    const loadDetail = vi.fn(async () => detail);
    render(<DevicesPage devices={devices} loadDetail={loadDetail} />);
    expect(loadDetail).not.toHaveBeenCalled();
    const open = screen.getByRole("button", { description: "Opens this device's evidence." });
    open.focus();
    fireEvent.click(open);
    const detailHeading = await screen.findByRole("heading", { name: "Speaker" });
    await waitFor(() => expect(document.activeElement).toBe(detailHeading));
    expect(loadDetail).toHaveBeenCalledWith("device.one");
    fireEvent.click(screen.getByRole("button", { name: "Back to devices" }));
    expect(document.activeElement).toBe(screen.getByRole("heading", { name: "Devices on your network" }));
  });

  it("keeps focus in the evidence view through loading, failure, and retry", async () => {
    let rejectRead: (error: Error) => void = () => undefined;
    const loadDetail = vi.fn()
      .mockImplementationOnce(() => new Promise<typeof detail>((_resolve, reject) => { rejectRead = reject; }))
      .mockResolvedValue(detail);
    render(<DevicesPage devices={devices} loadDetail={loadDetail} />);
    fireEvent.click(screen.getByRole("button", { description: "Opens this device's evidence." }));
    expect(document.activeElement).toBe(screen.getByRole("heading", { name: "Reading device evidence" }));
    await act(async () => { rejectRead(new Error("offline")); });
    expect(document.activeElement).toBe(screen.getByRole("heading", { name: "Device evidence is unavailable" }));
    fireEvent.click(screen.getByRole("button", { name: "Retry evidence" }));
    const detailHeading = await screen.findByRole("heading", { name: "Speaker" });
    await waitFor(() => expect(document.activeElement).toBe(detailHeading));
    fireEvent.click(screen.getByRole("button", { name: "Back to devices" }));
    expect(document.activeElement).toBe(screen.getByRole("heading", { name: "Devices on your network" }));
  });

  it("keeps read-only/demo rows from exposing live evidence fetch controls", () => {
    render(<DevicesPage devices={devices} />);
    expect(screen.queryByRole("button", { description: "Opens this device's evidence." })).toBeNull();
  });

  it("closes old evidence when a refreshed device list changes scope", async () => {
    const { rerender } = render(<DevicesPage devices={devices} loadDetail={async () => detail} />);
    fireEvent.click(screen.getByRole("button", { description: "Opens this device's evidence." }));
    await screen.findByRole("heading", { name: "Speaker" });
    rerender(<DevicesPage devices={otherScope} loadDetail={async () => detail} />);
    expect(screen.queryByRole("heading", { name: "Speaker" })).toBeNull();
    expect(screen.getByRole("heading", { name: "Devices on your network" })).toBe(document.activeElement);
    expect(screen.getByText("New scope device")).toBeTruthy();
  });

  it("closes detail when its device leaves the retained list", async () => {
    const { rerender } = render(<DevicesPage devices={devices} loadDetail={async () => detail} />);
    fireEvent.click(screen.getByRole("button", { description: "Opens this device's evidence." }));
    await screen.findByRole("heading", { name: "Speaker" });
    const empty = parseDeviceList({ configured: true, scope_id: "scope.home", as_of: "2026-09-10T13:01:00Z", truncated: false, devices: [] });
    rerender(<DevicesPage devices={empty} loadDetail={async () => detail} />);
    expect(screen.queryByRole("heading", { name: "Speaker" })).toBeNull();
    expect(screen.getByRole("heading", { name: "Devices on your network" })).toBe(document.activeElement);
  });

  it("ignores an in-flight detail read after scope changes", async () => {
    let finishRead: (value: typeof detail) => void = () => undefined;
    const loadDetail = vi.fn(() => new Promise<typeof detail>((resolve) => { finishRead = resolve; }));
    const { rerender } = render(<DevicesPage devices={devices} loadDetail={loadDetail} />);
    fireEvent.click(screen.getByRole("button", { description: "Opens this device's evidence." }));
    expect(screen.getByRole("heading", { name: "Reading device evidence" })).toBeTruthy();
    rerender(<DevicesPage devices={otherScope} loadDetail={loadDetail} />);
    await act(async () => { finishRead(detail); });
    expect(screen.queryByRole("heading", { name: "Speaker" })).toBeNull();
    expect(screen.getByRole("heading", { name: "Devices on your network" })).toBe(document.activeElement);
  });

  it("rejects detail from a scope different from the current list", async () => {
    const wrongScope = { ...detail, scope_id: "scope.other" };
    render(<DevicesPage devices={devices} loadDetail={async () => wrongScope} />);
    fireEvent.click(screen.getByRole("button", { description: "Opens this device's evidence." }));
    expect((await screen.findByText(/different network scope/)).textContent).toContain("Refresh the device list");
    expect(screen.queryByRole("heading", { name: "Speaker" })).toBeNull();
  });
});
