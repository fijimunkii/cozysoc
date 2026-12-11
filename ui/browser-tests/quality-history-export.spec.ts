import AxeBuilder from "@axe-core/playwright";
import { expect, test } from "@playwright/test";
import { readFile } from "node:fs/promises";

test("live gateway history reads by itself and saves only the reviewed read without executing a check", async ({ page }) => {
  const asOf = new Date().toISOString().replace(/\.\d{3}Z$/, "Z");
  const since = new Date(Date.parse(asOf) - 24 * 60 * 60_000).toISOString().replace(/\.\d{3}Z$/, "Z");
  const first = { enrolled: true, as_of: asOf, since, truncated: true, scan_truncated: true, runs: [] };
  const later = { ...first, truncated: false };
  let reads = 0;
  const writes: string[] = [];
  await page.route("**/api/**", (route) => {
    const path = new URL(route.request().url()).pathname;
    const reply = (payload: unknown, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(payload) });
    if (route.request().method() !== "GET") writes.push(path);
    switch (path) {
      case "/api/coverage": return reply({ as_of: asOf, reports: [] });
      case "/api/network-quality/history": reads++; return reply(reads === 1 ? first : later);
      default: return reply({ error: "unavailable" }, 503);
    }
  });
  await page.setViewportSize({ width: 320, height: 740 });
  await page.goto("/");
  const live = page.getByRole("status", { name: "Live controller data" });
  await expect(live).toBeVisible();
  await page.getByRole("button", { name: "Network", exact: true }).click();
  // The Status view's charts read the same history first; count only the
  // History view's own read from here.
  await expect(page.getByRole("region", { name: "Saved checks over time" }).getByRole("alert")).toBeVisible();
  reads = 0;
  await page.getByRole("tab", { name: "History" }).click();
  await page.evaluate(() => { document.documentElement.style.fontSize = "200%"; });
  // The card reads its stored history once when it appears, with no click.
  const card = page.getByRole("region", { name: "Recent gateway checks" });
  await expect(card.getByRole("status")).toContainText("up to 20 shown");
  await expect(card.getByRole("note")).toContainText("20-run limit");
  expect(reads).toBe(1);
  await expect(card.getByRole("button", { name: /read|refresh/i })).toHaveCount(0);
  await card.getByText("Save this gateway history as a file").click();
  await card.getByRole("button", { name: "Review gateway history JSON" }).click();
  const preview = page.getByLabel("gateway history JSON preview");
  await expect(preview).toContainText('"format": "cozysoc-gateway-history"');
  await expect(preview).toContainText('"truncated": true');
  await expect(preview).toContainText('"scan_truncated": true');
  const violations = (await new AxeBuilder({ page }).withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa"]).analyze()).violations;
  expect(violations).toEqual([]);
  const widths = await page.evaluate(() => ({ viewport: window.innerWidth, content: document.documentElement.scrollWidth }));
  expect(widths.content).toBeLessThanOrEqual(widths.viewport + 1);
  const reviewed = await preview.textContent();
  // The page's refresh reads the list again. The preview stays as reviewed,
  // says the list has moved on, and is what the file contains.
  await live.getByRole("button", { name: /^Refresh/ }).click();
  await expect(card.getByText(/has refreshed since this preview/)).toBeVisible();
  await expect(card.getByRole("note").filter({ hasText: "20-run limit" })).toHaveCount(0);
  expect(reads).toBe(2);
  expect(await preview.textContent()).toBe(reviewed);
  const downloadReady = page.waitForEvent("download");
  await card.getByRole("button", { name: "Save gateway history JSON" }).click();
  const download = await downloadReady;
  expect(download.suggestedFilename()).toBe("cozysoc-gateway-history.json");
  expect(await readFile(await download.path(), "utf8")).toBe(reviewed);
  expect(reads).toBe(2);
  expect(writes).toEqual([]);
  // Reviewing again uses the list now shown.
  await card.getByRole("button", { name: "Review gateway history JSON" }).click();
  await expect(preview).toContainText('"truncated": false');
  await expect(card.getByText(/has refreshed since this preview/)).toHaveCount(0);
  expect(reads).toBe(2);
});
