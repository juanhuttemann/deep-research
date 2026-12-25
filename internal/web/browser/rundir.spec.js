// A run saved in a folder of its own, "<stem>/<stem>.json", as drsh saves
// every run but a replay: listed, opened, offered for download and shown
// with its chart from that folder. Every request is answered here: nothing
// reaches a network or a drsh.
import { test, expect } from "@playwright/test";
import { pageHTML, staticFile } from "./page.js";

const stem = "How-do-tide-pools-recover-0123456789abcdef0123456789abcdef-2";
const name = stem + "/" + stem + ".json";
const chart = "chart-0123456789abcdef.svg";
const saved = { version: "1", question: "How do tide pools recover?", timestamp: "2026-01-01T00:00:00Z", report: "Barnacles first.",
  citations: [], analysis: { claims: [], charts: [{ file: chart }] } };

// serve answers the page for a reports directory holding the run in its
// folder, and returns the paths asked for. revision is what /api/revision
// sends beside the report's HTML.
async function serve(page, revision = {}) {
  const asked = [];
  await page.route("**/*", route => {
    const u = new URL(route.request().url()), p = decodeURIComponent(u.pathname);
    if (u.host !== "drsh.test") return route.abort();
    asked.push(p);
    if (u.pathname.startsWith("/static/")) return route.fulfill(staticFile(u.pathname));
    if (p === "/") return route.fulfill({ contentType: "text/html", body: pageHTML });
    if (p === "/api/info") return route.fulfill({ json: {} });
    if (p === "/api/runs") return route.fulfill({ json: [{ name, modified: "2026-01-02T00:00:00Z", written: "2026-01-02T00:00:00Z" }] });
    if (p === "/api/events") return route.fulfill({ headers: { "Content-Type": "text/event-stream" }, body: "retry: 86400000\n\n" });
    const headers = { "X-Drsh-Run": "ab12" };
    if (p === "/api/revision/" + name) return route.fulfill({ headers, json: { html: `<p>Barnacles first.</p><img src="${chart}" alt="Cover">`, ...revision } });
    if (p === "/api/chat/" + name) return route.fulfill({ headers, json: [] });
    if (p === "/api/compare/" + name) return route.fulfill({ json: [] });
    if (p === "/reports/" + name) return route.fulfill({ headers, json: saved });
    if (p.startsWith("/reports/" + stem + "/")) return route.fulfill({ body: "x" });
    return route.fulfill({ status: 404, body: "" });
  });
  await page.goto("http://drsh.test/");
  return asked;
}

// downloads is the name each of the header's file links asks to be saved
// under: null for the .json, which opens instead.
const downloads = links => links.evaluateAll(as => as.map(a => a.getAttribute("download")));

const fileURL = f => "/reports/" + encodeURIComponent(stem + "/" + f);

test("a run in its folder is listed by its question and opened from there, with its chart and files", async ({ page }) => {
  await serve(page);
  const row = page.locator("#runs li", { hasText: "How do tide pools recover" });
  await expect(row).toBeVisible();
  await expect(row).not.toContainText(stem);
  await expect(row.locator("a")).toHaveAttribute("href", "/?run=" + encodeURIComponent(name));
  await row.locator("a").click();
  await expect(page.locator("#report")).toContainText("Barnacles first.");
  await expect(page.locator("#report img.chart")).toHaveAttribute("src", fileURL(chart));
  const links = page.locator("#exports a");
  await expect(links).toHaveText(["md", "pdf", "json"]);
  expect(await links.evaluateAll(as => as.map(a => a.getAttribute("href")))).toEqual(
    [fileURL(stem + ".md"), fileURL(stem + ".pdf"), "/reports/" + encodeURIComponent(name)]);
  // The file's own name: a browser turns a folder's slash into "_".
  expect(await downloads(links)).toEqual([stem + ".md", stem + ".pdf", null]);
  const download = page.waitForEvent("download");
  await links.filter({ hasText: "pdf" }).click();
  expect((await download).suggestedFilename()).toBe(stem + ".pdf");
});

test("a saved edit of a run in its folder offers the edit's files from that folder", async ({ page }) => {
  await serve(page, { revision: 1, md: stem + ".r1.md", pdf: stem + ".r1.pdf" });
  await page.goto("http://drsh.test/?run=" + encodeURIComponent(name));
  await expect(page.locator("#report")).toContainText("Barnacles first.");
  const links = page.locator("#exports a");
  await expect(links).toHaveText(["md", "pdf", "json"]);
  expect(await links.evaluateAll(as => as.map(a => a.getAttribute("href")))).toEqual(
    [fileURL(stem + ".r1.md"), fileURL(stem + ".r1.pdf"), "/reports/" + encodeURIComponent(name)]);
  expect(await downloads(links)).toEqual([stem + ".r1.md", stem + ".r1.pdf", null]);
});

// Relative once the reports directory was moved: its path names no such file.
for (const [paths, reports] of [["paths", "/home/someone/reports/"], ["names relative to a moved reports directory", ""]]) test("a run that just finished is opened by its name in its folder, from the " + paths + " its done line gives", async ({ page }) => {
  const asked = await serve(page);
  const at = new Date(Date.now() + 5000).toISOString(), dir = reports + stem + "/";
  await page.evaluate(([t, d, s]) => {
    handle({ type: "start", time: t, question: "How do tide pools recover?" });
    handle({ type: "done", time: t, status: "complete", artifacts: [d + s + ".md", d + s + ".pdf", d + s + ".json"] });
  }, [at, dir, stem]);
  await expect(page.locator("#report")).toContainText("Barnacles first.");
  await expect(page.locator("#files a")).toHaveAttribute("href", "/?run=" + encodeURIComponent(name));
  expect(asked).toContain("/reports/" + name);
  await expect(page.locator("#report img.chart")).toHaveAttribute("src", fileURL(chart));
});
