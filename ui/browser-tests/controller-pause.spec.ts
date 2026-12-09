import AxeBuilder from "@axe-core/playwright";
import { expect, test, type Page } from "@playwright/test";

import { demoCapabilitiesRaw, demoStatusRaw } from "../src/demo/tools";

const wcagTags = ["wcag2a", "wcag2aa", "wcag21a", "wcag21aa"];

async function expectAccessibleNarrowState(page: Page) {
  const result = await new AxeBuilder({ page }).withTags(wcagTags).analyze();
  expect(result.violations, JSON.stringify(result.violations, null, 2)).toEqual([]);
  const widths = await page.evaluate(() => ({ viewport: innerWidth, content: document.documentElement.scrollWidth }));
  expect(widths.content, JSON.stringify(widths)).toBeLessThanOrEqual(widths.viewport + 1);
}

// Fixed so that the rendered times, including the zone that tells the two ends
// of a pause apart across a daylight-saving change, are the same everywhere.
test.use({ timezoneId: "America/New_York", locale: "en-US" });

test("a controller pause is stated on Overview and Coverage without a network claim", async ({ page }) => {
  const asOf = new Date().toISOString();
  let pauseReads = 0;
  // The first coverage read is held so the page can be inspected before any
  // live read has answered.
  let releaseFirstRead: () => void = () => undefined;
  const firstReadHeld = new Promise<void>((resolve) => { releaseFirstRead = resolve; });
  let coverageReads = 0;
  // Two gaps across the hour US clocks repeat: both ends read 1:30 AM and only
  // the zone distinguishes them. The gaps hold 57 of the 60 minutes, so three
  // minutes of recorded checks separate them, inside the five minutes the
  // controller groups gaps over. Four gaps were recorded in all.
  const paused = { recorded_since: "2026-10-31T19:00:00Z", gap_count: 4, last_pause: { started_at: "2026-11-01T05:30:00Z", ended_at: "2026-11-01T06:30:00Z", gap_count: 2, paused_ms: 3_420_000 } };
  await page.route("**/api/**", async (route) => {
    const path = new URL(route.request().url()).pathname;
    const reply = (value: unknown, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(value) });
    switch (path) {
      case "/api/session": return reply({ csrf_token: "c".repeat(43) });
      case "/api/coverage":
        if (++coverageReads === 1) await firstReadHeld;
        return reply({ as_of: asOf, reports: [] });
      case "/api/devices": return reply({ configured: false, as_of: asOf, devices: [], truncated: false });
      case "/api/networks": return reply({ candidates: [], candidates_truncated: false });
      case "/api/activity": return reply({ configured: false, since: new Date(Date.now() - 86400000).toISOString(), as_of: asOf, items: [], truncated: false });
      case "/api/status": return reply(demoStatusRaw);
      case "/api/capabilities": return reply(demoCapabilitiesRaw);
      case "/api/controller/pauses":
        // The first load and the last refresh cannot read the record; the
        // refresh between them reports a pause.
        return ++pauseReads === 2 ? reply(paused) : reply({ error: "controller_unavailable", message: "private controller diagnostic" }, 503);
      default: return reply({ error: "unavailable" }, 503);
    }
  });

  await page.setViewportSize({ width: 320, height: 740 });
  await page.emulateMedia({ reducedMotion: "reduce" });
  await page.goto("/");
  await page.evaluate(() => { document.documentElement.style.fontSize = "200%"; });

  // Before any live read answers, the status region for a failed pause read is
  // already on the page and silent.
  await expect(page.getByRole("status", { name: "Live data connection status" })).toBeVisible();
  const pauseStatus = page.locator('[role="status"].observation-pause-status');
  await expect(pauseStatus).toHaveCount(1);
  await expect(pauseStatus).toHaveText("");
  const mountedRegion = await pauseStatus.elementHandle();
  expect(mountedRegion).not.toBeNull();
  const stillTheMountedRegion = async () => expect(await pauseStatus.evaluate((element, mounted) => element === mounted, mountedRegion)).toBe(true);

  // First load: the pause read fails. The message arrives in that same region,
  // so it is announced, and the rest of the evidence is live.
  const failedRead = "could not read its controller's record of gaps in its health checks";
  releaseFirstRead();
  await expect(page.getByRole("status", { name: "Live controller data" })).toBeVisible();
  await expect(pauseStatus).toContainText(failedRead);
  await expect(pauseStatus).toContainText("Do not take that as continuous observation");
  await stillTheMountedRegion();
  await expect(page.getByText("private controller diagnostic")).toHaveCount(0);
  await expect(page.getByRole("region", { name: /regular health checks/ })).toHaveCount(0);
  await expectAccessibleNarrowState(page);
  expect(pauseReads).toBe(1);

  // A refresh reads the record: the failed-read message goes and the gaps are stated.
  await page.getByRole("button", { name: "Refresh", exact: true }).press("Enter");
  const title = "Cozy SOC recorded 2 gaps in its regular health checks, about 57 minutes in all";
  const notice = page.getByRole("region", { name: title });
  await expect(notice).toBeVisible();
  await expect(pauseStatus).toHaveText("");
  await stillTheMountedRegion();
  await expect(notice.locator('time[datetime="2026-11-01T05:30:00Z"]')).toHaveText(/1:30:00\s?AM EDT/);
  await expect(notice.locator('time[datetime="2026-11-01T06:30:00Z"]')).toHaveText(/1:30:00\s?AM EST/);
  await expect(notice).toContainText("Cozy SOC's controller records a health check every few seconds.");
  await expect(notice).toContainText("it recorded 2 gaps in those checks, about 57 minutes in all. Health checks were recorded between the gaps.");
  await expect(notice).toContainText("The record does not say why. A sleeping computer is one cause; others are the controller being held up, or being unable to read its clock.");
  await expect(notice).toContainText("Cozy SOC may have missed activity in this period");
  await expect(notice).toContainText("not a measurement of your network");
  await expect(notice).toContainText("Recorded by the running controller since");
  await expect(notice).toContainText("The record starts again whenever the controller restarts or finds its clock reset or not advancing, so gaps from before that are not in it.");
  await expect(notice).toContainText("Since then it has recorded 4 gaps in all; 2 of them came before these.");
  await expect(notice).toContainText("Times are shown on this computer's current clock and move if that clock is changed.");
  await expect(notice).not.toContainText(/nothing is known|about 1 hour|outage|offline|secure|protected|probably|did not run|stopped|paused|usual|do not cover|was not running/i);
  await expect(page.getByRole("alert")).toHaveCount(0);
  await expectAccessibleNarrowState(page);

  await page.getByRole("button", { name: "Coverage", exact: true }).press("Enter");
  await expect(page.getByRole("heading", { name: "No coverage reports yet" })).toBeVisible();
  await expect(page.getByRole("region", { name: title })).toBeVisible();
  await stillTheMountedRegion();
  await expectAccessibleNarrowState(page);

  await page.getByRole("button", { name: "Devices", exact: true }).click();
  await expect(page.getByRole("region", { name: title })).toHaveCount(0);
  await expect(pauseStatus).toHaveCount(0);

  // A refresh whose pause read fails is announced through a status region
  // that was on the page before the refresh, without moving focus.
  await page.getByRole("button", { name: "Coverage", exact: true }).click();
  await expect(pauseStatus).toHaveText("");
  const coverageRegion = await pauseStatus.elementHandle();
  await page.getByRole("button", { name: "Refresh", exact: true }).press("Enter");
  await expect(pauseStatus).toContainText(failedRead);
  expect(await pauseStatus.evaluate((element, mounted) => element === mounted, coverageRegion)).toBe(true);
  await expect(page.getByRole("status").filter({ hasText: failedRead })).toBeVisible();
  await expect(page.getByRole("button", { name: "Refresh", exact: true })).toBeFocused();
  await expect(page.getByRole("region", { name: title })).toHaveCount(0);
  await expect(page.getByText("private controller diagnostic")).toHaveCount(0);
  await expect(page.getByRole("status", { name: "Live controller data" })).toBeVisible();
  await expectAccessibleNarrowState(page);
  expect(pauseReads).toBe(3);
});
