// The Knowledge Base drawer's filters over saved sources: sites, cited, full
// text, run date and the latest run, asked of the server. A deliberate difference from the terminal
// (docs/surfaces.md), so it lives outside parity.spec.js. Hermetic: the page's
// requests are answered here, with invented sources.
import { test, expect } from "@playwright/test";
import { pageHTML, staticFile } from "./page.js";

const source = (id, url, cited, text_kind) => ({ url, captures_total: 1, other_captures: [],
  best: { id, short_id: id, url, title: id, status: "ok", cited, text_kind, run: { path: "a.json", run_date: "2026-01-01T00:00:00Z" } } });
const kelp = source("kelp", "https://sea.example/kelp", true, "page_text");
const reef = source("reef", "https://sea.example/reef", false, "page_text");
const dune = source("dune", "https://sand.example/dune", true, "search_snippet");

// serve answers as the server does; st.asked are the searches' parameters,
// st.hold keeps back the answer to the one it names until the test lets it go,
// st.run is the run an opened source comes from, st.limits the searches' limits,
// st.noRun says there is no finished run. The latest run saved reef and dune.
async function serve(page) {
  const st = { asked: [], checks: [], hold: null, run: null, limits: [], noRun: false };
  await page.route("**/*", async route => {
    const u = new URL(route.request().url()), p = u.searchParams;
    if (u.host !== "drsh.test") return route.abort();
    if (u.pathname.startsWith("/static/")) return route.fulfill(staticFile(u.pathname));
    switch (u.pathname) {
    case "/": return route.fulfill({ contentType: "text/html", body: pageHTML });
    case "/api/info": return route.fulfill({ json: { max_revisits: 10, settings: [] } });
    case "/api/runs": return route.fulfill({ json: [] });
    case "/api/events": return route.fulfill({ headers: { "Content-Type": "text/event-stream" }, body: "retry: 86400000\n\n" });
    case "/api/kb/check": st.checks.push(p.toString()); return route.fulfill({ json: { question: p.get("q"), runs: [], related: [] } });
    case "/api/kb/show": return route.fulfill({ json: { capture: { ...kelp.best, run: st.run } } });
    case "/api/kb/search": {
      const { q, limit, ...filters } = Object.fromEntries(p);
      st.asked.push(filters);
      st.limits.push(limit);
      if (st.hold && st.hold.asked === JSON.stringify(filters)) await st.hold.until;
      if (filters.domains === "localhost") return route.fulfill({ status: 400, body: 'domains: "localhost": not a public site' });
      if ((filters.since || "").includes("-") && filters.until && filters.since > filters.until)
        return route.fulfill({ status: 400, body: `since ${filters.since} is after until ${filters.until}\n` });
      if (!q && !filters.latest) return route.fulfill({ status: 400, body: "query q is required" });
      if (filters.latest && st.noRun) return route.fulfill({ status: 404, body: 'no finished runs to search in "reports"' });
      if (filters.latest) return route.fulfill({ json: { query: q, results: (!q || q === "life" ? [reef, dune] : [])
        .filter(({ best: b }) => !filters.cited || b.cited)
        .map(g => ({ ...g, best: { ...g.best, match: { coverage: q ? 1 : 0 } } })) } });
      if (q === "kelp reef fish tides") return route.fulfill({ json: { query: q, results: [
        { ...kelp, best: { ...kelp.best, match: { coverage: 1 } } },
        { ...reef, best: { ...reef.best, match: { coverage: 0.5, missing: ["fish", "tides"] } } },
      ] } });
      return route.fulfill({ json: { query: q, results: q !== "life" ? [] : [kelp, reef, dune].filter(({ best: b }) =>
        (!filters.domains || filters.domains.split(/[\s,]+/).includes(new URL(b.url).hostname)) &&
        (!filters.cited || b.cited) && (!filters.full_text || b.text_kind === "page_text")) } });
    }
    }
    return route.fulfill({ status: 404, body: "" });
  });
  await page.goto("http://drsh.test/");
  await page.locator("#kb-btn").click();
  return st;
}
const search = async (page, q) => { await page.locator("#kb-q").fill(q); await page.locator("#kb-q").press("Enter"); };
const titles = page => page.locator("#kb-results .kb-title");
const sites = page => page.getByRole("textbox", { name: "Only these sites" });
const toggle = (page, name) => page.locator("#kb-filters").getByRole("button", { name, exact: true });

test("only partial sources show coverage and missing query terms", async ({ page }) => {
  await serve(page);
  await search(page, "kelp reef fish tides");
  await expect(titles(page)).toHaveText(["kelp", "reef"]);
  const hits = page.locator("#kb-results .kb-hit");
  await expect(hits.first()).not.toContainText(/partial match|missing:|% of query terms/);
  await expect(hits.last().getByText("partial match · 50% of query terms · missing: fish, tides", { exact: true })).toBeVisible();
});

test("each filter searches again, alone and together, and staged pages stay", async ({ page }) => {
  const st = await serve(page);
  await search(page, "life");
  await expect(titles(page)).toHaveText(["kelp", "reef", "dune"]);
  await page.getByRole("checkbox", { name: "Stage dune for revisit" }).check();

  await toggle(page, "full text").click();
  await expect(toggle(page, "full text")).toHaveAttribute("aria-pressed", "true");
  await expect(titles(page)).toHaveText(["kelp", "reef"]);
  await toggle(page, "cited").click();
  await expect(titles(page)).toHaveText(["kelp"]);
  await toggle(page, "full text").click();
  await expect(titles(page)).toHaveText(["kelp", "dune"]);
  await sites(page).fill("sand.example, dry.example");
  await sites(page).press("Enter");
  await expect(titles(page)).toHaveText(["dune"]);
  expect(st.asked).toEqual([{}, { full_text: "true" }, { cited: "true", full_text: "true" }, { cited: "true" },
    { domains: "sand.example, dry.example", cited: "true" }]);

  // Filtered out and back, the staged page is still staged.
  await expect(page.locator("#revisit-chips .kb-chip")).toHaveText([/dune/]);
  await expect(page.getByRole("checkbox", { name: "Stage dune for revisit" })).toBeChecked();
});

test("an empty answer names the filters, and a refused site says why", async ({ page }) => {
  await serve(page);
  await search(page, "basalt");
  await expect(page.locator("#kb-results")).toHaveText("No saved sources match “basalt”.");
  await toggle(page, "cited").click();
  await toggle(page, "full text").click();
  await sites(page).fill("sea.example,sand.example");
  await sites(page).blur();
  await expect(page.locator("#kb-results")).toHaveText("No saved sources match “basalt” (only sea.example, sand.example, cited, full text).");

  await sites(page).fill("localhost");
  await sites(page).press("Enter");
  await expect(page.locator("#kb-status")).toContainText("not a public site");
  await expect(page.locator("#kb-status")).toHaveClass(/err/);
  await expect(page.locator("#kb-results")).toBeEmpty();
});

test("the date menu filters by an age or by custom dates, which an empty answer names", async ({ page }) => {
  const st = await serve(page), list = page.locator("#kb-results");
  const period = page.getByRole("combobox", { name: "Run date" });
  const from = page.locator("#kb-filters").getByLabel("from"), to = page.locator("#kb-filters").getByLabel("to", { exact: true });
  await expect(period.locator("option")).toHaveText(["any date", "last 24 hours", "last 7 days", "last 30 days", "custom dates"]);
  await expect(from).toBeHidden();
  await search(page, "basalt");
  for (const [name, since] of [["last 24 hours", "24h"], ["last 7 days", "7d"], ["last 30 days", "30d"]]) {
    await period.selectOption(name);
    await expect(list).toHaveText(`No saved sources match “basalt” (only ${name}).`);
    expect(st.asked.at(-1)).toEqual({ since });
  }

  // Custom dates filter nothing until one is given, and either is enough.
  await period.selectOption("custom dates");
  await expect(list).toHaveText("No saved sources match “basalt”.");
  await from.fill("2026-03-11");
  await expect(list).toHaveText("No saved sources match “basalt” (only from 2026-03-11).");
  await to.fill("2026-03-12");
  await toggle(page, "cited").click();
  await expect(list).toHaveText("No saved sources match “basalt” (only cited, from 2026-03-11 to 2026-03-12).");
  expect(st.asked.at(-1)).toEqual({ cited: "true", since: "2026-03-11", until: "2026-03-12" });
  await from.fill("");
  await expect(list).toHaveText("No saved sources match “basalt” (only cited, to 2026-03-12).");

  // Dates in the wrong order: the drawer says so, and correcting one recovers.
  await from.fill("2026-03-13");
  await expect(page.locator("#kb-status")).toHaveText("since 2026-03-13 is after until 2026-03-12");
  await expect(page.locator("#kb-status")).toHaveClass(/err/);
  await from.fill("2026-03-01");
  await expect(list).toContainText("from 2026-03-01 to 2026-03-12");

  // The dates stay with the latest run, and leave with the menu.
  await toggle(page, "latest run").click();
  await expect.poll(() => st.asked.at(-1)).toEqual({ cited: "true", since: "2026-03-01", until: "2026-03-12", latest: "true" });
  await period.selectOption("any date");
  await expect(from).toBeHidden();
  await expect.poll(() => st.asked.at(-1)).toEqual({ cited: "true", latest: "true" });
});

test("prior runs has no filters and sends none; they are kept for sources", async ({ page }) => {
  const st = await serve(page);
  await search(page, "life");
  await toggle(page, "cited").click();
  await page.locator('label[for="kb-mode-check"]').click();
  await expect(page.locator("#kb-filters")).toBeHidden();
  await expect.poll(() => st.checks).toEqual(["limit=20&q=life"]);
  await page.locator('label[for="kb-mode-sources"]').click();
  await expect(page.locator("#kb-filters")).toBeVisible();
  await expect(titles(page)).toHaveText(["kelp", "dune"]);
});

test("a filter set with no query asks nothing and drops the old answers", async ({ page }) => {
  const st = await serve(page);
  await toggle(page, "cited").click();
  await expect(page.locator("#kb-status")).toBeEmpty();
  expect(st.asked).toEqual([]);

  let release;
  st.hold = { asked: JSON.stringify({ cited: "true" }), until: new Promise(r => { release = r; }) };
  await search(page, "life");
  await expect.poll(() => st.asked.length).toBe(1);
  await page.locator("#kb-q").fill("");
  await toggle(page, "cited").click();
  const answered = page.waitForResponse(/kb\/search/);
  release();
  await answered;
  await page.evaluate(() => new Promise(r => setTimeout(r, 50)));
  await expect(titles(page)).toHaveCount(0);
  await expect(page.locator("#kb-results")).toContainText("Search saved sources offline");
});

test("latest run lists its sources with no query, and searches only them", async ({ page }) => {
  const st = await serve(page);
  const latest = toggle(page, "latest run");
  await expect(latest).toHaveAttribute("aria-pressed", "false");
  await latest.click();
  await expect(latest).toHaveAttribute("aria-pressed", "true");
  await expect(titles(page)).toHaveText(["reef", "dune"]);
  await expect(page.locator("#kb-status")).toHaveText("2 saved sources");
  // The list matched no terms: its zero coverage is not a partial match.
  await expect(page.locator("#kb-results")).not.toContainText("partial match");

  // Staging and the preview work on a listed source.
  await page.getByRole("checkbox", { name: "Stage dune for revisit" }).check();
  await expect(page.locator("#revisit-chips .kb-chip")).toHaveText([/dune/]);
  await page.locator("#kb-results .kb-hit").first().click();
  await expect(page.locator("#kb-preview")).toContainText("No text was saved");

  await toggle(page, "cited").click();
  await expect(titles(page)).toHaveText(["dune"]);
  await toggle(page, "cited").click();
  await search(page, "life");
  await expect(titles(page)).toHaveText(["reef", "dune"]);
  await latest.click();
  await expect(titles(page)).toHaveText(["kelp", "reef", "dune"]);
  expect(st.asked).toEqual([{ latest: "true" }, { cited: "true", latest: "true" }, { latest: "true" }, { latest: "true" }, {}]);
  expect(st.limits).toEqual(["100", "100", "100", "100", "20"]);

  // Off with nothing typed: the hint again, and Enter asks for terms.
  await page.locator("#kb-q").fill("");
  await latest.click();
  await expect(titles(page)).toHaveText(["reef", "dune"]);
  await latest.click();
  await expect(page.locator("#kb-results")).toContainText("Search saved sources offline");
  await search(page, "");
  await expect(page.locator("#kb-status")).toHaveText("Enter search terms.");
  expect(st.asked).toHaveLength(6);
});

test("an empty latest run and a missing one say so", async ({ page }) => {
  const st = await serve(page);
  await toggle(page, "latest run").click();
  await search(page, "basalt");
  await expect(page.locator("#kb-results")).toHaveText("No saved sources in the latest run match “basalt”.");
  await toggle(page, "cited").click();
  await expect(page.locator("#kb-results")).toHaveText("No saved sources in the latest run match “basalt” (only cited).");
  st.noRun = true;
  await search(page, "");
  await expect(page.locator("#kb-status")).toHaveText('no finished runs to search in "reports"');
  await expect(page.locator("#kb-status")).toHaveClass(/err/);
  await expect(page.locator("#kb-results")).toBeEmpty();
});

test("a latest run that saved nothing says so; prior runs ignores the button", async ({ page }) => {
  const st = await serve(page);
  await page.route(/\/api\/kb\/search/, route => route.fulfill({ json: { query: "", results: [] } }));
  await toggle(page, "latest run").click();
  await expect(page.locator("#kb-results")).toHaveText("No saved sources in the latest run.");
  await page.locator('label[for="kb-mode-check"]').click();
  await expect(toggle(page, "latest run")).toBeHidden();
  await expect(page.locator("#kb-results")).toContainText("Check whether a question");
  await search(page, "life");
  await expect.poll(() => st.checks).toEqual(["limit=20&q=life"]);
});

test("an opened source links to the run it comes from", async ({ page }) => {
  const st = await serve(page);
  await search(page, "life");
  const line = page.locator("#kb-preview .kb-meta", { hasText: "Run: " });
  const open = async run => {
    st.run = run;
    const shown = page.waitForResponse(/kb\/show/);
    await page.locator("#kb-results .kb-hit").first().click();
    await shown;
    await expect(page.locator("#kb-preview")).toContainText("No text was saved");
  };
  const question = "What lives in a kelp forest?";
  // A run with a title, one with only its question, one with neither.
  for (const [run, name, text] of [
    [{ path: "kelp & co/kelp & co.json", question, title: "Kelp Forests" }, "Kelp Forests", "Run: Kelp Forests (kelp & co/kelp & co.json)"],
    [{ path: "kelp.json", question, title: null }, question, "Run: " + question + " (kelp.json)"],
    [{ path: "bare.json", question: "", title: null }, "bare.json", "Run: bare.json"],
  ]) {
    await open(run);
    await expect(line).toHaveText(text);
    await expect(line.getByRole("link", { name, exact: true })).toHaveAttribute("href", "/?run=" + encodeURIComponent(run.path));
  }
  // One in a harness's folder of runs, which the server does not open, and
  // one with no path are named without a link.
  for (const [run, text] of [
    [{ path: "harness/kelp/kelp.json", question, title: "Kelp Forests" }, "Run: " + question + " (harness/kelp/kelp.json)"],
    [{ question }, "Run: " + question],
  ]) {
    await open(run);
    await expect(line).toHaveText(text);
    await expect(line.getByRole("link")).toHaveCount(0);
  }
  await open(null);
  await expect(line).toHaveCount(0);

  await open({ path: "kelp/kelp.json", question, title: "Kelp Forests" });
  await line.getByRole("link").click();
  await expect(page).toHaveURL("http://drsh.test/?run=kelp%2Fkelp.json");
});

test("the filters fit a narrow phone", async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 700 });
  await serve(page);
  await expect(page.locator("#kb-filters")).toBeVisible();
  await page.locator("#kb-period").selectOption("custom dates");
  await expect(page.locator("#kb-until")).toBeVisible();
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(320);
  // Nor is a button cut off at the drawer's edge, or the sites box squeezed shut.
  const right = await page.locator("#kb-panel").evaluate(e => e.getBoundingClientRect().right);
  for (const name of ["cited", "full text", "latest run"]) {
    const box = await toggle(page, name).boundingBox();
    expect(box.x + box.width).toBeLessThanOrEqual(right);
  }
  for (const id of ["kb-period", "kb-since", "kb-until"]) {
    const box = await page.locator("#" + id).boundingBox();
    expect(box.x + box.width).toBeLessThanOrEqual(right);
  }
  expect((await sites(page).boundingBox()).width).toBeGreaterThan(80);
});
