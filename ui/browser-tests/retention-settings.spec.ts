import AxeBuilder from "@axe-core/playwright";
import { expect, test } from "@playwright/test";

import { demoCapabilitiesRaw, demoStatusRaw } from "../src/demo/tools";
import { retentionPreviewFixture, retentionSettingsFixture } from "../src/tools/retention-fixtures.test-helper";

test("the standard retention setting previews, needs confirmation, reports an unknown outcome, and reflows", async ({ page }) => {
  const asOf = new Date().toISOString();
  let applies = 0;
  let retentionReads = 0;
  const bodies: unknown[] = [];
  await page.route("**/api/**", async (route) => {
    const path = new URL(route.request().url()).pathname;
    const reply = (value: unknown, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(value) });
    switch (path) {
      case "/api/session": return reply({ csrf_token: "c".repeat(43) });
      case "/api/coverage": return reply({ as_of: asOf, reports: [] });
      case "/api/devices": return reply({ configured: false, as_of: asOf, devices: [], truncated: false });
      case "/api/status": return reply(demoStatusRaw);
      case "/api/capabilities": return reply(demoCapabilitiesRaw);
      case "/api/devices/deletions": return reply({ deletions: [], truncated: false });
      case "/api/adguard/status": return reply({ connected: false });
      case "/api/opnsense/status": return reply({ connected: false });
      case "/api/opnsense/neighbors": return reply({ scope_enrolled: false, as_of: new Date().toISOString(), reports: [], truncated: false });
      case "/api/storage": return reply({
        as_of: asOf, quota_state: "current", database_bytes: 1048576, used_bytes: 1048576, reusable_bytes: 0, max_bytes: 1073741824,
        filesystem_state: "current", filesystem_supported: true, filesystem_total_bytes: 1073741824, filesystem_available_bytes: 536870912,
        retention: [{ class: "ephemeral", duration_seconds: 86400 }, { class: "short", duration_seconds: 604800 },
          { class: "standard", duration_seconds: 2592000 }, { class: "audit", duration_seconds: 15552000 }],
        inventory: { batch_evidence_records: 0, other_observations: 0, identity_claims: 0, coverage_samples: 0, findings: 0, audit_events: 0, saved_check_selections: 0, labeled_devices: 0 },
        device_deletions: { pending: 0, stuck: 0, stuck_error_classes: [] },
        retention_apply: { state: "idle" },
      });
      case "/api/storage/retention":
        retentionReads++;
        return reply(retentionReads === 1 ? retentionSettingsFixture() : retentionSettingsFixture({ saved: true, standard_seconds: 7 * 86400, previous_seconds: 30 * 86400,
          changed_at: asOf, apply: { state: "stuck", phase: "batches", changed_at: asOf, attempts: 1, error_class: "work-budget", next_attempt_at: asOf } }));
      case "/api/storage/retention/preview":
        bodies.push(route.request().postDataJSON());
        return reply(retentionPreviewFixture(7));
      case "/api/storage/retention/apply":
        applies++;
        bodies.push(route.request().postDataJSON());
        return reply({ error: "status_unknown", message: "read the retention setting to see whether it changed" }, 503);
      default: return reply({ error: "unavailable" }, 503);
    }
  });
  await page.setViewportSize({ width: 320, height: 740 });
  await page.goto("/");
  await expect(page.getByRole("status", { name: "Live controller data" })).toBeVisible();
  await page.getByRole("button", { name: "Tools", exact: true }).click();
  await page.getByRole("button", { name: /^Storage/ }).click();
  await expect(page.getByRole("heading", { name: "Standard retention setting" })).toBeVisible();
  await expect(page.getByRole("radio", { name: "30 days (current) (default)" })).toBeChecked();
  await expect(page.getByRole("button", { name: /Refresh retention setting|Read deletion status/ })).toHaveCount(0);
  // The period is stated once, by the setting, which withholds it when in doubt.
  await expect(page.getByText(/Standard evidence is kept for 30 days/)).toBeVisible();
  await expect(page.getByText("Device evidence kept for")).toHaveCount(0);
  await expect(page.getByRole("heading", { name: "Stored data inventory" })).toBeHidden();
  await page.getByRole("radio", { name: "7 days" }).check();
  await page.getByRole("button", { name: "Preview change" }).click();
  const preview = page.getByRole("group", { name: "Retention change preview" });
  await expect(preview).toContainText("30 days → 7 days (shorter)");
  await expect(preview).toContainText("keep that shorter expiry");
  const confirm = page.getByRole("button", { name: "Set standard retention to 7 days" });
  await expect(confirm).toBeDisabled();
  let result = await new AxeBuilder({ page }).withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa"]).analyze();
  expect(result.violations).toEqual([]);
  await page.getByRole("checkbox", { name: /expire and cannot be brought back/ }).check();
  expect(applies).toBe(0);
  await confirm.click();
  await expect(page.getByText(/The result is unknown/)).toBeVisible();
  await expect(page.getByText("Stopped, not complete")).toBeVisible();
  expect(applies).toBe(1);
  expect(bodies).toEqual([{ standard_days: 7 }, { review_id: "r".repeat(43) }]);
  await page.evaluate(() => { document.documentElement.style.fontSize = "200%"; });
  const widths = await page.evaluate(() => ({ viewport: window.innerWidth, content: document.documentElement.scrollWidth }));
  expect(widths.content).toBeLessThanOrEqual(widths.viewport + 1);
  result = await new AxeBuilder({ page }).withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa"]).analyze();
  expect(result.violations).toEqual([]);
});
