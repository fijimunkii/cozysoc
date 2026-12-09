import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { TabReturns } from "../auto-read";
import { SetupRequestError, type DeviceCorrectionClient, type DeviceLabelClient } from "../setup/setup";
import { DevicesPage } from "./DevicesPage";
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
  it("starts an open label edit and the correction lists over, and keeps the list itself", async () => {
    const loadMerges = vi.fn(async () => ({ configured: true as const, scope_id: "scope.home", merges: [] }));
    const correction = { mergeDevices: vi.fn(), unmergeDevices: vi.fn() } as unknown as DeviceCorrectionClient;
    const page = (returns: number) => <TabReturns.Provider value={returns}>
      <DevicesPage devices={devices} labelClient={client(vi.fn())} correctionClient={correction} loadMerges={loadMerges} onChanged={() => undefined} />
    </TabReturns.Provider>;
    const { rerender } = render(page(0));
    await waitFor(() => expect(loadMerges).toHaveBeenCalledTimes(1));
    const table = screen.getByRole("table");
    fireEvent.click(screen.getByRole("button", { name: "Rename Living Room TV" }));
    expect(screen.getByLabelText("Device label for Living Room TV")).toBeTruthy();
    rerender(page(1));
    // The half-made edit is gone and the corrections are read again.
    expect(screen.queryByLabelText("Device label for Living Room TV")).toBeNull();
    expect(screen.getByRole("button", { name: "Rename Living Room TV" })).toBeTruthy();
    await waitFor(() => expect(loadMerges).toHaveBeenCalledTimes(2));
    expect(screen.getByRole("table")).toBe(table);
  });
});

describe("DevicesPage labels", () => {
  it("renames a device and asks the parent to reload live state", async () => {
    const labelDevice = vi.fn(async (deviceID: string, label: string) => ({ device_id: deviceID, user_label: label, changed: true }));
    const onChanged = vi.fn();
    render(<DevicesPage devices={devices} labelClient={client(labelDevice)} onChanged={onChanged} />);
    fireEvent.click(screen.getByRole("button", { name: "Rename Living Room TV" }));
    fireEvent.change(screen.getByLabelText("Device label for Living Room TV"), { target: { value: "Kitchen TV" } });
    fireEvent.click(screen.getByRole("button", { name: "Save label" }));
    await waitFor(() => expect(labelDevice).toHaveBeenCalledWith("device.one", "Kitchen TV"));
    expect(onChanged).toHaveBeenCalledTimes(1);
  });

  it("clears only the label and reloads live state", async () => {
    const labelDevice = vi.fn(async (deviceID: string, label: string) => ({ device_id: deviceID, user_label: label, changed: true }));
    const onChanged = vi.fn();
    render(<DevicesPage devices={devices} labelClient={client(labelDevice)} onChanged={onChanged} />);
    fireEvent.click(screen.getByRole("button", { name: /^Clear label/ }));
    expect(labelDevice).not.toHaveBeenCalled();
    expect(screen.getByRole("group", { name: "Clear label review" }).textContent).toContain("older audit entries may still contain past label text");
    fireEvent.click(screen.getByRole("button", { name: "Keep label" }));
    expect(labelDevice).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: /^Clear label/ }));
    fireEvent.click(screen.getByRole("button", { name: "Confirm clear label" }));
    await waitFor(() => expect(labelDevice).toHaveBeenCalledWith("device.one", ""));
    expect(onChanged).toHaveBeenCalledTimes(1);
  });

  it("rejects a stale clear review after the label changes", () => {
    const labelDevice = vi.fn();
    const { rerender } = render(<DevicesPage devices={devices} labelClient={client(labelDevice)} onChanged={vi.fn()} />);
    fireEvent.click(screen.getByRole("button", { name: /^Clear label/ }));
    const changed = parseDeviceList({ ...devices, devices: [{ ...devices.devices[0]!, user_label: "Kitchen TV" }] });
    rerender(<DevicesPage devices={changed} labelClient={client(labelDevice)} onChanged={vi.fn()} />);
    fireEvent.click(screen.getByRole("button", { name: "Confirm clear label" }));
    expect(labelDevice).not.toHaveBeenCalled();
    expect(screen.getByRole("alert").textContent).toContain("The label changed");
  });

  it("keeps a scoped not-found error local to the row", async () => {
    const labelDevice = vi.fn(async () => { throw new SetupRequestError("not_found", "not found", 404); });
    render(<DevicesPage devices={devices} labelClient={client(labelDevice)} onChanged={vi.fn()} />);
    fireEvent.click(screen.getByRole("button", { name: "Rename Living Room TV" }));
    fireEvent.change(screen.getByLabelText("Device label for Living Room TV"), { target: { value: "Kitchen TV" } });
    fireEvent.click(screen.getByRole("button", { name: "Save label" }));
    expect((await screen.findByRole("alert")).textContent).toContain("no longer available in the current authorized scope");
  });

  it("blocks untrimmed labels before submission", () => {
    const labelDevice = vi.fn();
    render(<DevicesPage devices={devices} labelClient={client(labelDevice)} onChanged={vi.fn()} />);
    fireEvent.click(screen.getByRole("button", { name: "Rename Living Room TV" }));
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
