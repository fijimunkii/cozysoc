import AxeBuilder from "@axe-core/playwright";
import { expect, test, type Page } from "@playwright/test";
import { demoCoverageRaw } from "../src/demo/coverage";
import { demoCapabilitiesRaw, demoStatusRaw } from "../src/demo/tools";

// A live controller with the demo's coverage report and four arrival
// findings, newest first, two of them already reviewed.
async function openLive(page: Page) {
  await page.route("**/api/**", (route) => {
    const path = new URL(route.request().url()).pathname;
    const reply = (value: unknown, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(value) });
    const now = new Date().toISOString();
    switch (path) {
      case "/api/session": return reply({ csrf_token: "c".repeat(43) });
      case "/api/coverage": return reply({ as_of: now, reports: [demoCoverageRaw] });
      case "/api/devices": return reply({ configured: false, as_of: now, devices: [], truncated: false });
      case "/api/status": return reply(demoStatusRaw);
      case "/api/capabilities": return reply(demoCapabilitiesRaw);
      case "/api/findings/arrivals":
        return reply({ as_of: "2026-09-26T17:00:00Z", truncated: false, items: [4, 3, 2, 1].map((n) => ({
          id: `finding.${n}`, scope_id: "scope.home", observed_at: `2026-09-26T16:0${n}:00Z`, recorded_at: `2026-09-26T16:0${n}:30Z`,
          evidence_observation_id: `obs.${n}`, evidence_retained: false, ...(n % 2 === 1 ? { acknowledged_at: `2026-09-26T16:3${n}:00Z` } : {}),
        })) });
      default: return reply({ error: "unavailable" }, 503);
    }
  });
  await page.goto("/");
  await expect(page.getByRole("status", { name: "Live controller data" })).toBeVisible();
}

async function accessible(page: Page, label: string) {
  const result = await new AxeBuilder({ page }).withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa"]).analyze();
  expect(result.violations.flatMap((violation) => violation.nodes.map((node) => `${violation.id}: ${node.target.join(", ")}`)), label).toEqual([]);
}

async function shot(page: Page, name: string) {
  if (process.env.SHOT_DIR) await page.screenshot({ path: `${process.env.SHOT_DIR}/${name}.png`, fullPage: true });
}

test("coverage leads with what it covers and lists every limit in a grid", async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 900 });
  await openLive(page);
  await page.getByRole("button", { name: "Coverage", exact: true }).click();
  const covers = page.getByRole("group", { name: "What it covers" });
  await expect(covers.getByRole("listitem").first()).toBeVisible();
  // Two limits side by side on a wide screen, every one of them shown.
  const columns = await page.locator(".gap-list").first().evaluate((list) => getComputedStyle(list).gridTemplateColumns.split(" ").length);
  expect(columns).toBe(2);
  const limits = page.locator(".gap-list > li");
  expect(await limits.count()).toBeGreaterThan(0);
  for (const limit of await limits.all()) await expect(limit).toBeVisible();
  await shot(page, "coverage-wide");
  await accessible(page, "Coverage");
});

test("findings put entries to review first and reflow at 320 pixels with 200% text", async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 900 });
  await openLive(page);
  await page.getByRole("button", { name: "Findings", exact: true }).click();
  const toReview = page.getByRole("region", { name: "To review 2" });
  const reviewed = page.getByRole("region", { name: "Already reviewed 2" });
  await expect(toReview.getByRole("button", { name: /^Mark as reviewed/ })).toHaveCount(2);
  await expect(reviewed.getByText(/^Reviewed/)).toHaveCount(2);
  const order = await toReview.evaluate((first, second) => !!(first.compareDocumentPosition(second as Node) & Node.DOCUMENT_POSITION_FOLLOWING), await reviewed.elementHandle());
  expect(order).toBe(true);
  await shot(page, "findings-wide");
  await accessible(page, "Findings");

  await page.setViewportSize({ width: 320, height: 740 });
  await page.evaluate(() => { document.documentElement.style.fontSize = "200%"; });
  for (const section of ["Findings", "Coverage"]) {
    await page.getByRole("button", { name: section, exact: true }).click();
    const widths = await page.evaluate(() => ({ viewport: window.innerWidth, content: document.documentElement.scrollWidth }));
    expect(widths.content, section).toBeLessThanOrEqual(widths.viewport + 1);
    const clipped = await page.evaluate(() => [...document.querySelectorAll(".scope-chip, .gap-card, .arrival-findings-list li")].filter((item) => item.scrollWidth > item.clientWidth + 1).length);
    expect(clipped, `${section} clipped items`).toBe(0);
    await shot(page, `${section.toLowerCase()}-narrow`);
    await accessible(page, `${section} at 320 pixels with 200% text`);
  }
});
