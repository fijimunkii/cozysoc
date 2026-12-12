import { expect, test } from "@playwright/test";

// With reduced motion, a style change reaches the whole page at once. A
// transition on every element would make a larger text size arrive a frame at
// a time, so a row could move after it was clicked and close its menu.
test("reduced motion applies a text size change at once, with no transitions", async ({ page }) => {
  await page.route("**/api/coverage", (route) => route.fulfill({ status: 503, contentType: "application/json", body: '{"error":"controller_unavailable"}' }));
  await page.emulateMedia({ reducedMotion: "reduce" });
  await page.goto("/");
  await page.getByRole("button", { name: "Use synthetic demo" }).click();
  await expect(page.getByRole("status", { name: "Synthetic demo data" })).toBeVisible();
  await page.getByRole("button", { name: "Devices", exact: true }).click();
  await expect(page.getByRole("heading", { level: 1 })).toBeFocused();

  const result = await page.evaluate(async () => {
    const heading = document.querySelector("h1");
    if (heading === null) throw new Error("no page heading");
    const read = () => `${getComputedStyle(heading).fontSize} ${heading.getBoundingClientRect().height}`;
    const before = read();
    document.documentElement.style.fontSize = "200%";
    const atOnce = read();
    const running = document.getAnimations().length;
    for (let frame = 0; frame < 4; frame++) await new Promise((resolve) => requestAnimationFrame(resolve));
    return { root: getComputedStyle(document.documentElement).fontSize, changed: atOnce !== before, settled: read() === atOnce, running };
  });
  expect(result).toEqual({ root: "32px", changed: true, settled: true, running: 0 });
});
