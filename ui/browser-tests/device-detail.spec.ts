import AxeBuilder from "@axe-core/playwright";
import { expect, test, type Page } from "@playwright/test";
import { readFile } from "node:fs/promises";

const network = { interface_name: "en0", interface_index: 4, prefixes: ["192.168.1.0/24"] };

async function mockLiveDevice(page: Page, failFirstDetail: boolean) {
  const asOf = new Date().toISOString();
  const firstSeen = new Date(Date.parse(asOf) - 60 * 60_000).toISOString();
  const lastSeen = new Date(Date.parse(asOf) - 60_000).toISOString();
  const validUntil = new Date(Date.parse(asOf) + 9 * 60_000).toISOString();
  const device = { id: "device.one", user_label: "Speaker", first_seen: firstSeen, last_seen: lastSeen, state: "visible" };
  const source = { observation_id: "obs.one", sensor_id: "sensor.dw", kind: "device-neighbor-seen", source_stream: "device-watch-neighbors", ingested_at: lastSeen, attribution: "device-watch:arp-cache" };
  const detail = {
    scope_id: "scope.home", as_of: asOf, truncated: false, device, unexpected_private_value: "do-not-export",
    evidence: [
      { kind: "mac", value: "02:00:00:00:00:01", observed_at: lastSeen, valid_until: validUntil, link_valid_until: validUntil, current: true, claim_confidence: .9, link_confidence: .9, authority: "inferred", reason: "device-watch:new-mac-candidate:mac", source_sensor_id: "sensor.dw", source },
      { kind: "ipv6", value: "2001:db8:1111:2222:3333:4444:5555:6666", observed_at: firstSeen, valid_until: lastSeen, current: false, authority: "inferred", reason: "device-watch:recent-mac-continuity:ip", source_sensor_id: "sensor.dw", source: { ...source, observation_id: "obs.two", ingested_at: firstSeen, attribution: "device-watch:ndp-cache" } },
    ],
  };
  let detailAttempts = 0;
  await page.route("**/api/**", async (route) => {
    const path = new URL(route.request().url()).pathname;
    const reply = (payload: unknown, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(payload) });
    switch (path) {
      case "/api/coverage": return reply({ as_of: asOf, reports: [] });
      case "/api/devices": return reply({ configured: true, scope_id: "scope.home", as_of: asOf, devices: [device], truncated: false });
      case "/api/networks": return reply({ candidates: [network], candidates_truncated: false, enrolled: { scope_id: "scope.home", enrolled_at: firstSeen, interface: network } });
      case "/api/devices/detail":
        detailAttempts += 1;
        return failFirstDetail && detailAttempts === 1 ? reply({ error: "controller_unavailable" }, 503) : reply(detail);
      default: return reply({ error: "unavailable" }, 503);
    }
  });
}

async function openDeviceList(page: Page) {
  await page.goto("/");
  await expect(page.getByRole("status", { name: "Live controller data" })).toBeVisible();
  await page.getByRole("button", { name: "Devices", exact: true }).click();
  await expect(page.getByRole("heading", { name: "What Cozy SOC has actually seen" })).toBeFocused();
}

async function checkPage(page: Page) {
  const result = await new AxeBuilder({ page }).withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa"]).analyze();
  const failures = result.violations.flatMap((violation) => violation.nodes.map((node) => `${violation.id}: ${node.target.join(", ")} (${node.any.map((check) => check.message).join("; ")})`));
  expect(failures).toEqual([]);
}

test("device evidence failure, retry, details, and Back preserve focus and accessible copy", async ({ page }) => {
  await mockLiveDevice(page, true);
  await openDeviceList(page);
  await checkPage(page);
  await page.getByRole("button", { name: /^Speaker/ }).press("Enter");
  await expect(page.getByRole("heading", { name: "Device evidence is unavailable" })).toBeFocused();
  await checkPage(page);
  await page.getByRole("button", { name: "Retry evidence" }).press("Enter");
  await expect(page.getByRole("heading", { name: "Speaker" })).toBeFocused();
  await expect(page.getByText("Current identity evidence at read", { exact: true })).toBeVisible();
  await expect(page.getByText("Historical identity evidence at read", { exact: true })).toBeVisible();
  await checkPage(page);
  await page.getByText("Technical provenance", { exact: true }).first().click();
  await checkPage(page);
  await page.getByRole("button", { name: "Back to devices" }).press("Enter");
  await expect(page.getByRole("heading", { name: "Devices on your network" })).toBeFocused();
});

test("device detail and expanded provenance reflow at 320 pixels with 200% text", async ({ page }) => {
  await mockLiveDevice(page, false);
  await page.setViewportSize({ width: 320, height: 740 });
  await openDeviceList(page);
  await page.evaluate(() => { document.documentElement.style.fontSize = "200%"; });
  await page.getByRole("button", { name: /^Speaker/ }).click();
  await expect(page.getByRole("heading", { name: "Speaker" })).toBeVisible();
  await expectNoHorizontalOverflow(page);
  await page.getByText("Technical provenance", { exact: true }).first().click();
  await expectNoHorizontalOverflow(page);
  await checkPage(page);
});

test("device evidence export requires a preview and saves only the reviewed fields", async ({ page }) => {
  await mockLiveDevice(page, false);
  await page.setViewportSize({ width: 320, height: 740 });
  await openDeviceList(page);
  await page.evaluate(() => { document.documentElement.style.fontSize = "200%"; });
  await page.getByRole("button", { name: /^Speaker/ }).click();
  await expect(page.getByRole("button", { name: "Save reviewed JSON" })).toHaveCount(0);
  await page.getByRole("button", { name: "Review JSON before saving" }).click();
  const preview = page.getByLabel("Device evidence export preview");
  await expect(preview).toContainText('"format": "cozysoc-device-evidence"');
  await expect(preview).toContainText('"value": "02:00:00:00:00:01"');
  await expect(preview).not.toContainText("do-not-export");
  await checkPage(page);
  await expectNoHorizontalOverflow(page);
  const downloadReady = page.waitForEvent("download");
  await page.getByRole("button", { name: "Save reviewed JSON" }).click();
  const download = await downloadReady;
  expect(download.suggestedFilename()).toBe("cozysoc-device-evidence.json");
  const saved = await readFile(await download.path(), "utf8");
  expect(saved).toBe(await preview.textContent());
  expect(saved).not.toContain("do-not-export");
});

test("filter tiles, search and the row menu stay usable at 320 pixels with 200% text", async ({ page }) => {
  await mockLiveDevice(page, false);
  await page.setViewportSize({ width: 320, height: 740 });
  await openDeviceList(page);
  await page.evaluate(() => { document.documentElement.style.fontSize = "200%"; });
  // With the table scrolled to its far side, the no-match note is still in view.
  await page.getByRole("region", { name: "Device table" }).evaluate((table) => { table.scrollLeft = table.scrollWidth; });
  await page.getByRole("button", { name: /^Not seen recently/ }).click();
  await expect(page.getByRole("button", { name: /^Not seen recently/ })).toHaveAttribute("aria-pressed", "true");
  await expect(page.getByText("No devices match")).toBeVisible();
  const across = await page.getByRole("button", { name: "Show all devices" }).evaluate((button) => { const box = button.getBoundingClientRect(); return { left: box.left, right: box.right, width: window.innerWidth }; });
  expect(across.left).toBeGreaterThanOrEqual(0);
  expect(across.right).toBeLessThanOrEqual(across.width);
  await expectNoHorizontalOverflow(page);
  await checkPage(page);
  await page.getByRole("button", { name: "Show all devices" }).click();
  await page.getByRole("searchbox", { name: "Search devices" }).fill("speak");
  await expect(page.getByRole("button", { name: /^Speaker/ })).toBeVisible();
  await page.getByRole("searchbox", { name: "Search devices" }).fill("");
  await page.getByRole("button", { name: /^More actions for/ }).press("Enter");
  await expect(page.getByRole("menuitem")).toHaveText(["View evidence", "Rename…", "Clear label", "Group with another record…", "Separate an observation…"]);
  await page.getByRole("menuitem", { name: "Rename…" }).press("Enter");
  await expect(page.getByLabel("Device label for Speaker")).toBeFocused();
  await expectNoHorizontalOverflow(page);
  await page.getByRole("button", { name: "Cancel" }).click();
  await expect(page.getByRole("button", { name: /^More actions for/ })).toBeFocused();
  await page.getByRole("button", { name: /^More actions for/ }).press("Enter");
  await page.getByRole("menuitem", { name: "View evidence" }).press("Enter");
  await expect(page.getByRole("heading", { name: "Speaker" })).toBeVisible();
});

test("clearing a label requires an accessible review and keeps saved exports separate", async ({ page }) => {
  await mockLiveDevice(page, false);
  const requests: unknown[] = [];
  await page.route("**/api/session", (route) => route.fulfill({ contentType: "application/json", body: JSON.stringify({ csrf_token: "a".repeat(43) }) }));
  await page.route("**/api/devices/label", async (route) => {
    requests.push(route.request().postDataJSON());
    await route.fulfill({ contentType: "application/json", body: JSON.stringify({ device_id: "device.one", user_label: "", changed: true }) });
  });
  await page.setViewportSize({ width: 320, height: 740 });
  await openDeviceList(page);
  await page.evaluate(() => { document.documentElement.style.fontSize = "200%"; });
  await page.getByRole("button", { name: /^More actions for/ }).press("Enter");
  await page.getByRole("menuitem", { name: "Clear label" }).press("Enter");
  await expect(page.getByRole("group", { name: "Clear label review" })).toContainText("older audit entries may still contain past label text");
  await expect(page.getByRole("group", { name: "Clear label review" })).toBeFocused();
  expect(requests).toEqual([]);
  await checkPage(page);
  await expectNoHorizontalOverflow(page);
  await page.getByRole("button", { name: "Keep label" }).click();
  await expect(page.getByRole("button", { name: /^More actions for/ })).toBeFocused();
  expect(requests).toEqual([]);
  await page.getByRole("button", { name: /^More actions for/ }).click();
  await page.getByRole("menuitem", { name: "Clear label" }).click();
  await page.getByRole("button", { name: "Confirm clear label" }).click();
  await expect.poll(() => requests).toEqual([{ device_id: "device.one", label: "" }]);
  await expect(page.locator(".device-label-actions")).toBeFocused();
});

test("deleting a device shows the preview, requires the typed word and reports progress accessibly", async ({ page }) => {
  await mockLiveDevice(page, false);
  const requests: { path: string; body: unknown; csrf: string | null }[] = [];
  const now = Date.now();
  const iso = (offset: number) => new Date(now + offset).toISOString();
  const remains = ["audit-history", "saved-checks", "other-sources", "other-device-records", "files-outside-controller", "disk-contents", "can-reappear"]
    .map((code) => ({ code, text: code === "can-reappear" ? "It can come back. If Device Watch is on and the device is still on the network, its next sighting creates a new, unlabeled device." : `Kept: ${code}.` }));
  await page.route("**/api/session", (route) => route.fulfill({ contentType: "application/json", body: JSON.stringify({ csrf_token: "a".repeat(43) }) }));
  await page.route("**/api/devices/delete/**", async (route) => {
    const path = new URL(route.request().url()).pathname;
    requests.push({ path, body: route.request().postDataJSON(), csrf: await route.request().headerValue("X-Cozy-CSRF") });
    const body = path.endsWith("/preview")
      ? { device_id: "device.one", state: "ready", review_id: "r".repeat(43), expires_at: iso(120_000), label: "Speaker", created_at: iso(-3_600_000),
        hardware_addresses: ["02:00:00:00:00:01"], current_addresses: ["192.168.1.20"],
        removes: { observations: 2, claims: 4, counts_at_least: false, unlinked_sightings: 1, unlinked_at_least: false,
          text: ["The device record and its label.", "2 observations and 4 identity claims (hardware and IP addresses) linked to it, in both evidence formats.",
            "1 unlinked sighting in this network that carry one of its hardware addresses. Device Watch could not assign them because more than one device matched; any other device that shares the address loses them too."] },
        remains, settings: [{ kind: "automatic-check-gateway", id: "automatic-checks.one", text: "Automatic checks (authorization automatic-checks.one) use one of this device's current addresses as the gateway; they and their run history keep that address." }] }
      : { outcome: "accepted", deletion: { device_id: "device.one", state: "pending", requested_at: iso(0), hardware_addresses_kept: 1 } };
    await route.fulfill({ contentType: "application/json", body: JSON.stringify(body) });
  });
  await page.route("**/api/devices/deletions", (route) => route.fulfill({ contentType: "application/json", body: JSON.stringify({ truncated: false,
    deletions: [{ device_id: "device.one", state: "pending", requested_at: iso(0), hardware_addresses_kept: 1 },
      { device_id: "device.two", state: "stuck", requested_at: iso(-7_200_000), hardware_addresses_kept: 2, error_class: "corrupt-evidence", attempts: 2, next_attempt_at: iso(3_600_000) }] }) }));
  await page.setViewportSize({ width: 320, height: 740 });
  await openDeviceList(page);
  await page.evaluate(() => { document.documentElement.style.fontSize = "200%"; });
  await page.getByRole("button", { name: /^Speaker/ }).click();
  await page.getByRole("button", { name: "Preview deletion" }).press("Enter");
  const review = page.getByRole("group", { name: "Review device deletion" });
  await expect(page.getByRole("heading", { name: "Review device deletion" })).toBeFocused();
  await expect(review).toContainText("any other device that shares the address loses them too");
  await expect(review).toContainText("It can come back.");
  await expect(review).toContainText("Automatic checks (authorization automatic-checks.one)");
  const remove = page.getByRole("button", { name: "Delete device" });
  await expect(remove).toBeDisabled();
  await checkPage(page);
  await expectNoHorizontalOverflow(page);
  await page.getByLabel("Type “delete” to delete this device").fill("Delete");
  await expect(remove).toBeDisabled();
  await page.getByLabel("Type “delete” to delete this device").fill("delete");
  await expect(remove).toBeEnabled();
  expect(requests.map((request) => request.path)).toEqual(["/api/devices/delete/preview"]);
  await remove.click();
  await expect(page.getByRole("heading", { name: "Deletion in progress" })).toBeFocused();
  // The reload still returns a list read before the deletion; the device stays out of it.
  await expect(page.getByRole("button", { name: /^Speaker/ })).toHaveCount(0);
  await expect(page.getByText("left out of this list")).toBeVisible();
  await expect(page.getByRole("list", { name: "Device deletion records" })).toContainText("Stuck, not complete: a step found evidence it could not safely read");
  expect(requests).toEqual([
    { path: "/api/devices/delete/preview", body: { device_id: "device.one" }, csrf: "a".repeat(43) },
    { path: "/api/devices/delete/confirm", body: { review_id: "r".repeat(43), device_id: "device.one" }, csrf: "a".repeat(43) },
  ]);
  await checkPage(page);
  await expectNoHorizontalOverflow(page);
});

async function expectNoHorizontalOverflow(page: Page) {
  const widths = await page.evaluate(() => ({ viewport: window.innerWidth, content: document.documentElement.scrollWidth }));
  expect(widths.content).toBeLessThanOrEqual(widths.viewport + 1);
}
