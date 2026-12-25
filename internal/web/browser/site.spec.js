// The public site's docs search (site/index.html), on the site and the index
// scripts/docs-index builds from the docs in the tree.
import { execFileSync } from "node:child_process";
import { existsSync, readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { expect, test } from "@playwright/test";

const root = fileURLToPath(new URL("../../../", import.meta.url));
const origin = "http://site.test";
const types = { html: "text/html; charset=utf-8", js: "text/javascript; charset=utf-8" };

test.beforeAll(() => {
  test.setTimeout(120_000); // a cold Go build cache
  execFileSync("go", ["run", "./scripts/docs-index"], { cwd: root });
});

test.beforeEach(async ({ page }) => {
  await page.route("**/*", route => {
    const { origin: from, pathname } = new URL(route.request().url());
    const file = root + "dist/site" + pathname + (pathname.endsWith("/") ? "index.html" : "");
    if (from !== origin || !existsSync(file)) return route.fulfill({ status: 404, body: "" });
    return route.fulfill({ contentType: types[file.split(".").pop()], body: readFileSync(file) });
  });
});

for (const start of ["/", "/docs/"]) {
  for (const key of ["DEEP_RESEARCH_PDF_FONT", "DEEP_RESEARCH_LIVE_RUNS"]) {
    test(`searching the docs from ${start} for ${key} opens the configuration keys`, async ({ page }) => {
      await page.goto(origin + start);
      await page.locator("button.search").click();
      await page.locator("#q").fill(key);
      const first = page.locator("#results li").first();
      await expect(first.locator(".doc")).toHaveText("Configuration");
      await expect(first.locator("mark").first()).toHaveText(key);
      expect((await first.locator(".x").textContent()).length).toBeLessThanOrEqual(161);
      await page.locator("#q").press("Enter");
      await expect(page).toHaveURL(origin + "/docs/configuration/#configyaml-keys");
      await expect(page.locator("#configyaml-keys")).toBeInViewport();
    });
  }
}
