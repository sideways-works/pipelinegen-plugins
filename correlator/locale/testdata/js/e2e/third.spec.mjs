import { expect, test } from "./fixture.mjs";

test("a spec after one that left a context open records only its own lookups", async ({ page }) => {
  await page.goto("http://app.test/app?lng=en");
  await expect(page.locator("#out")).toHaveText("Welcome | 1 ticket | Hello, Welcome");
});
