// The start screen's lists of runs on a narrow screen: which run a row is
// must be readable there, as every action on the row depends on it.
// Every request is answered here: nothing reaches a network or a drsh.
import { test, expect } from "@playwright/test";
import { pageHTML, staticFile } from "./page.js";

const long = "How fast do tide pools recover after a winter storm season";
const runs = [
  { name: "tides.json", title: long, modified: "2026-01-03T00:00:00Z", written: "1", number: 12, confidence: "medium", blocked: 12 },
  { name: "kelp.json", title: "Kelp forests", modified: "2026-01-02T00:00:00Z", written: "2" },
  { name: long.replaceAll(" ", "-") + "-0123456789abcdef0123456789abcdef.ab12.partial.json", modified: "2026-01-01T00:00:00Z", interrupted: true },
];
const live = [{ id: "r1", question: long, started: "2026-01-03T00:00:00Z" }];

async function open(page, width) {
  await page.setViewportSize({ width, height: 900 });
  await page.route("**/*", route => {
    const u = new URL(route.request().url()), p = u.pathname;
    if (u.host !== "drsh.test") return route.abort();
    if (p.startsWith("/static/")) return route.fulfill(staticFile(p));
    if (p === "/") return route.fulfill({ contentType: "text/html", body: pageHTML });
    if (p === "/api/info") return route.fulfill({ json: {} });
    if (p === "/api/runs") return route.fulfill({ json: runs });
    if (p === "/api/live") return route.fulfill({ json: live });
    if (p === "/api/events") return route.fulfill({ headers: { "Content-Type": "text/event-stream" }, body: "retry: 86400000\n\n" });
    return route.fulfill({ status: 404, body: "" });
  });
  await page.goto("http://drsh.test/");
  await expect(page.locator("#runs li.saved")).toHaveCount(2);
}
// box measures an element, and whether any of its text is cut off.
const box = l => l.evaluate(e => {
  const r = e.getBoundingClientRect();
  return { left: r.left, right: r.right, top: r.top, bottom: r.bottom, width: r.width, cut: e.scrollWidth > e.clientWidth };
});
const lists = { "#runs li.saved": "finished", "#stopped li": "interrupted", "#live-runs li": "live" };

for (const width of [320, 390, 700]) {
  test(`every run's title is read in full at ${width}px, its note under it`, async ({ page }) => {
    await open(page, width);
    for (const [rows, kind] of Object.entries(lists)) {
      const row = page.locator(rows).first();
      await expect(row.locator(".t"), kind).toHaveText(long);
      const title = await box(row.locator(".t")), note = await box(row.locator(".when"));
      expect(title.cut, kind).toBe(false);
      expect(title.width, kind).toBeGreaterThan(width / 2);
      expect(title.right, kind).toBeLessThanOrEqual(width);
      expect(note.top, kind).toBeGreaterThanOrEqual(title.bottom - 1);
      expect(note.top, kind).toBeLessThan(title.bottom + 8);
      expect(note.right, kind).toBeLessThanOrEqual(width);
    }
    await expect(page.locator("#runs .when").first()).toContainText("· run 12 · medium confidence · 12 blocked");
    for (const name of ["Delete " + long, "resume", "discard"]) {
      const b = await box(page.getByRole("button", { name, exact: true }));
      expect(b.left, name).toBeGreaterThanOrEqual(0);
      expect(b.right, name).toBeLessThanOrEqual(width);
    }
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
  });
}

test("a run is one row on a wide screen: its title, then its note", async ({ page }) => {
  await open(page, 1200);
  for (const [rows, kind] of Object.entries(lists)) {
    const row = page.locator(rows).first();
    const title = await box(row.locator(".t")), note = await box(row.locator(".when"));
    expect(note.left, kind).toBeGreaterThanOrEqual(title.right);
    expect(Math.abs(note.top - title.top), kind).toBeLessThan(2);
  }
});
