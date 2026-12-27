// The serve page's comparison of two reports, and the
// launch of a reshape from a saved run's own page. Every request is answered
// here: nothing reaches a network or a drsh.
import { test, expect } from "@playwright/test";
import { pageHTML, staticFile } from "./page.js";

const chart = "chart-0123456789abcdef.svg";
const claims = (...s) => ({ claims: s.map((status, i) => ({ id: "c" + (i + 1), claim: "x", status, sources: [] })), charts: [{ file: chart }] });
const base = { question: "How do tide pools recover?", timestamp: "2026-01-01T00:00:00Z", citations: [] };
const saved = {
  "tides.json": { ...base, report: "One", model: "maker/first", confidence: "high", sources: 12, tokens: 88000,
    stages: [{ wall_ms: 60000 }, { wall_ms: 30000 }], analysis: claims("supported", "supported", "partial") },
  "replay/tides.json": { ...base, report: "Two", model: "maker/second", confidence: "low", sources: 12, tokens: 41000,
    timestamp: "2026-01-03T23:30:00-04:00", report_spec: { format: "brief", words: 300 }, stages: [{ wall_ms: 5000 }],
    analysis: { ...claims("supported"), conclusions: [{ blocked: "Missing evidence" }, { blocked: "" }],
      recommendations: [{ blocked: "Unconfirmed" }, { choose: "Wait" }] } },
};
const html = { "tides.json": "<p>Barnacles first.</p>", "replay/tides.json": `<p>Limpets first.</p><img src="${chart}"><img src="https://tracker.example/x.png"><script>window.pwned = 1</script>` };

const formatOnly = [{ key: "format", label: "format", value: "standard", choices: [{ value: "standard", label: "standard" }, { value: "brief", label: "brief" }] }];
async function open(page, others, launched = [], reshape = formatOnly) {
  await page.route("**/*", route => {
    const u = new URL(route.request().url()), path = decodeURIComponent(u.pathname);
    if (u.host !== "drsh.test") return route.abort();
    if (u.pathname.startsWith("/static/")) return route.fulfill(staticFile(u.pathname));
    if (path === "/") return route.fulfill({ contentType: "text/html", body: pageHTML });
    if (path === "/api/info") return route.fulfill({ json: {} });
    if (path === "/api/runs") return route.fulfill({ json: [] });
    if (path === "/api/run") { launched.push(route.request().postDataJSON()); return route.fulfill({ status: 202, body: "" }); }
    if (path === "/api/compare/tides.json") return route.fulfill({ json: others });
    if (path === "/api/revision/tides.json") return route.fulfill({ json: { html: html["tides.json"], reshape } });
    if (path === "/api/revision/tides-2.json") return route.fulfill({ json: { html: html["tides-2.json"] } });
    if (path.startsWith("/api/report/") && html[path.slice(12)]) return route.fulfill({ contentType: "text/html", body: html[path.slice(12)] });
    if (path.startsWith("/reports/") && saved[path.slice(9)]) return route.fulfill({ json: saved[path.slice(9)] });
    return route.fulfill({ status: 404, body: "" });
  });
  await page.goto("http://drsh.test/?run=tides.json");
  await expect(page.locator("#report")).toContainText("Barnacles first.");
}
const replay = { question: base.question, name: "replay/tides.json", modified: "2026-01-02T00:00:00Z", replay: true, number: 1, model: "maker/second" };

test("Compare filters across fields and resets on reopening", async ({ page }) => {
  const other = { name: "sand.json", question: "Where does sand move?", modified: replay.modified };
  await open(page, [{ ...replay, title: "Rocky shores" }, other]);
  const toggle = page.locator("#compare-btn"), filter = page.getByRole("searchbox", { name: "Filter reports" });
  const choices = page.locator("#compare-list").getByRole("button");
  await toggle.click();
  await expect(choices).toHaveText([/^replay 1 · .+ · maker\/second · How do tide pools recover\?$/, /^report · .+ · Where does sand move\?$/]);
  for (const id of ["#compare-left", "#compare-right"]) {
    await expect(page.locator(id + " option")).toHaveText([/^this report · maker\/first · /, /^replay 1 · .+ · maker\/second · /, /^report · .+ · Where does sand move\?$/]);
  }
  await filter.fill("  ROCKY  tide  SECOND replay ");
  await expect(choices).toHaveCount(1);
  await expect(choices).toContainText("maker/second");
  await filter.fill("sand second");
  await expect(choices).toHaveCount(0);
  await expect(page.locator("#compare-empty")).toBeVisible();
  await toggle.click();
  await toggle.click();
  await expect(filter).toHaveValue("");
  await expect(choices).toHaveCount(2);
  await expect(page.locator("#compare-empty")).toBeHidden();
  await page.setViewportSize({ width: 390, height: 800 });
  await filter.fill("second");
  await expect(choices).toHaveCount(1);
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
  await choices.click();
  await expect(page.locator("#compare-right")).toHaveValue(replay.name);
});

test("two reports of a question are compared: their facts, then both side by side", async ({ page }) => {
  await open(page, [replay]);
  await page.locator("#compare-btn").click();
  await expect(page.locator("#compare-list button")).toHaveText([/^replay 1 · /]);
  await page.locator("#compare-list button").click();
  await expect(page.locator("#audit")).toBeHidden();
  const rows = page.locator("#compare-facts tbody tr");
  await expect(rows.nth(0).locator("td")).toHaveText(["maker/first", "2026-01-01", "standard", "high", "0", "2/3", "12", "88.0k", "1:30"]);
  await expect(rows.nth(1).locator("td")).toHaveText(["maker/second", "2026-01-03", "brief, 300 words", "low", "2", "1/1", "12", "41.0k", "0:05"]);
  const [a, b] = [page.locator("#compare-reports article").nth(0), page.locator("#compare-reports article").nth(1)];
  await expect(a).toContainText("Barnacles first.");
  await expect(b).toContainText("Limpets first.");
  // The other report is untrusted text too, and its chart is in its own folder.
  await expect(b.locator("img")).toHaveCount(1);
  expect(await b.locator("img").getAttribute("src")).toBe("/reports/" + encodeURIComponent("replay/" + chart));
  expect(await page.evaluate(() => window.pwned)).toBeUndefined();
  const [ba, bb] = [await a.boundingBox(), await b.boundingBox()];
  expect(Math.abs(ba.y - bb.y)).toBeLessThan(2);
  expect(bb.x).toBeGreaterThan(ba.x + ba.width);
  await page.setViewportSize({ width: 390, height: 800 });
  const [na, nb] = [await a.boundingBox(), await b.boundingBox()];
  expect(nb.y).toBeGreaterThanOrEqual(na.y + na.height);
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true);
  await page.locator("#compare-close").click();
  await expect(page.locator("#compare")).toBeHidden();
  await expect(page.locator("#report")).toBeVisible();
});

test("different questions are visible in the picker, both selectors and above the reports", async ({ page }) => {
  const other = { name: "sand.json", question: "How does sand move <in winter>?", modified: "2026-01-03T00:00:00Z" };
  saved[other.name] = { ...base, question: other.question, report: "Three", model: "maker/third" };
  html[other.name] = "<p>Waves move sand.</p>";
  await open(page, [other]);
  await page.locator("#compare-btn").click();
  await expect(page.locator("#compare-list button")).toContainText(other.question);
  await page.locator("#compare-list button").click();
  const questions = page.locator("#compare-reports .compare-question");
  await expect(questions).toHaveText([base.question, other.question]);
  await expect(page.locator("#compare-facts tbody td:nth-child(2)")).toHaveText(["maker/first", "maker/third"]);
  await expect(page.locator("#compare-reports article").last()).toContainText("Waves move sand.");
  await page.unrouteAll();
  await open(page, [replay, other]);
  await page.locator("#compare-btn").click();
  await expect(page.locator("#compare-list button")).toContainText([base.question, other.question]);
  await page.locator("#compare-list button").last().click();
  for (const id of ["#compare-left", "#compare-right"]) {
    const choices = page.locator(id + " option");
    await expect(choices).toContainText([base.question, base.question, other.question]);
    expect(await choices.evaluateAll(options => options.map(o => o.value))).toEqual(["tides.json", replay.name, other.name]);
  }
  await page.locator("#compare-left").selectOption(replay.name);
  await expect(questions).toHaveText([base.question, other.question]);
  await expect(page.locator("#compare-reports article").first()).toContainText("Limpets first.");
  await page.locator("#compare-right").selectOption("tides.json");
  await expect(questions).toHaveText([base.question, base.question]);
});

test("Compare shows dashes for unavailable blocked counts and dates independently", async ({ page }) => {
  const before = { ...saved };
  saved["tides.json"] = { ...before["tides.json"], instant: true };
  saved[replay.name] = { ...before[replay.name], analysis: undefined, timestamp: undefined };
  try {
    await open(page, [replay]);
    await page.locator("#compare-btn").click();
    await page.locator("#compare-list button").click();
    const rows = page.locator("#compare-facts tbody tr");
    await expect(rows.locator("td:nth-child(3)")).toHaveText(["2026-01-01", "–"]);
    await expect(rows.locator("td:nth-child(6)")).toHaveText(["–", "–"]);
  } finally {
    Object.assign(saved, before);
  }
});

test("the comparison has a cost column only when a run compared was priced", async ({ page }) => {
  const before = { ...saved }, header = page.locator("#compare-facts thead th");
  const facts = ["", "model", "date", "format", "confidence", "blocked", "claims supported", "sources", "tokens", "time"];
  const priced = [...facts.slice(0, -1), "cost", "time"];
  const compare = async (left, right) => {
    saved["tides.json"] = { ...before["tides.json"], ...left };
    saved["replay/tides.json"] = { ...before["replay/tides.json"], ...right };
    await page.unrouteAll();
    await open(page, [replay]);
    await page.locator("#compare-btn").click();
    await page.locator("#compare-list button").click();
    await expect(page.locator("#compare-facts tbody tr")).toHaveCount(2);
  };
  const costs = page.locator("#compare-facts tbody td:nth-last-child(2)");
  try {
    await compare({ cost_usd: 0.1372 }, { cost_usd: 0.004 });
    await expect(header).toHaveText(priced);
    await expect(costs).toHaveText(["~$0.14", "<$0.01"]);
    await compare({}, { cost_usd: 0.1372 });
    await expect(header).toHaveText(priced);
    await expect(costs).toHaveText(["–", "~$0.14"]);
    await compare({ cost_usd: 0 }, {});
    await expect(header).toHaveText(facts);
    await expect(page.locator("#compare-facts tbody tr").first().locator("td")).toHaveCount(9);
  } finally {
    Object.assign(saved, before);
  }
});

test("a replay opened from its permalink shows its own chart, not the original's of the same name", async ({ page }) => {
  // Both runs drew a chart named alike; only the replay's folder has the replay's.
  const svg = w => `<svg xmlns="http://www.w3.org/2000/svg" width="${w}" height="10"><rect width="${w}" height="10"/></svg>`;
  const charts = [];
  await page.route("**/*", route => {
    const u = new URL(route.request().url()), path = decodeURIComponent(u.pathname);
    if (u.host !== "drsh.test") return route.abort();
    if (u.pathname.startsWith("/static/")) return route.fulfill(staticFile(u.pathname));
    if (path === "/") return route.fulfill({ contentType: "text/html", body: pageHTML });
    if (path === "/api/info") return route.fulfill({ json: {} });
    if (path === "/api/revision/replay/tides.json") return route.fulfill({ json: { html: html["replay/tides.json"] } });
    if (path.endsWith(".svg")) {
      charts.push(path);
      return route.fulfill({ contentType: "image/svg+xml", body: svg(path === "/reports/replay/" + chart ? 40 : 20) });
    }
    if (path.startsWith("/reports/") && saved[path.slice(9)]) return route.fulfill({ json: saved[path.slice(9)] });
    return route.fulfill({ status: 404, body: "" });
  });
  await page.goto("http://drsh.test/?run=" + encodeURIComponent("replay/tides.json"));
  await expect(page.locator("#report")).toContainText("Limpets first.");
  const img = page.locator("#report img");
  await expect(img).toHaveCount(1);
  expect(await img.getAttribute("src")).toBe("/reports/" + encodeURIComponent("replay/" + chart));
  await expect.poll(() => img.evaluate(i => i.naturalWidth)).toBe(40);
  expect(charts).toEqual(["/reports/replay/" + chart]);
});

test("two replays are compared with each other from the report they came from", async ({ page }) => {
  saved["replay/tides-2.json"] = { ...saved["replay/tides.json"], model: "maker/third" };
  html["replay/tides-2.json"] = "<p>Anemones first.</p>";
  await open(page, [{ ...replay, name: "replay/tides-2.json", number: 2 }, replay]);
  await page.locator("#compare-btn").click();
  await page.locator("#compare-list button").first().click();
  const sides = page.locator("#compare-reports article");
  await expect(sides.nth(0)).toContainText("Barnacles first.");
  await expect(sides.nth(1)).toContainText("Anemones first.");
  await page.locator("#compare-left").selectOption("replay/tides.json");
  await expect(sides.nth(0)).toContainText("Limpets first.");
  await expect(sides.nth(1)).toContainText("Anemones first.");
  await expect(page.locator("#compare-facts tbody td:nth-child(2)")).toHaveText(["maker/second", "maker/third"]);
});

test("a lone report offers no comparison, and one that cannot be read says so", async ({ page }) => {
  await open(page, []);
  await expect(page.locator("#reshape-btn")).toBeVisible();
  await expect(page.locator("#compare-btn")).toBeHidden();
  await page.unrouteAll();
  await open(page, [{ ...replay, name: "replay/gone.json" }]);
  await page.locator("#compare-btn").click();
  await page.locator("#compare-list button").click();
  await expect(page.locator("#compare-msg")).toHaveText("Could not load replay/gone.json.");
});

test("a reshape launched from a saved run's page is followed there, and Back returns to the report", async ({ page }) => {
  const launched = [];
  await open(page, [], launched);
  let loads = 0;
  page.on("request", r => { if (r.isNavigationRequest()) loads++; });
  saved["tides-2.json"] = { ...saved["tides.json"], title: "Pools after storms" };
  html["tides-2.json"] = "<p>Barnacles, briefly.</p>";
  await page.route("**/api/events", route => {
    const time = new Date().toISOString(), launch = launched[0].launch;
    const events = [{ type: "start", time, reshape: "tides.json", launch }, { type: "phase", time, phase: "Summarize" },
      { type: "done", time, status: "complete", artifacts: ["reports/tides-2.json"] }];
    return route.fulfill({ headers: { "Content-Type": "text/event-stream" }, body: "retry: 86400000\n\n" + events.map((e, i) => `id: ${i}\ndata: ${JSON.stringify(e)}\n\n`).join("") });
  });
  await page.locator("#reshape-btn").click();
  await page.locator("label[for=r-format-brief]").click();
  await page.locator("#reshape button[type=submit]").click();
  await expect(page.locator("#report")).toContainText("Barnacles, briefly.");
  await expect(page.locator("#run-title")).toHaveText("Reshape complete");
  expect(launched).toHaveLength(1);
  expect(launched[0]).toMatchObject({ reshape: "tides.json", settings: { format: "brief" } });
  // Loading another page took time in which the run could end, and another
  // tab's begin: the report was then never opened.
  expect(loads).toBe(0);
  expect(page.url()).toBe("http://drsh.test/");
  await page.goBack();
  await expect(page.locator("#report")).toContainText("Barnacles first.");
});

test("after a reshape from a saved run's page, new research is the start screen", async ({ page }) => {
  await open(page, []);
  await page.locator("#reshape-btn").click();
  await page.route("**/api/events", route => route.fulfill({ headers: { "Content-Type": "text/event-stream" }, body: "retry: 86400000\n\n" }));
  await page.locator("#reshape button[type=submit]").click();
  await expect.poll(() => page.url()).toBe("http://drsh.test/");
  await page.locator("#new").click();
  await expect(page.locator("#home")).toBeVisible();
  await expect(page.locator("#start-settings")).toBeAttached();
});

// The reshape form takes one length, as the start form does: pages chosen
// put the report's own words at auto, and words chosen put pages back.
test("a reshape in pages puts the report's word count at auto", async ({ page }) => {
  const count = (key, value, excludes, ...values) => ({ key, label: key, count: true, value, excludes,
    choices: ["0", ...values].map(v => ({ value: v, label: v === "0" ? "auto" : v })) });
  const launched = [];
  await open(page, [], launched, [...formatOnly, count("words", "1000", "pages", "300", "600", "1000", "1500"), count("pages", "0", "words", "5", "10", "15", "20")]);
  await page.route("**/api/events", route => route.fulfill({ headers: { "Content-Type": "text/event-stream" }, body: "retry: 86400000\n\n" }));
  await page.locator("#reshape-btn").click();
  const [words, pages] = [page.locator("#reshape-settings select").nth(0), page.locator("#reshape-settings select").nth(1)];
  await expect(words).toHaveValue("1000");
  await pages.selectOption("10");
  await expect(words).toHaveValue("0");
  await page.locator("#reshape button[type=submit]").click();
  await expect.poll(() => launched.length).toBe(1);
  expect(launched[0].settings).toEqual({ format: "standard", words: "0", pages: "10" });
});

test("a report written to a page target is compared by it", async ({ page }) => {
  const before = saved["replay/tides.json"];
  saved["replay/tides.json"] = { ...before, report_spec: { format: "detailed", pages: 10 } };
  try {
    await open(page, [replay]);
    await page.locator("#compare-btn").click();
    await page.locator("#compare-list button").click();
    await expect(page.locator("#compare-facts tbody tr").nth(1).locator("td").nth(2)).toHaveText("detailed, 10 pages");
  } finally {
    saved["replay/tides.json"] = before;
  }
});

test("opening Compare with citations on loads ?citations=1, toggles both sides in sync with Reading view, and drops stale responses", async ({ page }) => {
  const asked = [];
  let hold = false, release = null;
  const rev = {
    html: "<p>Barnacles first.</p>",
    cited: "<p>Barnacles first<span class=\"source-group\"> (<a href=\"https://tides.example/barnacles\">Barnacles</a>)</span>.</p>",
  };
  const reports = {
    "tides.json": {
      plain: "<p>Barnacles first.</p>",
      cited: "<p>Barnacles first (<a href=\"https://tides.example/barnacles\" onclick=\"window.pwned=1\">Barnacles</a>, <a href=\"javascript:window.pwned=1\">bad</a>).</p>",
    },
    "replay/tides.json": {
      plain: "<p>Limpets first.</p>",
      cited: "<p>Limpets first (<a href=\"https://tides.example/limpets\">Limpets</a>).</p>",
    },
  };
  await page.addInitScript(() => localStorage.setItem("citations", "1"));
  await page.route("**/*", async route => {
    const u = new URL(route.request().url()), path = decodeURIComponent(u.pathname);
    if (u.host !== "drsh.test") return route.abort();
    if (u.pathname.startsWith("/static/")) return route.fulfill(staticFile(u.pathname));
    if (path === "/") return route.fulfill({ contentType: "text/html", body: pageHTML });
    if (path === "/api/info") return route.fulfill({ json: {} });
    if (path === "/api/runs") return route.fulfill({ json: [] });
    if (path === "/api/compare/tides.json") return route.fulfill({ json: [replay] });
    if (path === "/api/revision/tides.json") return route.fulfill({ json: rev });
    if (path.startsWith("/api/report/") && reports[path.slice(12)]) {
      const name = path.slice(12), citations = u.searchParams.get("citations") === "1";
      asked.push(name + u.search);
      if (hold && !citations && name === "tides.json") await new Promise(r => { release = r; });
      return route.fulfill({ contentType: "text/html", body: reports[name][citations ? "cited" : "plain"] });
    }
    if (path.startsWith("/reports/") && saved[path.slice(9)]) return route.fulfill({ json: saved[path.slice(9)] });
    return route.fulfill({ status: 404, body: "" });
  });

  await page.goto("http://drsh.test/?run=tides.json");
  await expect(page.locator("#report a")).toHaveCount(1);
  await expect(page.locator("#cite")).toHaveAttribute("aria-pressed", "true");

  await page.locator("#compare-btn").click();
  await page.locator("#compare-list button").click();
  const [left, right] = [page.locator("#compare-reports article").nth(0), page.locator("#compare-reports article").nth(1)];
  const citeBtn = page.locator("#compare-cite");
  await expect(citeBtn).toBeVisible();
  await expect(citeBtn).toHaveAttribute("aria-pressed", "true");
  expect(asked).toEqual(["tides.json?citations=1", "replay/tides.json?citations=1"]);
  await expect(left.locator("a")).toHaveCount(1);
  await expect(left.locator("a")).toHaveAttribute("href", "https://tides.example/barnacles");
  await expect(left.locator("a")).toHaveAttribute("rel", "noopener noreferrer");
  await expect(left.locator("a")).toHaveAttribute("target", "_blank");
  expect(await left.locator("a").getAttribute("onclick")).toBeNull();
  await expect(left).toContainText("Barnacles first (Barnacles, bad).");
  await expect(right.locator("a")).toHaveCount(1);
  await expect(right.locator("a")).toHaveAttribute("href", "https://tides.example/limpets");
  expect(await page.evaluate(() => window.pwned)).toBeUndefined();

  // Rapidly toggling citations off then back on drops the stale uncited response.
  asked.length = 0;
  hold = true;
  await citeBtn.click();
  await expect.poll(() => !!release).toBe(true);
  await expect(citeBtn).toHaveAttribute("aria-pressed", "false");
  await citeBtn.click();
  await expect(citeBtn).toHaveAttribute("aria-pressed", "true");
  await expect(left.locator("a")).toHaveCount(1);
  await expect(right.locator("a")).toHaveCount(1);
  release();
  await expect(left.locator("a")).toHaveCount(1);
  await expect(right.locator("a")).toHaveCount(1);
  expect(asked).toEqual(["tides.json", "replay/tides.json", "tides.json?citations=1", "replay/tides.json?citations=1"]);

  // Turning citations off in Compare updates both sides, localStorage, and Reading view.
  hold = false;
  asked.length = 0;
  await citeBtn.click();
  await expect(citeBtn).toHaveAttribute("aria-pressed", "false");
  await expect(left).toContainText("Barnacles first.");
  await expect(left.locator("a")).toHaveCount(0);
  await expect(right).toContainText("Limpets first.");
  await expect(right.locator("a")).toHaveCount(0);
  expect(asked).toEqual(["tides.json", "replay/tides.json"]);
  expect(await page.evaluate(() => localStorage.getItem("citations"))).toBe("0");

  await page.locator("#compare-close").click();
  await expect(page.locator("#cite")).toHaveAttribute("aria-pressed", "false");
  await expect(page.locator("#report a")).toHaveCount(0);

  // Turning citations on in Reading view applies when Compare opens next.
  await page.locator("#cite").click();
  asked.length = 0;
  await page.locator("#compare-btn").click();
  await page.locator("#compare-list button").click();
  await expect(citeBtn).toHaveAttribute("aria-pressed", "true");
  await expect(left.locator("a")).toHaveCount(1);
  await expect(right.locator("a")).toHaveCount(1);
  expect(asked).toEqual(["tides.json?citations=1", "replay/tides.json?citations=1"]);
});

test("Compare hides its citations button when neither side has a report body", async ({ page }) => {
  const noReport = { ...replay, name: "replay/empty.json" };
  saved[noReport.name] = { ...saved[replay.name], report: "" };
  try {
    await open(page, [noReport]);
    await page.locator("#compare-btn").click();
    await page.locator("#compare-list button").click();
    await page.locator("#compare-left").selectOption(noReport.name);
    await expect(page.locator("#compare-reports article")).toHaveCount(2);
    await expect(page.locator("#compare-reports")).toContainText("This run has no report.");
    await expect(page.locator("#compare-cite")).toBeHidden();
  } finally {
    delete saved[noReport.name];
  }
});
