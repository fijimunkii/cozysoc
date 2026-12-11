import AxeBuilder from "@axe-core/playwright";
import { expect, test } from "@playwright/test";
import { demoCapabilitiesRaw, demoStatusRaw } from "../src/demo/tools";

test("browser lists, saves and retires explicit DNS and HTTPS targets without starting checks", async ({ page }) => {
  const writes: string[] = [];
  const saved = { dns: [] as unknown[], https: [] as unknown[] };
  let checkCalls = 0, listReads = 0;
  const dnsID = `selection.${"a".repeat(32)}`, httpsID = `https-selection.${"b".repeat(32)}`;
  const dns = { endpoint: "192.168.50.53:53", name: "example.invalid.", family: "ipv4", transport: "udp", query_type: "A", expect: "answer", destination_scope: "exact-endpoint" };
  const https = { endpoint: "192.168.50.53:443", server_name: "private.example", request_target: "/check", family: "ipv4", method: "HEAD", expected_status: 204, destination_policy: "exact-endpoint" };
  await page.route("**/api/**", (route) => {
    const path = new URL(route.request().url()).pathname;
    const reply = (value: unknown, status = 200) => route.fulfill({ status, contentType: "application/json", body: JSON.stringify(value) });
    const now = new Date();
    switch (path) {
      case "/api/session": return reply({ csrf_token: "c".repeat(43) });
      case "/api/coverage": return reply({ as_of: now.toISOString(), reports: [] });
      case "/api/devices": return reply({ configured: false, as_of: now.toISOString(), devices: [], truncated: false });
      case "/api/status": return reply(demoStatusRaw);
      case "/api/capabilities": return reply(demoCapabilitiesRaw);
      case "/api/network-quality/resolver/selections": listReads++; return reply({ items: saved.dns });
      case "/api/network-quality/https/selections": listReads++; return reply({ items: saved.https });
      case "/api/network-quality/resolver/selections/save":
        expect(route.request().postDataJSON()).toEqual(dns); expect(route.request().headers()["x-cozy-csrf"]).toBe("c".repeat(43));
        writes.push("dns-save"); saved.dns = [{ selection_id: dnsID, settings: dns }]; return reply({ selection_id: dnsID, settings: dns });
      case "/api/network-quality/https/selections/save":
        expect(route.request().postDataJSON()).toEqual(https); expect(route.request().headers()["x-cozy-csrf"]).toBe("c".repeat(43));
        writes.push("https-save"); saved.https = [{ selection_id: httpsID, settings: https }]; return reply({ selection_id: httpsID, settings: https });
      case "/api/network-quality/resolver/selections/retire":
        expect(route.request().postDataJSON()).toEqual({ selection_id: dnsID });
        writes.push("dns-retire"); saved.dns = []; return reply({ schema_version: 1, selection_id: dnsID, state: "retired" });
      case "/api/network-quality/https/selections/retire":
        expect(route.request().postDataJSON()).toEqual({ selection_id: httpsID });
        writes.push("https-retire"); saved.https = []; return reply({ schema_version: 1, selection_id: httpsID, state: "retired" });
      default:
        if (path.endsWith("/review") || path.endsWith("/run")) checkCalls++;
        return reply({ error: "unavailable" }, 503);
    }
  });
  await page.setViewportSize({ width: 320, height: 740 });
  await page.goto("/");
  await expect(page.getByRole("status", { name: "Live controller data" })).toBeVisible();
  await page.getByRole("button", { name: "Network", exact: true }).click();
  await page.getByRole("tab", { name: "Saved targets" }).click();
  // The saved targets are read without a click. Each add form stays folded until asked for.
  const dnsPanel = page.getByRole("region", { name: "DNS check targets", exact: true });
  await expect(dnsPanel.getByText("No DNS target is saved for the enrolled network.")).toBeVisible();
  expect(listReads).toBeGreaterThan(0);
  await expect(page.getByRole("button", { name: /^Load saved/ })).toHaveCount(0);
  await expect(dnsPanel.getByRole("button", { name: "Save DNS target" })).toBeHidden();
  await dnsPanel.getByText("Add a DNS check target").click();
  await dnsPanel.getByRole("textbox", { name: "Numeric resolver IP and port 53" }).fill(dns.endpoint);
  await dnsPanel.getByRole("textbox", { name: "Fully qualified query name" }).fill(dns.name);
  await dnsPanel.getByLabel("Address family").selectOption(dns.family);
  await dnsPanel.getByLabel("Transport").selectOption(dns.transport);
  await dnsPanel.getByLabel("Query type").selectOption(dns.query_type);
  await dnsPanel.getByLabel("Expected answer").selectOption(dns.expect);
  await dnsPanel.getByLabel("Destination policy").selectOption(dns.destination_scope);
  await dnsPanel.getByRole("button", { name: "Save DNS target" }).click();
  await expect(dnsPanel.getByText(/did not send a query or approve a check/)).toBeVisible();
  await expect(dnsPanel.getByRole("list", { name: "Saved DNS targets" })).toContainText("192.168.50.53:53 · A example.invalid.");
  // With a target saved, the form folds away until it is asked for.
  await expect(dnsPanel.getByRole("button", { name: "Save DNS target" })).toBeHidden();
  await dnsPanel.getByText("Add a DNS check target").click();
  await expect(dnsPanel.getByRole("button", { name: "Save DNS target" })).toBeVisible();
  const httpsPanel = page.getByRole("region", { name: "HTTPS check targets", exact: true });
  await expect(httpsPanel.getByText("No HTTPS target is saved for the enrolled network.")).toBeVisible();
  await httpsPanel.getByText("Add an HTTPS check target").click();
  await httpsPanel.getByRole("textbox", { name: "Numeric server IP and port 443" }).fill(https.endpoint);
  await httpsPanel.getByRole("textbox", { name: "TLS server name and HTTP Host" }).fill(https.server_name);
  await httpsPanel.getByRole("textbox", { name: "Exact path and optional query" }).fill(https.request_target);
  await httpsPanel.getByLabel("Address family").selectOption(https.family);
  await httpsPanel.getByLabel("HTTP method").selectOption(https.method);
  await httpsPanel.getByRole("spinbutton", { name: "Expected final HTTP status" }).fill(String(https.expected_status));
  await httpsPanel.getByLabel("Destination policy").selectOption(https.destination_policy);
  await httpsPanel.getByRole("button", { name: "Save HTTPS target" }).click();
  await expect(httpsPanel.getByText(/did not send a request or approve a check/)).toBeVisible();
  await expect(httpsPanel.getByRole("list", { name: "Saved HTTPS targets" })).toContainText("HEAD private.example/check via 192.168.50.53:443");
  expect(writes).toEqual(["dns-save", "https-save"]); expect(checkCalls).toBe(0);
  await page.evaluate(() => { document.documentElement.style.fontSize = "200%"; });
  const widths = await page.evaluate(() => ({ viewport: window.innerWidth, content: document.documentElement.scrollWidth }));
  expect(widths.content).toBeLessThanOrEqual(widths.viewport + 1);
  const a11y = await new AxeBuilder({ page }).withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa"]).analyze();
  expect(a11y.violations).toEqual([]);
  await dnsPanel.getByRole("button", { name: /^Review retirement of / }).click();
  expect(writes).toEqual(["dns-save", "https-save"]);
  await dnsPanel.getByRole("button", { name: "Retire this DNS target" }).click();
  await expect(dnsPanel.getByText("No DNS target is saved for the enrolled network.")).toBeVisible();
  await httpsPanel.getByRole("button", { name: /^Review retirement of / }).click();
  await httpsPanel.getByRole("button", { name: "Retire this HTTPS target" }).click();
  await expect(httpsPanel.getByText("No HTTPS target is saved for the enrolled network.")).toBeVisible();
  expect(writes).toEqual(["dns-save", "https-save", "dns-retire", "https-retire"]); expect(checkCalls).toBe(0);
});
