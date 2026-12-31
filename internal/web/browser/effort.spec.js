// The per-run effort setting on the serve page: offered in the settings drawer
// from /api/info, carried through clarify, plan, answering again from review,
// and the reviewed launch. Not a live-frame feature in docs/surfaces.md, so it
// lives beside cost.spec.js. Hermetic: every request is answered here.
import { test, expect } from "@playwright/test";
import { pageHTML, staticFile } from "./page.js";

const infoSettings = [
  {
    key: "mode", label: "depth", help: "Research depth.", value: "standard", default: "standard",
    choices: [
      { value: "quick", label: "quick", note: "≤3" },
      { value: "standard", label: "standard", note: "≤4" },
      { value: "deep", label: "deep", note: "≤6" },
      { value: "instant", label: "instant", note: "not fact-checked" },
    ],
    start: true, review: true, flag: "mode",
  },
  {
    key: "effort", label: "effort", help: "Cap how hard each pipeline phase reasons before answering.",
    value: "auto", default: "auto",
    choices: ["auto", "none", "minimal", "low", "medium", "high", "xhigh", "max"].map(v => ({ value: v, label: v })),
    start: true, review: false, flag: "effort",
  },
];
const qs = [{ id: "q1", text: "Which region?", options: ["EU", "US"] }];
const basePlan = {
  question: "Compare municipal ferry operating costs",
  depth: { key: "standard", label: "Standard" },
  max_sources: 8,
  sub_topics: [
    { id: "1", name: "Hull maintenance", query: "municipal ferry hull maintenance cost" },
    { id: "2", name: "Crew scheduling", query: "municipal ferry crew scheduling cost" },
  ],
  questions: qs,
  clarifications: [{ question: "Which region?", answer: "EU" }],
};

async function serve(page, launched) {
  await page.route("**/*", route => {
    const u = new URL(route.request().url());
    if (u.host !== "drsh.test") return route.abort();
    if (u.pathname.startsWith("/static/")) return route.fulfill(staticFile(u.pathname));
    switch (u.pathname) {
    case "/": return route.fulfill({ contentType: "text/html", body: pageHTML });
    case "/api/info": return route.fulfill({ json: { settings: infoSettings } });
    case "/api/runs": return route.fulfill({ json: [] });
    case "/api/events": return route.fulfill({ headers: { "Content-Type": "text/event-stream" }, body: "retry: 86400000\n\n" });
    case "/api/plan": return route.fulfill({ json: { ...route.request().postDataJSON().plan, per_topic: 4, settings: [] } });
    case "/api/run": launched.push(route.request().postDataJSON()); return route.fulfill({ status: 202, body: "" });
    }
    return route.fulfill({ status: 404, body: "" });
  });
  await page.goto("http://drsh.test/");
}

const step = (page, start, events) => page.evaluate(([start, events]) => {
  const at = new Date(Date.now() + 5000).toISOString();
  handle({ type: "start", time: at, ...start });
  for (const e of events) handle(e);
  handle({ type: "done", time: at, status: "complete" });
}, [start, events]);

test("effort chosen in the drawer flows through clarify, plan, change answers, and launch", async ({ page }) => {
  const launched = [];
  await serve(page, launched);

  // Drawer offers effort as a select from /api/info; selecting a non-default
  // value updates the changed-settings summary.
  await page.locator("#more").click();
  const select = page.locator("#more-panel label", { hasText: "effort" }).locator("select");
  await expect(select).toBeVisible();
  await expect(select.locator("option")).toHaveText(["auto", "none", "minimal", "low", "medium", "high", "xhigh", "max"]);
  await select.selectOption("low");
  await expect(page.locator("#changed")).toContainText("effort low");

  // Launch clarify step: carries effort=low.
  await page.locator("#q").fill(basePlan.question);
  await page.locator("#launch button[type=submit]").click();
  await expect.poll(() => launched.length).toBe(1);
  expect(launched[0]).toMatchObject({ clarify_only: true, settings: { effort: "low" } });

  // Server answers clarify; user picks an answer -> plan step keeps effort=low.
  await step(page, launched[0], [{ type: "clarify", questions: qs }]);
  await expect(page.locator("#clarify")).toBeVisible();
  await page.locator('#questions input[name="q-0"]').first().check();
  await page.locator("#clarify-go").click();
  await expect.poll(() => launched.length).toBe(2);
  expect(launched[1]).toMatchObject({ plan_only: true, settings: { effort: "low" } });

  // Server delivers plan stamped with effort=low -> review shows it.
  await step(page, launched[1], [{ type: "plan", plan: { ...basePlan, effort: "low" } }]);
  await expect(page.locator("#brief")).toBeVisible();

  // User clicks "change answers" from review and submits new answers -> new
  // plan request still carries effort=low.
  await page.locator("#brief-reading button", { hasText: "change answers" }).click();
  await expect(page.locator("#clarify")).toBeVisible();
  await page.locator('#questions input[name="q-0"]').nth(1).check();
  await page.locator("#clarify-go").click();
  await expect.poll(() => launched.length).toBe(3);
  expect(launched[2]).toMatchObject({ plan_only: true, settings: { effort: "low" } });

  // Server delivers revised plan with effort=low; user launches -> run carries
  // plan.effort=low.
  await step(page, launched[2], [{ type: "plan", plan: { ...basePlan, effort: "low", clarifications: [{ question: "Which region?", answer: "US" }] } }]);
  await expect(page.locator("#brief")).toBeVisible();
  await page.locator("#start").click();
  await expect.poll(() => launched.length).toBe(4);
  expect(launched[3].plan.effort).toBe("low");
});

test("answering again from a reviewed plan keeps the plan's effort when the start event has no settings", async ({ page }) => {
  const launched = [];
  await serve(page, launched);

  // The plan's request (the start event) carries no settings, so the effort
  // the next plan step asks for can only come from the plan itself.
  await step(page, { plan_only: true, question: basePlan.question }, [{ type: "plan", plan: { ...basePlan, effort: "medium" } }]);
  await expect(page.locator("#brief")).toBeVisible();

  await page.locator("#brief-reading button", { hasText: "change answers" }).click();
  await expect(page.locator("#clarify")).toBeVisible();
  await page.locator("#clarify-go").click();
  await expect.poll(() => launched.length).toBe(1);
  expect(launched[0]).toMatchObject({ plan_only: true, settings: { effort: "medium" } });
});

test("answering again from a reviewed plan keeps the plan's effort without the request it was made from", async ({ page }) => {
  const launched = [];
  await serve(page, launched);

  await step(page, { plan_only: true, question: basePlan.question }, [{ type: "plan", plan: { ...basePlan, effort: "medium" } }]);
  await expect(page.locator("#brief")).toBeVisible();
  // A review this tab did not plan (a kept draft shown again after a reload)
  // has no planAsked: the next plan step is rebuilt from the plan alone.
  await page.evaluate(() => { planAsked = null; });

  await page.locator("#brief-reading button", { hasText: "change answers" }).click();
  await expect(page.locator("#clarify")).toBeVisible();
  await page.locator("#clarify-go").click();
  await expect.poll(() => launched.length).toBe(1);
  expect(launched[0]).toMatchObject({ plan_only: true, question: basePlan.question, settings: { effort: "medium" } });
});

test("a reviewed plan keeps its paper setting and the topics marked for papers", async ({ page }) => {
  const launched = [];
  await serve(page, launched);
  await page.locator("#q").fill(basePlan.question);
  await page.locator("#launch button[type=submit]").click();
  await expect.poll(() => launched.length).toBe(1);
  await step(page, launched[0], [{ type: "clarify", questions: qs }]);
  await page.locator('#questions input[name="q-0"]').first().check();
  await page.locator("#clarify-go").click();
  await expect.poll(() => launched.length).toBe(2);
  const [hull, crew] = basePlan.sub_topics;
  await step(page, launched[1], [{ type: "plan", plan: { ...basePlan, academic: "on", sub_topics: [{ ...hull, papers: true }, crew] } }]);
  await expect(page.locator("#brief")).toBeVisible();
  await page.locator("#start").click();
  await expect.poll(() => launched.length).toBe(3);
  expect(launched[2].plan.academic).toBe("on");
  expect(launched[2].plan.sub_topics.map(t => !!t.papers)).toEqual([true, false]);
});
