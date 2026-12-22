// The planning cost the serve page carries between a reviewed run's steps:
// the clarify event's goes back with the answers, the plan's with every
// change and with the launch, so the run's Plan stage counts them all. Not
// a run feature shared with the terminal (docs/surfaces.md), so it lives
// outside parity.spec.js. Hermetic like it: every request is answered here.
import { test, expect } from "@playwright/test";
import { pageHTML, staticFile } from "./page.js";

const asked = { name: "Plan", wall_ms: 900, model_calls: 1, input_tokens: 400 };
const planned = { name: "Plan", wall_ms: 2100, model_calls: 2, input_tokens: 1300 };
const failed = { name: "Plan", wall_ms: 3300, model_calls: 3, input_tokens: 1900 };
const qs = [{ id: "q1", text: "Which coast?", options: ["east", "west"] }];
const plan = {
  question: "Why do tides differ?", depth: { key: "standard", label: "Standard" }, max_sources: 6,
  sub_topics: [{ id: "1", name: "Basins", query: "tidal basins" }, { id: "2", name: "Moon", query: "lunar tides" }],
  questions: qs, clarifications: [{ question: "Which coast?", answer: "east" }], cost: planned,
};

async function serve(page, launched) {
  await page.route("**/*", route => {
    const u = new URL(route.request().url());
    if (u.host !== "drsh.test") return route.abort();
    if (u.pathname.startsWith("/static/")) return route.fulfill(staticFile(u.pathname));
    switch (u.pathname) {
    case "/": return route.fulfill({ contentType: "text/html", body: pageHTML });
    case "/api/info": return route.fulfill({ json: { settings: [] } });
    case "/api/runs": return route.fulfill({ json: [] });
    case "/api/events": return route.fulfill({ headers: { "Content-Type": "text/event-stream" }, body: "retry: 86400000\n\n" });
    // The server keeps the plan's cost as it takes any field (ReadPlan).
    case "/api/plan": return route.fulfill({ json: { ...route.request().postDataJSON().plan, per_topic: 3, settings: [] } });
    case "/api/run": launched.push(route.request().postDataJSON()); return route.fulfill({ status: 202, body: "" });
    }
    return route.fulfill({ status: 404, body: "" });
  });
  await page.goto("http://drsh.test/");
}

const step = (page, start, events, status = "complete") => page.evaluate(([start, events, status]) => {
  const at = new Date(Date.now() + 5000).toISOString();
  handle({ type: "start", time: at, ...start });
  for (const e of events) handle(e);
  handle({ type: "done", time: at, status, detail: status === "failed" ? "the planner gave no changed plan" : "" });
}, [start, events, status]);

// drsh holds every count at 2^53-1, the largest the page reads exactly: a
// plan's cost there goes back to the server as drsh wrote it.
test("the largest cost drsh writes goes back to it unchanged", async ({ page }) => {
  const launched = [];
  await serve(page, launched);
  const most = { name: "Plan", wall_ms: Number.MAX_SAFE_INTEGER, model_calls: 2, input_tokens: Number.MAX_SAFE_INTEGER };
  const raw = JSON.stringify({ ...plan, cost: most });
  await page.evaluate(raw => {
    const at = new Date(Date.now() + 5000).toISOString();
    handle({ type: "start", time: at, plan_only: true, question: "q" });
    handle(JSON.parse(`{"type":"plan","plan":${raw}}`));
    handle({ type: "done", time: at, status: "complete" });
  }, raw);
  await expect(page.locator("#brief")).toBeVisible();
  await page.locator("#refine-text").fill("cover surges");
  await page.locator("#refine-go").click();
  await expect.poll(() => launched.length).toBe(1);
  expect(launched[0].plan.cost).toEqual(most);
});

test("the questions' cost goes back with the answers, and the plan's with each change", async ({ page }) => {
  const launched = [];
  await serve(page, launched);
  await step(page, { clarify_only: true, question: plan.question }, [{ type: "clarify", questions: qs, cost: asked }]);
  await expect(page.locator("#clarify")).toBeVisible();
  await page.locator('#questions input[name="q-0"]').first().check();
  await page.locator("#clarify-go").click();
  await expect.poll(() => launched.length).toBe(1);
  expect(launched[0]).toMatchObject({ plan_only: true, answers: { cost: asked } });
  expect(launched[0].reviewed).toBeUndefined();

  // The plan made for the answers carries both steps' cost.
  await step(page, { plan_only: true, question: plan.question }, [{ type: "plan", plan }]);
  await expect(page.locator("#brief")).toBeVisible();
  await page.locator("#refine-text").fill("cover the moon's distance");
  await page.locator("#refine-go").click();
  await expect.poll(() => launched.length).toBe(2);
  expect(launched[1]).toMatchObject({ refine: "cover the moon's distance", plan: { cost: planned } });

  // The change fails after its call was billed: the plan under review
  // keeps what it took.
  await step(page, { plan_only: true, refine: "cover the moon's distance" }, [{ type: "cost", cost: failed }], "failed");
  await expect(page.locator("#brief-msg")).toContainText("Could not change the plan");
  await page.locator("#refine-text").fill("cover storm surges");
  await page.locator("#refine-go").click();
  await expect.poll(() => launched.length).toBe(3);
  expect(launched[2]).toMatchObject({ refine: "cover storm surges", plan: { cost: failed } });
  await step(page, { plan_only: true, refine: "cover storm surges" }, [], "cancelled");

  // New answers plan again, and the plan they replace was paid for.
  await page.locator("#brief-reading button", { hasText: "change answers" }).click();
  await expect(page.locator("#clarify")).toBeVisible();
  await page.locator("#clarify-go").click();
  await expect.poll(() => launched.length).toBe(4);
  expect(launched[3]).toMatchObject({ plan_only: true, answers: { cost: failed }, reviewed: expect.any(String) });
});

// The review's image check is a model call the run pays for: /api/plan
// answers with the probe added to the plan's cost, or, when the probe was
// billed and failed, 422 with the error and that cost. The page keeps it,
// and the reviewed launch carries it.
const imagesSetting = value => [{
  key: "images", label: "images", help: "Images in the report.", value, default: "off",
  choices: [{ value: "off", label: "off" }, { value: "on", label: "on" }], start: true, review: true, flag: "images",
}];
const probed = { ...planned, model_calls: 3, input_tokens: 1310, output_tokens: 8 };

async function reviewWithImageCheck(page, launched, answer) {
  await serve(page, launched);
  const asked = [];
  await page.route("**/api/plan", route => {
    const req = route.request().postDataJSON();
    asked.push(req);
    if (req.key === "images" && req.value === "on") return answer(route, req.plan);
    const images = !!req.plan.report?.images;
    return route.fulfill({ json: { ...req.plan, per_topic: 3, settings: imagesSetting(images ? "on" : "off") } });
  });
  await step(page, { plan_only: true, question: plan.question }, [{ type: "plan", plan }]);
  await expect(page.locator("#brief")).toBeVisible();
  await expect(page.locator("#b-images-off")).toBeChecked();
  return asked;
}

test("the review's image check is counted in the plan the run launches", async ({ page }) => {
  const launched = [];
  const asked = await reviewWithImageCheck(page, launched, (route, sent) => route.fulfill({
    json: { ...sent, report: { ...sent.report, images: true }, cost: probed, per_topic: 3, settings: imagesSetting("on") },
  }));
  await page.locator('label[for="b-images-on"]').click();
  await expect(page.locator("#b-images-on")).toBeChecked();
  expect(asked.at(-1)).toMatchObject({ key: "images", value: "on", plan: { cost: planned } });
  await page.locator("#start").click();
  await expect.poll(() => launched.length).toBe(1);
  expect(launched[0].plan).toMatchObject({ report: { images: true }, cost: probed });
});

test("a failed image check's cost stays with the plan", async ({ page }) => {
  const launched = [];
  await reviewWithImageCheck(page, launched, (route, sent) => route.fulfill({
    status: 422, json: { error: "vision probe could not verify the supplied pixels", plan: { ...sent, cost: probed, per_topic: 3, settings: imagesSetting("off") } },
  }));
  await page.locator('label[for="b-images-on"]').click();
  await expect(page.locator("#brief-msg")).toHaveText("vision probe could not verify the supplied pixels");
  await page.locator("#start").click();
  await expect.poll(() => launched.length).toBe(1);
  expect(launched[0].plan.cost).toEqual(probed);
  expect(launched[0].plan.report?.images).toBeFalsy();
});

test("a change asked with images on carries the image check's cost", async ({ page }) => {
  const launched = [];
  await reviewWithImageCheck(page, launched, (route, sent) => route.fulfill({
    json: { ...sent, report: { ...sent.report, images: true }, cost: sent.report?.images ? probed : planned, per_topic: 3, settings: imagesSetting("on") },
  }));
  await page.locator('label[for="b-images-on"]').click();
  await expect(page.locator("#b-images-on")).toBeChecked();
  await page.locator("#refine-text").fill("cover storm surges");
  await page.locator("#refine-go").click();
  await expect.poll(() => launched.length).toBe(1);
  expect(launched[0]).toMatchObject({ refine: "cover storm surges", plan: { report: { images: true }, cost: probed } });
});

// streamed serves the page to every tab of context from one stream, as
// drsh's buffer is: each tab, and each reload, gets every line so far.
// onPlan answers /api/plan and can add lines, as the server adds a
// review_cost event after a check that spent.
async function streamed(context, launched, lines, onPlan) {
  await context.route("**/*", route => {
    const u = new URL(route.request().url());
    if (u.host !== "drsh.test") return route.abort();
    if (u.pathname.startsWith("/static/")) return route.fulfill(staticFile(u.pathname));
    switch (u.pathname) {
    case "/": return route.fulfill({ contentType: "text/html", body: pageHTML });
    case "/api/info": return route.fulfill({ json: { settings: [] } });
    case "/api/runs": return route.fulfill({ json: [] });
    case "/api/events": return route.fulfill({ headers: { "Content-Type": "text/event-stream" },
      body: lines.map((l, i) => `id: ${i}\ndata: ${JSON.stringify(l)}\n\n`).join("") + "retry: 86400000\n\n" });
    case "/api/plan": return onPlan(route, route.request().postDataJSON());
    case "/api/run": launched.push(route.request().postDataJSON()); return route.fulfill({ status: 202, body: "" });
    }
    return route.fulfill({ status: 404, body: "" });
  });
}

// cachedVision answers /api/plan as drsh does for a model whose vision is
// checked once: the first images-on check bills the probe (one call, 10 in
// and 8 out, on the plan's cost) and says so in the stream; every later
// one finds it cached and spends nothing.
function cachedVision(lines, runs) {
  let checked = false;
  return (route, req) => {
    const on = req.key === "images" ? req.value === "on" : !!req.plan.report?.images;
    let cost = req.plan.cost;
    if (req.key === "images" && on && !checked) {
      checked = true;
      runs.push(req.run);
      cost = { ...cost, model_calls: cost.model_calls + 1, input_tokens: cost.input_tokens + 10, output_tokens: 8 };
      lines.push({ type: "review_cost", plan: req.run, cost });
    }
    return route.fulfill({ json: { ...req.plan, report: { ...req.plan.report, images: on }, cost, per_topic: 3, settings: imagesSetting(on ? "on" : "off") } });
  };
}

// turnImagesOn turns images on in page's review and waits for the answer:
// the radio is checked on the click, the check's answer comes after it.
async function turnImagesOn(page) {
  await expect(page.locator("#b-images-off")).toBeChecked();
  await page.locator('label[for="b-images-on"]').click();
  await expect(page.locator("#b-images-on")).toBeChecked();
  await page.evaluate(() => planEdits);
}

// Another tab, or a reload, reopens the plan from its run's events, which
// carry the cost from before the review, and its own check finds the
// model's vision cached and bills nothing: the cost the review spent comes
// from the stream.
test("another tab, and a reload, launch with what the review's image check spent", async ({ context }) => {
  const launched = [], runs = [];
  const at = new Date(Date.now() + 5000).toISOString();
  const lines = [{ type: "start", time: at, plan_only: true, question: plan.question }, { type: "plan", plan }, { type: "done", time: at, status: "complete" }];
  await streamed(context, launched, lines, cachedVision(lines, runs));
  const first = await context.newPage();
  await first.goto("http://drsh.test/");
  await expect(first.locator("#brief")).toBeVisible();
  await turnImagesOn(first);
  expect(runs).toEqual([at]);

  const other = await context.newPage();
  await other.goto("http://drsh.test/");
  await expect(other.locator("#brief")).toBeVisible();
  await turnImagesOn(other);
  await other.locator("#start").click();
  await expect.poll(() => launched.length).toBe(1);
  expect(launched[0].plan).toMatchObject({ report: { images: true }, cost: probed });
  // Named by its run, for the server to add a check still out elsewhere.
  expect(launched[0].reviewed).toBe(at);

  await first.reload();
  await expect(first.locator("#brief")).toBeVisible();
  await turnImagesOn(first);
  await first.locator("#start").click();
  await expect.poll(() => launched.length).toBe(2);
  expect(launched[1].plan.cost).toEqual(probed);
});

// A change that failed after it was billed puts the plan back with the
// change's cost. An image check made on that plan afterwards is later
// still: a reload must not put the change's cost back over it.
test("a reload after a failed change keeps what a later image check spent", async ({ page }) => {
  const launched = [], runs = [];
  const at = new Date(Date.now() + 5000).toISOString();
  const lines = [{ type: "start", time: at, plan_only: true, question: plan.question }, { type: "plan", plan }, { type: "done", time: at, status: "complete" }];
  await streamed(page.context(), launched, lines, cachedVision(lines, runs));
  await page.goto("http://drsh.test/");
  await expect(page.locator("#brief")).toBeVisible();
  await page.locator("#refine-text").fill("cover storm surges");
  await page.locator("#refine-go").click();
  await expect.poll(() => launched.length).toBe(1);
  expect(launched[0].reviewed).toBe(at);

  // The change's run, as the server streams it and keeps it.
  const changed = new Date(Date.now() + 6000).toISOString();
  lines.splice(0, lines.length,
    { type: "start", time: changed, plan_only: true, refine: "cover storm surges", question: plan.question },
    { type: "cost", cost: failed },
    { type: "done", time: changed, status: "failed", detail: "the planner gave no changed plan" });
  await page.evaluate(lines => lines.forEach(handle), lines);
  await expect(page.locator("#brief-msg")).toContainText("Could not change the plan");
  await turnImagesOn(page);
  expect(runs).toEqual([changed]);
  const checked = { ...failed, model_calls: 4, input_tokens: 1910, output_tokens: 8 };

  await page.reload();
  await expect(page.locator("#brief")).toBeVisible();
  await turnImagesOn(page);
  await page.locator("#start").click();
  await expect.poll(() => launched.length).toBe(2);
  expect(launched[1].plan.cost).toEqual(checked);
});

// The stream's review_cost is for the plan its run made: one for another
// plan is not taken.
test("another plan's review cost is not taken", async ({ page }) => {
  const launched = [];
  await serve(page, launched);
  await step(page, { plan_only: true, question: plan.question }, [{ type: "plan", plan }]);
  await expect(page.locator("#brief")).toBeVisible();
  await page.evaluate(probed => handle({ type: "review_cost", plan: "an earlier plan", cost: probed }), probed);
  await page.locator("#start").click();
  await expect.poll(() => launched.length).toBe(1);
  expect(launched[0].plan.cost).toEqual(planned);
});
