// Recent runs' filters: model, depth, confidence, date, blocked and incomplete, asked of
// the server, which filters every saved run. Hermetic: the page's requests
// are answered here, with invented runs.
import { test, expect } from "@playwright/test";
import { pageHTML, staticFile } from "./page.js";

const now = new Date().toISOString();
const values = { modes: ["quick", "standard", "deep", "instant"], confidences: ["high", "medium", "low", "unchecked", "unknown"] };
const reef = { name: "reef.json", modified: now, title: "Reef growth", model: "Lab/Atlas-1", number: 2, confidence: "low", blocked: 2, mode: "deep", day: "2026-03-10" };
const dunes = { name: "dunes.json", modified: now, title: "Dune drift", confidence: "high", blocked: 0, mode: "deep", day: "2026-03-12" };
const moss = { name: "moss.json", modified: now, title: "Moss on roofs", model: "Lab/Spruce" + "x".repeat(80), confidence: "low", mode: "quick", error: true, day: "2026-03-14" };
const stopped = { name: "tides.ab12.partial.json", modified: now, interrupted: true };

// serve answers as the server does; st.asked are the queries of the list,
// st.hold keeps back the answers to a query until the test lets them go.
async function serve(page) {
  const st = { runs: [reef, dunes, moss], stopped: [stopped], asked: [], hold: null, filters: true };
  await page.route("**/*", async route => {
    const u = new URL(route.request().url());
    if (u.host !== "drsh.test") return route.abort();
    if (u.pathname.startsWith("/static/")) return route.fulfill(staticFile(u.pathname));
    if (route.request().method() === "DELETE") {
      const name = decodeURIComponent(u.pathname.split("/").pop());
      st.runs = st.runs.filter(r => r.name !== name);
      st.stopped = st.stopped.filter(r => r.name !== name);
      return route.fulfill({ status: 204, body: "" });
    }
    switch (u.pathname) {
    case "/": return route.fulfill({ contentType: "text/html", body: pageHTML });
    case "/api/info": return route.fulfill({ status: 500, body: "no key" });
    case "/api/run-filters": return st.filters ? route.fulfill({ json: values }) : route.fulfill({ status: 500, body: "" });
    case "/api/runs": {
      const p = u.searchParams, q = (p.get("q") || "").toLowerCase();
      st.asked.push(p.toString());
      if (st.hold && st.hold.query === p.toString()) await st.hold.until;
      const since = p.get("since") || "", until = p.get("until") || "9999";
      if (since.includes("-") && since > until) return route.fulfill({ status: 400, body: `since ${since} is after until ${until}\n` });
      if (!p.size) return route.fulfill({ json: [...st.stopped, ...st.runs] });
      return route.fulfill({ json: st.runs.filter(r => r.title.toLowerCase().includes(q) &&
        (!p.get("model") || r.model?.toLowerCase().includes(p.get("model").toLowerCase())) &&
        (!p.get("mode") || r.mode === p.get("mode")) && (!p.get("confidence") || r.confidence === p.get("confidence")) &&
        (!p.get("blocked") || r.blocked > 0) && (!p.get("incomplete") || r.error) &&
        // The invented runs are older than any age the menu offers but 30 days.
        (since.includes("-") || !since ? r.day >= since : since === "30d") && r.day <= until) });
    }
    case "/api/events": return route.fulfill({ headers: { "Content-Type": "text/event-stream" }, body: "retry: 86400000\n\n" });
    }
    return route.fulfill({ status: 404, body: "" });
  });
  await page.goto("http://drsh.test/");
  await expect(page.locator("#runs .saved")).toHaveCount(3);
  return st;
}
const titles = page => page.locator("#runs .saved .t");
const model = page => page.locator("#run-model");
const mode = page => page.getByRole("combobox", { name: "Depth" });
const confidence = page => page.getByRole("combobox", { name: "Confidence" });
const period = page => page.locator("#run-filters").getByRole("combobox", { name: "Date" });
const from = page => page.locator("#run-filters").getByLabel("from", { exact: true });
const to = page => page.locator("#run-filters").getByLabel("to", { exact: true });
const toggle = (page, name) => page.locator("#run-filters").getByRole("button", { name, exact: true });

test("each filter asks the server, alone, together and with the search", async ({ page }) => {
  const st = await serve(page);
  // The menus are filled though the configuration is not usable.
  await expect(mode(page).locator("option")).toHaveText(["any depth", ...values.modes]);
  await expect(confidence(page).locator("option")).toHaveText(["any confidence", ...values.confidences]);

  await mode(page).selectOption("deep");
  await expect(titles(page)).toHaveText(["Reef growth", "Dune drift"]);
  await confidence(page).selectOption("low");
  await expect(titles(page)).toHaveText(["Reef growth"]);
  await mode(page).selectOption("");
  await expect(titles(page)).toHaveText(["Reef growth", "Moss on roofs"]);
  await toggle(page, "incomplete").click();
  await expect(toggle(page, "incomplete")).toHaveAttribute("aria-pressed", "true");
  await expect(titles(page)).toHaveText(["Moss on roofs"]);
  await toggle(page, "incomplete").click();
  await toggle(page, "blocked").click();
  await expect(titles(page)).toHaveText(["Reef growth"]);
  await page.locator("#run-search").fill("reef");
  await expect.poll(() => st.asked.at(-1)).toBe("q=reef&confidence=low&blocked=true");
  await expect(titles(page)).toHaveText(["Reef growth"]);
  // The interrupted runs' list is not filtered.
  await expect(page.locator("#stopped li")).toHaveCount(1);
});

test("the model is shown when recorded and filters with the search and switches", async ({ page }) => {
  const st = await serve(page);
  await expect(page.locator("#runs .when")).toHaveText([
    "just now · run 2 · Lab/Atlas-1 · low confidence · 2 blocked",
    "just now · high confidence",
    "just now · " + moss.model + " · low confidence",
  ]);
  await model(page).fill(" LaB/ ");
  await expect(titles(page)).toHaveText(["Reef growth", "Moss on roofs"]);
  await model(page).fill("ATLAS");
  await expect(titles(page)).toHaveText(["Reef growth"]);
  await page.locator("#run-search").fill("reef");
  await mode(page).selectOption("deep");
  await confidence(page).selectOption("low");
  await toggle(page, "blocked").click();
  await expect.poll(() => st.asked.at(-1)).toBe("q=reef&model=ATLAS&mode=deep&confidence=low&blocked=true");
  await expect(titles(page)).toHaveText(["Reef growth"]);
  await toggle(page, "incomplete").click();
  await expect(page.locator("#runs .empty")).toHaveText("No runs match “reef” and use a model matching “ATLAS” with these filters.");
  await expect(page.locator("#stopped li")).toHaveCount(1);
  await page.evaluate(() => show("home"));
  await expect(model(page)).toHaveValue("");
  await expect(titles(page)).toHaveCount(3);
  await model(page).fill("missing");
  await expect(page.locator("#runs .empty")).toHaveText("No runs use a model matching “missing”.");
  await model(page).fill("");
  await expect(titles(page)).toHaveCount(3);
});

test("an empty list says what was asked for", async ({ page }) => {
  await serve(page);
  const list = page.locator("#runs .empty");
  await mode(page).selectOption("instant");
  await expect(list).toHaveText("No runs match these filters.");
  await page.locator("#run-search").fill("kelp");
  await expect(list).toHaveText("No runs match “kelp” with these filters.");
  await mode(page).selectOption("");
  await expect(list).toHaveText("No runs match “kelp”.");
});

test("Esc clears the search alone, and a return home clears the filters too", async ({ page }) => {
  const st = await serve(page);
  await mode(page).selectOption("deep");
  await toggle(page, "blocked").click();
  await page.locator("#run-search").fill("dune");
  await expect(page.locator("#runs .empty")).toContainText("with these filters");
  await page.locator("#run-search").press("Escape");
  await expect(titles(page)).toHaveText(["Reef growth"]);
  await expect(mode(page)).toHaveValue("deep");

  st.stopped = [];
  await page.evaluate(() => show("home"));
  await expect(titles(page)).toHaveCount(3);
  await expect(mode(page)).toHaveValue("");
  await expect(toggle(page, "blocked")).toHaveAttribute("aria-pressed", "false");
  await expect(page.locator("#stopped-wrap")).toBeHidden();
  // Asked for once, the menus' values are not added again.
  await expect(mode(page).locator("option")).toHaveCount(5);
});

test("the date menu filters by an age or by custom dates, and a return home clears it", async ({ page }) => {
  const st = await serve(page), list = page.locator("#runs .empty");
  await expect(period(page).locator("option")).toHaveText(["any date", "last 24 hours", "last 7 days", "last 30 days", "custom dates"]);
  await expect(from(page)).toBeHidden();
  for (const [name, since] of [["last 24 hours", "24h"], ["last 7 days", "7d"]]) {
    await period(page).selectOption(name);
    await expect.poll(() => st.asked.at(-1)).toBe("since=" + since);
    await expect(list).toHaveText("No runs match these filters.");
  }
  await expect(page.locator("#stopped li")).toHaveCount(1);
  await period(page).selectOption("last 30 days");
  await expect(titles(page)).toHaveCount(3);

  // Custom dates filter nothing until one is given, and either is enough.
  await period(page).selectOption("custom dates");
  await expect.poll(() => st.asked.at(-1)).toBe("");
  await from(page).fill("2026-03-11");
  await expect(titles(page)).toHaveText(["Dune drift", "Moss on roofs"]);
  await to(page).fill("2026-03-12");
  await expect(titles(page)).toHaveText(["Dune drift"]);
  expect(st.asked.at(-1)).toBe("since=2026-03-11&until=2026-03-12");
  await from(page).fill("");
  await expect(titles(page)).toHaveText(["Reef growth", "Dune drift"]);
  await mode(page).selectOption("deep");
  await confidence(page).selectOption("low");
  await page.locator("#run-search").fill("reef");
  await expect.poll(() => st.asked.at(-1)).toBe("q=reef&mode=deep&confidence=low&until=2026-03-12");
  await expect(titles(page)).toHaveText(["Reef growth"]);

  // Dates in the wrong order: the list says so, and correcting one recovers.
  await from(page).fill("2026-03-13");
  await expect(list).toHaveText("since 2026-03-13 is after until 2026-03-12");
  await from(page).fill("2026-03-09");
  await expect(titles(page)).toHaveText(["Reef growth"]);

  await page.evaluate(() => show("home"));
  await expect(titles(page)).toHaveCount(3);
  expect(st.asked.at(-1)).toBe("");
  await expect(period(page)).toHaveValue("");
  await expect(from(page)).toBeHidden();
  await period(page).selectOption("custom dates");
  await expect(from(page)).toHaveValue("");
  await expect(to(page)).toHaveValue("");
  // Another choice puts the boxes away.
  await period(page).selectOption("last 7 days");
  await expect(to(page)).toBeHidden();
});

test("a late answer never replaces the list of a later filter, nor does Enter open it", async ({ page }) => {
  const st = await serve(page);
  let go;
  st.hold = { query: "mode=deep", until: new Promise(done => { go = done; }) };
  await mode(page).selectOption("deep");
  await page.locator("#run-search").press("Enter");
  await expect.poll(() => st.asked.filter(q => q === "mode=deep").length).toBe(2);
  await mode(page).selectOption("quick");
  await expect(titles(page)).toHaveText(["Moss on roofs"]);
  go();
  await page.waitForTimeout(300);
  await expect(titles(page)).toHaveText(["Moss on roofs"]);
  expect(page.url()).toBe("http://drsh.test/");
  await page.locator("#run-search").press("Enter");
  await expect(page).toHaveURL(/\?run=moss\.json/);
});

test("under a filter, a discard and the last delete still update what is offered", async ({ page }) => {
  const st = await serve(page);
  st.runs = [reef];
  await toggle(page, "blocked").click();
  await expect(titles(page)).toHaveText(["Reef growth"]);
  await page.locator("#stopped button", { hasText: "discard" }).click();
  await expect(page.locator("#stopped-wrap")).toBeHidden();
  await expect(titles(page)).toHaveText(["Reef growth"]);

  await page.getByRole("button", { name: "Delete Reef growth" }).click();
  await page.locator("#runs").getByRole("button", { name: "delete", exact: true }).click();
  // Nothing is left to filter: the controls go, and their filters with them.
  await expect(page.locator("#runs li")).toHaveText("No runs yet. Your reports will appear here.");
  await expect(page.locator("#run-search")).toBeHidden();
  await expect(page.locator("#run-filters")).toBeHidden();
  await expect(toggle(page, "blocked")).toHaveCount(0);
});

test("values the server could not give are asked for on the next return home", async ({ page }) => {
  const st = await serve(page);
  await page.evaluate(() => { runFiltersLoaded = false; for (const id of ["run-mode", "run-confidence"]) while ($(id).options.length > 1) $(id).options[1].remove(); });
  st.filters = false;
  await page.evaluate(() => show("home"));
  await expect(mode(page).locator("option")).toHaveCount(1);
  st.filters = true;
  await page.evaluate(() => show("home"));
  await expect(mode(page).locator("option")).toHaveCount(5);
});

// serveMany answers as the server does past the cut: 50 runs of st.runs, with
// the count, tokens and cost of all that match in the headers.
async function serveMany(page, runs, stopped = []) {
  const st = { runs, stopped, fail: 0 };
  await page.route("**/*", route => {
    const u = new URL(route.request().url());
    if (u.host !== "drsh.test") return route.abort();
    if (u.pathname.startsWith("/static/")) return route.fulfill(staticFile(u.pathname));
    if (route.request().method() === "DELETE") {
      const name = decodeURIComponent(u.pathname.split("/").pop());
      st.runs = st.runs.filter(r => r.name !== name);
      return route.fulfill({ status: 204, body: "" });
    }
    switch (u.pathname) {
    case "/": return route.fulfill({ contentType: "text/html", body: pageHTML });
    case "/api/info": return route.fulfill({ status: 500, body: "no key" });
    case "/api/run-filters": return route.fulfill({ json: values });
    case "/api/runs": {
      if (st.fail) return route.fulfill({ status: st.fail, body: "refused\n" });
      const p = u.searchParams, q = (p.get("q") || "").toLowerCase();
      const found = st.runs.filter(r => r.title.toLowerCase().includes(q) && (!p.get("confidence") || r.confidence === p.get("confidence")));
      const priced = found.filter(r => r.cost), headers = {
        "X-Total-Count": String(found.length), "X-Priced-Runs": String(priced.length),
        "X-Total-Tokens": String(found.reduce((n, r) => n + (r.tokens || 0), 0)),
      };
      if (st.search) headers["X-Total-Search-Cost-USD"] = String(st.search);
      if (priced.length) headers["X-Total-Cost-USD"] = String(priced.reduce((n, r) => n + r.cost, 0));
      return route.fulfill({ headers, json: (p.size ? found : [...st.stopped, ...found]).slice(0, 50) });
    }
    case "/api/events": return route.fulfill({ headers: { "Content-Type": "text/event-stream" }, body: "retry: 86400000\n\n" });
    }
    return route.fulfill({ status: 404, body: "" });
  });
  await page.goto("http://drsh.test/");
  return st;
}
const many = (n, title, fields) => Array.from({ length: n }, (_, i) => ({ name: `${title}-${i}.json`, modified: now, title: `${title} ${i}`, ...fields }));
const summary = page => page.locator("#runs-summary");

test("a line over the list counts and totals the runs past the 50 listed", async ({ page }) => {
  const st = await serveMany(page, [
    ...many(60, "Reef", { confidence: "high", tokens: 20000, cost: 0.05 }),
    ...many(20, "Dune", { confidence: "low", tokens: 100 }),
    ...many(1, "Moss", { confidence: "medium", tokens: 900, cost: 0.002 }),
  ], [stopped]);
  // The interrupted run takes one of the 50 and is not counted.
  await expect(titles(page)).toHaveCount(49);
  await expect(summary(page)).toHaveText("Showing 49 of 81 runs · 1.2M tokens · ~$3.00 (61 of 81 runs priced)");
  await confidence(page).selectOption("high");
  await expect(summary(page)).toHaveText("Showing 50 of 60 matching runs · 1.2M tokens · ~$3.00");
  st.search = 1.2;
  await confidence(page).selectOption("");
  await expect(summary(page)).toHaveText("Showing 49 of 81 runs · 1.2M tokens · ~$3.00 (search ~$1.20) (61 of 81 runs priced)");
  st.search = 0;
  // Filtered, it shows with nothing cut too; no known price is no cost.
  await confidence(page).selectOption("low");
  await expect(summary(page)).toHaveText("20 matching runs · 2.0k tokens");
  await confidence(page).selectOption("");
  await page.locator("#run-search").fill("moss");
  await expect(summary(page)).toHaveText("1 matching run · 900 tokens · <$0.01");
  await page.locator("#run-search").fill("kelp");
  await expect(page.locator("#runs .empty")).toHaveText("No runs match “kelp”.");
  await expect(summary(page)).toBeHidden();

  // A deleted run leaves the count.
  await page.locator("#run-search").fill("dune");
  await expect(summary(page)).toHaveText("20 matching runs · 2.0k tokens");
  await page.getByRole("button", { name: "Delete Dune 0", exact: true }).click();
  await page.locator("#runs").getByRole("button", { name: "delete", exact: true }).first().click();
  await expect(summary(page)).toHaveText("19 matching runs · 1.9k tokens");

  // A refused or failed list has no count left over from the one before.
  for (const status of [400, 500]) {
    st.fail = 0;
    await page.locator("#run-search").fill("dune");
    await expect(summary(page)).toBeVisible();
    st.fail = status;
    await page.locator("#run-search").fill("dune 1");
    await expect(page.locator("#runs .empty")).toBeVisible();
    await expect(summary(page)).toBeHidden();
  }
});

test("the full list has no count when it shows every run", async ({ page }) => {
  await serveMany(page, many(3, "Reef", { confidence: "high", tokens: 10, cost: 1 }), [stopped]);
  await expect(titles(page)).toHaveCount(3);
  await expect(summary(page)).toBeHidden();
  await confidence(page).selectOption("high");
  await expect(summary(page)).toHaveText("3 matching runs · 30 tokens · ~$3.00");
  await page.evaluate(() => show("home"));
  await expect(summary(page)).toBeHidden();
});

test("runs that recorded no tokens are totalled as 0, not left without a total", async ({ page }) => {
  await serveMany(page, many(2, "Reef", { confidence: "low", tokens: 0 }));
  await confidence(page).selectOption("low");
  await expect(summary(page)).toHaveText("2 matching runs · 0 tokens");
});

test("finished runs all cut by interrupted ones are not called none", async ({ page }) => {
  await serveMany(page, many(2, "Reef", { tokens: 10 }), Array.from({ length: 50 }, (_, i) => ({ ...stopped, name: `tides-${i}.ab12.partial.json` })));
  await expect(page.locator("#runs li")).toHaveText("The newest 50 are all interrupted runs. Search or filter to find the finished ones.");
  await expect(summary(page)).toHaveText("Showing 0 of 2 runs · 20 tokens");
});

for (const width of [1280, 390]) {
  test(`the count fits a ${width}px screen`, async ({ page }) => {
    await page.setViewportSize({ width, height: 800 });
    await serveMany(page, [...many(100, "Reef", { tokens: 12000, cost: 0.034 }), ...many(27, "Dune", {})]);
    await expect(summary(page)).toHaveText("Showing 50 of 127 runs · 1.2M tokens · ~$3.40 (100 of 127 runs priced)");
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
    if (process.env.SHOTS) await page.screenshot({ path: `${process.env.SHOTS}/count-${width}.png` });
  });
}

for (const width of [1280, 390]) {
  test(`the filters fit a ${width}px screen`, async ({ page }) => {
    await page.setViewportSize({ width, height: 800 });
    await serve(page);
    await period(page).selectOption("custom dates");
    for (const c of [model(page), mode(page), confidence(page), period(page), from(page), to(page), toggle(page, "blocked"), toggle(page, "incomplete")]) await expect(c).toBeVisible();
    for (const note of await page.locator("#runs .when").all()) {
      expect(await note.evaluate(e => e.scrollWidth <= e.clientWidth)).toBe(true);
    }
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
    if (process.env.SHOTS) await page.screenshot({ path: `${process.env.SHOTS}/filters-${width}.png`, fullPage: true });
  });
}
