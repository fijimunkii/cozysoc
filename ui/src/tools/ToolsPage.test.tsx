import { act, fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { demoCapabilitiesRaw, demoStatusRaw } from "../demo/tools";
import { parseToolsSnapshot } from "./tools";
import { ToolsPage } from "./ToolsPage";
import { parseStorageOverview } from "./storage";
import { parseRetentionApplyResult, parseRetentionPreview, parseRetentionSettings } from "./retention";
import { retentionApplyFixture, retentionPreviewFixture, retentionSettingsFixture } from "./retention-fixtures.test-helper";

describe("ToolsPage", () => {
  it("labels a release controller as a release build", () => {
    render(<ToolsPage tools={parseToolsSnapshot({ ...demoStatusRaw, controller_version: "0.1.1", build_channel: "release" }, demoCapabilitiesRaw)} onNavigate={() => undefined} />);
    expect(screen.getByText("0.1.1 · release build")).toBeTruthy();
  });

  it("keeps candidate and unmeasured claims explicit", () => {
    render(<ToolsPage tools={parseToolsSnapshot(demoStatusRaw, demoCapabilitiesRaw)} onNavigate={() => undefined} />);
    expect(screen.getByRole("heading", { name: "Local Cozy SOC controller" })).toBeTruthy();
    expect(screen.getByText("synthetic-demo · unsigned developer build")).toBeTruthy();
    expect(screen.getByRole("heading", { name: "Device Watch" })).toBeTruthy();
    expect(screen.getByText("Candidate; release validation is still pending.")).toBeTruthy();
    expect(screen.getByText("Not measured yet")).toBeTruthy();
    expect(screen.getByText("Built into Cozy SOC")).toBeTruthy();
    expect(screen.getAllByText("Verification passed").length).toBeGreaterThan(0);
    expect(screen.getByText("Coverage is still evaluated separately from this lifecycle state.")).toBeTruthy();
    expect(screen.getByText(/no separate engine UI/i)).toBeTruthy();
    expect(screen.getByRole("heading", { name: "What this capability collects" })).toBeTruthy();
    expect(screen.getByText("Collection starts only after network enrollment and separate Device Watch enablement. Device Watch sends no discovery probes or scans.")).toBeTruthy();
    expect(screen.getByText("Packet payloads and browsing history.")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Enable Device Watch" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Disable Device Watch" })).toBeNull();
    expect(screen.queryByText(/fully protected/i)).toBeNull();
  });

  it("offers an on-demand device deletion status read in live mode only", async () => {
    const load = vi.fn(async () => ({ deletions: [], truncated: false }));
    const { unmount } = render(<ToolsPage tools={parseToolsSnapshot(demoStatusRaw, demoCapabilitiesRaw)} mode="live" loadDeletions={load} onNavigate={() => undefined} />);
    expect(screen.getByRole("heading", { level: 2, name: "Device deletions" })).toBeTruthy();
    expect(load).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "Read deletion status" }));
    expect(await screen.findByText("No device deletions are pending, stuck or recently completed.")).toBeTruthy();
    expect(load).toHaveBeenCalledTimes(1);
    unmount();
    render(<ToolsPage tools={parseToolsSnapshot(demoStatusRaw, demoCapabilitiesRaw)} onNavigate={() => undefined} />);
    expect(screen.queryByRole("heading", { name: "Device deletions" })).toBeNull();
  });

  it("routes Device Watch back to internal evidence views", () => {
    const navigate = vi.fn();
    render(<ToolsPage tools={parseToolsSnapshot(demoStatusRaw, demoCapabilitiesRaw)} onNavigate={navigate} />);
    fireEvent.click(screen.getByRole("button", { name: "View devices" }));
    fireEvent.click(screen.getByRole("button", { name: "View activity" }));
    fireEvent.click(screen.getByRole("button", { name: "View coverage" }));
    expect(navigate.mock.calls.map(([page]) => page)).toEqual(["devices", "activity", "coverage"]);
  });

  it("explains live database usage and retention without treating volume space as quota", () => {
    const storage = parseStorageOverview({
      as_of: "2026-09-25T12:00:00Z", quota_state: "pressure", database_bytes: 80 * 1048576,
      used_bytes: 70 * 1048576, reusable_bytes: 10 * 1048576, max_bytes: 100 * 1048576,
      filesystem_state: "full", filesystem_supported: true, filesystem_total_bytes: 1000 * 1048576,
      filesystem_available_bytes: 0, retention: [
        { class: "ephemeral", duration_seconds: 86400 }, { class: "short", duration_seconds: 7 * 86400 },
        { class: "standard", duration_seconds: 30 * 86400 }, { class: "audit", duration_seconds: 180 * 86400 },
      ],
      inventory: { batch_evidence_records: 12, other_observations: 1, identity_claims: 2, coverage_samples: 3, findings: 0, audit_events: 4, saved_check_selections: 1, labeled_devices: 2 },
      device_deletions: { pending: 1, stuck: 2, oldest_stuck_requested_at: "2026-09-25T11:00:00Z", stuck_error_classes: ["work-budget", "storage"] },
      retention_apply: { state: "stuck", phase: "batches", changed_at: "2026-09-25T10:00:00Z", attempts: 2, error_class: "corrupt-evidence", next_attempt_at: "2026-09-25T12:02:00Z" },
    });
    render(<ToolsPage tools={parseToolsSnapshot(demoStatusRaw, demoCapabilitiesRaw)} storage={storage} onNavigate={() => undefined} />);
    expect(screen.getByText("70 MiB")).toBeTruthy();
    expect(screen.getByText("100 MiB · Approaching quota")).toBeTruthy();
    expect(screen.getByText("0 MiB available · Volume full")).toBeTruthy();
    expect(screen.getByText("180 days")).toBeTruthy();
    expect(screen.getByRole("heading", { name: "Stored data inventory" })).toBeTruthy();
    expect(screen.getByText("Device Watch evidence records")).toBeTruthy();
    expect(screen.getByText(/^2 stuck, not complete, oldest requested .+ \(work budget exhausted, storage error\) · 1 in progress$/)).toBeTruthy();
    expect(screen.getByText(/^Stopped, not complete \(corrupt evidence\); retrying .+$/)).toBeTruthy();
  });

  it("shows an unreadable work summary as unavailable and keeps the rest of storage", () => {
    const storage = parseStorageOverview({
      as_of: "2026-09-25T12:00:00Z", quota_state: "current", database_bytes: 80 * 1048576,
      used_bytes: 70 * 1048576, reusable_bytes: 10 * 1048576, max_bytes: 100 * 1048576,
      filesystem_state: "current", filesystem_supported: true, filesystem_total_bytes: 1000 * 1048576,
      filesystem_available_bytes: 500 * 1048576, retention: [
        { class: "ephemeral", duration_seconds: 86400 }, { class: "short", duration_seconds: 7 * 86400 },
        { class: "standard", duration_seconds: 7 * 86400 }, { class: "audit", duration_seconds: 180 * 86400 },
      ],
      inventory: { batch_evidence_records: 12, other_observations: 1, identity_claims: 2, coverage_samples: 3, findings: 0, audit_events: 4, saved_check_selections: 1, labeled_devices: 2 },
      device_deletions: { unavailable: true, pending: 0, stuck: 0, stuck_error_classes: [] },
      retention_apply: { unavailable: true },
    });
    render(<ToolsPage tools={parseToolsSnapshot(demoStatusRaw, demoCapabilitiesRaw)} storage={storage} onNavigate={() => undefined} />);
    expect(screen.getAllByText("Status unavailable")).toHaveLength(2);
    expect(screen.getByText("70 MiB")).toBeTruthy();
  });

  it("offers the retention setting only in live mode, with storage read and a mutation client", async () => {
    const tools = parseToolsSnapshot(demoStatusRaw, demoCapabilitiesRaw);
    const storage = parseStorageOverview({
      as_of: "2026-09-25T12:00:00Z", quota_state: "current", database_bytes: 1048576, used_bytes: 1048576, reusable_bytes: 0, max_bytes: 100 * 1048576,
      filesystem_state: "current", filesystem_supported: true, filesystem_total_bytes: 1000 * 1048576, filesystem_available_bytes: 500 * 1048576,
      retention: [{ class: "ephemeral", duration_seconds: 86400 }, { class: "short", duration_seconds: 7 * 86400 },
        { class: "standard", duration_seconds: 30 * 86400 }, { class: "audit", duration_seconds: 180 * 86400 }],
      inventory: { batch_evidence_records: 0, other_observations: 0, identity_claims: 0, coverage_samples: 0, findings: 0, audit_events: 0, saved_check_selections: 0, labeled_devices: 0 },
      device_deletions: { pending: 0, stuck: 0, stuck_error_classes: [] }, retention_apply: { state: "idle" },
    });
    const load = vi.fn(async () => parseRetentionSettings(retentionSettingsFixture()));
    const client = { previewRetention: vi.fn(), applyRetention: vi.fn() };
    const demo = render(<ToolsPage tools={tools} storage={storage} mode="demo" retentionClient={client} loadRetention={load} onNavigate={() => undefined} />);
    expect(screen.queryByRole("heading", { name: "Standard retention setting" })).toBeNull();
    demo.unmount();
    // Without the storage overview, its unavailable notice stands alone.
    const unread = render(<ToolsPage tools={tools} storage={null} storageError="Storage information is temporarily unavailable." mode="live" retentionClient={client} loadRetention={load} onNavigate={() => undefined} />);
    expect(screen.queryByRole("heading", { name: "Standard retention setting" })).toBeNull();
    unread.unmount();
    expect(load).not.toHaveBeenCalled();
    await act(async () => { render(<ToolsPage tools={tools} storage={storage} mode="live" retentionClient={client} loadRetention={load} onNavigate={() => undefined} />); });
    expect(screen.getByRole("heading", { name: "Standard retention setting" })).toBeTruthy();
    expect(load).toHaveBeenCalledTimes(1);
    expect(client.previewRetention).not.toHaveBeenCalled();
  });

  it("keeps the retention control and its notice when the storage re-read after a change fails", async () => {
    const tools = parseToolsSnapshot(demoStatusRaw, demoCapabilitiesRaw);
    const storage = parseStorageOverview({
      as_of: "2026-09-25T12:00:00Z", quota_state: "current", database_bytes: 1048576, used_bytes: 1048576, reusable_bytes: 0, max_bytes: 100 * 1048576,
      filesystem_state: "current", filesystem_supported: true, filesystem_total_bytes: 1000 * 1048576, filesystem_available_bytes: 500 * 1048576,
      retention: [{ class: "ephemeral", duration_seconds: 86400 }, { class: "short", duration_seconds: 7 * 86400 },
        { class: "standard", duration_seconds: 30 * 86400 }, { class: "audit", duration_seconds: 180 * 86400 }],
      inventory: { batch_evidence_records: 0, other_observations: 0, identity_claims: 0, coverage_samples: 0, findings: 0, audit_events: 0, saved_check_selections: 0, labeled_devices: 0 },
      device_deletions: { pending: 0, stuck: 0, stuck_error_classes: [] }, retention_apply: { state: "idle" },
    });
    const load = vi.fn(async () => parseRetentionSettings(retentionSettingsFixture()));
    const client = {
      previewRetention: vi.fn(async (days: number) => parseRetentionPreview(retentionPreviewFixture(days), days)),
      applyRetention: vi.fn(async (_id: string, days: number) => parseRetentionApplyResult(retentionApplyFixture(days), days)),
    };
    const page = (overview: typeof storage | null, onRetryStorage: () => void) => <ToolsPage tools={tools} storage={overview}
      storageError={overview ? undefined : "Storage information is temporarily unavailable."} mode="live" retentionClient={client} loadRetention={load}
      onRetryStorage={onRetryStorage} onNavigate={() => undefined} />;
    let view!: ReturnType<typeof render>;
    // The re-read the change asks for fails: the overview is replaced by its notice.
    const onRetryStorage = vi.fn(() => { view.rerender(page(null, onRetryStorage)); });
    await act(async () => { view = render(page(storage, onRetryStorage)); });
    await act(async () => fireEvent.click(screen.getByRole("radio", { name: /^90 days/ })));
    await act(async () => fireEvent.click(screen.getByRole("button", { name: "Preview change" })));
    await act(async () => fireEvent.click(screen.getByRole("button", { name: "Set standard retention to 90 days" })));
    expect(onRetryStorage).toHaveBeenCalledTimes(1);
    expect(screen.getByText("Storage information is temporarily unavailable.")).toBeTruthy();
    expect(screen.getByRole("heading", { name: "Standard retention setting" })).toBeTruthy();
    expect(screen.getByText(/Standard retention is now 90 days \(was 30 days\)/)).toBeTruthy();
    expect(load).toHaveBeenCalledTimes(1);
  });
});
