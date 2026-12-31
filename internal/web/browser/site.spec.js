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

test("a search result for a repeated heading opens its own section", async ({ page }) => {
  await page.goto(origin + "/docs/");
  await page.locator("button.search").click();
  await page.locator("#q").fill("DEGOOG_SETTINGS_PASSWORDS start the container");
  const first = page.locator("#results li").first();
  await expect(first.locator(".t")).toHaveText("Start the container");
  await first.locator("a").click();
  await expect(page).toHaveURL(origin + "/docs/services/#start-the-container-1");
  const heading = page.locator(":target");
  await expect(heading).toBeInViewport();
  // The section's part of the guide: the nearest h2 above it.
  expect(await heading.evaluate(h => {
    while (h.tagName !== "H2") h = h.previousElementSibling;
    return h.id;
  })).toBe("using-degoog-instead-of-searxng");
});

// The search dialog, earlier on the page, once had this heading's id.
test("a link to the install guide's Search section opens it", async ({ page }) => {
  await page.goto(origin + "/docs/getting-started/#search");
  await expect(page.locator("h2:target")).toHaveText("Search");
  await expect(page.locator("h2:target")).toBeInViewport();
});

test("fact-checking guide, sample Article JSON-LD, links and mobile layout", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  for (const path of ["/", "/docs/", "/docs/pi/", "/docs/fact-checking/", "/examples/fact-check-test/", "/examples/copilot-55-percent/", "/examples/moe/", "/examples/gpt4-bar-exam/"]) {
    await page.goto(origin + path);
    const overflow = await page.evaluate(() => document.documentElement.scrollWidth > document.documentElement.clientWidth);
    expect(overflow, `horizontal overflow on ${path}`).toBe(false);
    await expect(page.locator('a[href="/docs/fact-checking/"]').first()).toBeAttached();
  }
  await page.goto(origin + "/");
  await page.locator("#t-pi").click();
  await expect(page.locator("#p-pi")).toBeVisible();
  await expect(page.locator(".note.pi")).toBeVisible();
  await expect(page.locator(".start")).toBeHidden();
  await page.goto(origin + "/docs/pi/");
  await expect(page.locator("h1")).toHaveText("Deep research in Pi with drsh");
  const piCrumbs = JSON.parse(await page.locator('script[type="application/ld+json"]').textContent());
  expect(piCrumbs["@type"]).toBe("BreadcrumbList");
  await page.goto(origin + "/docs/fact-checking/");
  await expect(page.locator("h1")).toHaveText("How drsh fact-checks AI research");
  const crumbs = JSON.parse(await page.locator('script[type="application/ld+json"]').textContent());
  expect(crumbs["@type"]).toBe("BreadcrumbList");
  const wantPublished = {
    "fact-check-test": "2026-12-28T12:00:00-03:00",
    "copilot-55-percent": "2026-12-27T23:30:00-03:00",
    moe: "2026-12-22T01:52:29-03:00",
    "gpt4-bar-exam": "2026-12-22T02:21:26-03:00",
  };
  const wantModified = {
    "fact-check-test": "2026-12-28",
    "copilot-55-percent": "2026-12-28",
    moe: "2026-12-27",
    "gpt4-bar-exam": "2026-12-27",
  };
  for (const slug of ["fact-check-test", "copilot-55-percent", "moe", "gpt4-bar-exam"]) {
    await page.goto(origin + `/examples/${slug}/`);
    const article = JSON.parse(await page.locator('script[type="application/ld+json"]').textContent());
    expect(article["@type"]).toBe("Article");
    expect(article.author?.name).toBe("Juan Huttemann");
    expect(article.datePublished).toBe(wantPublished[slug]);
    expect(article.dateModified).toBe(wantModified[slug]);
  }
});
