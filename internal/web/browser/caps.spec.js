// The spending caps typed on the start screen, through every step the page
// launches: a plan does not carry them, so a step that left them out ran
// uncapped. Hermetic like parity.spec.js: every request is answered here.
import { test, expect } from "@playwright/test";
import { pageHTML, staticFile } from "./page.js";

const typed = { max_tokens: 40000, max_cost_usd: 0.5 };
const qs = [{ id: "q1", text: "Which coast?", options: ["east", "west"] }];
const plan = {
  question: "Why do tides differ?", depth: { key: "standard", label: "Standard" }, max_sources: 6,
  sub_topics: [{ id: "1", name: "Basins", query: "tidal basins" }], questions: qs, clarifications: [{ question: "Which coast?", answer: "east" }],
};

async function serve(page) {
  const sent = { runs: [], plans: [] };
  await page.route("**/*", route => {
    const u = new URL(route.request().url()), body = () => route.request().postDataJSON();
    if (u.host !== "drsh.test") return route.abort();
    if (u.pathname.startsWith("/static/")) return route.fulfill(staticFile(u.pathname));
    switch (u.pathname) {
    case "/": return route.fulfill({ contentType: "text/html", body: pageHTML });
    case "/api/info": return route.fulfill({ json: { settings: [], max_tokens: 90000, max_cost_usd: 0 } });
    case "/api/runs": return route.fulfill({ json: [{ name: "x.partial.json", question: "stopped", interrupted: true, time: new Date().toISOString() }] });
    case "/api/events": return route.fulfill({ headers: { "Content-Type": "text/event-stream" }, body: "retry: 86400000\n\n" });
    case "/api/plan": sent.plans.push(body()); return route.fulfill({ json: { ...body().plan, per_topic: 3, settings: [] } });
    case "/api/run": sent.runs.push(body()); return route.fulfill({ status: 202, body: "" });
    }
    return route.fulfill({ status: 404, body: "" });
  });
  await page.goto("http://drsh.test/");
  await page.locator("#more").click();
  return sent;
}
const step = (page, start, events, status = "complete") => page.evaluate(([start, events, status]) => {
  const at = new Date(Date.now() + 5000).toISOString();
  handle({ type: "start", time: at, ...start });
  for (const e of events) handle(e);
  handle({ type: "done", time: at, status });
}, [start, events, status]);
const fill = async page => {
  await page.locator("#max-tokens").fill("40000");
  await page.locator("#max-cost-usd").fill("$0.50");
};
const capsIn = b => Object.fromEntries(["max_tokens", "max_cost_usd"].filter(k => k in b).map(k => [k, b[k]]));
const last = async (list, n) => { await expect.poll(() => list.length).toBe(n); return capsIn(list[n - 1]); };

test("typed caps go with the questions, the plan, its changes and its run", async ({ page }) => {
  const { runs, plans } = await serve(page);
  await fill(page);
  await page.locator("#q").fill("Why do tides differ?");
  await page.locator("#go").click();
  expect(await last(runs, 1)).toEqual(typed);
  // The later steps take them from the start event, not from the form.
  await page.evaluate(() => { for (const id of ["max-tokens", "max-cost-usd"]) document.getElementById(id).value = ""; });
  await step(page, { clarify_only: true, question: plan.question, ...typed }, [{ type: "clarify", questions: qs }]);
  await page.locator("#clarify-form button[type=submit]").click();
  expect(await last(runs, 2)).toEqual(typed);
  await step(page, { plan_only: true, question: plan.question, ...typed }, [{ type: "plan", plan }]);
  await expect(page.locator("#brief")).toBeVisible();
  await page.evaluate(() => applyPlanEdit("images", "on"));
  expect(capsIn(plans.at(-1))).toEqual(typed);
  await page.locator("#refine-text").fill("cover surges");
  await page.locator("#refine-go").click();
  expect(await last(runs, 3)).toEqual(typed);
  await step(page, { plan_only: true, refine: "cover surges", ...typed }, [], "failed");
  await page.locator("#brief-reading button").click();
  await page.locator("#clarify-form button[type=submit]").click();
  expect(await last(runs, 4)).toEqual(typed);
  await step(page, { plan_only: true, question: plan.question, ...typed }, [{ type: "plan", plan }]);
  await page.locator("#start").click();
  expect(await last(runs, 5)).toEqual(typed);
});

// The reload empties the boxes, which the warning went by: a model with no
// price picked in the review was sent its paid image check unwarned.
test("a reloaded review warns of its dollar cap before a picked model's image check", async ({ page }) => {
  const note = "max_cost_usd is set, but this model's price is unknown: only max_tokens can stop the run";
  let picked = false, warned = null;
  const models = () => ({ json: { models: [{ id: "a", model: "priced", provider: "p", current: !picked }, { id: "b", model: "unpriced", provider: "p", current: picked }] } });
  const withImages = { ...plan, report: { images: true } };
  await serve(page);
  await page.route("**/api/info", route => route.fulfill({ json: { model: picked ? "unpriced" : "priced", search: "searxng", pages: "direct",
    settings: [], max_tokens: 0, max_cost_usd: 0, ...(picked ? { cost_cap_note: note } : {}) } }));
  await page.route("**/api/models", route => route.fulfill(models()));
  await page.route("**/api/model", route => { picked = true; return route.fulfill(models()); });
  await page.route("**/api/events", route => {
    const at = new Date(Date.now() + 5000).toISOString();
    const events = [{ type: "start", time: at, plan_only: true, question: plan.question, ...typed }, { type: "plan", plan: withImages }, { type: "done", time: at, status: "complete" }];
    return route.fulfill({ headers: { "Content-Type": "text/event-stream" }, body: "retry: 86400000\n\n" + events.map((e, i) => `id: ${i}\ndata: ${JSON.stringify(e)}\n\n`).join("") });
  });
  await page.route("**/api/plan", async route => {
    const b = route.request().postDataJSON();
    if (b.key === "images") warned = await page.locator("#brief .cost-note").textContent();
    return route.fulfill({ json: { ...b.plan, per_topic: 3, settings: [] } });
  });
  await page.reload();
  await expect(page.locator("#brief")).toBeVisible();
  await expect(page.locator("#max-cost-usd")).toHaveValue("");
  await expect(page.locator("#setup-model .v")).toHaveText("priced");
  await expect(page.locator("#brief .cost-note")).toBeHidden();
  await page.locator("#setup-model").click();
  await page.locator(".model-row", { hasText: "unpriced" }).click();
  await expect.poll(() => warned).toBe("! " + note);
  await expect(page.locator("#brief .cost-note")).toBeVisible();
  // The start screen goes by its own boxes again.
  await page.locator("#discard").click();
  await expect(page.locator("#q")).toBeVisible();
  await expect(page.locator("#home .cost-note")).toBeHidden();
});

test("empty boxes send no cap, so the run keeps the one in force", async ({ page }) => {
  const { runs } = await serve(page);
  await page.locator("#max-tokens").fill("0");
  await page.locator("#q").fill("a question");
  await page.locator("#go").click();
  expect(await last(runs, 1)).toEqual({});
});

test("resuming a run takes the caps typed", async ({ page }) => {
  const { runs } = await serve(page);
  await fill(page);
  await page.locator("#stopped button", { hasText: "resume" }).click();
  expect(await last(runs, 1)).toEqual(typed);
});

for (const [id, value, want] of [["max-tokens", "1.5", "a whole number of tokens"], ["max-tokens", "-5", "a whole number"],
  ["max-cost-usd", "five", "an amount in US dollars"], ["max-cost-usd", "-1", "an amount in US dollars"]]) {
  test(`${id} ${value} stops the launch and says why`, async ({ page }) => {
    const { runs } = await serve(page);
    await page.locator("#" + id).fill(value);
    await page.locator("#more").click();
    await page.locator("#q").fill("a question");
    await page.locator("#go").click();
    await expect(page.locator("#msg")).toContainText(want);
    await expect(page.locator("#" + id)).toBeFocused();
    expect(runs).toEqual([]);
  });
}
