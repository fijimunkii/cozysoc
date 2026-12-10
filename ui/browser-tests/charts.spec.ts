import AxeBuilder from "@axe-core/playwright";
import { expect, test, type Page } from "@playwright/test";

// Synthetic saved runs and activity. No check is executed to create them.
const asOfMS = Math.floor(Date.now() / 1000) * 1000;
const iso = (ms: number) => new Date(ms).toISOString();
const asOf = iso(asOfMS), since = iso(asOfMS - 24 * 3_600_000);
const min = 60_000;
const hex = (n: number) => n.toString(16).padStart(32, "0");

function gatewayRuns() {
  return Array.from({ length: 20 }, (_, i) => {
    const start = asOfMS - (i * 15 + 2) * min;
    const evidence = i === 6 ? "no-replies" : i === 11 ? "some-replies" : "all-replied";
    const replies = evidence === "no-replies" ? 0 : evidence === "some-replies" ? 1 : 3;
    const measurement: Record<string, unknown> = { started_at: iso(start), completed_at: iso(start + 3200), send_calls: 3, accepted_requests: 3, replies, timeouts: 3 - replies, complete: true };
    if (replies > 0) measurement.mean_rtt_ns = Math.round((2.2 + ((i * 7) % 5) * 0.6 + (i === 11 ? 6 : 0)) * 1e6);
    return { run_id: hex(i + 1), interface_name: "en0", interface_index: 7, target: "192.168.1.1", source: "192.168.1.218", last_audit_at: iso(start + 4000),
      approval: "automatic", authorization_retained: true, admission_retained: true, terminal_retained: true, outcome: "completed", evidence, confidence: "limited", measurement };
  });
}

function resolverRuns() {
  return Array.from({ length: 16 }, (_, i) => {
    const start = asOfMS - (i * 15 + 2) * min;
    const base = { run_id: hex(100 + i), selection: { id: "selection.home", resolver_id: "resolver.router", query_id: "query.example", family: "ipv4", transport: "udp", query_type: "A", expect: "answer" },
      interface_name: "en0", interface_index: 7, last_audit_at: iso(start + 3000), approval: "automatic", authorization_retained: true, admission_retained: true, terminal_retained: true, outcome: "completed", confidence: "limited" };
    if (i === 4) return { ...base, evidence: "timeout", measurement: { started_at: iso(start), completed_at: iso(start + 2100), exchange: "timeout", request: "accepted" } };
    const ms = 9 + ((i * 5) % 7) * 3 + (i === 9 ? 40 : 0);
    if (i === 9) return { ...base, evidence: "nxdomain", expectation_matched: false, measurement: { started_at: iso(start), completed_at: iso(start + 200), exchange: "response-received", request: "accepted", rcode: 3, response_time_ns: ms * 1e6 } };
    return { ...base, evidence: "answer", expectation_matched: true, measurement: { started_at: iso(start), completed_at: iso(start + 200), exchange: "response-received", request: "accepted", rcode: 0, response_time_ns: ms * 1e6 } };
  });
}

function activityItems() {
  const hours = [1.2, 2.5, 2.7, 5.1, 7.9, 8.2, 8.3, 13.4, 17.6, 21.0, 22.5];
  return hours.map((h, i) => {
    const at = iso(asOfMS - h * 3_600_000), id = `obs.${i}`;
    const moved = i % 3 === 1;
    return { id, kind: moved ? "address-changed" : "first-observed", at, device_id: `device.${i}`, address_family: "ipv4", address: `192.168.1.${40 + i}`,
      ...(moved ? { previous_address: `192.168.1.${140 + i}` } : {}), hardware_address: `02:00:00:00:00:${(10 + i).toString(16).padStart(2, "0")}`,
      source: { observation_id: id, sensor_id: "sensor.dw", kind: "device-neighbor-seen", source_stream: "device-watch-neighbors", ingested_at: at, attribution: "device-watch:arp-cache" } };
  });
}

async function mock(page: Page) {
  await page.route("**/api/**", (route) => {
    const path = new URL(route.request().url()).pathname;
    const reply = (payload: unknown, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(payload) });
    if (route.request().method() !== "GET") return reply({ error: "unavailable" }, 503);
    switch (path) {
      case "/api/coverage": return reply({ as_of: asOf, reports: [] });
      case "/api/devices": return reply({ configured: true, scope_id: "scope.home", as_of: asOf, devices: [], truncated: false });
      case "/api/activity": return reply({ configured: true, scope_id: "scope.home", since, as_of: asOf, truncated: false, items: activityItems() });
      case "/api/network-quality/automatic": return reply({ state: "on", gateway: "192.168.1.1", resolver_included: false });
      case "/api/network-quality/history": return reply({ enrolled: true, as_of: asOf, since, truncated: true, scan_truncated: false, runs: gatewayRuns() });
      case "/api/network-quality/resolver-history": return reply({ enrolled: true, as_of: asOf, since, truncated: false, scan_truncated: false, runs: resolverRuns() });
      default: return reply({ error: "unavailable" }, 503);
    }
  });
}

const shots = process.env.CHART_SHOTS;
const axe = async (page: Page) => (await new AxeBuilder({ page }).withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa"]).analyze()).violations;

test("network, activity and overview lead with charts of the saved data", async ({ page }) => {
  await mock(page);
  await page.setViewportSize({ width: 1180, height: 900 });
  await page.goto("/");
  await expect(page.getByRole("status", { name: "Live controller data" })).toBeVisible();

  // Overview: the router's recent times as one small line.
  const spark = page.getByRole("article", { name: "Network checks" }).getByRole("img");
  await expect(spark).toHaveAttribute("aria-label", /20 runs\. Mean round-trip time from .* ms to .* ms, median .* ms\. 1 no time measured\./);
  if (shots) await page.getByRole("article", { name: "Network checks" }).screenshot({ path: `${shots}/overview-sparkline.png` });

  // Network: router and DNS charts above the lists, keyboard-readable.
  await page.getByRole("button", { name: "Network", exact: true }).click();
  const router = page.getByRole("group", { name: /^Round-trip time to 192\.168\.1\.1\./ });
  await expect(router).toBeVisible();
  await expect(router).toHaveAttribute("aria-label", /the newest 20 saved checks since .*: 20 runs\..*1 no time\. 1 some requests unanswered\./);
  await router.focus();
  await page.keyboard.press("End");
  await expect(router.locator("[aria-live]")).toContainText("ms");
  await expect(router.locator(".chart-tooltip")).toBeVisible();
  const dns = page.getByRole("group", { name: /^DNS response time\./ });
  await expect(dns).toHaveAttribute("aria-label", /16 runs\..*1 no time\. 1 error or unexpected reply\./);
  expect(await axe(page)).toEqual([]);
  if (shots) {
    await page.locator("figure.chart").filter({ has: router }).screenshot({ path: `${shots}/network-router-latency.png` });
    await page.locator("figure.chart").filter({ has: dns }).screenshot({ path: `${shots}/network-dns-latency.png` });
  }

  // Activity: changes per hour above the list.
  await page.getByRole("button", { name: "Activity", exact: true }).click();
  const changes = page.getByRole("group", { name: /^Changes per hour\./ });
  await expect(changes).toHaveAttribute("aria-label", /last 24 hours: 7 first seen, 4 address changed\./);
  await changes.hover({ position: { x: 600, y: 60 } });
  expect(await axe(page)).toEqual([]);
  if (shots) await page.locator("figure.chart").filter({ has: changes }).screenshot({ path: `${shots}/activity-changes.png` });

  // Narrow screens keep the charts inside the page.
  await page.setViewportSize({ width: 340, height: 800 });
  await page.getByRole("button", { name: "Network", exact: true }).click();
  await expect(page.getByRole("group", { name: /^Round-trip time to/ })).toBeVisible();
  const widths = await page.evaluate(() => ({ viewport: window.innerWidth, content: document.documentElement.scrollWidth }));
  expect(widths.content).toBeLessThanOrEqual(widths.viewport + 1);
  if (shots) await page.locator("figure.chart").first().screenshot({ path: `${shots}/network-router-latency-narrow.png` });
});
