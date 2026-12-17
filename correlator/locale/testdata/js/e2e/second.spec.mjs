import { expect, serve, test } from "./fixture.mjs";

test("a page of a context the test opened itself counts to this spec", async ({ browser }) => {
  const other = await browser.newContext();
  await serve(other);
  const page = await other.newPage();
  await page.goto("http://app.test/mod?lng=de");
  await expect(page.locator("#out")).toHaveText("Willkommen | 1 Ticket | Hello, Willkommen");
  // left open: the fixture still takes what its pages recorded
});
