import AxeBuilder from "@axe-core/playwright";
import { expect, test } from "@playwright/test";
import { readFile } from "node:fs/promises";

import { demoCapabilitiesRaw, demoStatusRaw } from "../src/demo/tools";
import { diagnosticFixture } from "../src/tools/diagnostics-fixtures.test-helper";

test("live diagnostics load only on request while the other cards read by themselves, stay redacted, and reflow", async ({ page }) => {
  let previewReads = 0;
  await page.route("**/api/**", (route) => {
    const path = new URL(route.request().url()).pathname;
    const reply = (value: unknown, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(value) });
    switch (path) {
      case "/api/session": return reply({ csrf_token: "c".repeat(43) });
      case "/api/coverage": return reply({ as_of: new Date().toISOString(), reports: [] });
      case "/api/devices": return reply({ configured: false, as_of: new Date().toISOString(), devices: [], truncated: false });
      case "/api/status": return reply(demoStatusRaw);
      case "/api/capabilities": return reply(demoCapabilitiesRaw);
      case "/api/devices/deletions": return reply({ deletions: [], truncated: false });
      case "/api/adguard/status": return reply({ connected: false });
      case "/api/opnsense/status": return reply({ connected: false });
      case "/api/opnsense/neighbors": return reply({ scope_enrolled: false, as_of: new Date().toISOString(), reports: [], truncated: false });
      case "/api/diagnostics/preview":
        previewReads++;
        return reply({ ...diagnosticFixture, raw_error: "private /Users/name/token=abc" });
      default: return reply({ error: "unavailable" }, 503);
    }
  });
  await page.setViewportSize({ width: 320, height: 740 });
  await page.goto("/");
  await expect(page.getByRole("status", { name: "Live controller data" })).toBeVisible();
  await page.getByRole("button", { name: "Tools", exact: true }).click();
  const tile = (name: string) => page.getByRole("button", { name: new RegExp(`^${name}`) });
  // The cards that only read stored state or a saved connection have answered without a click.
  await expect(tile("Device deletions")).toContainText("None pending");
  await tile("Device Watch").click();
  await expect(page.getByRole("heading", { name: "What this capability collects" })).toBeVisible();
  await expect(page.getByText("Local macOS ARP and IPv6 neighbor caches for the enrolled network interface.")).toBeVisible();
  await expect(page.getByText("Packet payloads and browsing history.")).toBeVisible();
  // Secondary capability detail is one disclosure away.
  await expect(page.getByText("Candidate; release validation is still pending.").first()).toBeHidden();
  await page.getByText("Platform support, resources and permissions").first().click();
  await expect(page.getByText("Candidate; release validation is still pending.").first()).toBeVisible();
  await tile("Device deletions").click();
  await expect(page.getByText("No device deletions are pending, stuck or recently completed.")).toBeVisible();
  // The external services are asked nothing until the person checks.
  await tile("AdGuard Home").click();
  await expect(page.getByRole("button", { name: "Check AdGuard Home status" })).toBeVisible();
  await tile("OPNsense").click();
  await expect(page.getByRole("button", { name: "Check OPNsense status" })).toBeVisible();
  await expect(page.getByText("No network scope is enrolled for router reports.")).toBeVisible();
  await expect(page.getByRole("button", { name: /^Read / })).toHaveCount(0);
  await tile("Diagnostics").click();
  await expect(page.getByRole("heading", { name: "Diagnostic preview" })).toBeVisible();
  expect(previewReads).toBe(0);
  await page.getByRole("button", { name: "Preview diagnostics" }).click();
  await expect(page.getByRole("button", { name: "Save preview as JSON" })).toBeVisible();
  expect(previewReads).toBe(1);
  await expect(page.getByLabel("Diagnostic bundle preview")).toContainText('"failure_category": "sensor"');
  await expect(page.getByLabel("Diagnostic bundle preview")).toContainText('"id": "adguard-home"');
  await expect(page.getByLabel("Diagnostic bundle preview")).toContainText('"id": "opnsense"');
  await expect(page.getByLabel("Diagnostic bundle preview")).toContainText('"quota_state": "pressure"');
  await expect(page.getByLabel("Diagnostic bundle preview")).not.toContainText("private");
  const downloadReady = page.waitForEvent("download");
  await page.getByRole("button", { name: "Save preview as JSON" }).click();
  const download = await downloadReady;
  expect(download.suggestedFilename()).toBe("cozysoc-diagnostic-preview.json");
  const saved = await readFile(await download.path(), "utf8");
  expect(saved).toContain('"failure_category": "sensor"');
  expect(saved).toContain('"volume_state": "current"');
  expect(saved).toContain('"adapter_build_version": "dev"');
  expect(saved).not.toContain("private");
  await page.evaluate(() => { document.documentElement.style.fontSize = "200%"; });
  const widths = await page.evaluate(() => ({ viewport: window.innerWidth, content: document.documentElement.scrollWidth }));
  expect(widths.content).toBeLessThanOrEqual(widths.viewport + 1);
  const result = await new AxeBuilder({ page }).withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa"]).analyze();
  expect(result.violations).toEqual([]);
});
