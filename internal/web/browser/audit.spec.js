// The serve page's Audit view of a finished run, opened from a saved .json
// that this file answers for: nothing reaches a network or a drsh.
import { readFileSync } from "node:fs";
import { test, expect } from "@playwright/test";
import { pageHTML, staticFile } from "./page.js";

const title = "Tide Pool Atlas";
const long = "https://www.tides.example/atlas/" + "north-shore-survey/".repeat(12);
const urls = {
  barnacles: "https://www.tides.example/species/barnacles",
  query: "https://www.tides.example/species?name=limpets",
  slash: "https://www.tides.example/species/anemones/",
  longA: long + "winter",
  longB: long + "summer",
  root: "https://www.tides.example/",
  accent: "https://www.tides.example/esp%C3%A8ces",
  escaped: "https://www.tides.example/a%2Fb%20c",
  // Saved apart, and the same once decoded or rewritten by the URL parser.
  upper: "https://www.tides.example/atlas?edition=%C3%A8",
  lower: "https://www.tides.example/atlas?edition=%c3%a8",
  bare: "https://www.tides.example/atlas?edition=è",
  bracketsEscaped: "https://www.tides.example/atlas?edition=%5B2025%5D",
  brackets: "https://www.tides.example/atlas?edition=[2025]",
  mixed: "https://www.tides.example/esp%C3%A8ces%2Frares",
  hidden: "https://www.tides.example/a\u202eb",
  slashQuery: "https://www.tides.example/atlas/?page=a/#top",
  // Short addresses that read the same: each is shown in full.
  slashKept: "https://www.tides.example/x%2Fy/",
  slashNone: "https://www.tides.example/x%2Fy",
  www: "https://www.tides.example/tables",
  noWWW: "https://tides.example/tables",
  http: "http://tides.example/tables",
  space: "https://www.tides.example/atlas?name=north shore",
  spaceEscaped: "https://www.tides.example/atlas?name=north%20shore",
  spaceMark: "https://www.tides.example/atlas?name=north⟨U+0020⟩shore",
  accentOne: "https://www.tides.example/atlas?name=caf\u00e9",
  accentTwo: "https://www.tides.example/atlas?name=cafe\u0301",
  markup: "https://www.tides.example/?q=<img src=x onerror=window.pwned=1>",
};
const quote = "Barnacles return within a season.";
const saved = {
  version: "1",
  question: "How do tide pools recover after storms?",
  timestamp: "2026-01-01T00:00:00Z",
  report: "Barnacles return first.",
  citations: Object.values(urls).map((url, i) => ({ title, url, status: "ok", cited: i > 0 })),
  analysis: { claims: [{ id: "c1", claim: "Barnacles return first.", status: "supported", sources: [urls.barnacles, urls.query] }] },
  fact_check: { verdicts: [{ id: "c1", status: "supported", reason: "Both pages say so." }] },
  passages: [{ verdict: 0, quote, page: urls.query, located: true }],
  pages: { [urls.query]: quote },
};

async function openAudit(page, run = saved, report = "<p>Barnacles return first.</p>") {
  await page.route("**/*", route => {
    const u = new URL(route.request().url());
    if (u.host !== "drsh.test") return route.abort();
    if (u.pathname.startsWith("/static/")) return route.fulfill(staticFile(u.pathname));
    switch (u.pathname) {
    case "/": return route.fulfill({ contentType: "text/html", body: pageHTML });
    case "/api/info": return route.fulfill({ json: {} });
    case "/api/runs": return route.fulfill({ json: [] });
    case "/api/revision/tides.json": return route.fulfill({ json: { html: report } });
    case "/reports/tides.json": return route.fulfill({ json: run });
    }
    return route.fulfill({ status: 404, body: "" });
  });
  await page.goto("http://drsh.test/?run=tides.json");
  await page.locator("label[for=v-audit]").click();
  await expect(page.locator("#srcs .row")).toHaveCount(run.citations.length);
}

test("audit sources sharing a title and a site are told apart by path and query", async ({ page }) => {
  await openAudit(page);
  const shown = await page.locator("#srcs .row .sub").allTextContents();
  const tail = long.replace("https://www.", "");
  expect(shown).toEqual([
    "tides.example/species/barnacles · not cited in the report",
    "tides.example/species?name=limpets",
    "tides.example/species/anemones",
    tail + "winter",
    tail + "summer",
    "tides.example",
    "tides.example/esp%C3%A8ces",
    "tides.example/a%2Fb%20c",
    "tides.example/atlas?edition=%C3%A8",
    "tides.example/atlas?edition=%c3%a8",
    "tides.example/atlas?edition=è",
    "tides.example/atlas?edition=%5B2025%5D",
    "tides.example/atlas?edition=[2025]",
    "tides.example/esp%C3%A8ces%2Frares",
    "tides.example/a⟨U+202E⟩b",
    "tides.example/atlas?page=a/",
    urls.slashKept,
    urls.slashNone,
    urls.www,
    urls.noWWW,
    urls.http,
    "tides.example/atlas?name=north⟨U+0020⟩shore",
    "tides.example/atlas?name=north%20shore",
    "tides.example/atlas?name=north⟨U+27E8⟩U+0020⟩shore",
    "https://www.tides.example/atlas?name=caf⟨U+00E9⟩",
    "https://www.tides.example/atlas?name=cafe⟨U+0301⟩",
    "tides.example?q=<img⟨U+0020⟩src=x⟨U+0020⟩onerror=window.pwned=1>",
  ]);
  expect(new Set(shown).size).toBe(shown.length);
  const titles = await page.locator("#srcs .row").evaluateAll(rows => rows.map(r => r.title));
  expect(titles).toEqual(Object.values(urls));
  expect(await page.locator("#srcs img").count()).toBe(0);
});

for (const width of [1200, 390]) {
  test(`a long source address wraps instead of being cut at ${width}px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 });
    await openAudit(page);
    for (const i of [3, 4]) {
      const fits = await page.locator("#srcs .row .sub").nth(i).evaluate(n =>
        ({ cut: getComputedStyle(n).textOverflow === "ellipsis" && getComputedStyle(n).overflow === "hidden",
           wide: n.scrollWidth > n.clientWidth, lines: n.getBoundingClientRect().height / parseFloat(getComputedStyle(n).lineHeight) }));
      expect(fits.cut).toBe(false);
      expect(fits.wide).toBe(false);
      expect(fits.lines).toBeGreaterThan(1.5);
    }
  });
}

test("the inspector shows each source's address under its title", async ({ page }) => {
  await openAudit(page);
  await page.locator("#claims .claim-row").click();
  const inspector = page.locator("#inspector");
  await expect(inspector.locator(".src.cited .addr")).toHaveText(["tides.example/species/barnacles", "tides.example/species?name=limpets"]);
  await expect(inspector.locator(".evidence-foot .addr")).toHaveText("tides.example/species?name=limpets");
  await expect(inspector.locator(".evidence-foot a")).toHaveAttribute("href", urls.query);

  for (const [key, line] of [
    ["slashKept", urls.slashKept],
    ["accentOne", "https://www.tides.example/atlas?name=caf⟨U+00E9⟩"],
    ["accentTwo", "https://www.tides.example/atlas?name=cafe⟨U+0301⟩"],
  ]) {
    const row = page.locator("#srcs .row").nth(Object.keys(urls).indexOf(key));
    await expect(row).toHaveAttribute("title", urls[key]);
    await row.click();
    await expect(inspector.locator(".src.cited .addr")).toHaveText(line);
    await expect(inspector.locator(".src.cited a")).toHaveAttribute("href", new URL(urls[key]).href);
  }

  await page.locator("#srcs .row").nth(1).click();
  await expect(inspector.locator(".src.cited a")).toHaveText(title);
  await expect(inspector.locator(".src.cited .addr")).toHaveText("tides.example/species?name=limpets");
});

// The browser's URL parser reads "http:///go/v1/x" as the site "go": sources
// older runs saved that way were links to http://go/v1/x.
test("a saved source with no host is shown as text, never as a link", async ({ page }) => {
  const hostless = ["http:///go/v1/abc", "HTTPS:///go/v1/def", "http:/go/v1/ghi"];
  const run = { ...saved,
    citations: [...hostless, urls.barnacles].map(url => ({ title: "", url, status: "degraded", cited: true })),
    analysis: { claims: [{ id: "c1", claim: "Barnacles return first.", status: "supported", sources: [...hostless, urls.barnacles] }] },
    passages: [], pages: {} };
  const report = [...hostless, urls.barnacles].map(u => `<p><a href="${u}">source</a></p>`).join("");
  await openAudit(page, run, report);
  expect(await page.locator("#srcs .row .sub").allTextContents()).toEqual([...hostless, "tides.example/species/barnacles"]);
  await page.locator("#claims .claim-row").click();
  const cited = page.locator("#inspector .src.cited");
  await expect(cited.locator(".addr")).toHaveText([...hostless, "tides.example/species/barnacles"]);
  await expect(cited.locator("a")).toHaveCount(1);
  // Every link on the page, the report's included: only the real source's.
  const external = await page.locator("a[target=_blank]").evaluateAll(as => [...new Set(as.map(a => a.href))]);
  expect(external).toEqual([urls.barnacles]);
});

test("approved statements and claims say how many sites or owners they rest on", async ({ page }) => {
  const analysis = {
    claims: [
      { id: "c1", claim: "Barnacles return first.", status: "supported", sources: [urls.barnacles] },
      { id: "c2", claim: "Limpets follow.", status: "unsourced" },
    ],
    recommendations: [{ choose: "spring", when: "surveying", claims: ["c1"] }],
    conclusions: [
      { statement: "Pools recover in order.", claims: ["c1", "c2"] },
      { statement: "Storms help.", claims: ["c2"], blocked: "it does not follow" },
    ],
  };
  const source_clusters = {
    claims: [{ id: "c1", count: 1, clusters: ["github.com/ana"] }, { id: "c2", count: 0, clusters: [] }],
    units: [{ id: "r1", count: 1, clusters: ["github.com/ana"] }, { id: "k1", count: 3, clusters: ["a.example", "b.example", "github.com/ana"] }],
  };
  await openAudit(page, { ...saved, analysis, source_clusters });
  await expect(page.locator("#unit-r1 .clusters")).toHaveText("Sources: all from github.com/ana");
  await expect(page.locator("#unit-k1 .clusters")).toHaveText("Sources: 3 distinct sites or owners");
  await expect(page.locator("#unit-k2 .clusters")).toHaveCount(0);
  await page.locator("#claims .claim-row").first().click();
  await expect(page.locator("#inspector .clusters")).toHaveText("Sources: all from github.com/ana");
  await page.locator("#claims .claim-row").nth(1).click();
  await expect(page.locator("#inspector .lead")).toHaveText("Limpets follow.");
  await expect(page.locator("#inspector .clusters")).toHaveText("Sources: 0 distinct sites or owners");
});

test("a run saved without source counts shows none", async ({ page }) => {
  await openAudit(page);
  await page.locator("#claims .claim-row").click();
  await expect(page.locator("#inspector .lead")).toBeVisible();
  await expect(page.locator(".clusters")).toHaveCount(0);
});

// How firmly a claim's quotes assert it, when its sources were published, and
// which side of a conflict is the older one.
test("a claim shows its assertion strength, and a conflict its older source", async ({ page }) => {
  const analysis = { claims: [{ id: "c1", claim: "Limpets may follow.", status: "contradicted", assertion_strength: "tentative", sources: [urls.barnacles] },
    { id: "c2", claim: "Limpets lead.", status: "supported", sources: [urls.query] }] };
  const staleness = [{ claims: ["c1"], older: { url: urls.barnacles, published: "2020-01-01" }, newer: { url: "https://new.example/x", published: "2024-06" } }];
  const fact_check = { verdicts: [{ id: "c1", status: "contradicted" }, { id: "c2", status: "supported", sweep_note: "Its figure overlaps the claim's." }] };
  await openAudit(page, { ...saved, analysis, staleness, fact_check, passages: [] });
  await page.locator("#claims .claim-row").first().click();
  await expect(page.locator("#inspector .kv")).toContainText("assertion strengthtentative");
  await expect(page.locator("#inspector .stale")).toHaveText("May be outdated: tides.example (published 2020-01-01) conflicts with new.example (published 2024-06).");
  await page.locator("#claims .claim-row").nth(1).click();
  await expect(page.locator("#inspector .stale")).toHaveCount(0);
  await expect(page.locator("#inspector .kv")).toHaveCount(0);
  await expect(page.locator("#inspector .verdict")).toContainText("Its figure overlaps the claim's.");
});

test("a source shows when it was published and updated, a paper's date once", async ({ page }) => {
  await openAudit(page, { ...saved, citations: [
    { title, url: urls.barnacles, status: "ok", cited: true, published: "2020-01-01", modified: "2021-02-03" },
    { title, url: urls.query, status: "ok", cited: true, published: "2020-05-06", modified: "2020-05-06" },
    { title, url: urls.slash, status: "ok", cited: true, published: "2019-07-08", paper: { doi: "10.1/x", published: "2019-07-08", coverage: "full_text" } },
    { title, url: urls.accent, status: "ok", cited: true },
  ] });
  const row = n => page.locator("#srcs .row").nth(n);
  await expect(row(0)).toContainText("published 2020-01-01, updated 2021-02-03");
  await expect(row(1)).toContainText("published 2020-05-06");
  await expect(row(1)).not.toContainText("updated");
  await expect(row(2)).toContainText("2019-07-08 · DOI 10.1/x");
  await expect(row(2)).not.toContainText("published");
  await expect(row(3)).not.toContainText("published");
});

// What a run's stages took and cost (meta.stages): the Analyze stage's
// provider reported no reasoning or cached tokens, which read "–", and the
// totals add only the stages that report them.
const stages = [
  { name: "Plan", wall_ms: 900, model_calls: 1, attempts: 1, input_tokens: 400, output_tokens: 200, reasoning_tokens: 50, cached_tokens: 0, wasted_tokens: 0 },
  { name: "Research", wall_ms: 61000, queued_ms: 4200, model_calls: 6, attempts: 9, retries: 3, rate_limited: 2, input_tokens: 12000, output_tokens: 3000,
    reasoning_tokens: 1500, cached_tokens: 2000, wasted_tokens: 800, searches: 14 },
  { name: "Analyze", wall_ms: 20500, model_calls: 1, attempts: 1, input_tokens: 9000, output_tokens: 1000, wasted_tokens: 0 },
];

const rowsOf = async (page, id) => page.locator("#" + id + " tr").evaluateAll(trs => trs.map(tr => [...tr.cells].map(c => c.textContent)));

// A run whose model has no known price has no cost column (below: the
// header ends at "wasted").
test("the audit shows each stage's time, calls and tokens, with totals", async ({ page }) => {
  const errors = [];
  page.on("pageerror", e => errors.push(e.message));
  await openAudit(page, { ...saved, stages });
  const wrap = page.locator("#stages-wrap");
  await expect(wrap).toBeVisible();
  await expect(page.locator("#stage-time")).not.toBeVisible();
  await expect(wrap.locator("summary")).toHaveText("Time and tokens 1:22");
  await wrap.locator("summary").click();
  expect(await rowsOf(page, "stage-time")).toEqual([
    ["stage", "time", "queued", "calls", "retries", "429s", "searches"],
    ["Plan", "0.9s", "", "1", "", "", ""],
    ["Research", "1:01", "4.2s", "6", "3", "2", "14"],
    ["Analyze", "20.5s", "", "1", "", "", ""],
    ["Total", "1:22", "4.2s", "8", "3", "2", "14"],
  ]);
  // The reasoning share of the total is over Plan's and Research's output
  // only, as Analyze reported no reasoning: 1550 / 3200.
  expect(await rowsOf(page, "stage-tokens")).toEqual([
    ["stage", "input", "output", "reasoning", "cached", "wasted"],
    ["Plan", "400", "200", "50 (25%)", "0", "0"],
    ["Research", "12.0k", "3.0k", "1.5k (50%)", "2.0k", "800"],
    ["Analyze", "9.0k", "1.0k", "–", "–", "0"],
    ["Total", "21.4k", "4.2k", "1.6k (48%)", "2.0k", "800"],
  ]);
  await expect(page.locator("#stage-tokens tbody td.wasted")).toHaveText(["800"]);
  await expect(page.locator("#stage-tokens tbody tr").nth(1).locator("td").nth(1)).toHaveAttribute("title", "12,000");
  // Both tables fit the Audit's column at a desktop width.
  for (const w of await page.locator("#stages-wrap .facts-wrap").evaluateAll(ws => ws.map(e => e.scrollWidth - e.clientWidth))) expect(w).toBe(0);
  expect(errors).toEqual([]);
});

test("a priced run's stages show their estimated cost, and the total", async ({ page }) => {
  // Research's calls went through a subscription its plan pays for: only its
  // paid searches cost anything there.
  const priced = [{ ...stages[0], cost_usd: 0.004 }, { ...stages[1], cost_usd: 0.07, search_cost_usd: 0.07 }, { ...stages[2], cost_usd: 0.1372 }];
  await openAudit(page, { ...saved, stages: priced });
  await page.locator("#stages-wrap summary").click();
  expect(await rowsOf(page, "stage-tokens")).toEqual([
    ["stage", "input", "output", "reasoning", "cached", "wasted", "cost"],
    ["Plan", "400", "200", "50 (25%)", "0", "0", "<$0.01"],
    ["Research", "12.0k", "3.0k", "1.5k (50%)", "2.0k", "800", "~$0.07 (search only)"],
    ["Analyze", "9.0k", "1.0k", "–", "–", "0", "~$0.14"],
    ["Total", "21.4k", "4.2k", "1.6k (48%)", "2.0k", "800", "~$0.21 (search ~$0.07)"],
  ]);
  for (const w of await page.locator("#stages-wrap .facts-wrap").evaluateAll(ws => ws.map(e => e.scrollWidth - e.clientWidth))) expect(w).toBe(0);
});

test("totals of reasoning and cached tokens no stage reported read as a dash", async ({ page }) => {
  await openAudit(page, { ...saved, stages: [stages[2]] });
  await page.locator("#stages-wrap summary").click();
  expect((await rowsOf(page, "stage-tokens")).at(-1)).toEqual(["Total", "9.0k", "1.0k", "–", "–", "0"]);
});

test("a run saved before stages were recorded has no time and tokens section", async ({ page }) => {
  const errors = [];
  page.on("pageerror", e => errors.push(e.message));
  await openAudit(page);
  await expect(page.locator("#stages-wrap")).toBeHidden();
  await expect(page.locator("#stages-wrap tr")).toHaveCount(0);
  expect(errors).toEqual([]);
});

test("opening a run without stages after one with them leaves none of the first's", async ({ page }) => {
  await openAudit(page, { ...saved, stages });
  await page.locator("#stages-wrap summary").click();
  await expect(page.locator("#stage-time tbody tr")).toHaveCount(3);
  await page.route("**/old.json", route => route.fulfill({ json: route.request().url().includes("/api/revision/") ? { html: "<p>Old.</p>" } : saved }));
  await page.evaluate(() => loadAudit("old.json"));
  await expect(page.locator("#stages-wrap")).toBeHidden();
  await expect(page.locator("#stages-wrap tr")).toHaveCount(0);
  await expect(page.locator("#c-stages")).toHaveText("");
});

test("a figure left out of Key figures keeps its value in the audit and says why", async ({ page }) => {
  await openAudit(page, {
    ...saved,
    analysis: {
      ...saved.analysis,
      computations: [
        { id: "m1", label: "Sum of the pools", op: "sum", inputs: ["c2", "c3"], result: "52", unit: "species", formula: "m1 = c2 + c3",
          valid: true, omitted: "c4 is on the side of a disagreement the approved answer was decided against" },
        { id: "m2", label: "Gap between the pools", op: "difference", inputs: ["c3", "c2"], result: "8", unit: "species", formula: "m2 = c3 - c2", valid: true },
      ],
    },
  });
  const cards = page.locator("#figs .card");
  await expect(cards).toHaveCount(2);
  await expect(cards.nth(0)).toContainText("52 species");
  await expect(cards.nth(0).locator(".why")).toHaveText("Not in Key figures: c4 is on the side of a disagreement the approved answer was decided against");
  await expect(cards.nth(0)).not.toHaveClass(/blocked/);
  await expect(cards.nth(1)).toContainText("8 species");
  await expect(cards.nth(1).locator(".why")).toHaveCount(0);
});

// How the pages chosen from earlier runs went (meta.revisits).
const revisits = [
  { id: "a1.a", url: urls.query, run_date: "2026-03-04T12:00:00Z", outcome: "read", text: "same" },
  { id: "a1.b", url: "https://www.tides.example/old", read_url: urls.barnacles, run_date: "2026-03-04T12:00:00Z", outcome: "read", text: "differs" },
  // Cited with a last slash, which drsh does not record as a redirect.
  { id: "a1.c", url: "https://www.tides.example/species/anemones", outcome: "read", text: "not_comparable", text_reason: "saved_snippet" },
  { id: "a1.d", url: "https://www.tides.example/uncited", outcome: "read", text: "not_comparable", text_reason: "reader_unknown", saved_reader: "direct/3", reader: "liteparse" },
  { id: "a1.e", url: "https://www.tides.example/lost", outcome: "gone", code: "http404" },
  { id: "a1.f", url: "https://www.tides.example/shut", outcome: "refused", code: "challenge" },
  { id: "a1.g", url: "https://www.tides.example/late", outcome: "budget_skipped" },
  { id: "a1.h", url: urls.query, outcome: "duplicate" },
  { id: "a1.i", url: "https://other.example/<b>x</b>", outcome: "out_of_scope" },
  { id: "a1.j", url: "https://www.tides.example/new", outcome: "a_later_one" },
];

test("the audit lists how each revisited page went, in the order chosen", async ({ page }) => {
  await openAudit(page, { ...saved, revisits });
  await expect(page.locator("#revisits-wrap h2")).toHaveText("Revisited pages 10");
  const unknown = "earlier run: date unknown";
  const rows = await page.locator("#revisits .row").evaluateAll(rs => rs.map(r =>
    [r.querySelector(".tag").textContent, r.querySelector(".txt").firstChild.textContent, ...[...r.querySelectorAll(".sub")].map(s => s.textContent)]));
  expect(rows).toEqual([
    ["✓ Read", urls.query, "earlier run: 2026-03-04", "the extracted text matches the saved capture"],
    ["✓ Read", "https://www.tides.example/old", "now at " + urls.barnacles, "earlier run: 2026-03-04", "the extracted text differs from the saved capture"],
    ["✓ Read", "https://www.tides.example/species/anemones", unknown, "not compared with the saved capture (saved snippet)"],
    ["✓ Read", "https://www.tides.example/uncited", unknown,
      "not compared: saved by built-in page reader (direct/3), read now by liteparse; only two reads by the built-in page reader are compared"],
    ["✗ Gone (http404)", "https://www.tides.example/lost", unknown],
    ["✗ Refused (challenge)", "https://www.tides.example/shut", unknown],
    ["∅ Budget skipped", "https://www.tides.example/late", unknown, "past the run's page budget, not read"],
    ["∅ Duplicate", urls.query, unknown, "chosen twice, read once"],
    ["∅ Out of scope", "https://other.example/<b>x</b>", unknown, "outside the domain list, not read"],
    ["? Outcome unknown", "https://www.tides.example/new", unknown],
  ]);
  await expect(page.locator("#revisits b")).toHaveCount(0);
});

test("a revisited page that was read opens its saved text, and no other does", async ({ page }) => {
  await openAudit(page, { ...saved, revisits });
  const inspector = page.locator("#inspector");
  await expect(page.locator("#revisits button")).toHaveCount(3);
  await page.locator("#revisits button").nth(0).click();
  await expect(inspector.locator("pre.page")).toHaveText(quote);
  // Moved, and saved under another spelling: the source as the run cites it.
  await page.locator("#revisits button").nth(1).click();
  await expect(inspector.locator(".src.cited a")).toHaveAttribute("href", urls.barnacles);
  await page.locator("#revisits button").nth(2).click();
  await expect(inspector.locator(".src.cited a")).toHaveAttribute("href", urls.slash);
});

// What the search for contradicted claims' settlement came to (meta.conflict_round).
test("the audit links each contradicted claim to its searches and their outcome", async ({ page }) => {
  const [first, second] = ["c1", "c2"];
  const analysis = { claims: [...saved.analysis.claims, { id: second, claim: "Kelp returns last.", status: "disputed", sources: [urls.query] }] };
  const conflict_round = {
    claims: [
      { claim: first, before: "contradicted", after: "supported", searches: ["x1"], rejudged: true },
      { claim: second, before: "disputed", after: "disputed", searches: ["x2"], rejudged: false, note: "its searches found no new page" },
    ],
    searches: [
      { id: "x1", name: "N", query: "tides primary record", claims: [first], pages: [urls.query] },
      { id: "x2", name: "M", query: "<b>other</b> record", claims: [second] },
    ],
  };
  await openAudit(page, { ...saved, analysis, conflict_round });
  await expect(page.locator("#conflicts-wrap h2")).toHaveText("Conflict follow-ups 2");
  await expect(page.locator("#conflicts-skipped")).toBeHidden();
  const rows = page.locator("#conflicts .row");
  await expect(rows.nth(0)).toContainText("claim #1");
  await expect(rows.nth(0).locator(".tag")).toHaveCount(2);
  await expect(rows.nth(0)).toContainText("searched: tides primary record");
  await expect(rows.nth(1).locator(".tag")).toHaveCount(1);
  await expect(rows.nth(1)).toContainText("claim #2");
  await expect(rows.nth(1)).toContainText("its searches found no new page");
  await expect(rows.nth(1)).toContainText("searched: <b>other</b> record");
  await expect(rows.nth(1)).toContainText("found no page");
  await rows.nth(0).locator("button.addr").click();
  await expect(page.locator("#inspector pre.page")).toHaveText(quote);
});

test("the audit says why contradictions were not searched, and nothing for a run with none", async ({ page }) => {
  const claims = [{ claim: saved.analysis.claims[0].id, before: "contradicted", after: "contradicted", rejudged: false }];
  await openAudit(page, { ...saved, conflict_round: { skipped: "less than 25% of max_tokens is left", claims } });
  await expect(page.locator("#conflicts-skipped")).toHaveText("Not searched: less than 25% of max_tokens is left.");
});

test("a run with no contradiction to settle has no conflict section", async ({ page }) => {
  await openAudit(page, saved);
  await expect(page.locator("#conflicts-wrap")).toBeHidden();
});

// What the citation linter took out of the report (meta.citation_repairs).
test("the audit lists the citations taken out of the report", async ({ page }) => {
  const citation_repairs = [{ kind: "link", text: "the <b>survey</b>", url: "https://stray.example/x" }, { kind: "marker", text: "[7]" },
    { kind: "address", text: "the paper", url: "https://doi.org/10.1234/kiln.5", to: "https://arxiv.org/abs/2401.00001" }];
  await openAudit(page, { ...saved, citation_repairs });
  await expect(page.locator("#repairs-wrap h2")).toHaveText("Citation repairs 3");
  const rows = page.locator("#repairs .row");
  await expect(rows.nth(0)).toContainText("Link made plain text: the <b>survey</b>");
  await expect(rows.nth(0)).toContainText("stray.example/x");
  await expect(rows.nth(0).locator("a")).toHaveCount(0);
  await expect(rows.nth(1)).toHaveText("Marker removed: [7]");
  await expect(rows.nth(2)).toContainText("Link sent to the page the run read: the paper");
  await expect(rows.nth(2)).toContainText("doi.org/10.1234/kiln.5");
  await expect(rows.nth(2)).toContainText("→ ");
  await expect(rows.nth(2)).toContainText("arxiv.org/abs/2401.00001");
});

test("a report with no citation taken out has no repairs section", async ({ page }) => {
  await openAudit(page, saved);
  await expect(page.locator("#repairs-wrap")).toBeHidden();
});

// drsh takes these for one page, so the revisit names no read_url.
for (const [chosen, cited] of [
  ["https://www.tides.example/wiki/Café", "https://www.tides.example/wiki/Caf%C3%A9"],
  ["https://www.tides.example/wiki/Caf%C3%A9", "https://www.tides.example/wiki/Café"],
  ["https://www.tides.example/north shore", "https://www.tides.example/north%20shore/"],
  ["https://bücher.example/tides", "https://b%C3%BCcher.example/tides"],
  ["https://b%C3%BCcher.example/tides", "https://Bücher.example/tides"],
]) {
  test(`a revisit of ${chosen} opens the text saved as ${cited}`, async ({ page }) => {
    await openAudit(page, { ...saved, citations: [{ title, url: cited, status: "ok", cited: true }], pages: { [cited]: quote },
      revisits: [{ url: chosen, outcome: "read", text: "same" }] });
    await page.locator("#revisits button").click();
    await expect(page.locator("#inspector pre.page")).toHaveText(quote);
  });
}

test("the page knows one address from another as drsh does", async ({ page }) => {
  // tools.CanonicalURL is held to the same table.
  const table = JSON.parse(readFileSync(new URL("testdata/canonical-urls.json", import.meta.url), "utf8"));
  await openAudit(page);
  expect(await page.evaluate(us => us.map(u => [u, canonicalURL(u)]), table.map(([u]) => u))).toEqual(table);
});

test("a run that revisited nothing has no Revisited pages, even after one that did", async ({ page }) => {
  await openAudit(page, { ...saved, revisits });
  await expect(page.locator("#revisits-wrap")).toBeVisible();
  await page.route("**/old.json", route => route.fulfill({ json: route.request().url().includes("/api/revision/") ? { html: "<p>Old.</p>" } : saved }));
  await page.evaluate(() => loadAudit("old.json"));
  await expect(page.locator("#revisits-wrap")).toBeHidden();
  await expect(page.locator("#revisits .row")).toHaveCount(0);
});

for (const width of [1200, 390]) {
  test(`revisited pages fit the audit at ${width}px`, async ({ page }, info) => {
    await page.setViewportSize({ width, height: 900 });
    await openAudit(page, { ...saved, revisits: [...revisits, { url: long, outcome: "read", read_url: long + "winter", text: "same" }] });
    for (const over of await page.locator("#revisits .row, #revisits .sub").evaluateAll(ns => ns.map(n => n.scrollWidth - n.clientWidth))) expect(over).toBeLessThanOrEqual(0);
    await page.locator("#revisits-wrap").screenshot({ path: info.outputPath(`revisits-${width}.png`) });
  });
}

// One claim of each status, one of a status this page does not know, and one
// that was never given any.
const mixedClaims = ["supported", "partial", "disputed", "contradicted", "insufficient", "unsourced", "a_later_one", undefined, "supported"]
  .map((status, i) => ({ id: "c" + (i + 1), claim: "Pool finding " + (i + 1) + ".", status, sources: [urls.query] }));
const mixedSources = [["ok", true], ["ok", false], ["degraded", true], ["unverified", false], [undefined, true]]
  .map(([status, cited], i) => ({ title: "Source " + (i + 1), url: "https://www.tides.example/s" + (i + 1), status, cited }));
const mixed = { ...saved, analysis: { claims: mixedClaims }, citations: mixedSources, passages: [], fact_check: {} };
const pick = (page, id) => page.locator(`label[for=${id}]`).click();
const openRun = async (page, run) => {
  await page.route("**/other.json", route => route.fulfill({ json: route.request().url().includes("/api/revision/") ? { html: "<p>Other.</p>" } : run }));
  await page.evaluate(() => loadAudit("other.json"));
};

test("the audit's claims filter to the unconfirmed or the supported", async ({ page }) => {
  await openAudit(page, mixed);
  const rows = page.locator("#claims .claim-row:visible"), names = page.locator("#claims .claim-row:visible .muted");
  await expect(rows).toHaveCount(9);
  await expect(page.locator("#c-claims")).toHaveText("9");
  const stats = await page.locator("#stats").textContent();
  await pick(page, "claims-unconfirmed");
  // Numbered as in the whole list.
  await expect(names).toHaveText([2, 3, 4, 5, 6, 7, 8].map(n => "Claim #" + n));
  await expect(page.locator("#c-claims")).toHaveText("7 of 9");
  await pick(page, "claims-supported");
  await expect(names).toHaveText(["Claim #1", "Claim #9"]);
  await expect(page.locator("#c-claims")).toHaveText("2 of 9");
  // The sources and the run's totals are not the claims filter's.
  await expect(page.locator("#srcs .row:visible")).toHaveCount(5);
  await expect(page.locator("#stats")).toHaveText(stats);
  await pick(page, "claims-all");
  await expect(rows).toHaveCount(9);
  await expect(page.locator("#c-claims")).toHaveText("9");
});

test("the audit's sources filter to the cited or those not read in full", async ({ page }) => {
  await openAudit(page, mixed);
  const titles = () => page.locator("#srcs .row:visible").evaluateAll(rs => rs.map(r => r.querySelector(".txt").firstChild.textContent));
  await pick(page, "srcs-cited");
  expect(await titles()).toEqual(["Source 1", "Source 3", "Source 5"]);
  await expect(page.locator("#c-srcs")).toHaveText("3 of 5");
  await pick(page, "srcs-unread");
  expect(await titles()).toEqual(["Source 3", "Source 4", "Source 5"]);
  await expect(page.locator("#claims .claim-row:visible")).toHaveCount(9);
  await pick(page, "srcs-all");
  expect(await titles()).toHaveLength(5);
  await expect(page.locator("#c-srcs")).toHaveText("5");
});

test("a filter that matches nothing says so, and goes when it matches again", async ({ page }) => {
  await openAudit(page, { ...saved, citations: [{ title, url: urls.query, status: "ok", cited: false }] });
  await pick(page, "claims-unconfirmed");
  await expect(page.locator("#claims li:visible")).toHaveText(["No unconfirmed claims: every claim is supported."]);
  await expect(page.locator("#c-claims")).toHaveText("0 of 1");
  await pick(page, "claims-supported");
  await expect(page.locator("#claims .empty")).toHaveCount(0);
  await expect(page.locator("#claims .claim-row:visible")).toHaveCount(1);
  await expect(page.locator("#c-claims")).toHaveText("1 of 1");
  await pick(page, "srcs-cited");
  await expect(page.locator("#srcs li:visible")).toHaveText(["No source is cited in the report."]);
  await pick(page, "srcs-unread");
  await expect(page.locator("#srcs li:visible")).toHaveText(["Every source was read in full."]);
  await openRun(page, { ...mixed, analysis: { claims: [mixedClaims[1]] } });
  await pick(page, "claims-supported");
  await expect(page.locator("#claims li:visible")).toHaveText(["No supported claims."]);
});

test("a filtered claim or source opens in the inspector, and filtering leaves it open", async ({ page }) => {
  await openAudit(page, mixed);
  const lead = page.locator("#inspector .lead"), back = page.locator("#inspector .back");
  await pick(page, "claims-unconfirmed");
  const row = page.locator("#claims .claim-row").nth(3);
  await row.click();
  await expect(lead).toHaveText("Pool finding 4.");
  await back.click();
  // Its row is shown: the filter stays.
  await expect(row).toBeFocused();
  await expect(page.locator("#claims-unconfirmed")).toBeChecked();
  await pick(page, "claims-supported");
  await expect(lead).toHaveText("Pool finding 4.");
  await expect(row).toBeHidden();
  await expect(row).toHaveClass(/active/);
  // Hidden by the filter: going back to it shows the whole list again.
  await back.click();
  await expect(row).toBeFocused();
  await expect(page.locator("#claims-all")).toBeChecked();
  await expect(page.locator("#c-claims")).toHaveText("9");

  await pick(page, "srcs-unread");
  await page.locator("#srcs .row:visible").first().click();
  await expect(lead).toHaveText("Source 3");
});

test("another run opens unfiltered, and one with no claims or sources has no filter", async ({ page }) => {
  await openAudit(page, mixed);
  await pick(page, "claims-supported");
  await pick(page, "srcs-unread");
  await openRun(page, { ...mixed, analysis: { claims: mixedClaims.slice(0, 3) } });
  await expect(page.locator("#c-claims")).toHaveText("3");
  await expect(page.locator("#claims-all")).toBeChecked();
  await expect(page.locator("#claims .claim-row:visible")).toHaveCount(3);
  await expect(page.locator("#srcs-all")).toBeChecked();
  await expect(page.locator("#srcs .row:visible")).toHaveCount(5);
  await openRun(page, { ...saved, instant: true, analysis: {}, citations: [], passages: [], fact_check: {} });
  await expect(page.locator("#claims li")).toHaveText(["An instant run states no claims to check."]);
  await expect(page.locator("#claims-filter")).toBeHidden();
  await expect(page.locator("#srcs-filter")).toBeHidden();
  await expect(page.locator("#c-claims")).toHaveText("0");
});

for (const width of [1200, 390]) {
  test(`the audit's filters fit and work from the keyboard at ${width}px`, async ({ page }, info) => {
    await page.setViewportSize({ width, height: 900 });
    await openAudit(page, mixed);
    await page.locator("#claims-all").focus();
    await page.keyboard.press("ArrowRight");
    await expect(page.locator("#c-claims")).toHaveText("7 of 9");
    await pick(page, "srcs-unread");
    for (const over of await page.locator(".list-filter").evaluateAll(ns => ns.map(n => n.scrollWidth - n.clientWidth))) expect(over).toBeLessThanOrEqual(0);
    // No rule above the first row shown, under the card's own edge.
    expect(await page.locator("#claims li:visible").first().evaluate(n => getComputedStyle(n).borderTopWidth)).toBe("0px");
    expect(await page.locator("#claims li:visible").nth(1).evaluate(n => getComputedStyle(n).borderTopWidth)).toBe("1px");
    await page.locator(".audit").screenshot({ path: info.outputPath(`filters-${width}.png`) });
  });
}

// Sources searched by title, address and saved text.
const searched = { ...mixed, analysis: { claims: [mixedClaims[0]] },
  citations: [
    { title: "Limpet survey", url: "https://www.tides.example/north", status: "ok", cited: true },
    { title: "Storm log", url: "https://www.tides.example/esp%C3%A8ces", status: "ok", cited: false },
    { title: "Harbour notes", url: "https://www.tides.example/harbour", status: "degraded", cited: true },
    { title: "Lost page", url: "https://www.tides.example/lost", status: "unverified", cited: false },
  ],
  fact_check: { verdicts: [{ id: "c1", status: "supported", reason: "The page says so." }] },
  passages: [{ verdict: 0, quote: "Kelp regrew by 40% (est.) in spring.", page: "https://www.tides.example/north", located: true }],
  pages: {
    "https://www.tides.example/north": "\u0130zmir bay. " + "Rock and sand.\n".repeat(200) + "Kelp regrew by 40% (est.) in spring. KELP held.",
    "https://www.tides.example/esp%C3%A8ces": "Kelp was torn out by the storm.",
    "https://www.tides.example/harbour": "A snippet on harbour seaweed.",
  } };
const search = page => page.getByRole("searchbox", { name: "Search sources" });
const found = page => page.locator("#srcs .row:visible .txt").evaluateAll(ns => ns.map(n => n.firstChild.textContent));

test("the audit's sources are searched by title, address and saved text, with the filter", async ({ page }) => {
  await openAudit(page, searched);
  const count = page.locator("#c-srcs");
  for (const [text, want] of [
    ["kelp", ["Limpet survey", "Storm log"]],
    ["  SURVEY regr ", ["Limpet survey"]], // title and part of a word in the text
    ["kelp seaweed", []],
    ["seaweed", ["Harbour notes"]], // a snippet
    ["/lost", ["Lost page"]],
    ["ESP%c3", ["Storm log"]],
    ["40% (est.)", ["Limpet survey"]], // not a pattern
    [".*", []],
  ]) {
    await search(page).fill(text);
    expect(await found(page), text).toEqual(want);
    await expect(count).toHaveText(want.length + " of 4");
  }
  await search(page).fill("kelp");
  await pick(page, "srcs-cited");
  expect(await found(page)).toEqual(["Limpet survey"]);
  await expect(count).toHaveText("1 of 4");
  await pick(page, "srcs-unread");
  await expect(page.locator("#srcs li:visible")).toHaveText(["No source matches \u201ckelp\u201d (only not read in full)."]);
  await pick(page, "srcs-all");
  await search(page).fill("plankton");
  await expect(page.locator("#srcs li:visible")).toHaveText(["No source matches \u201cplankton\u201d."]);
  await search(page).fill("   ");
  await expect(count).toHaveText("4");
  // The claims are not searched.
  await expect(page.locator("#claims .claim-row:visible")).toHaveCount(1);
});

test("a source opened from the search has every match marked, at the first", async ({ page }) => {
  await openAudit(page, searched);
  const marks = page.locator("#inspector pre mark"), text = page.locator("#inspector pre");
  await search(page).fill("kelp elp regrew");
  await page.locator("#srcs .row:visible").first().click();
  // Overlapping matches are one mark, and a letter that lowers to two moves none.
  await expect(marks).toHaveText(["Kelp", "regrew", "KELP"]);
  await expect(marks.first()).toBeInViewport();
  expect(await text.textContent()).toBe(searched.pages["https://www.tides.example/north"]);
  // A quote opened from its claim is the only mark, whatever is searched.
  await page.locator("#claims .claim-row").click();
  await page.getByRole("button", { name: "view saved page text" }).click();
  await expect(marks).toHaveText(["Kelp regrew by 40% (est.) in spring."]);
  // Found by its title alone: the text opens with no mark.
  await search(page).fill("log");
  await page.locator("#srcs .row:visible").click();
  await expect(text).toHaveText("Kelp was torn out by the storm.");
  await expect(marks).toHaveCount(0);
});

test("the source search clears on Esc, on another run and on the way back to a hidden row", async ({ page }) => {
  await openAudit(page, searched);
  const box = search(page), row = page.locator("#srcs .row").first(), back = page.locator("#inspector .back");
  await box.fill("kelp");
  await box.press("Escape");
  await expect(box).toHaveValue("");
  await expect(page.locator("#c-srcs")).toHaveText("4");

  await box.fill("limpet");
  await row.click();
  await back.click();
  // Its row is shown: the search stays.
  await expect(row).toBeFocused();
  await expect(box).toHaveValue("limpet");
  await box.fill("storm");
  await expect(row).toBeHidden();
  await back.click();
  await expect(row).toBeFocused();
  await expect(box).toHaveValue("");

  await box.fill("storm");
  await openRun(page, mixed);
  await expect(page.locator("#srcs .row:visible")).toHaveCount(5);
  await expect(box).toHaveValue("");
  await openRun(page, { ...mixed, citations: [] });
  await expect(page.locator("#srcs-search")).toBeHidden();
});

for (const width of [1200, 390]) {
  test(`the source search fits at ${width}px`, async ({ page }, info) => {
    await page.setViewportSize({ width, height: 900 });
    await openAudit(page, searched);
    await search(page).fill("kelp");
    await page.locator("#srcs .row:visible").first().click();
    await expect(page.locator("#inspector pre mark").first()).toBeInViewport();
    expect(await page.locator(".list-tools").evaluate(n => n.scrollWidth - n.clientWidth)).toBeLessThanOrEqual(0);
    await page.screenshot({ path: info.outputPath(`search-${width}.png`) });
    await page.locator(".list-tools").screenshot({ path: info.outputPath(`tools-${width}.png`) });
  });
}

// Papers, by how much of each was read.
const papers = { ...saved, analysis: { claims: [{ id: "c1", claim: "Barnacles return first.", status: "supported", sources: ["https://pubmed.ncbi.nlm.nih.gov/111/"] }] },
  citations: [
    { title: "Shore recovery", url: "https://arxiv.org/pdf/2401.01234", status: "ok", cited: true,
      paper: { doi: "10.1234/shore", arxiv_id: "2401.01234", published: "2024-01-02", coverage: "full_text" } },
    { title: "Barnacle settlement", url: "https://pubmed.ncbi.nlm.nih.gov/111/", status: "degraded", cited: true, paper: { pmid: "111", coverage: "abstract_only" } },
    { title: "Closed study", url: "https://journal.example/doi/10.1234/closed", status: "degraded", cited: false, paper: { doi: "10.1234/closed", coverage: "inaccessible" } },
    { title: "Tide tables", url: urls.www, status: "ok", cited: true },
  ],
  fact_check: { verdicts: [{ id: "c1", status: "supported", reason: "The abstract says so." }] },
  passages: [{ verdict: 0, quote, page: "https://pubmed.ncbi.nlm.nih.gov/111/", located: true }],
  pages: { "https://pubmed.ncbi.nlm.nih.gov/111/": quote } };

test("a run that read abstracts alone says so, and blames no scraper", async ({ page }) => {
  const abstract = papers.citations[1], snippet = { title: "S", url: "https://site.example/s", status: "degraded", cited: true };
  await openAudit(page, { ...papers, citations: [abstract, { ...abstract, url: "https://pubmed.ncbi.nlm.nih.gov/222/" }] });
  await expect(page.locator("#src-warn")).toHaveText("No paper was read in full: all 2 sources are abstracts, so each claim was checked against those, not the papers.");
  await openRun(page, { ...papers, citations: [abstract, snippet] });
  await expect(page.locator("#src-warn")).toHaveText(/^No page was read in full: of 2 sources, 1 abstract only and 1 search snippets or never fetched.* drsh doctor checks it\.$/);
  await openRun(page, papers);
  await expect(page.locator("#src-warn")).toBeHidden();
});

test("the audit says how much of each paper was read", async ({ page }) => {
  await openAudit(page, papers);
  await expect(page.locator("#srcs-papers")).toHaveText("Papers: 1 read in full · 1 abstract only · 1 not accessible");
  await expect(page.locator("#srcs .row .tag")).toHaveText(["✓ Full text", "~ Abstract only", "✗ Not accessible", "✓ Fetched"]);
  await expect(page.locator("#srcs .row").first()).toContainText("2024-01-02 · DOI 10.1234/shore · arXiv 2401.01234");
  await page.locator("#srcs .row").nth(1).click();
  await expect(page.getByRole("heading", { name: "Saved abstract" })).toBeVisible();
  await page.locator("#claims .claim-row").first().click();
  await expect(page.getByText("~ Quote found in abstract")).toBeVisible();
  // A run with no papers has no total, even after one that did.
  await openRun(page, saved);
  await expect(page.locator("#srcs-papers")).toBeHidden();
});
