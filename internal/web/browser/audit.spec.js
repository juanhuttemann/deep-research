// The serve page's Audit view of a finished run, opened from a saved .json
// that this file answers for: nothing reaches a network or a drsh.
import { test, expect } from "@playwright/test";
import { readFileSync } from "node:fs";

const pageHTML = readFileSync(new URL("../index.html", import.meta.url), "utf8");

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
