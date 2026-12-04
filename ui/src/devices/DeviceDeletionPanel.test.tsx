import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { SetupRequestError } from "../setup/setup";
import { DeviceDeletionPanel, DeviceDeletionStatus } from "./DeviceDeletionPanel";
import { DevicesPage } from "./DevicesPage";
import { completeRecord, pendingRecord, readyPreview, reviewID, stuckRecord } from "./deletion-fixtures.test-helper";
import { parseDeviceDeletionList, parseDeviceDeletionPreview, parseDeviceDeletionRecord, type DeviceDeletionClient, type DeviceDeletionPreview } from "./deletion";
import { parseDeviceDetail } from "./detail";
import { parseDeviceList } from "./devices";

const ready = () => parseDeviceDeletionPreview(readyPreview(), "device.one");
const accepted = { outcome: "accepted" as const, deletion: parseDeviceDeletionRecord(pendingRecord) };

function deletionClient(preview: DeviceDeletionPreview, confirm: DeviceDeletionClient["confirmDeviceDeletion"] = vi.fn(async () => accepted)) {
  return { previewDeviceDeletion: vi.fn(async () => preview), confirmDeviceDeletion: vi.fn(confirm) };
}

async function openPreview(client: DeviceDeletionClient, handlers: { onDeleted?: () => void; onUnknown?: () => void } = {}) {
  const view = render(<DeviceDeletionPanel deviceID="device.one" client={client} onDeleted={handlers.onDeleted ?? vi.fn()} onUnknown={handlers.onUnknown ?? vi.fn()} />);
  fireEvent.click(screen.getByRole("button", { name: "Preview deletion" }));
  await screen.findByRole("group");
  return view;
}

describe("DeviceDeletionPanel preview", () => {
  it("shows what is removed, every remainder and matching settings, with the label as text", async () => {
    const client = deletionClient(ready());
    const { container } = await openPreview(client);
    expect(client.previewDeviceDeletion).toHaveBeenCalledWith("device.one");
    expect(client.confirmDeviceDeletion).not.toHaveBeenCalled();
    const group = screen.getByRole("group", { name: "Review device deletion" });
    expect(screen.getByRole("heading", { name: "Review device deletion" })).toBe(document.activeElement);
    expect(group.textContent).toContain("<img src=x onerror=alert(1)>");
    expect(container.querySelector("img")).toBeNull();
    expect(group.textContent).toContain("02:00:00:00:00:01");
    expect(group.textContent).toContain("fe80::1");
    expect(group.textContent).toContain("3 observations and 6 identity claims");
    expect(group.textContent).toContain("any other device that shares the address loses them too");
    expect(group.textContent).toContain("Saved DNS check selection.0123456789abcdef0123456789abcdef");
    for (const code of ["audit-history", "saved-checks", "other-sources", "other-device-records", "files-outside-controller", "disk-contents", "can-reappear"]) {
      expect(group.textContent).toContain(`Remains text for ${code}.`);
    }
    expect(screen.getByRole("heading", { name: "Deleting it does not remove" })).toBeTruthy();
  });

  it("shows a refusal that names each correction and offers no confirmation", async () => {
    const refused = parseDeviceDeletionPreview({ device_id: "device.one", state: "refused", hardware_addresses: [], current_addresses: [], remains: [], settings: [],
      refusal: { code: "corrected", message: "This device is part of a merge or split. Undo each correction listed here first, then preview the deletion again.",
        corrections: [{ kind: "merge", source_device_id: "device.one", target_device_id: "device.two" }, { kind: "split", source_device_id: "device.three", target_device_id: "device.one", observation_id: "obs.one" }] } }, "device.one");
    await openPreview(deletionClient(refused));
    const group = screen.getByRole("group", { name: "This device cannot be deleted yet" });
    expect(within(group).getByRole("alert").textContent).toContain("Undo each correction");
    expect(group.textContent).toContain("cozysoc device-unmerge device.one");
    expect(group.textContent).toContain("Group duplicate devices");
    expect(group.textContent).toContain("cozysoc device-unsplit obs.one");
    expect(group.textContent).toContain("Separate an observation");
    expect(screen.queryByRole("button", { name: "Delete device" })).toBeNull();
    expect(screen.queryByRole("textbox")).toBeNull();
  });

  it("shows a deletion already in progress without asking again", async () => {
    const pending = parseDeviceDeletionPreview({ device_id: "device.one", state: "pending", hardware_addresses: [], current_addresses: [], remains: [], settings: [], pending: { ...stuckRecord, device_id: "device.one" } }, "device.one");
    await openPreview(deletionClient(pending));
    const group = screen.getByRole("group", { name: "This device already has a deletion in progress" });
    expect(group.textContent).toContain("Stuck, not complete: a step ran out of its work budget after 3 failed attempts");
    expect(screen.queryByRole("button", { name: "Delete device" })).toBeNull();
  });

  it("reports an unavailable preview without offering a confirmation", async () => {
    const client = { previewDeviceDeletion: vi.fn(async () => { throw new SetupRequestError("unavailable", "private", 503); }), confirmDeviceDeletion: vi.fn() };
    render(<DeviceDeletionPanel deviceID="device.one" client={client} onDeleted={vi.fn()} onUnknown={vi.fn()} />);
    fireEvent.click(screen.getByRole("button", { name: "Preview deletion" }));
    expect((await screen.findByRole("alert")).textContent).toContain("Nothing was changed");
    expect(screen.queryByText("private")).toBeNull();
    expect(screen.getByRole("button", { name: "Retry deletion preview" })).toBeTruthy();
  });
});

describe("DeviceDeletionPanel confirmation", () => {
  it("enables Delete only after the exact word is typed, then sends only the reviewed IDs", async () => {
    const client = deletionClient(ready());
    const onDeleted = vi.fn();
    await openPreview(client, { onDeleted });
    const button = screen.getByRole("button", { name: "Delete device" }) as HTMLButtonElement;
    const input = screen.getByLabelText("Type “delete” to delete this device");
    expect(button.disabled).toBe(true);
    for (const value of ["", "Delete", "delete ", "DELETE", "yes"]) {
      fireEvent.change(input, { target: { value } });
      expect(button.disabled).toBe(true);
      fireEvent.submit(input.closest("form")!);
    }
    expect(client.confirmDeviceDeletion).not.toHaveBeenCalled();
    fireEvent.change(input, { target: { value: "delete" } });
    expect(button.disabled).toBe(false);
    fireEvent.click(button);
    await waitFor(() => expect(onDeleted).toHaveBeenCalledWith(accepted));
    expect(client.confirmDeviceDeletion).toHaveBeenCalledTimes(1);
    expect(client.confirmDeviceDeletion).toHaveBeenCalledWith(reviewID, "device.one");
  });

  it("cancels without confirming and returns focus to the preview button", async () => {
    const client = deletionClient(ready());
    await openPreview(client);
    fireEvent.change(screen.getByLabelText("Type “delete” to delete this device"), { target: { value: "delete" } });
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    expect(client.confirmDeviceDeletion).not.toHaveBeenCalled();
    expect(screen.getByRole("button", { name: "Preview deletion" })).toBe(document.activeElement);
  });

  it.each([
    ["review_expired", 409, "review expired or was already used"],
    ["review_changed", 409, "changed since the preview"],
    ["refused", 409, "refused this deletion"],
    ["not_found", 404, "no longer in the current device view"],
    ["unavailable", 503, "could not accept the deletion"],
    ["csrf_required", 403, "could not authorize this deletion"],
  ])("treats %s as definite: nothing was deleted and a new preview is needed", async (code, status, text) => {
    const onUnknown = vi.fn();
    const client = deletionClient(ready(), async () => { throw new SetupRequestError(code, "private controller message", status); });
    await openPreview(client, { onUnknown });
    fireEvent.change(screen.getByLabelText("Type “delete” to delete this device"), { target: { value: "delete" } });
    fireEvent.click(screen.getByRole("button", { name: "Delete device" }));
    const group = await screen.findByRole("group", { name: "Nothing was deleted" });
    expect(within(group).getByRole("alert").textContent).toContain(text);
    expect(group.textContent).not.toContain("private");
    expect(onUnknown).not.toHaveBeenCalled();
    expect(screen.queryByRole("button", { name: "Delete device" })).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Preview again" }));
    await screen.findByRole("group", { name: "Review device deletion" });
    expect(client.previewDeviceDeletion).toHaveBeenCalledTimes(2);
  });

  it.each([
    ["a lost connection", new SetupRequestError("controller_unavailable", "Unable to reach the local Cozy SOC web service.")],
    ["a status_unknown answer", new SetupRequestError("status_unknown", "unknown", 503)],
    ["an unreadable answer", new SetupRequestError("invalid_response", "The deletion answer was unreadable.")],
    ["a generic 503", new SetupRequestError("request_failed", "failed", 503)],
    ["a non-request error", new TypeError("boom")],
  ])("treats %s after confirmation as an unknown outcome", async (_name, error) => {
    const onUnknown = vi.fn();
    const onDeleted = vi.fn();
    await openPreview(deletionClient(ready(), async () => { throw error; }), { onUnknown, onDeleted });
    fireEvent.change(screen.getByLabelText("Type “delete” to delete this device"), { target: { value: "delete" } });
    fireEvent.click(screen.getByRole("button", { name: "Delete device" }));
    await waitFor(() => expect(onUnknown).toHaveBeenCalledTimes(1));
    expect(onDeleted).not.toHaveBeenCalled();
    expect(screen.queryByText(/Nothing was deleted/)).toBeNull();
  });
});

describe("DeviceDeletionStatus", () => {
  it("shows pending, stuck with a plain-language reason, and complete with counts", async () => {
    const load = vi.fn(async () => parseDeviceDeletionList({ deletions: [pendingRecord, stuckRecord, completeRecord], truncated: true }));
    render(<DeviceDeletionStatus load={load} />);
    expect(screen.getByText(/Status has not been read yet/)).toBeTruthy();
    expect(load).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "Read deletion status" }));
    const list = await screen.findByRole("list", { name: "Device deletion records" });
    const items = within(list).getAllByRole("listitem").map((item) => item.textContent ?? "");
    expect(items[0]).toContain("In progress");
    expect(items[0]).toContain("keeps 1 hardware address.");
    expect(items[1]).toContain("Stuck, not complete: a step ran out of its work budget after 3 failed attempts");
    expect(items[1]).toContain("keeps 2 hardware addresses");
    expect(items[2]).toContain("removed 3 observations, 6 identity claims, 6 links and 1 finding.");
    expect(screen.getByText("More deletions exist than are listed.")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Refresh deletion status" })).toBeTruthy();
  });

  it("reads once on mount when asked, and shows empty and failed reads", async () => {
    const load = vi.fn(async () => parseDeviceDeletionList({ deletions: [], truncated: false }));
    render(<DeviceDeletionStatus load={load} readOnMount />);
    expect((await screen.findByText("No device deletions are pending, stuck or recently completed.")).textContent).toBeTruthy();
    expect(load).toHaveBeenCalledTimes(1);
    const failing = vi.fn(async () => { throw new Error("private"); });
    render(<DeviceDeletionStatus load={failing} readOnMount />);
    expect((await screen.findByRole("alert")).textContent).toContain("Device deletion status is unavailable");
    expect(screen.queryByText("private")).toBeNull();
  });
});

describe("DevicesPage deletion", () => {
  const devices = parseDeviceList({ configured: true, scope_id: "scope.home", as_of: "2026-12-04T12:00:00Z", truncated: false,
    devices: [{ id: "device.one", user_label: "Speaker", first_seen: "2026-12-04T10:00:00Z", last_seen: "2026-12-04T11:59:00Z", state: "visible" }] });
  const detail = parseDeviceDetail({ scope_id: "scope.home", as_of: "2026-12-04T12:00:00Z", truncated: false,
    device: { id: "device.one", user_label: "Speaker", first_seen: "2026-12-04T10:00:00Z", last_seen: "2026-12-04T11:59:00Z", state: "visible" }, evidence: [] });

  async function deleteFromDetail(confirm: DeviceDeletionClient["confirmDeviceDeletion"]) {
    const onChanged = vi.fn();
    const loadDeletions = vi.fn(async () => parseDeviceDeletionList({ deletions: [pendingRecord], truncated: false }));
    render(<DevicesPage devices={devices} onChanged={onChanged} loadDetail={async () => detail} deletionClient={deletionClient(ready(), confirm)} loadDeletions={loadDeletions} />);
    fireEvent.click(screen.getByRole("button", { name: "View evidence" }));
    fireEvent.click(await screen.findByRole("button", { name: "Preview deletion" }));
    fireEvent.change(await screen.findByLabelText("Type “delete” to delete this device"), { target: { value: "delete" } });
    fireEvent.click(screen.getByRole("button", { name: "Delete device" }));
    return { onChanged, loadDeletions };
  }

  it("leaves the hidden device's detail, shows Deletion in progress and reads its status", async () => {
    const { onChanged, loadDeletions } = await deleteFromDetail(async () => accepted);
    const heading = await screen.findByRole("heading", { name: "Deletion in progress" });
    expect(heading).toBe(document.activeElement);
    expect(screen.queryByRole("heading", { name: "Speaker" })).toBeNull();
    expect(onChanged).toHaveBeenCalledTimes(1);
    await waitFor(() => expect(loadDeletions).toHaveBeenCalledTimes(1));
    expect((await screen.findByRole("list", { name: "Device deletion records" })).textContent).toContain("In progress");
    fireEvent.click(screen.getByRole("button", { name: "Dismiss" }));
    expect(screen.queryByRole("heading", { name: "Deletion in progress" })).toBeNull();
  });

  it("after an unknown outcome, says so, refreshes devices and reads the deletion status", async () => {
    const { onChanged, loadDeletions } = await deleteFromDetail(async () => { throw new SetupRequestError("status_unknown", "unknown", 503); });
    expect(await screen.findByRole("heading", { name: "Deletion result unknown" })).toBe(document.activeElement);
    expect(screen.getByText(/whether it was deleted is unknown/)).toBeTruthy();
    expect(onChanged).toHaveBeenCalledTimes(1);
    await waitFor(() => expect(loadDeletions).toHaveBeenCalledTimes(1));
  });

  it("offers no deletion without a live deletion client", async () => {
    render(<DevicesPage devices={devices} onChanged={vi.fn()} loadDetail={async () => detail} />);
    fireEvent.click(screen.getByRole("button", { name: "View evidence" }));
    await screen.findByRole("heading", { name: "Speaker" });
    expect(screen.queryByRole("button", { name: "Preview deletion" })).toBeNull();
  });
});
