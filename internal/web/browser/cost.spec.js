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
  expect(launched[3]).toMatchObject({ plan_only: true, answers: { cost: failed } });
});
