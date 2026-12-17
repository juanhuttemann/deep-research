// Deleting a finished run from the start screen's list and from its report:
// asked first, in place, and sent with what says which run the page shows.
// Every request is answered here: nothing reaches a network or a drsh.
import { test, expect } from "@playwright/test";
import { pageHTML, staticFile } from "./page.js";

const written = "2026-01-01T10:00:00.123456789+02:00";
const run = (name, title) => ({ name, title, modified: "2026-01-03T00:00:00Z", written });
const saved = { question: "How do tide pools recover?", title: "Tide pool recovery", timestamp: "2026-01-01T00:00:00Z", citations: [], report: "One" };

// serve opens path on a server with runs, and returns them with the deletes
// asked for. refuse, when set, is the next delete's {status, body}.
async function serve(page, path) {
  const st = { runs: [run("tides.json", "Tide pool recovery"), run("kelp.json", "Kelp forests")], deletes: [], refuse: null };
  await page.route("**/*", route => {
    const u = new URL(route.request().url()), p = decodeURIComponent(u.pathname);
    if (u.host !== "drsh.test") return route.abort();
    if (u.pathname.startsWith("/static/")) return route.fulfill(staticFile(u.pathname));
    if (p === "/") return route.fulfill({ contentType: "text/html", body: pageHTML });
    if (p === "/api/info") return route.fulfill({ json: {} });
    if (p === "/api/runs") {
      const q = u.searchParams.get("q");
      return route.fulfill({ json: st.runs.filter(r => !q || r.title.toLowerCase().includes(q)) });
    }
    if (p === "/api/events") return route.fulfill({ headers: { "Content-Type": "text/event-stream" }, body: "retry: 86400000\n\n" });
    if (p.startsWith("/api/runs/") && route.request().method() === "DELETE") {
      st.deletes.push(p.slice(10) + " " + [...u.searchParams].flat().join("="));
      if (st.refuse) return route.fulfill(st.refuse);
      st.runs = st.runs.filter(r => r.name !== p.slice(10));
      return route.fulfill({ status: 204, body: "" });
    }
    const headers = { "X-Drsh-Run": "ab12", ...(p.includes("replay") ? { "X-Drsh-Replay": "true" } : {}) };
    if (p.startsWith("/api/compare/")) return route.fulfill({ json: [] });
    if (p.startsWith("/api/revision/")) return route.fulfill({ headers, json: { html: "<p>Barnacles first.</p>" } });
    if (p.startsWith("/api/chat/")) return route.fulfill({ headers, json: [] });
    if (p === "/reports/plan.json") return route.fulfill({ json: { question: "x", sub_topics: [] } });
    if (p.startsWith("/reports/") && p.endsWith(".json")) return route.fulfill({ headers, json: saved });
    return route.fulfill({ status: 404, body: "" });
  });
  await page.goto("http://drsh.test" + path);
  return st;
}
const row = (page, title) => page.locator("#runs li", { hasText: title });
const asks = "Delete this run and its files? This can't be undone.";

test("a listed run is deleted once confirmed, and its link still opens it", async ({ page }) => {
  const st = await serve(page, "/");
  const tides = row(page, "Tide pool recovery");
  await expect(tides.locator("a")).toHaveAttribute("href", "/?run=tides.json");
  await page.getByRole("button", { name: "Delete Tide pool recovery" }).click();
  await expect(tides).toContainText(asks);
  await expect(tides.getByRole("button", { name: "keep" })).toBeFocused();
  expect(st.deletes).toEqual([]);
  await expect(page).toHaveURL("http://drsh.test/");
  await tides.getByRole("button", { name: "delete", exact: true }).click();
  await expect(page.locator("#runs li")).toHaveCount(1);
  await expect(row(page, "Kelp forests")).toBeVisible();
  // Which run was listed goes with it, the offset's "+" intact.
  expect(st.deletes).toEqual(["tides.json written=" + written]);
});

test("keep, Esc and another run's delete each put the button back", async ({ page }) => {
  const st = await serve(page, "/");
  const tides = row(page, "Tide pool recovery"), kelp = row(page, "Kelp forests");
  const first = page.getByRole("button", { name: "Delete Tide pool recovery" });
  await first.click();
  await tides.getByRole("button", { name: "keep" }).click();
  await expect(tides).not.toContainText(asks);
  await expect(first).toBeFocused();
  await first.click();
  await page.keyboard.press("Escape");
  await expect(tides).not.toContainText(asks);
  // Esc keeps the run wherever the cursor is, before it clears a search.
  await first.click();
  await page.locator("#run-search").focus();
  await page.keyboard.press("Escape");
  await expect(tides).not.toContainText(asks);
  await expect(page.locator("#run-search")).toBeFocused();
  await first.click();
  await page.getByRole("button", { name: "Delete Kelp forests" }).click();
  await expect(tides).not.toContainText(asks);
  await expect(kelp).toContainText(asks);
  expect(st.deletes).toEqual([]);
});

test("a refused delete says why and keeps the run", async ({ page }) => {
  const st = await serve(page, "/");
  st.refuse = { status: 409, body: "a run is active\n" };
  await page.getByRole("button", { name: "Delete Kelp forests" }).click();
  await row(page, "Kelp forests").getByRole("button", { name: "delete", exact: true }).click();
  await expect(page.locator("#msg")).toHaveText("a run is active");
  await expect(page.locator("#runs li")).toHaveCount(2);
  st.refuse = null;
  await page.getByRole("button", { name: "Delete Kelp forests" }).click();
  await row(page, "Kelp forests").getByRole("button", { name: "delete", exact: true }).click();
  await expect(page.locator("#runs li")).toHaveCount(1);
  await expect(page.locator("#msg")).toBeEmpty();
});

test("a run found by a search is deleted, and the search kept", async ({ page }) => {
  await serve(page, "/");
  await page.locator("#run-search").fill("kelp");
  await expect(page.locator("#runs li")).toHaveCount(1);
  await page.getByRole("button", { name: "Delete Kelp forests" }).click();
  await row(page, "Kelp forests").getByRole("button", { name: "delete", exact: true }).click();
  await expect(page.locator("#runs")).toContainText("No runs match");
  await expect(page.locator("#run-search")).toHaveValue("kelp");
});

test("the question fits a narrow screen", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 800 });
  await serve(page, "/");
  await page.getByRole("button", { name: "Delete Kelp forests" }).click();
  await expect(row(page, "Kelp forests").getByRole("button", { name: "keep" })).toBeInViewport();
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
});

test("the open report is deleted from its header, back to the start screen", async ({ page }) => {
  const st = await serve(page, "/?run=tides.json");
  const tool = page.locator("#delete-run");
  await tool.getByRole("button", { name: "Delete Tide pool recovery" }).click();
  await expect(tool).toContainText(asks);
  await page.keyboard.press("Escape");
  await expect(tool).not.toContainText(asks);
  st.refuse = { status: 409, body: "the report was replaced\n" };
  await tool.getByRole("button").click();
  await tool.getByRole("button", { name: "delete", exact: true }).click();
  await expect(page.locator("#delete-msg")).toHaveText("the report was replaced");
  await expect(page.locator("#report")).toContainText("Barnacles first.");
  st.refuse = null;
  // The report loaded again, as after an edit, is still the one to delete.
  await page.evaluate(() => reloadReport(askRun));
  await tool.getByRole("button").click();
  await tool.getByRole("button", { name: "delete", exact: true }).click();
  await expect(page).toHaveURL("http://drsh.test/");
  await expect(page.locator("#home")).toBeVisible();
  await expect(page.locator("#runs li")).toHaveCount(1);
  expect(st.deletes).toEqual(["tides.json loaded=ab12", "tides.json loaded=ab12"]);
});

test("a replay and a file that is no run have no delete", async ({ page }) => {
  const st = await serve(page, "/?run=replay/tides.json");
  await expect(page.locator("#report")).toContainText("Barnacles first.");
  await expect(page.locator("#delete-run")).toBeHidden();
  // Its directory served on its own, a replay has a bare name and is listed.
  await page.goto("http://drsh.test/?run=replayed.json");
  await expect(page.locator("#report")).toContainText("Barnacles first.");
  await expect(page.locator("#delete-run")).toBeHidden();
  st.runs[0].replay = true;
  await page.goto("http://drsh.test/");
  await expect(row(page, "Kelp forests").getByRole("button")).toHaveCount(1);
  await expect(row(page, "Tide pool recovery").locator("a")).toBeVisible();
  await expect(row(page, "Tide pool recovery").getByRole("button")).toHaveCount(0);
  await page.goto("http://drsh.test/?run=plan.json");
  await expect(page.locator("#outcome-msg")).toContainText("not a finished research run");
  await expect(page.locator("#delete-run")).toBeHidden();
});
