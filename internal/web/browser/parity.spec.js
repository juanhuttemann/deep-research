// The serve page's live frame, driven through a run's events, checked for
// each feature it shares with the terminal UI. docs/surfaces.md lists the
// features; every test names the one it covers in brackets, and
// TestSurfacesParity (internal/ui) fails when a listed feature has no test
// here. The page is the file in the tree, and every request it makes is
// answered below: nothing reaches a network or a drsh.
import { test, expect } from "@playwright/test";
import { readFileSync } from "node:fs";
import { pageHTML, staticFile } from "./page.js";

const run = readFileSync(new URL("./testdata/run.jsonl", import.meta.url), "utf8")
  .trim().split("\n").map(l => JSON.parse(l));
const question = run[0].question;
const plan = run.find(e => e.type === "plan").plan;

// before is the index of the first event matching f: the events served
// stop there, leaving the run live at that point.
const before = f => run.findIndex(f);

// serve opens the page with the run's events up to (not including) upTo.
// Their times are moved to just after the page loaded: a run that ended
// before the page opened is history, and the page shows the start screen.
// planSettings is what /api/plan answers for the run's plan: the review
// settings the terminal's brief row shows, as the server draws them.
const planSettings = { per_topic: 3, settings: [
  { key: "mode", label: "depth", value: "quick", choices: [{ value: "quick", label: "quick" }] },
  { key: "follow_ups", label: "follow-ups", value: "off", choices: [{ value: "off", label: "off" }] },
] };

async function serve(page, upTo = run.length, extra = []) {
  await page.route("**/*", async route => {
    const u = new URL(route.request().url());
    if (u.host !== "drsh.test") return route.abort();
    if (u.pathname.startsWith("/static/")) return route.fulfill(staticFile(u.pathname));
    switch (u.pathname) {
    case "/": return route.fulfill({ contentType: "text/html", body: pageHTML });
    case "/api/info": return route.fulfill({ json: {} });
    case "/api/runs": return route.fulfill({ json: [] });
    case "/api/plan": return route.fulfill({ json: planSettings });
    case "/api/events": {
      const base = Date.now() + 1000, t0 = Date.parse(run[0].time);
      const body = "retry: 86400000\n\n" + run.slice(0, upTo).concat(extra).map((e, i) =>
        `id: ${i}\ndata: ${JSON.stringify({ ...e, time: new Date(base + Date.parse(e.time) - t0).toISOString() })}\n\n`).join("");
      return route.fulfill({ headers: { "Content-Type": "text/event-stream" }, body });
    }
    }
    return route.fulfill({ status: 404, body: "" });
  });
  await page.goto("http://drsh.test/");
  await expect(page.locator("#run")).toBeVisible();
}
// serveReview opens the page on a plan under review; launched collects what
// it asks the server to run.
async function serveReview(page, launched) {
  await serve(page, 1);
  await page.route("**/api/plan", route => route.fulfill({ json: { ...plan, ...route.request().postDataJSON().plan, ...planSettings } }));
  await page.route("**/api/run", route => { launched.push(route.request().postDataJSON()); return route.fulfill({ status: 202, body: "" }); });
  await review(page, plan, {});
}
const review = (page, p, start) => page.evaluate(([p, start]) => {
  const at = new Date(Date.now() + 5000).toISOString();
  handle({ type: "start", time: at, plan_only: true, ...start });
  handle({ type: "plan", plan: p });
  handle({ type: "done", time: at, status: "complete" });
}, [p, start]);
async function openActivity(page) {
  await page.locator("#activity > summary").click();
  await expect(page.locator("#log")).toBeVisible();
}
const head = (page, n) => page.locator("#log .head").nth(n);

test("[topic-groups] each topic's rows sit under one header, opened by a click or its digit", async ({ page }) => {
  await serve(page);
  await openActivity(page);
  await expect(page.locator("#log .head")).toHaveCount(3);
  await expect(head(page, 0)).toContainText("Wind and solar share");
  await expect(head(page, 0).locator(".num")).toHaveText("#1");
  await expect(head(page, 0).locator(".mark")).toHaveText("▹");
  // Shut, a header shows its latest row; no topic row stands on its own.
  await expect(head(page, 0).locator(".latest")).toBeVisible();
  await expect(page.locator("#log .act.sub")).toHaveCount(0);
  await head(page, 0).click();
  await expect(head(page, 0).locator(".mark")).toHaveText("▿");
  await expect(page.locator("#log .act.sub")).toHaveCount(5);
  await page.keyboard.press("2");
  await expect(head(page, 1).locator(".mark")).toHaveText("▿");
  await page.keyboard.press("1");
  await expect(head(page, 0).locator(".mark")).toHaveText("▹");
  // The run's own rows (a phase starting) stay rows of their own.
  await expect(page.locator("#log > .act:not(.head):not(.sub)").first()).toContainText("Planning research scope");
});

test("[topic-colours] a topic keeps one colour in the tree and the tail, and topics differ", async ({ page }) => {
  await serve(page);
  await openActivity(page);
  const colour = l => l.evaluate(n => getComputedStyle(n).color);
  const tree = page.locator("#agents .agent .nm");
  expect(await colour(tree.nth(0))).toBe(await colour(head(page, 0).locator(".nm")));
  expect(await colour(tree.nth(0))).not.toBe(await colour(tree.nth(1)));
  expect(await colour(tree.nth(1))).not.toBe(await colour(tree.nth(2)));
});

test("[topic-labels] tree rows and headers carry the topic's number, follow-ups after the divider", async ({ page }) => {
  await serve(page);
  await expect(page.locator("#agents .agent .num")).toHaveText(["#1", "#2", "#3"]);
  await expect(page.locator("#agents > *").nth(2)).toHaveClass(/divider/);
  await expect(page.locator("#agents .agent").nth(2)).toContainText("Gas share 2024");
});

test("[read-rows] a page's read and its verify are one row: spinner, then a dot, linked when read", async ({ page }) => {
  // Live, before any verify: the reads spin.
  await serve(page, before(e => e.type === "verify"));
  await openActivity(page);
  await head(page, 0).click();
  await expect(page.locator("#log .act.sub .spin")).toHaveCount(3);
  await expect(page.locator("#log .act.sub", { has: page.locator(".spin") }).first()).toContainText("ember-energy.org/latest-insights/european-electricity-review-2025");
});

test("[read-rows] settled reads show their outcome in place; reads never verified are dropped", async ({ page }) => {
  await serve(page);
  await openActivity(page);
  await head(page, 0).click();
  const rows = page.locator("#log .act.sub");
  await expect(rows.locator(".dot.ok")).toHaveCount(1);
  await expect(rows.locator(".dot.warn")).toHaveCount(1);
  await expect(rows.locator(".dot.bad")).toHaveCount(1);
  await expect(rows.locator("a[href^='https://ember-energy.org/']")).toHaveCount(1);
  await expect(rows.locator("a[href='https://blocked.example.com/x']")).toHaveCount(0);
  // No second row for how a read went.
  await expect(page.locator("#log")).not.toContainText("ok ember-energy.org");
  // Topic 2's read was in flight when it finished: it will never be verified.
  await page.keyboard.press("1");
  await page.keyboard.press("2");
  await expect(page.locator("#log")).not.toContainText("example.net");
});

test("[read-rows] a read of an address with no host is text, never a link", async ({ page }) => {
  const at = run.findLast(e => e.sub_id === run.find(e => e.type === "read").sub_id);
  const e = { time: at.time, sub_id: at.sub_id, url: "http:///go/v1/abc", domain: "http:" };
  await serve(page, before(x => x.type === "verify"), [{ ...e, type: "read" }, { ...e, type: "verify", status: "degraded" }]);
  await openActivity(page);
  await head(page, 0).click();
  await expect(page.locator("#log .act.sub .dot.warn")).toHaveCount(1);
  await expect(page.locator("#log a[href*='go/v1']")).toHaveCount(0);
  await expect(page.locator("#log")).not.toContainText("go/v1");
});

test("[read-rows] a page fetched past the budget says how its fetch went, as text, not as a source", async ({ page }) => {
  const at = before(e => e.type === "verify"), time = run[at - 1].time;
  const url = "https://spare.example.com/paper";
  await serve(page, at, [
    { type: "read", time, phase: "Research", url, domain: "spare.example.com", sub_id: "1", line: "read spare.example.com" },
    { type: "verify", time, phase: "Research", url, status: "unused", code: "403", sub_id: "1",
      line: "~ spare.example.com unverified (403) · not used: budget full" },
  ]);
  await openActivity(page);
  await head(page, 0).click();
  const row = page.locator("#log .act.sub", { hasText: "spare.example.com unverified (403) · not used: budget full" });
  await expect(row).toHaveCount(1);
  await expect(row.locator(".dot, .spin, a")).toHaveCount(0);
});

test("[row-styles] rows are told apart by kind: phase, error, search, the run's notes", async ({ page }) => {
  await serve(page);
  await openActivity(page);
  await expect(page.locator("#log .x .cy", { hasText: "▸" }).first()).toBeVisible();
  await expect(page.locator("#log b", { hasText: "Planning research scope" })).toBeVisible();
  await head(page, 0).click();
  await head(page, 1).click();
  await expect(page.locator("#log .x .rd", { hasText: "!" })).toHaveCount(1);
  await expect(page.locator("#log .x .dim", { hasText: "search" }).first()).toBeVisible();
  await expect(page.locator("#log .x .dim", { hasText: "searxng: 8 results" })).toBeVisible();
  // A citation has no row of its own.
  await expect(page.locator("#log")).not.toContainText("European Electricity Review 2025");
});

test("[tree-lines] a tree row follows its topic's searches and reads, and its errors", async ({ page }) => {
  await serve(page, before(e => e.type === "read"));
  await expect(page.locator("#agents .agent").nth(0).locator(".ln")).toHaveText("Searching: Ember 2024 EU wind solar share");
});

test("[tree-lines] an error on a topic puts its detail on the topic's row", async ({ page }) => {
  await serve(page, before(e => e.type === "token"));
  await expect(page.locator("#agents .agent").nth(1).locator(".ln")).toHaveText("search failed: rate-limited");
});

test("[tree-lines] streamed URL-suggestion progress updates the topic row without flooding the tail, and Research thinking stays separated by sub_id", async ({ page }) => {
  const cut = before(e => e.type === "read");
  const t = run[cut - 1].time;
  await serve(page, cut, [
    { type: "subagent", phase: "Research", sub_id: "1", sub_name: "Wind and solar share", line: "suggesting URLs — thinking · 0:15", time: t },
    { type: "thinking", phase: "Research", sub_id: "1", part: "Wind and solar share", status: "start", detail: "First A. ", time: t },
    { type: "thinking", phase: "Research", sub_id: "2", part: "Wind and solar share", status: "start", detail: "Second A. ", time: t },
    { type: "thinking", phase: "Research", sub_id: "1", part: "Wind and solar share", detail: "First B.", time: t },
    { type: "thinking", phase: "Research", sub_id: "2", part: "Wind and solar share", detail: "Second B.", time: t },
  ]);
  await expect(page.locator("#agents .agent").nth(0).locator(".ln")).toHaveText("suggesting URLs — thinking · 0:15");
  await expect(page.locator("#status")).toBeHidden();
  await page.keyboard.press("a");
  await expect(page.locator("#log")).not.toContainText("suggesting URLs");
  // Interleaved chunks from same-name topics stay in their own sections.
  await expect(page.locator("#thought-log .thought-head").filter({ hasText: "Research · Wind and solar share" })).toHaveCount(2);
  await expect(page.locator("#thought-log .thought-text").nth(1)).toHaveText("First A. First B.");
  await expect(page.locator("#thought-log .thought-text").nth(2)).toHaveText("Second A. Second B.");
  await page.locator("#stepper button.step", { hasText: "Research" }).click();
  await expect(page.locator("#pv-body .reason").nth(0)).toHaveText("First A. First B.");
  await expect(page.locator("#pv-body .reason").nth(1)).toHaveText("Second A. Second B.");
});

test("[phase-nav] reached phases on the strip open their view; Esc and the open phase go back", async ({ page }) => {
  await serve(page, before(e => e.type === "phase" && e.phase === "Analyze"));
  await expect(page.locator("#stepper button.step")).toHaveText(["✓ Plan", "▸ Research"]);
  await expect(page.locator("#stepper span.step", { hasText: "Analyze" })).toBeVisible();
  await page.locator("#stepper button.step", { hasText: "Plan" }).click();
  await expect(page.locator("#phase-view")).toBeVisible();
  await expect(page.locator("#agents")).toBeHidden();
  await expect(page.locator("#stepper button.step.open")).toHaveText("✓ Plan");
  await page.keyboard.press("Escape");
  await expect(page.locator("#phase-view")).toBeHidden();
  await expect(page.locator("#agents")).toBeVisible();
  await page.locator("#stepper button.step", { hasText: "Research" }).click();
  await page.locator("#stepper button.step", { hasText: "Research" }).click();
  await expect(page.locator("#phase-view")).toBeHidden();
});

test("[phase-views] the plan view lists each sub-topic, its search and terms, and when the phase ran", async ({ page }) => {
  await serve(page);
  await page.locator("#stepper button.step", { hasText: "Plan" }).click();
  await expect(page.locator("#pv-title")).toContainText("Plan");
  await expect(page.locator("#pv-title")).toContainText("started 0:01 · took 0:04");
  const body = page.locator("#pv-body");
  await expect(body).toContainText("2 sub-topics · multi-part question");
  for (const [i, t] of plan.sub_topics.entries()) {
    await expect(body.locator(".hn", { hasText: "#" + (i + 1) })).toBeVisible();
    await expect(body).toContainText(t.name);
    await expect(body).toContainText(t.query);
    await expect(body).toContainText(t.terms.join(" · "));
  }
  await expect(body).toContainText("reasoning");
});

test("[phase-views] the research view lists every topic with its sources and rows; later phases their reasoning", async ({ page }) => {
  await serve(page);
  await page.locator("#stepper button.step", { hasText: "Research" }).click();
  const body = page.locator("#pv-body");
  await expect(body).toContainText("Wind and solar share");
  await expect(body).toContainText("2 sources");
  await expect(body).toContainText("Gas share 2024");
  await page.locator("#stepper button.step", { hasText: "Fact-Check" }).click();
  await expect(page.locator("#pv-title")).toContainText("took 0:10");
  await expect(body).toContainText("claims 1-2");
  await expect(body).toContainText("Claim three needs the gas page.");
});

test("[activity-toggle] the tail starts hidden and a toggles it", async ({ page }) => {
  await serve(page);
  await expect(page.locator("#log")).toBeHidden();
  await page.keyboard.press("a");
  await expect(page.locator("#log")).toBeVisible();
  await page.keyboard.press("a");
  await expect(page.locator("#log")).toBeHidden();
});

test("[source-split] the total names the follow-up round's share", async ({ page }) => {
  await serve(page);
  await expect(page.locator("#n-sources")).toHaveText("3");
  await expect(page.locator("#n-split")).toHaveText(" (2 planned + 1 follow-up)");
});

test("[source-split] the total names the revisited pages' share", async ({ page }) => {
  const last = run[run.length - 1];
  await serve(page, run.length, [{ type: "citation", time: last.time, sources: 4, source_url: "https://ice.example/a", url: "https://ice.example/a", line: "revisited" }]);
  await expect(page.locator("#n-split")).toHaveText(" (1 revisited + 2 planned + 1 follow-up)");
});

test("[conflict-searches] the searches for contradicted claims have a divider and a share of their own", async ({ page }) => {
  const last = run[run.length - 1], at = { time: last.time, phase: "Fact-Check", sub_id: "x1" };
  await serve(page, run.length - 1, [
    { type: "subagent", ...at, sub_name: "Rated capacity", sub_state: "running", line: "starting" },
    { type: "citation", ...at, sources: 4, source_url: "https://maker.example/a", url: "https://maker.example/a" },
  ]);
  await expect(page.locator("#agents .divider")).toHaveText(["follow-up searches for the analysis's open questions", "searches to settle contradictions"]);
  await expect(page.locator("#agents > *").last()).toContainText("Rated capacity");
  await expect(page.locator("#agents > *").nth(-2)).toHaveClass(/divider/);
  await expect(page.locator("#n-split")).toHaveText(/ \+ 1 follow-up \+ 1 conflict\)$/);
});

test("[status-row] the status row stays out of the research", async ({ page }) => {
  await serve(page, before(e => e.type === "token"));
  await expect(page.locator("#status")).toBeHidden();
});

test("[status-row] the clarifying check and the planning show the model's progress before they finish", async ({ page }) => {
  await serve(page, 1);
  for (const [step, label, counted] of [
    [{ clarify_only: true }, "checking the question", "1 question so far"],
    [{ plan_only: true }, "planning", "3 sub-topics so far"],
  ]) {
    const send = e => page.evaluate(e => handle({ time: new Date(Date.now() + 5000).toISOString(), phase: "Plan", ...e }), e);
    await send({ type: "start", question, ...step });
    for (const now of ["waiting for the model to start (2s)", "thinking · 0:12", counted + " · 0:14"]) {
      await send({ type: "info", transient: true, detail: label + " — " + now });
      await expect(page.locator("#status")).toBeVisible();
      await expect(page.locator("#status-now")).toHaveText(label + " — " + now);
    }
    await send({ type: "thinking", status: "start", detail: "Weighing " + label });
    await expect(page.locator("#thought-log")).toContainText("Weighing " + label);
  }
});

// The calls' events, after the fact-check starts; times are in the recorded
// run's clock, which serve moves.
const factCheck = run.findIndex(e => e.type === "phase" && e.phase === "Fact-Check");
const callEvents = states => states.map(([part, call]) => ({ type: "call", phase: "Fact-Check", part, call, time: run[factCheck].time }));

test("[fact-check-calls] each parallel call has a row that stays put, and the status is the phase's", async ({ page }) => {
  await serve(page, factCheck + 1, [
    ...callEvents([
      ["claims c1-c6", { state: "waiting", attempt: 1, asked: 6 }],
      ["claims c7-c13", { state: "waiting", attempt: 1, asked: 7 }],
      ["recommendations r1-r2, conclusion k1", { state: "waiting", attempt: 1, asked: 3 }],
      ["conclusions k2-k4", { state: "waiting", attempt: 1, asked: 3 }],
      ["conclusions k2-k4", { state: "done", judged: 3, asked: 3 }],
      ["claims c7-c13", { state: "writing", attempt: 1, judged: 3, asked: 7 }],
      ["claims c1-c6", { state: "waiting", attempt: 2, attempts: 3, asked: 6, seconds: 600 }],
      ["recommendations r1-r2, conclusion k1", { state: "failed", asked: 3 }],
    ]),
    { type: "info", transient: true, phase: "Fact-Check", detail: "fact-checking claims c7-c13 — 3 judged · 1:38", time: run[factCheck].time },
  ]);
  await expect(page.locator("#calls .nm")).toHaveText(["claims c1-c6", "claims c7-c13", "recommendations r1-r2, conclusion k1", "conclusions k2-k4"]);
  await expect(page.locator("#calls .mk")).toHaveText(["○", "●", "✗", "✓"]);
  await expect(page.locator("#calls .st")).toHaveText([/^attempt 2 · waiting (9|10):\d\d$/, "~3 of 7 judged", "failed, not checked", "3 of 3 judged"]);
  await expect(page.locator("#status-now")).toHaveText(run[factCheck].detail);
  // A phase's view is shown in place of the run.
  await page.locator("#stepper button.step", { hasText: "Plan" }).click();
  await expect(page.locator("#calls")).toBeHidden();
  await page.keyboard.press("Escape");
  await expect(page.locator("#calls")).toBeVisible();
});

test("[fact-check-calls] the rows go when the revision starts, and a run without them keeps its status", async ({ page }) => {
  const revising = { type: "phase", phase: "Fact-Check", detail: "Revising 2 statements the check did not approve", time: run[factCheck].time };
  const line = { type: "info", transient: true, phase: "Fact-Check", detail: "analyzing — thinking · 0:03", time: run[factCheck].time };
  await serve(page, factCheck + 1, [...callEvents([["claims c1-c6", { state: "waiting", attempt: 1, asked: 6 }]]), revising, line]);
  await expect(page.locator("#calls")).toBeHidden();
  await expect(page.locator("#status-now")).toHaveText(line.detail);
});

// throttleEvent is a change of the run's limits as drsh sends it: the line
// is drsh's (agent.Throttle.Text), which the page shows as it is.
const throttleEvent = (resource, from, to, reason, detail) =>
  ({ type: "throttle", phase: "Fact-Check", detail, throttle: { resource, from, to, reason }, time: run[factCheck].time });

test("[throttle] each resource's latest limit stays under the tree, model calls first, and is a row of its phase", async ({ page }) => {
  await serve(page, factCheck + 1, [
    throttleEvent("search", 3, 2, "saved", "searches: 2 at once (rate-limited 3 h ago)"),
    throttleEvent("model", 8, 6, "rate-limited", "model calls: 6 at once, down from 8 (rate-limited; pausing 2s)"),
    throttleEvent("model", 6, 4, "rate-limited", "model calls: 4 at once, down from 6 (rate-limited; pausing 2s)"),
  ]);
  await expect(page.locator("#throttles .throttle")).toHaveText([
    "⇣ model calls: 4 at once, down from 6 (rate-limited; pausing 2s)",
    "⇣ searches: 2 at once (rate-limited 3 h ago)",
  ]);
  await page.locator("#activity > summary").click();
  await expect(page.locator("#log")).toContainText("model calls: 6 at once, down from 8");
});

test("[throttle] a paper API's pause is a line of its own", async ({ page }) => {
  const limit = throttleEvent("papers", 1, 1, "rate-limited", "arxiv requests: 1 at once (rate-limited; pausing 10s)");
  limit.throttle.engine = "arxiv";
  await serve(page, factCheck + 1, [limit]);
  await expect(page.locator("#throttles .throttle")).toHaveText(["⇣ " + limit.detail]);
});

test("[throttle] after a switch of search engine the limit line names the engine it is about", async ({ page }) => {
  const limit = throttleEvent("search", 3, 2, "rate-limited", "searxng searches: 2 at once, down from 3 (rate-limited; pausing 1m)");
  limit.throttle.engine = "searxng";
  await serve(page, factCheck + 1, [limit,
    { type: "info", phase: "Fact-Check", detail: "searxng rate-limited · searching with degoog", time: run[factCheck].time }]);
  await expect(page.locator("#throttles .throttle")).toHaveText(["⇣ " + limit.detail]);
});

test("[search-switch] a switch of search engine while planning is a row of the plan step's activity, once", async ({ page }) => {
  const line = "searxng rate-limited · searching with degoog";
  await serve(page, 1);
  await page.evaluate(({ question, line }) => {
    const at = new Date(Date.now() + 5000).toISOString();
    handle({ type: "start", time: at, question, plan_only: true });
    handle({ type: "info", time: at, phase: "Plan", detail: line });
    // The planner's status replaces the row above the tail, not the tail's.
    handle({ type: "info", time: at, phase: "Plan", transient: true, detail: "planning — thinking · 0:12" });
  }, { question, line });
  await page.locator("#activity > summary").click();
  await expect(page.locator("#log .act", { hasText: line })).toHaveCount(1);
});

test("[search-switch] a switch in the research is a row of its topic, as is the return", async ({ page }) => {
  const topic = run.find(e => e.type === "subagent" && e.sub_id), time = run[factCheck].time;
  const said = detail => ({ type: "info", phase: "Research", time, detail, sub_id: topic.sub_id, sub_name: topic.sub_name });
  await serve(page, factCheck, [said("searxng rate-limited · searching with degoog"), said("searxng answers again · searching with it")]);
  await page.keyboard.press("a");
  await page.keyboard.press("1");
  for (const line of ["searching with degoog", "answers again"]) await expect(page.locator("#log .act", { hasText: line })).toHaveCount(1);
});

test("[throttle] a run with no throttle event shows no limit line", async ({ page }) => {
  await serve(page);
  await expect(page.locator("#throttles")).toBeHidden();
});

test("[throttle] the plan's concurrency survives the review into the run", async ({ page }) => {
  const launched = [];
  await serve(page, 1);
  await page.route("**/api/plan", route => route.fulfill({ json: { ...plan, ...route.request().postDataJSON().plan, ...planSettings } }));
  await page.route("**/api/run", route => { launched.push(route.request().postDataJSON()); return route.fulfill({ status: 202, body: "" }); });
  await review(page, { ...plan, concurrency: 1 }, {});
  await page.locator("#start").click();
  await expect.poll(() => launched.length).toBe(1);
  expect(launched[0].plan.concurrency).toBe(1);
});

test("[throttle] a brief switched to instant launches its plan at the instant's concurrency", async ({ page }) => {
  // Kept from before the switch, the brief's 3 went to the run with an
  // instant plan, whose domain checks then searched at 3.
  const launched = [];
  await serve(page, 1);
  await page.route("**/api/plan", route => {
    const body = route.request().postDataJSON();
    const instant = body.key === "mode" && body.value === "instant";
    route.fulfill({ json: { ...plan, ...body.plan, ...planSettings,
      ...(instant ? { instant: true, concurrency: 1, depth: { key: "instant" }, sub_topics: [{ id: "1", name: question, query: question }] } : {}) } });
  });
  await page.route("**/api/run", route => { launched.push(route.request().postDataJSON()); return route.fulfill({ status: 202, body: "" }); });
  await review(page, { ...plan, concurrency: 3 }, {});
  await page.evaluate(() => refreshPlan("mode", "instant"));
  await page.locator("#start").click();
  await expect.poll(() => launched.length).toBe(1);
  expect(launched[0].plan.instant).toBe(true);
  expect(launched[0].plan.concurrency).toBe(1);
});

test("[counts] counts and times read as the terminal's", async ({ page }) => {
  await serve(page);
  await expect(page.locator("#n-tokens")).toHaveText("1.2M");
  expect(await page.evaluate(() => [clock(3723000), clock(65000), fmtNum(12345), fmtNum(999)])).toEqual(["1:02:03", "1:05", "12.3k", "999"]);
});

test("[counts] an estimated cost reads as the terminal's, beside the tokens", async ({ page }) => {
  await serve(page);
  expect(await page.evaluate(() => [fmtCost(0), fmtCost(undefined), fmtCost(0.004), fmtCost(0.1372), fmtCost(12.5)]))
    .toEqual(["", "", "<$0.01", "~$0.14", "~$12.50"]);
  // The recorded run's model had no known price: no figure, never $0.00.
  await expect(page.locator("#n-cost")).toHaveText("");
});

test("[counts] a live run's cost follows its token events", async ({ page }) => {
  await serve(page, before(e => e.type === "report"), [{ type: "token", tokens: 42300, cost_usd: 0.1372, time: run[0].time }]);
  await expect(page.locator("#n-tokens")).toHaveText("42.3k");
  await expect(page.locator("#n-cost")).toHaveText(" · ~$0.14");
});

test("[counts] a saved run shows its cost, and one with no price none", async ({ page }) => {
  await openSaved(page, { tokens: 42300, cost_usd: 0.1372 });
  await expect(page.locator("#n-cost")).toHaveText(" · ~$0.14");
  await page.unrouteAll({ behavior: "ignoreErrors" });
  await openSaved(page, { tokens: 42300 });
  await expect(page.locator("#n-cost")).toHaveText("");
});

test("[counts] a cost with paid searches says their part, as the terminal's", async ({ page }) => {
  await serve(page, before(e => e.type === "report"), [{ type: "token", tokens: 42300, cost_usd: 0.21, search_cost_usd: 0.07, time: run[0].time }]);
  await expect(page.locator("#n-cost")).toHaveText(" · ~$0.21 (search ~$0.07)");
  expect(await page.evaluate(() => [fmtCosts(0, 0), fmtCosts(0.21, 0), fmtCosts(0.21, 0.004), fmtCosts(0.1 + 0.2, 0.3)]))
    .toEqual(["", "~$0.21", "~$0.21 (search <$0.01)", "~$0.30 (search only)"]);
  await page.unrouteAll({ behavior: "ignoreErrors" });
  await openSaved(page, { tokens: 42300, cost_usd: 0.07, search_cost_usd: 0.07 });
  await expect(page.locator("#n-cost")).toHaveText(" · ~$0.07 (search only)");
});

test("[counts] a reviewed plan's run starts from the planning's spend, before any model answers", async ({ page }) => {
  // Start research resets the counters; the run's first event gives them
  // back the planning's tokens and cost, which a run stopped at its cap
  // before another answer would otherwise never show.
  const launched = [];
  await serveReview(page, launched);
  await page.locator("#start").click();
  await expect.poll(() => launched.length).toBe(1);
  await page.evaluate(() => {
    const at = new Date(Date.now() + 6000).toISOString();
    handle({ type: "start", time: at });
    handle({ type: "token", time: at, tokens: 1550, cost_usd: 0.75 });
  });
  await expect(page.locator("#n-tokens")).toHaveText("1.6k");
  await expect(page.locator("#n-cost")).toHaveText(" · ~$0.75");
});

// openSetup opens the start screen on a setup /api/info answers with.
async function openSetup(page, info) {
  await page.route("**/*", route => {
    const u = new URL(route.request().url());
    if (u.host !== "drsh.test") return route.abort();
    if (u.pathname.startsWith("/static/")) return route.fulfill(staticFile(u.pathname));
    switch (u.pathname) {
    case "/": return route.fulfill({ contentType: "text/html", body: pageHTML });
    case "/api/info": return route.fulfill({ json: { model: "m", line: "m (example.test)", search: "searxng", pages: "built-in", ...info } });
    case "/api/runs": return route.fulfill({ json: [] });
    }
    return route.fulfill({ status: 404, body: "" });
  });
  await page.goto("http://drsh.test/");
  await expect(page.locator("#setup-model .v")).toHaveText(info.model || "m");
}

test("[cost-note] a cost cap the model cannot be held to is said beside it", async ({ page }) => {
  const note = "max_cost_usd is set, but this model's price is unknown: only max_tokens can stop the run";
  await openSetup(page, { cost_note: note });
  await expect(page.locator("#home .cost-note")).toBeVisible();
  await expect(page.locator("#home .cost-note")).toHaveText("! " + note);
});

test("[cost-note] OpenCode Go explains the conditional cap on setup and in the live run", async ({ page }) => {
  const note = "max_cost_usd counts OpenCode Go's reported balance charges. Calls without billing fields have unknown cost";
  await openSetup(page, { cost_note: note });
  await expect(page.locator("#home .cost-note")).toBeVisible();
  await expect(page.locator("#home .cost-note")).toHaveText("! " + note);
  await serve(page, before(e => e.type === "report"), [{ type: "info", phase: "Plan", code: "unpriced-cap", detail: note, time: run[0].time }]);
  await expect(page.locator("#throttles .cost-cap")).toHaveText("! " + note);
});

test("[cost-note] a backup the cap does not count is named in full on a phone's setup and in the live run", async ({ page }) => {
  const note = "max_cost_usd counts the main model's calls, but not those a backup with no known price answers (ollama, nvidia): max_tokens counts both";
  await page.setViewportSize({ width: 320, height: 800 });
  await openSetup(page, { cost_note: note });
  await expect(page.locator("#home .cost-note")).toBeVisible();
  await expect(page.locator("#home .cost-note")).toHaveText("! " + note);
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(320);
  await serve(page, before(e => e.type === "report"), [{ type: "info", phase: "Plan", code: "unpriced-cap", detail: note, time: run[0].time }]);
  await expect(page.locator("#throttles .cost-cap")).toHaveText("! " + note);
});

test("[cost-note] a live run keeps the notice above the limit lines, and the next run starts without it", async ({ page }) => {
  const note = "max_cost_usd is set, but this model's price is unknown: only max_tokens can stop the run";
  await serve(page, before(e => e.type === "report"), [{ type: "info", phase: "Plan", code: "unpriced-cap", detail: note, time: run[0].time }]);
  await expect(page.locator("#throttles .cost-cap")).toHaveText("! " + note);
  await page.evaluate(() => reset());
  await expect(page.locator("#throttles .cost-cap")).toHaveCount(0);
});

test("[cost-note] a setup with no such cap shows nothing", async ({ page }) => {
  await openSetup(page, {});
  await expect(page.locator("#home .cost-note")).toBeHidden();
});

test("[cost-note] a dollar cap typed for an unpriced model is warned of at once", async ({ page }) => {
  const note = "max_cost_usd is set, but this model's price is unknown: only max_tokens can stop the run";
  await openSetup(page, { cost_cap_note: note });
  await expect(page.locator("#home .cost-note")).toBeHidden();
  await page.locator("#more").click();
  await page.locator("#max-cost-usd").fill("0.5");
  await expect(page.locator("#home .cost-note")).toHaveText("! " + note);
  await expect(page.locator("#home .cost-note")).toBeVisible();
  await page.locator("#max-cost-usd").fill("0");
  await expect(page.locator("#home .cost-note")).toBeHidden();
});

// The warning was a header chip: cut to "cost cap" at these widths, and its
// reason a tooltip no touch or key could open.
for (const width of [320, 360, 390, 430]) {
  test("[cost-note] the reason reads in full at " + width + "px where a paid call is launched, and the header stays whole", async ({ page }) => {
    const note = "max_cost_usd is set, but this model's price is unknown: only max_tokens can stop the run";
    await page.setViewportSize({ width, height: 800 });
    await openSetup(page, { model: "openrouter/a-long-model-name", cost_cap_note: note });
    // header checks that nothing in the bar overlaps or leaves the screen.
    const header = async () => {
      const boxes = await page.locator(".topbar-inner > *").evaluateAll(ns => ns.filter(n => n.offsetWidth && !n.classList.contains("spacer"))
        .map(n => { const r = n.getBoundingClientRect(); return { id: n.id || n.className, left: r.left, right: r.right }; }));
      boxes.forEach((b, i) => { if (i) expect(b.left, b.id).toBeGreaterThanOrEqual(boxes[i - 1].right); });
      expect(boxes.at(-1).right).toBeLessThanOrEqual(width);
      expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width);
    };
    // whole checks that the screen's note is all there.
    const whole = async screen => {
      const p = page.locator(screen + " .cost-note");
      await expect(p).toBeVisible();
      await expect(p).toHaveText("! " + note);
      await page.screenshot({ path: "test-results/cost-" + screen.slice(1) + "-" + width + ".png" });
      const cut = await p.evaluate(n => {
        const text = document.createRange(); text.selectNodeContents(n);
        const t = text.getBoundingClientRect(), b = n.getBoundingClientRect();
        return t.left < b.left || t.right > b.right + .5 || t.bottom > b.bottom + .5 || n.scrollWidth > n.clientWidth;
      });
      expect(cut).toBe(false);
      await header();
    };
    await page.locator("#more").click();
    await page.locator("#max-cost-usd").fill("0.5");
    await whole("#home");
    // Shut settings keep it.
    await page.locator("#more").click();
    await whole("#home");
    await page.evaluate(() => {
      const at = new Date(Date.now() + 5000).toISOString();
      handle({ type: "start", time: at, clarify_only: true, question: "Why do tides differ?", max_cost_usd: 0.5 });
      handle({ type: "clarify", questions: [{ id: "q1", text: "Which coast?", options: ["east", "west"] }] });
      handle({ type: "done", time: at, status: "complete" });
    });
    await whole("#clarify");
    await review(page, plan, { max_cost_usd: 0.5 });
    await whole("#brief");
    await review(page, plan, {});
    await expect(page.locator("#brief .cost-note")).toBeHidden();
    // The run view is where the header has its "new" button.
    await page.evaluate(() => show("run"));
    await expect(page.locator("#new")).toBeVisible();
    await page.screenshot({ path: "test-results/cost-run-" + width + ".png" });
    await header();
  });
}

// The bar's other parts keep their width, so the model's name was cut to one
// letter beside "new", and to none beside a starting run's "cancel".
for (const width of [320, 360, 390, 430]) {
  test("the header names the model at " + width + "px beside new and cancel, and opens its menu", async ({ page }) => {
    await page.setViewportSize({ width, height: 800 });
    await openSetup(page, { model: "openrouter/a-long-model-name" });
    await page.route("**/api/models", route => route.fulfill({ json: { models: [{ id: "1", model: "openrouter/a-long-model-name", provider: "openrouter", current: true }] } }));
    await expect(page.getByRole("link", { name: "DEEP RESEARCH", exact: true })).toBeVisible();
    const check = async button => {
      await expect(page.locator(button)).toBeVisible();
      const { boxes, shown, room } = await page.evaluate(() => {
        const v = document.querySelector("#setup-model .v");
        const one = document.createElement("span");
        one.textContent = "0"; v.parentNode.append(one);
        const ch = one.getBoundingClientRect().width; one.remove();
        return {
          boxes: [...document.querySelectorAll(".topbar-inner > *")].filter(n => n.offsetWidth && !n.classList.contains("spacer"))
            .map(n => { const r = n.getBoundingClientRect(); return { id: n.id || n.className, left: r.left, right: r.right }; }),
          shown: v.innerText, room: v.getBoundingClientRect().width / ch,
        };
      });
      expect(shown).toBe("a-long-model-name");
      expect(room).toBeGreaterThanOrEqual(8);
      boxes.forEach((b, i) => { if (i) expect(b.left, b.id).toBeGreaterThanOrEqual(boxes[i - 1].right); });
      expect(boxes.at(-1).right).toBeLessThanOrEqual(width);
      expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width);
      await page.screenshot({ path: "test-results/header-" + button.slice(1) + "-" + width + ".png" });
      await page.locator("#setup-model").click();
      await expect(page.locator("#model-panel .model-row .m")).toHaveText("openrouter/a-long-model-name");
      await expect(page.locator("#model-panel .model-row .m")).toBeInViewport();
      await page.locator("#setup-model").click();
      await expect(page.locator("#model-panel")).toBeHidden();
    };
    await page.evaluate(() => show("run"));
    await check("#new");
    await page.evaluate(() => { preparing = "another"; drawState(); });
    await check("#cancel-start");
  });
}

test("the header has the brand and the model's vendor in full past a phone's width", async ({ page }) => {
  const names = () => page.evaluate(() => [document.querySelector(".brand").innerText, document.querySelector("#setup-model .v").innerText]);
  await page.setViewportSize({ width: 481, height: 800 });
  await openSetup(page, { model: "openrouter/a-long-model-name" });
  expect(await names()).toEqual(["DEEP RESEARCH", "openrouter/a-long-model-name"]);
  await page.setViewportSize({ width: 480, height: 800 });
  expect(await names()).toEqual(["DR", "a-long-model-name"]);
});

test("[cost-note] a typed cap's warning goes once the model has a price", async ({ page }) => {
  const note = "max_cost_usd is set, but this model's price is unknown: only max_tokens can stop the run";
  await openSetup(page, { cost_cap_note: note });
  await page.locator("#more").click();
  await page.locator("#max-cost-usd").fill("0.5");
  await expect(page.locator("#home .cost-note")).toBeVisible();
  await page.route("**/api/info", route => route.fulfill({ json: { model: "priced", search: "searxng", pages: "built-in" } }));
  await page.evaluate(() => loadSetup());
  await expect(page.locator("#setup-model .v")).toHaveText("priced");
  await expect(page.locator("#max-cost-usd")).toHaveValue("0.5");
  await expect(page.locator("#home .cost-note")).toBeHidden();
});

test("[spending-caps] the caps in force are named by the settings button, and one typed wins", async ({ page }) => {
  await openSetup(page, { max_tokens: 40000, max_cost_usd: 0.5 });
  await expect(page.locator("#changed")).toHaveText("max tokens 40000 · max cost $0.50");
  await page.locator("#more").click();
  await expect(page.locator("#max-tokens")).toHaveAttribute("placeholder", "40000");
  await expect(page.locator("#max-cost-usd")).toHaveAttribute("placeholder", "$0.50");
  await page.locator("#max-cost-usd").fill("$0.125");
  await expect(page.locator("#changed")).toHaveText("max tokens 40000 · max cost $0.125");
});

test("[spending-caps] with none in force nothing is named", async ({ page }) => {
  await openSetup(page, { max_tokens: 0, max_cost_usd: 0 });
  await expect(page.locator("#changed")).toHaveText("");
  await expect(page.locator("#max-tokens")).toHaveAttribute("placeholder", "no cap");
});

test("[report-title] the run is headed by its title, the question under it", async ({ page }) => {
  await serve(page);
  await expect(page.locator("#question")).toHaveText(plan.title);
  await expect(page.locator("#question-sub")).toHaveText(question);
});

test("[report-title] a run with no title is headed by its question alone", async ({ page }) => {
  await serve(page, before(e => e.type === "plan"));
  await expect(page.locator("#question")).toHaveText(question);
  await expect(page.locator("#question-sub")).toBeHidden();
});

// openSaved opens a saved run on its own page; revision is what the server
// says of the report in effect.
async function openSaved(page, saved, revision = {}) {
  await page.route("**/*", route => {
    const u = new URL(route.request().url());
    if (u.host !== "drsh.test") return route.abort();
    if (u.pathname.startsWith("/static/")) return route.fulfill(staticFile(u.pathname));
    switch (u.pathname) {
    case "/": return route.fulfill({ contentType: "text/html", body: pageHTML });
    case "/api/info": return route.fulfill({ json: {} });
    case "/api/runs": return route.fulfill({ json: [] });
    case "/api/revision/ice.json": return route.fulfill({ json: { html: "<p>Ice floats.</p>", ...revision } });
    case "/reports/ice.json": return route.fulfill({ json: { version: "1", question: "Why does ice float?",
      timestamp: "2026-01-01T00:00:00Z", report: "Ice floats.", citations: [], ...saved } });
    }
    return route.fulfill({ status: 404, body: "" });
  });
  await page.goto("http://drsh.test/?run=ice.json");
  await expect(page.locator("#question")).toHaveText("Why does ice float?");
  await expect(page.locator("#report")).toContainText("Ice floats.");
}
const claimsOf = (...statuses) => ({ analysis: { claims: statuses.map((status, i) => ({ id: "c" + (i + 1), claim: "Claim " + i, status })) } });

test("[fact-check-counts] a saved run's header counts its claims in the Audit's words, once", async ({ page }) => {
  await openSaved(page, claimsOf("insufficient", "supported", "contradicted", "partial", "supported", "disputed", "unsourced", undefined));
  await expect(page.locator("#fact-check")).toHaveText("fact-check: 2 supported · 1 partly supported · 1 sources disagree · " +
    "1 contradicted by sources · 1 not enough evidence · 1 no retrieved source · 1 not checked");
  await expect(page.locator("#report")).not.toContainText("supported");
});

test("[pdf-pages] a saved run's header says its PDF's pages and the target it was written to", async ({ page }) => {
  await openSaved(page, { pdf_pages: 8, report_spec: { pages: 10 } });
  await expect(page.locator("#pdf-pages")).toHaveText("pdf: 8 pages, about 10 asked");
});

test("[pdf-pages] a report the provider cut off says so, the one reason it knows", async ({ page }) => {
  await openSaved(page, { pdf_pages: 1, report_cut_off: true });
  await expect(page.locator("#pdf-pages")).toHaveText("pdf: 1 page · the report was cut off at the model's output limit");
});

test("[pdf-pages] images that moved the PDF off its target are named, whichever way", async ({ page }) => {
  const image = { file: "ice.assets/a.png", caption: "Ice", artist: "Example author", license: "CC0" };
  await openSaved(page, { pdf_pages: 6, report_spec: { pages: 5 }, images: { approved: [image], planned: 1 } });
  await expect(page.locator("#pdf-pages")).toHaveText("pdf: 6 pages, about 5 asked · images take part of the pages asked");
  await page.unrouteAll();
  await openSaved(page, { pdf_pages: 3, report_spec: { pages: 5 }, images: { approved: [image], planned: 3 } });
  await expect(page.locator("#pdf-pages")).toHaveText("pdf: 3 pages, about 5 asked · room was kept for 3 images, 1 used");
});

test("[pdf-pages] a run saved before the count was kept, and an edited report, show none", async ({ page }) => {
  await openSaved(page, {});
  await expect(page.locator("#pdf-pages")).toBeHidden();
  await page.unrouteAll();
  await openSaved(page, { pdf_pages: 8 }, { revision: 1 });
  await expect(page.locator("#revised")).toBeVisible();
  await expect(page.locator("#pdf-pages")).toBeHidden();
});

test("[pdf-pages] a run that just finished shows them, and the next run starts without", async ({ page }) => {
  await serve(page, run.length - 1);
  await page.route("**/reports/ice.json", route => route.fulfill({ json: { version: "1", question, timestamp: "2026-01-01T00:00:00Z",
    report: "Ice floats.", citations: [], pdf_pages: 6, report_spec: { pages: 5 } } }));
  await expect(page.locator("#pdf-pages")).toBeHidden();
  await page.evaluate(() => handle({ type: "done", time: new Date(Date.now() + 5000).toISOString(), status: "complete", artifacts: ["reports/ice.json"] }));
  await expect(page.locator("#pdf-pages")).toHaveText("pdf: 6 pages, about 5 asked");
  await page.evaluate(() => handle({ type: "start", time: new Date(Date.now() + 6000).toISOString(), question: "Next?" }));
  await expect(page.locator("#pdf-pages")).toBeHidden();
});

test("[fact-check-counts] an instant run, which states no claims, shows none", async ({ page }) => {
  await openSaved(page, { instant: true, depth: "instant" });
  await expect(page.locator("#mode-label")).toHaveText("instant");
  await expect(page.locator("#fact-check")).toBeHidden();
});

test("[fact-check-counts] a run that just finished shows them, and the next run starts without", async ({ page }) => {
  await serve(page, run.length - 1);
  await page.route("**/reports/ice.json", route => route.fulfill({ json: { version: "1", question, timestamp: "2026-01-01T00:00:00Z",
    report: "Ice floats.", citations: [], ...claimsOf("supported", "contradicted") } }));
  await expect(page.locator("#fact-check")).toBeHidden();
  await page.evaluate(() => handle({ type: "done", time: new Date(Date.now() + 5000).toISOString(), status: "complete", artifacts: ["reports/ice.json"] }));
  await expect(page.locator("#fact-check")).toHaveText("fact-check: 1 supported · 1 contradicted by sources");
  await page.evaluate(() => handle({ type: "start", time: new Date(Date.now() + 6000).toISOString(), question: "Next?" }));
  await expect(page.locator("#fact-check")).toBeHidden();
});

test("[fact-check-counts] a finished run's report that loads late leaves the next run's header alone", async ({ page }) => {
  await serve(page, run.length - 1);
  let answer, asked;
  const wanted = new Promise(r => { asked = r; }), held = new Promise(r => { answer = r; });
  await page.route("**/reports/ice.json", async route => {
    asked(); await held;
    return route.fulfill({ json: { version: "1", question, timestamp: "2026-01-01T00:00:00Z",
      report: "Ice floats.", citations: [], ...claimsOf("supported", "contradicted") } });
  });
  await page.evaluate(() => handle({ type: "done", time: new Date(Date.now() + 5000).toISOString(), status: "complete", artifacts: ["reports/ice.json"] }));
  await wanted;
  await page.evaluate(() => handle({ type: "start", time: new Date(Date.now() + 6000).toISOString(), question: "Next?" }));
  const loaded = page.waitForResponse("**/reports/ice.json");
  answer();
  await loaded;
  await page.waitForTimeout(300);
  await expect(page.locator("#question")).toHaveText("Next?");
  await expect(page.locator("#fact-check")).toBeHidden();
  await expect(page.locator("#exports")).toBeEmpty();
});

test("[phase-views] the plan view gives the plan's settings as the server reads them", async ({ page }) => {
  await serve(page);
  await page.locator("#stepper button.step", { hasText: "Plan" }).click();
  await expect(page.locator("#pv-body")).toContainText("follow-ups off");
  await expect(page.locator("#pv-body")).toContainText("per sub-agent 3");
});

test("[phase-views] a cancelled run's last phase is not still running", async ({ page }) => {
  const at = before(e => e.type === "phase" && e.phase === "Analyze");
  await serve(page, at + 1, [{ type: "done", time: "2026-01-01T00:00:23Z", status: "cancelled" }]);
  await page.locator("#stepper button.step", { hasText: "Analyze" }).click();
  await expect(page.locator("#pv-title")).toContainText("took 0:03");
});

test("[topic-labels] on a narrow screen the number keeps the name readable", async ({ page }) => {
  await page.setViewportSize({ width: 380, height: 800 });
  await serve(page);
  const box = await page.locator("#agents .agent .nm").first().boundingBox();
  expect(box.width).toBeGreaterThan(120);
});

test("[run-numbers] the past runs number a question's several runs, as /resume does", async ({ page }) => {
  const hash = "0123456789abcdef0123456789abcdef", now = new Date().toISOString();
  // As /api/runs numbers them, over the whole directory; run 1 of the
  // second question is past the listing's cut, and run 2 keeps its number.
  const runs = [
    { name: `why-glaciers-move-${hash}-2.json`, modified: now, number: 2 },
    { name: `why-glaciers-move-${hash}.json`, modified: now, title: "Glacier flow", number: 1 },
    { name: `why-is-the-sea-salty-${hash}-2.json`, modified: now, number: 2 },
    { name: `why-is-ice-slippery-${hash}.json`, modified: now },
    { name: `why-glaciers-move-${hash}.ab12.partial.json`, modified: now, interrupted: true },
  ];
  await page.route("**/*", route => {
    const u = new URL(route.request().url());
    if (u.host !== "drsh.test") return route.abort();
    if (u.pathname.startsWith("/static/")) return route.fulfill(staticFile(u.pathname));
    switch (u.pathname) {
    case "/": return route.fulfill({ contentType: "text/html", body: pageHTML });
    case "/api/info": return route.fulfill({ json: {} });
    case "/api/runs": return route.fulfill({ json: runs });
    case "/api/events": return route.fulfill({ headers: { "Content-Type": "text/event-stream" }, body: "retry: 86400000\n\n" });
    }
    return route.fulfill({ status: 404, body: "" });
  });
  await page.goto("http://drsh.test/");
  const rows = page.locator("#runs li");
  await expect(rows).toHaveCount(4);
  await expect(rows.nth(0).locator(".when")).toHaveText("just now · run 2");
  // A rerun's name, read back for a run with no headline, keeps no hash.
  await expect(rows.nth(0).locator(".t")).toHaveText("Why glaciers move");
  await expect(rows.nth(1).locator(".when")).toHaveText("just now · run 1");
  await expect(rows.nth(2).locator(".when")).toHaveText("just now · run 2");
  await expect(rows.nth(3).locator(".when")).toHaveText("just now");
  // A stopped run is not numbered.
  await expect(page.locator("#stopped li")).toHaveCount(1);
  await expect(page.locator("#stopped li")).not.toContainText("run ");
});

test("[run-quality] the past runs say a finished run's confidence and blocked count, as /resume does", async ({ page }) => {
  const hash = "0123456789abcdef0123456789abcdef", now = new Date().toISOString();
  const runs = [
    { name: `why-glaciers-move-${hash}.json`, modified: now, title: "Glacier flow", confidence: "high", blocked: 2 },
    { name: `why-is-the-sea-salty-${hash}.json`, modified: now, confidence: "medium", blocked: 0 },
    // An instant or older run's .json says neither.
    { name: `why-is-ice-slippery-${hash}.json`, modified: now },
  ];
  await page.route("**/*", route => {
    const u = new URL(route.request().url());
    if (u.host !== "drsh.test") return route.abort();
    if (u.pathname.startsWith("/static/")) return route.fulfill(staticFile(u.pathname));
    switch (u.pathname) {
    case "/": return route.fulfill({ contentType: "text/html", body: pageHTML });
    case "/api/info": return route.fulfill({ json: {} });
    case "/api/runs": return route.fulfill({ json: runs });
    case "/api/events": return route.fulfill({ headers: { "Content-Type": "text/event-stream" }, body: "retry: 86400000\n\n" });
    }
    return route.fulfill({ status: 404, body: "" });
  });
  await page.goto("http://drsh.test/");
  const rows = page.locator("#runs li");
  await expect(rows).toHaveCount(3);
  await expect(rows.nth(0).locator(".when")).toHaveText("just now · high confidence · 2 blocked");
  // A count of 0 says nothing.
  await expect(rows.nth(1).locator(".when")).toHaveText("just now · medium confidence");
  await expect(rows.nth(2).locator(".when")).toHaveText("just now");
});

test("[run-search] the past runs are searched by every word, beyond the 50 listed", async ({ page }) => {
  const hash = "0123456789abcdef0123456789abcdef", now = Date.now();
  // Invented runs, newest first: 60 fillers and, past the cut of 50, the
  // one the search is for. The route answers as /api/runs does: 50 runs
  // without q, and with q the finished runs holding every word, from all.
  const all = [];
  for (let i = 0; i < 60; i++) all.push({ name: `filler-${i}-${hash}.json`, modified: new Date(now - i * 60e3).toISOString(), title: `Filler question ${i}` });
  all.push({ name: `why-do-otters-hold-hands-${hash}.json`, modified: new Date(now - 100 * 3600e3).toISOString(), title: "Otters asleep" });
  let stopped = [{ name: `tidal-locking-${hash}.ab12.partial.json`, modified: new Date(now).toISOString(), interrupted: true }];
  const asked = [];
  await page.route("**/*", route => {
    const u = new URL(route.request().url());
    if (u.host !== "drsh.test") return route.abort();
    if (u.pathname.startsWith("/static/")) return route.fulfill(staticFile(u.pathname));
    switch (u.pathname) {
    case "/": return route.fulfill({ contentType: "text/html", body: pageHTML });
    case "/api/info": return route.fulfill({ json: {} });
    case "/api/runs": {
      const q = u.searchParams.get("q");
      asked.push(q);
      if (!q) return route.fulfill({ json: [...stopped, ...all].slice(0, 50) });
      const words = q.toLowerCase().split(/\s+/).filter(Boolean);
      return route.fulfill({ json: all.filter(r => words.every(w => (r.title + " " + r.name).toLowerCase().includes(w))) });
    }
    case "/api/events": return route.fulfill({ headers: { "Content-Type": "text/event-stream" }, body: "retry: 86400000\n\n" });
    }
    return route.fulfill({ status: 404, body: "" });
  });
  await page.goto("http://drsh.test/");
  const rows = page.locator("#runs li"), box = page.locator("#run-search");
  await expect(rows).toHaveCount(49);
  await expect(page.locator("#runs")).not.toContainText("Otters");

  // "/" from the page, not from the research box, where it is typed.
  await page.locator("#q").press("/");
  await expect(page.locator("#q")).toHaveValue("/");
  await page.locator("#q").fill("");
  await page.locator("#runs").click({ position: { x: 1, y: 1 } });
  await page.keyboard.press("/");
  await expect(box).toBeFocused();
  await expect(box).toHaveValue("");

  await page.keyboard.type("OTTERS hands");
  await expect(rows).toHaveCount(1);
  await expect(rows.first().locator(".t")).toHaveText("Otters asleep");
  expect(asked.at(-1)).toBe("OTTERS hands");
  // A search leaves the interrupted runs' list as it was.
  await expect(page.locator("#stopped li")).toHaveCount(1);

  await box.fill("otters zebras");
  await expect(rows).toHaveCount(1);
  await expect(rows.first()).toHaveText("No runs match “otters zebras”.");

  await box.press("Escape");
  await expect(box).toHaveValue("");
  await expect(rows).toHaveCount(49);
  await box.press("Escape");
  await expect(box).not.toBeFocused();

  // Back on the start screen, the list is the whole one again, with the
  // interrupted runs drawn from it: a checkpoint resumed meanwhile is gone.
  await box.fill("zebras");
  await expect(rows.first()).toHaveText("No runs match \u201czebras\u201d.");
  stopped = [];
  await page.evaluate(() => show("home"));
  await expect(box).toHaveValue("");
  await expect(rows).toHaveCount(50);
  await expect(page.locator("#stopped-wrap")).toBeHidden();

  // Enter before the search is answered waits for it: the top match is the
  // search's, never the list it replaces.
  await box.fill("otters");
  await box.press("Enter");
  await expect(page).toHaveURL(/\?run=why-do-otters-hold-hands-/);
});

test("[run-search] an answer that comes late never shows or opens a search the box no longer says", async ({ page }) => {
  const hash = "0123456789abcdef0123456789abcdef", now = new Date().toISOString();
  const runs = [
    { name: `why-do-otters-hold-hands-${hash}.json`, modified: now, title: "Otters asleep" },
    { name: `lighthouse-lenses-${hash}.json`, modified: now, title: "Lighthouse lenses" },
  ];
  let stopped = [{ name: `tidal-locking-${hash}.ab12.partial.json`, modified: now, interrupted: true }];
  // held keeps an answer back until the test lets it go: the full list
  // first, then each "otters" search and each discard.
  const held = [];
  const hold = () => new Promise(go => held.push(go));
  let holdFull = true;
  await page.route("**/*", async route => {
    const u = new URL(route.request().url());
    if (u.host !== "drsh.test") return route.abort();
    if (u.pathname.startsWith("/static/")) return route.fulfill(staticFile(u.pathname));
    if (route.request().method() === "DELETE") {
      await hold();
      stopped = [];
      return route.fulfill({ status: 204, body: "" });
    }
    switch (u.pathname) {
    case "/": return route.fulfill({ contentType: "text/html", body: pageHTML });
    case "/api/info": return route.fulfill({ json: {} });
    case "/api/runs": {
      const q = (u.searchParams.get("q") || "").toLowerCase();
      if (!q && holdFull) { holdFull = false; await hold(); }
      if (q === "otters") await hold();
      return route.fulfill({ json: q ? runs.filter(r => r.title.toLowerCase().includes(q)) : [...stopped, ...runs] });
    }
    case "/api/events": return route.fulfill({ headers: { "Content-Type": "text/event-stream" }, body: "retry: 86400000\n\n" });
    }
    return route.fulfill({ status: 404, body: "" });
  });
  await page.goto("http://drsh.test/");
  const rows = page.locator("#runs li"), box = page.locator("#run-search");
  await expect.poll(() => held.length).toBe(1);
  // A search answered before the full list: the full list still draws the
  // interrupted runs when it comes.
  // The box shows once a full list is in; on a return home one already was.
  await page.evaluate(() => { $("run-search").hidden = false; });
  await box.fill("lighthouse");
  await expect(rows.locator(".t")).toHaveText("Lighthouse lenses");
  held.shift()();
  await expect(page.locator("#stopped li")).toHaveCount(1);
  await expect(rows.locator(".t")).toHaveText("Lighthouse lenses");

  // A search typed over: its answer, come before the next search is even
  // asked, is never drawn, not even for a moment.
  await page.evaluate(() => new MutationObserver(() => {
    if ($("runs").textContent.includes("Otters")) window.sawOtters = true;
  }).observe($("runs"), { childList: true, subtree: true }));
  await box.fill("otters");
  await expect.poll(() => held.length).toBe(1);
  await box.fill("lighthouse");
  held.shift()();
  await page.waitForTimeout(400);
  await expect(rows.locator(".t")).toHaveText("Lighthouse lenses");
  expect(await page.evaluate(() => !!window.sawOtters)).toBe(false);

  // Enter waiting on a search typed over opens nothing.
  await box.fill("otters");
  await box.press("Enter");
  await expect.poll(() => held.length).toBe(1);
  await box.fill("lighthouse");
  await expect(rows.locator(".t")).toHaveText("Lighthouse lenses");
  held.shift()();
  await page.waitForTimeout(300);
  expect(page.url()).toBe("http://drsh.test/");

  // Nor does one whose search was typed over and typed back to the same
  // words: it was for the search replaced.
  await box.fill("otters");
  await box.press("Enter");
  await expect.poll(() => held.length).toBe(1);
  await box.fill("otter");
  await box.fill("otters");
  await expect.poll(() => held.length).toBe(2);
  // The search typed back is answered first, then the one Enter waits on.
  held.pop()();
  await expect(rows.locator(".t")).toHaveText("Otters asleep");
  held.shift()();
  await page.waitForTimeout(300);
  expect(page.url()).toBe("http://drsh.test/");

  // A discard waiting on the server while the interrupted runs are drawn
  // again, from a full list asked before it was done: once it is, the
  // checkpoint goes, though a search holds the runs list by then.
  await box.fill("");
  await expect(page.locator("#stopped li")).toHaveCount(1);
  await box.fill("lighthouse");
  await expect(rows.locator(".t")).toHaveText("Lighthouse lenses");
  await page.locator("#stopped button", { hasText: "discard" }).click();
  await expect.poll(() => held.length).toBe(1);
  await box.fill("");
  await expect(rows).toHaveCount(2);
  await box.fill("lighthouse");
  await expect(rows).toHaveCount(1);
  held.shift()();
  await expect(page.locator("#stopped-wrap")).toBeHidden();

  // A return home whose full list comes late, after a search was typed: the
  // checkpoint resumed meanwhile goes when it does.
  stopped = [{ name: `tidal-locking-${hash}.ab12.partial.json`, modified: now, interrupted: true }];
  await box.fill("");
  await expect(page.locator("#stopped li")).toHaveCount(1);
  stopped = [];
  holdFull = true;
  await page.evaluate(() => show("home"));
  await expect.poll(() => held.length).toBe(1);
  await box.fill("lighthouse");
  await expect(rows).toHaveCount(1);
  await expect(rows.locator(".t")).toHaveText("Lighthouse lenses");
  held.shift()();
  await expect(page.locator("#stopped-wrap")).toBeHidden();
  await expect(rows.locator(".t")).toHaveText("Lighthouse lenses");

  // Enter waiting while the start screen gave way to a run opens nothing.
  await box.fill("otters");
  await box.press("Enter");
  await expect.poll(() => held.length).toBe(1);
  await page.evaluate(() => show("run"));
  held.shift()();
  await page.waitForTimeout(300);
  expect(page.url()).toBe("http://drsh.test/");
});

test("[run-search] discarding the last run in the directory takes the search away with its box", async ({ page }) => {
  const hash = "0123456789abcdef0123456789abcdef", now = new Date().toISOString();
  let all = [{ name: `tidal-locking-${hash}.ab12.partial.json`, modified: now, interrupted: true }];
  await page.route("**/*", route => {
    const u = new URL(route.request().url());
    if (u.host !== "drsh.test") return route.abort();
    if (u.pathname.startsWith("/static/")) return route.fulfill(staticFile(u.pathname));
    if (route.request().method() === "DELETE") { all = []; return route.fulfill({ status: 204, body: "" }); }
    switch (u.pathname) {
    case "/": return route.fulfill({ contentType: "text/html", body: pageHTML });
    case "/api/info": return route.fulfill({ json: {} });
    case "/api/runs": return route.fulfill({ json: u.searchParams.get("q") ? [] : all });
    case "/api/events": return route.fulfill({ headers: { "Content-Type": "text/event-stream" }, body: "retry: 86400000\n\n" });
    }
    return route.fulfill({ status: 404, body: "" });
  });
  await page.goto("http://drsh.test/");
  const box = page.locator("#run-search");
  await box.fill("tides");
  await expect(page.locator("#runs li")).toHaveText("No runs match \u201ctides\u201d.");
  await page.locator("#stopped button", { hasText: "discard" }).click();
  await expect(box).toBeHidden();
  await expect(box).toHaveValue("");
  await expect(page.locator("#runs li")).toHaveText("No runs yet. Your reports will appear here.");
});

test("[run-search] the search is offered when the 50 listed are all interrupted runs", async ({ page }) => {
  const hash = "0123456789abcdef0123456789abcdef", now = new Date().toISOString();
  const stopped = Array.from({ length: 50 }, (_, i) => ({ name: `stopped-${i}-${hash}.ab12.partial.json`, modified: now, interrupted: true }));
  await page.route("**/*", route => {
    const u = new URL(route.request().url());
    if (u.host !== "drsh.test") return route.abort();
    if (u.pathname.startsWith("/static/")) return route.fulfill(staticFile(u.pathname));
    switch (u.pathname) {
    case "/": return route.fulfill({ contentType: "text/html", body: pageHTML });
    case "/api/info": return route.fulfill({ json: {} });
    case "/api/runs": return route.fulfill({ json: u.searchParams.get("q") ? [{ name: `older-${hash}.json`, modified: now, title: "An older run" }] : stopped });
    case "/api/events": return route.fulfill({ headers: { "Content-Type": "text/event-stream" }, body: "retry: 86400000\n\n" });
    }
    return route.fulfill({ status: 404, body: "" });
  });
  await page.goto("http://drsh.test/");
  await expect(page.locator("#stopped li")).toHaveCount(50);
  await page.locator("#run-search").fill("older");
  await expect(page.locator("#runs li .t")).toHaveText("An older run");
});

test("[refine-plan] the review takes a change in words and shows the plan made for it", async ({ page }) => {
  const launched = [];
  await serveReview(page, launched);
  await expect(page.locator("#brief")).toBeVisible();
  await page.locator("#refine-text").fill("cover tides too");
  await page.locator("#refine-go").click();
  await expect.poll(() => launched.length).toBe(1);
  expect(launched[0]).toMatchObject({ plan_only: true, refine: "cover tides too" });
  expect(launched[0].plan.sub_topics.length).toBe(plan.sub_topics.length);
  const changed = { ...plan, sub_topics: [...plan.sub_topics, { id: "9", name: "Tides" }],
    clarifications: [...(plan.clarifications || []), { question: "", answer: "cover tides too" }] };
  await review(page, changed, { refine: "cover tides too" });
  await expect(page.locator("#topics .topic")).toHaveCount(plan.sub_topics.length + 1);
  await expect(page.locator("#brief-reading")).toContainText("refined cover tides too");
  await expect(page.locator("#refine-text")).toHaveValue("");
});

test("[refine-grown] a change that grows the plan past its tier says so in the review", async ({ page }) => {
  await serveReview(page, []);
  await expect(page.locator("#brief")).toBeVisible();
  const changed = { ...plan, sub_topics: [...plan.sub_topics, { id: "9", name: "Tides" }] };
  const note = "the change grew the plan to 4 sub-topics, more than quick plans (3): max sources is now 12, was 9";
  await page.evaluate(([p, note]) => {
    const at = new Date(Date.now() + 5000).toISOString();
    handle({ type: "start", time: at, plan_only: true, refine: "cover tides too" });
    handle({ type: "info", time: at, phase: "Plan", detail: "asking the model for sub-topics (up to 2m)" });
    handle({ type: "info", time: at, phase: "Plan", code: "plan-grown", detail: note });
    handle({ type: "plan", plan: p });
    handle({ type: "done", time: at, status: "complete" });
  }, [changed, note]);
  await expect(page.locator("#topics .topic")).toHaveCount(plan.sub_topics.length + 1);
  await expect(page.locator("#brief-msg")).toHaveText(note);
  // The next change grew nothing: neither the last one's note nor the
  // planner's progress line, an info event of the Plan phase too, is shown.
  await page.evaluate(p => {
    const at = new Date(Date.now() + 7000).toISOString();
    handle({ type: "start", time: at, plan_only: true, refine: "shorter names" });
    handle({ type: "info", time: at, phase: "Plan", detail: "asking the model for sub-topics (up to 2m)" });
    handle({ type: "plan", plan: p });
    handle({ type: "done", time: at, status: "complete" });
  }, changed);
  await expect(page.locator("#topics .topic")).toHaveCount(plan.sub_topics.length + 1);
  await expect(page.locator("#brief-msg")).toHaveText("");
});

test("[refine-plan] a change that fails leaves the plan under review, edits included", async ({ page }) => {
  const launched = [];
  await serveReview(page, launched);
  await page.locator("#topics .topic-name").first().fill("My own name");
  await page.locator("#refine-text").fill("cover tides too");
  await page.locator("#refine-go").click();
  await expect.poll(() => launched.length).toBe(1);
  expect(launched[0].plan.sub_topics[0].name).toBe("My own name");
  await page.evaluate(() => {
    const at = new Date(Date.now() + 9000).toISOString();
    handle({ type: "start", time: at, plan_only: true, refine: "cover tides too" });
    handle({ type: "done", time: at, status: "failed", detail: "no changed plan" });
  });
  await expect(page.locator("#brief")).toBeVisible();
  await expect(page.locator("#topics .topic-name").first()).toHaveValue("My own name");
  await expect(page.locator("#brief-msg")).toContainText("no changed plan");
  // It can be asked again, and a reload while it is made loses nothing: the
  // tab's own copy stands in for the plan the events do not carry.
  await expect(page.locator("#start")).toBeEnabled();
  await page.locator("#refine-go").click();
  await expect.poll(() => launched.length).toBe(2);
  const at = new Date(Date.now() + 9000).toISOString();
  const events = [{ type: "start", time: at, plan_only: true, refine: "cover tides too" }, { type: "done", time: at, status: "cancelled" }];
  await page.route("**/api/events*", route => route.fulfill({ headers: { "Content-Type": "text/event-stream" },
    body: "retry: 86400000\n\n" + events.map((e, i) => `id: ${i}\ndata: ${JSON.stringify(e)}\n\n`).join("") }));
  await page.reload();
  await expect(page.locator("#topics .topic-name").first()).toHaveValue("My own name");
  await expect(page.locator("#brief-msg")).toContainText("as it was");
});

test("[active-checkpoints] active checkpoints are omitted until their run ends, and locked resume/discard show the conflict", async ({ page }) => {
  const hash = "0123456789abcdef0123456789abcdef", now = new Date().toISOString();
  const done = { name: `tidal-heating-${hash}.json`, modified: now, title: "Tidal heating" };
  const checkpoint = { name: `ocean-currents-${hash}.ab12.partial.json`, modified: now, interrupted: true };
  let active = true;
  let conflict = false;
  await page.route("**/*", route => {
    const u = new URL(route.request().url());
    if (u.host !== "drsh.test") return route.abort();
    if (u.pathname.startsWith("/static/")) return route.fulfill(staticFile(u.pathname));
    switch (u.pathname) {
    case "/": return route.fulfill({ contentType: "text/html", body: pageHTML });
    case "/api/info": return route.fulfill({ json: {} });
    case "/api/runs": return route.fulfill({ json: active ? [done] : [checkpoint, done] });
    case "/api/run":
      if (conflict) return route.fulfill({ status: 409, body: "checkpoint is in use by an active run\n" });
      return route.fulfill({ status: 202, body: "" });
    case "/api/events": return route.fulfill({ headers: { "Content-Type": "text/event-stream" }, body: "retry: 86400000\n\n" });
    }
    if (u.pathname.startsWith("/api/runs/") && route.request().method() === "DELETE") {
      if (conflict) return route.fulfill({ status: 409, body: "checkpoint is in use by an active run\n" });
      return route.fulfill({ status: 204, body: "" });
    }
    return route.fulfill({ status: 404, body: "" });
  });

  // While the checkpoint's run is active, only finished runs appear and the
  // stopped section stays hidden.
  await page.goto("http://drsh.test/");
  await expect(page.locator("#runs li")).toHaveCount(1);
  await expect(page.locator("#stopped-wrap")).toBeHidden();

  // Once the active run stops, reloading shows the checkpoint as stopped.
  active = false;
  await page.reload();
  await expect(page.locator("#stopped-wrap")).toBeVisible();
  await expect(page.locator("#stopped li")).toHaveCount(1);
  await expect(page.locator("#stopped li .t")).toHaveText("Ocean currents");

  // If another process re-locks the checkpoint before the user clicks resume
  // or discard, the 409 conflict is shown without leaving the home screen.
  conflict = true;
  await page.locator("#stopped li button", { hasText: "resume" }).click();
  await expect(page.locator("#msg")).toHaveText("checkpoint is in use by an active run");
  await expect(page.locator("#home")).toBeVisible();

  await page.locator("#stopped li button", { hasText: "discard" }).click();
  await expect(page.locator("#msg")).toHaveText("checkpoint is in use by an active run");
  await expect(page.locator("#stopped li")).toHaveCount(1);
});

test("[run-validation] direct /?run= rejects non-run JSON without empty audit, active Ask, or 404 cascade", async ({ page }) => {
  const files = {
    "plan.json": JSON.stringify({
      question: "How do tide pools recover after storms?",
      depth: { key: "standard", label: "Standard" },
      max_sources: 16,
      sub_topics: [{ id: "1", name: "Barnacles", query: "intertidal barnacles" }],
      report: { format: "brief", words: 500 },
    }),
    "questions.json": JSON.stringify({
      questions: [{ id: "q1", text: "Which coast?" }],
      answers: [],
    }),
    "arbitrary.json": JSON.stringify({ foo: "bar" }),
    "legacy.json": JSON.stringify({
      version: "1",
      question: "Legacy question?",
      timestamp: "2026-01-01T00:00:00Z",
      depth: "standard",
      tokens: 1200,
      sources: 1,
      report: "## Answer\n\nLegacy answer.",
      citations: [{ title: "Example", url: "https://example.com", status: "ok", cited: true }],
    }),
    "empty-report.json": JSON.stringify({
      version: "1",
      question: "Summarizer wrote nothing?",
      timestamp: "2026-01-02T00:00:00Z",
      depth: "quick",
      tokens: 800,
      sources: 0,
      report: "",
      citations: [],
    }),
    "server-rejected.json": JSON.stringify({
      version: "1",
      question: "Server rejects report?",
      timestamp: "2026-01-03T00:00:00Z",
      report: "",
      citations: [],
    }),
  };
  let seen = [];
  await page.route("**/*", route => {
    const u = new URL(route.request().url());
    if (u.host !== "drsh.test") return route.abort();
    if (u.pathname.startsWith("/static/")) return route.fulfill(staticFile(u.pathname));
    seen.push(`${route.request().method()} ${u.pathname}`);
    switch (u.pathname) {
    case "/": return route.fulfill({ contentType: "text/html", body: pageHTML });
    case "/api/info": return route.fulfill({ json: {} });
    case "/api/runs": return route.fulfill({ json: [] });
    case "/api/revision/legacy.json": return route.fulfill({ json: { html: "<h2>Answer</h2><p>Legacy answer.</p>" } });
    case "/api/revision/empty-report.json": return route.fulfill({ json: { html: "" } });
    case "/api/revision/server-rejected.json": return route.fulfill({ status: 400, body: "server-rejected.json is not a finished research run" });
    }
    if (u.pathname.startsWith("/reports/")) {
      const name = decodeURIComponent(u.pathname.slice("/reports/".length));
      if (Object.hasOwn(files, name)) return route.fulfill({ contentType: "application/json", body: files[name] });
      return route.fulfill({ status: 404, body: "" });
    }
    return route.fulfill({ status: 404, body: "" });
  });

  // Non-run files fail immediately after fetching /reports/<name>: no empty
  // audit, no zero-stats header, disabled Ask controls, and zero 404 cascade.
  for (const name of ["plan.json", "questions.json", "arbitrary.json"]) {
    seen = [];
    await page.goto(`http://drsh.test/?run=${encodeURIComponent(name)}`);
    await expect(page.locator("#outcome")).toBeVisible();
    await expect(page.locator("#outcome-msg")).toContainText(`${name} is not a finished research run.`);
    await expect(page.locator("#audit")).toBeHidden();
    await expect(page.locator("#run-meta")).toBeHidden();
    await expect(page.locator("#ask-go")).toBeDisabled();
    await expect(page.locator("#ask-q")).toBeDisabled();
    expect(seen.filter(r => r.includes("/api/report/") || r.includes("/api/revision/") || r.endsWith(".md") || r.endsWith(".pdf"))).toEqual([]);
  }

  // If the server still rejects /api/revision/<name> with 400, show the error
  // state instead of rendering an empty audit or enabling Ask.
  await page.goto("http://drsh.test/?run=server-rejected.json");
  await expect(page.locator("#outcome")).toBeVisible();
  await expect(page.locator("#outcome-msg")).toContainText("server-rejected.json is not a finished research run.");
  await expect(page.locator("#audit")).toBeHidden();
  await expect(page.locator("#run-meta")).toBeHidden();
  await expect(page.locator("#ask-go")).toBeDisabled();

  // Valid legacy finished runs still open normally with Ask enabled.
  await page.goto("http://drsh.test/?run=legacy.json");
  await expect(page.locator("#audit")).toBeVisible();
  await expect(page.locator("#run-meta")).toBeVisible();
  await expect(page.locator("#question")).toHaveText("Legacy question?");
  await expect(page.locator("#report")).toContainText("Legacy answer.");
  await expect(page.locator("#ask-go")).toBeEnabled();

  // A valid finished run whose summarizer wrote nothing
  // still opens its audit view normally.
  await page.goto("http://drsh.test/?run=empty-report.json");
  await expect(page.locator("#audit")).toBeVisible();
  await expect(page.locator("#run-meta")).toBeVisible();
  await expect(page.locator("#ask-go")).toBeEnabled();
});

test("[brief-revisits] plan review displays revisited pages and preserves them on launch", async ({ page }) => {
  const launched = [];
  await serveReview(page, launched);
  // Plan without revisits hides #brief-revisits.
  await expect(page.locator("#brief-revisits")).toBeHidden();

  // Plan with revisits displays deduplicated host+path and count, matching Renderer.revisitRow.
  const revPlan = {
    ...plan,
    revisit: [
      { id: "a1.r1.1", url: "https://ice.example/fjord/" },
      { id: "a1.r1.2", url: "https://geology.example/glaciers/erosion" },
    ],
  };
  await review(page, revPlan, { revisit: ["a1.r1.1", "a1.r1.2"] });
  await expect(page.locator("#brief-revisits")).toBeVisible();
  await expect(page.locator("#brief-revisits")).toHaveText("Revisits 2 pages: ice.example/fjord, geology.example/glaciers/erosion");

  // Starting the reviewed plan preserves revisit in POST /api/run.
  await page.locator("#start").click();
  await expect.poll(() => launched.length).toBe(1);
  expect(launched[0].plan.revisit).toEqual(revPlan.revisit);
});

test("[brief-revisits] changing a reviewed plan's answers keeps the pages it revisits", async ({ page }) => {
  const launched = [];
  await serveReview(page, launched);
  const asked = {
    ...plan,
    questions: [{ text: "Which region?", options: ["Norway", "Chile"] }],
    clarifications: [{ question: "Which region?", answer: "Norway" }],
  };
  const revisit = [
    { id: "a1.r1.1", url: "https://ice.example/fjord/" },
    { id: "a1.r1.2", url: "https://geology.example/glaciers/erosion" },
  ];
  const ids = revisit.map(r => r.id);
  const answerAgain = async option => {
    const before = launched.length;
    await page.locator("#brief-reading button", { hasText: "change answers" }).click();
    await page.locator("#questions label", { hasText: option }).click();
    await page.locator("#clarify-go").click();
    await expect.poll(() => launched.length).toBe(before + 1);
    return launched[before];
  };
  // planned answers a plan step as the server does: its start line is the
  // request, and its plan revisits only the pages that request named.
  const planned = (body, answer) => review(page, {
    ...asked,
    clarifications: [{ question: "Which region?", answer }],
    revisit: revisit.filter(r => (body.revisit || []).includes(r.id)),
  }, body);
  const line = page.locator("#brief-revisits");
  const said = "Revisits 2 pages: ice.example/fjord, geology.example/glaciers/erosion";

  await planned({ question: asked.question, revisit: ids }, "Norway");
  await expect(line).toHaveText(said);

  let body = await answerAgain("Chile");
  expect(body).toMatchObject({ plan_only: true, answers: { answers: [{ question: "Which region?", answer: "Chile" }] } });
  expect(body.revisit).toEqual(ids);
  await planned(body, "Chile");
  await expect(line).toHaveText(said);

  // A second change keeps them too.
  body = await answerAgain("Norway");
  expect(body.revisit).toEqual(ids);
  await planned(body, "Norway");
  await expect(line).toHaveText(said);

  // A plan that revisits nothing asks for nothing.
  await planned({ question: asked.question }, "Norway");
  await expect(line).toBeHidden();
  expect(await answerAgain("Chile")).not.toHaveProperty("revisit");
});

test("[brief-pages] the plan's review shows its page target beside the budgets, and a plan with none shows nothing", async ({ page }) => {
  const launched = [];
  await serveReview(page, launched);
  await expect(page.locator("#brief-pages")).toBeHidden();
  await review(page, { ...plan, report: { format: "detailed", pages: 10 } }, {});
  await expect(page.locator("#brief-pages")).toHaveText("· pdf about 10 pages");
  // The plan launched keeps the target.
  await page.locator("#start").click();
  await expect.poll(() => launched.length).toBe(1);
  expect(launched[0].plan.report).toEqual({ format: "detailed", pages: 10 });
});

test("[prior-run] the plan's review names an earlier run of its question, as the terminal brief does", async ({ page }) => {
  const launched = [], yesterday = new Date(Date.now() - 30 * 3600 * 1000).toISOString();
  const asked = [];
  let check = { runs: [], related: [], total: 0 };
  const firstCheck = page.waitForResponse(r => r.url().includes("/api/kb/check"));
  await serveReview(page, launched);
  await firstCheck;
  await page.route("**/api/kb/check*", route => {
    asked.push(new URL(route.request().url()).searchParams.get("q"));
    return route.fulfill({ json: check });
  });
  // No earlier run: no hint.
  await review(page, plan, {});
  await expect.poll(() => asked.length).toBe(1);
  expect(asked[0]).toBe(plan.question);
  await expect(page.locator("#brief-prior")).toBeHidden();

  // A run of the same question, in the reports directory: its quality, and
  // an open button.
  check = { total: 2, related: [], runs: [{ path: "energy.json", question: plan.question, title: "Energy mix", run_date: yesterday,
    state: "complete", depth: "standard", model: "vendor/Atlas-2", confidence: "medium", blocked: 2 }] };
  await review(page, plan, {});
  const prior = page.locator("#brief-prior");
  await expect(prior).toBeVisible();
  await expect(prior).toContainText("Researched 2 times before, last yesterday · vendor/Atlas-2 · medium confidence · 2 blocked");
  await expect(prior.locator("button")).toHaveText("open");

  // With none of the question, the closest related run, by its title; one
  // below the reports directory has no button.
  check = { total: 0, runs: [], related: [{ path: "pi-run/b.json", question: "Something close?", title: "Close  match",
    run_date: yesterday, state: "complete", model: "vendor/Atlas-1", depth: null, confidence: null, blocked: null }] };
  await review(page, plan, {});
  await expect(prior).toHaveText("A related question was researched yesterday: Close match · vendor/Atlas-1");
  await expect(prior.locator("button")).toHaveCount(0);

  check = { total: 1, related: [], runs: [{ state: "stopped", run_date: yesterday, model: "vendor/Atlas-2" }] };
  await review(page, plan, {});
  await expect(prior).toHaveText("Researched before, yesterday · stopped");

  // An instant plan has no brief in the terminal, and no hint here.
  const n = asked.length;
  await review(page, { ...plan, instant: true }, {});
  await expect(prior).toBeHidden();
  expect(asked.length).toBe(n);

  // open discards the plan and opens the run.
  check = { total: 1, related: [], runs: [{ path: "energy.json", question: plan.question, title: null, run_date: yesterday,
    state: "complete", depth: null, confidence: "high", blocked: 0 }] };
  await review(page, plan, {});
  await expect(prior).toContainText("Researched before, yesterday · high confidence");
  await prior.locator("button").click();
  await expect(page).toHaveURL(/\?run=energy\.json$/);
  expect(launched.length).toBe(0);
});

test("[prior-run] an earlier run saved in its own folder opens from the hint; a harness's run below it does not", async ({ page }) => {
  const launched = [], yesterday = new Date(Date.now() - 30 * 3600 * 1000).toISOString();
  let check = { total: 1, related: [], runs: [{ path: "energy-2/energy-2.json", question: plan.question, title: "Energy mix", run_date: yesterday,
    state: "complete", depth: null, confidence: "high", blocked: 0 }] };
  const firstCheck = page.waitForResponse(r => r.url().includes("/api/kb/check"));
  await serveReview(page, launched);
  await firstCheck;
  await page.route("**/api/kb/check*", route => route.fulfill({ json: check }));
  await review(page, plan, {});
  const prior = page.locator("#brief-prior");
  await expect(prior.locator("button")).toHaveText("open");
  check = { total: 1, related: [], runs: [{ ...check.runs[0], path: "pi-run/energy/energy.json" }] };
  await review(page, plan, {});
  await expect(prior).toContainText("Researched before, yesterday");
  await expect(prior.locator("button")).toHaveCount(0);
  check = { total: 1, related: [], runs: [{ ...check.runs[0], path: "energy-2/energy-2.json" }] };
  await review(page, plan, {});
  await prior.locator("button").click();
  await expect(page).toHaveURL(/\?run=energy-2%2Fenergy-2\.json$/);
  expect(launched.length).toBe(0);
});

test("knowledge base drawer searches captures, inspects verdicts, checks prior runs, and stages revisits", async ({ page }) => {
  const launched = [];
  const searchResult = {
    kb: 1,
    query: "fjord",
    root: "reports",
    results: [
      {
        url: "https://ice.example/fjord",
        captures_total: 1,
        other_captures: [],
        best: {
          id: "a1.cap.fjord1",
          short_id: "aa11bb22cc33",
          url: "https://ice.example/fjord",
          title: "Fjord Formation Guide",
          status: "ok",
          cited: true,
          text_kind: "page_text",
          excerpt: "A fjord forms where a glacier erodes a deep U-shaped valley.",
          run: { path: "fjords.json", question: "How do fjords form?", run_date: "2026-04-01T00:00:00Z", fact_checked: true },
        },
      },
      {
        url: "https://geology.example/glaciers",
        captures_total: 1,
        other_captures: [],
        best: {
          id: "a1.cap.glacier2",
          short_id: "dd44ee55ff66",
          url: "https://geology.example/glaciers",
          title: "Glacial Erosion Notes",
          status: "degraded",
          cited: false,
          text_kind: "search_snippet",
          excerpt: "Basal sliding accelerates valley carving.",
          run: { path: "glaciers.json", question: "How fast do glaciers erode rock?", run_date: "2026-04-02T00:00:00Z", fact_checked: true },
        },
      },
    ],
    skipped: [],
    unread: 0,
  };
  const showResult = {
    kb: 1,
    capture: {
      id: "a1.cap.fjord1",
      short_id: "aa11bb22cc33",
      url: "https://ice.example/fjord",
      canonical_url: "https://ice.example/fjord",
      title: "Fjord Formation Guide",
      status: "ok",
      cited: true,
      text_kind: "page_text",
      text: "A fjord forms where a glacier erodes a deep U-shaped valley below sea level.",
      run: { path: "fjords.json", question: "How do fjords form?", run_date: "2026-04-01T00:00:00Z", fact_checked: true },
      passages_available: true,
      passages: [
        {
          quote: "a glacier erodes a deep U-shaped valley",
          located: true,
          verdict: { id: "c1", status: "supported" },
          claim: { id: "c1", claim: "Glaciers carve fjords into U-shaped valleys.", status: "supported" },
        },
      ],
    },
  };
  const checkResult = {
    kb: 1,
    question: "How do fjords form?",
    root: "reports",
    total: 1,
    runs: [{ path: "fjords.json", question: "How do fjords form?", title: "Fjord Formation", run_date: "2026-04-01T00:00:00Z", state: "complete",
      depth: "standard", model: "vendor/Atlas-2", confidence: "high", blocked: 1 }],
    related: [{ path: "glaciers/glaciers.json", question: "How fast do glaciers erode rock?", title: "Glacial Erosion", run_date: "2026-04-02T00:00:00Z", state: "complete", model: "vendor/Atlas-1" },
      { path: "older.json", question: "Where do glaciers form?", run_date: "2026-04-04T00:00:00Z", state: "complete", model: "  " },
      { path: "pi-run/x.json", question: "Where do icebergs drift?", title: "Icebergs", run_date: "2026-04-03T00:00:00Z", state: "complete" }],
    skipped: [],
    unread: 0,
  };

  await page.route("**/*", route => {
    const u = new URL(route.request().url());
    if (u.host !== "drsh.test") return route.abort();
    if (u.pathname.startsWith("/static/")) return route.fulfill(staticFile(u.pathname));
    switch (u.pathname) {
    case "/": return route.fulfill({ contentType: "text/html", body: pageHTML });
    case "/api/info": return route.fulfill({ json: {
      max_revisits: 10,
      settings: [{
        key: "mode", label: "depth", start: true, value: "standard", default: "standard",
        choices: [{ value: "standard", label: "standard" }, { value: "instant", label: "instant" }],
      }],
    } });
    case "/api/runs": return route.fulfill({ json: [] });
    case "/api/events": return route.fulfill({ headers: { "Content-Type": "text/event-stream" }, body: "retry: 86400000\n\nevent: idle\ndata: {}\n\n" });
    case "/api/kb/search": return route.fulfill({ json: searchResult });
    case "/api/kb/show": return route.fulfill({ json: showResult });
    case "/api/kb/check": return route.fulfill({ json: checkResult });
    case "/api/plan": return route.fulfill({ json: { ...plan, ...route.request().postDataJSON().plan, ...planSettings } });
    case "/api/run":
      launched.push(route.request().postDataJSON());
      return route.fulfill({ status: 202, body: "" });
    }
    return route.fulfill({ status: 404, body: "" });
  });

  await page.goto("http://drsh.test/");
  await expect(page.locator("#home")).toBeVisible();
  await expect(page.locator("#kb-panel")).toBeHidden();

  // Open KB drawer and search saved sources.
  await page.locator("#kb-btn").click();
  await expect(page.locator("#kb-panel")).toBeVisible();
  await page.locator("#kb-q").fill("fjord");
  await page.locator("#kb-go").click();
  await expect(page.locator("#kb-results .kb-item")).toHaveCount(2);

  // Inspect first capture: quotes, verdict tag, and saved text appear.
  await page.locator("#kb-results .kb-hit").first().click();
  await expect(page.locator("#kb-preview")).toBeVisible();
  await expect(page.locator("#kb-preview")).toContainText("Fjord Formation Guide");
  await expect(page.locator("#kb-preview")).toContainText("Supported");
  await expect(page.locator("#kb-preview")).toContainText("below sea level");

  // Stage from preview button and second capture via checkbox.
  await page.locator("#kb-preview [data-stage-id]").click();
  await page.locator('#kb-results input[type=checkbox][data-id="a1.cap.glacier2"]').check();
  await expect(page.locator("#revisit-chips")).toBeVisible();
  await expect(page.locator("#revisit-chips .kb-chip")).toHaveCount(2);
  await expect(page.locator("#kb-btn")).toContainText("(2)");

  // Switch to Prior runs mode and verify exact + related runs render.
  await page.locator('label[for="kb-mode-check"]').click();
  await expect(page.locator("#kb-results")).toContainText("Exact matches (1)");
  await expect(page.locator("#kb-results")).toContainText("Related past runs (3)");
  await expect(page.locator("#kb-results .kb-run-row .kb-meta")).toHaveText([
    "2026-04-01 · complete · standard · vendor/Atlas-2 · high confidence · 1 blocked · fjords.json",
    "2026-04-02 · complete · vendor/Atlas-1 · glaciers/glaciers.json",
    "2026-04-04 · complete · older.json",
    "2026-04-03 · complete · pi-run/x.json",
  ]);
  await expect(page.locator('#kb-results a[href="/?run=fjords.json"]')).toBeVisible();
  // A run in its own folder opens too; one in a harness's folder of runs,
  // which the server does not open, is named without a link.
  await expect(page.locator('#kb-results a[href="/?run=glaciers%2Fglaciers.json"]')).toBeVisible();
  await expect(page.locator("#kb-results .kb-run-row", { hasText: "Icebergs" }).locator("a")).toHaveCount(0);

  // Instant mode rejects launching while revisits are staged.
  await page.locator('label[for="m-mode-instant"]').click();
  await page.locator("#q").fill("How do fjords evolve?");
  await page.locator("#go").click();
  await expect(page.locator("#msg")).toContainText("instant run reads no page again");
  expect(launched).toHaveLength(0);

  // Switch back to standard mode and launch: POST /api/run carries staged revisits.
  await page.locator('label[for="m-mode-standard"]').click();
  await page.locator("#go").click();
  await expect.poll(() => launched.length).toBe(1);
  expect(launched[0].clarify_only).toBe(true);
  expect(launched[0].revisit).toEqual(["a1.cap.fjord1", "a1.cap.glacier2"]);

  // Simulate clarify completion handing off to plan_only: revisits are forwarded.
  await page.evaluate(launch => {
    const at = new Date(Date.now() + 5000).toISOString();
    handle({ type: "start", launch, time: at, clarify_only: true, question: "How do fjords evolve?", settings: { mode: "standard" }, revisit: ["a1.cap.fjord1", "a1.cap.glacier2"] });
    handle({ type: "clarify", questions: [] });
    handle({ type: "done", time: at, status: "complete" });
  }, launched[0].launch);
  await expect.poll(() => launched.length).toBe(2);
  expect(launched[1].plan_only).toBe(true);
  expect(launched[1].revisit).toEqual(["a1.cap.fjord1", "a1.cap.glacier2"]);

  // Discarding a plan review keeps staged revisits on the start screen.
  const revPlan = { ...plan, revisit: [{ id: "a1.cap.fjord1", url: "https://ice.example/fjord" }, { id: "a1.cap.glacier2", url: "https://geology.example/glaciers" }] };
  await review(page, revPlan, { revisit: ["a1.cap.fjord1", "a1.cap.glacier2"] });
  await expect(page.locator("#brief-revisits")).toContainText("Revisits 2 pages");
  await page.locator("#discard").click();
  await expect(page.locator("#home")).toBeVisible();
  await expect(page.locator("#revisit-chips .kb-chip")).toHaveCount(2);

  // Starting the reviewed plan clears staged revisits.
  await review(page, revPlan, { revisit: ["a1.cap.fjord1", "a1.cap.glacier2"] });
  await page.locator("#start").click();
  await expect.poll(() => launched.length).toBe(3);
  await page.evaluate(() => show("home"));
  await expect(page.locator("#revisit-chips")).toBeHidden();
  await expect(page.locator("#kb-btn")).not.toContainText("(2)");
});

// shapeSettings is what /api/revision sends with a report that can be
// written again: the form's controls, at the report's own values.
const choice = (...v) => v.map(value => ({ value, label: value }));
const shapeSettings = [
  { key: "format", label: "format", value: "detailed", choices: choice("standard", "brief", "detailed", "table") },
  { key: "words", label: "length", value: "0", choices: choice("0", "300", "600", "1000", "1500", "3000") },
  { key: "tables", label: "tables", value: "auto", choices: choice("auto", "none", "some", "many") },
];
async function serveReports(page, reports) {
  for (const [name, { report, reshape, saved }] of Object.entries(reports)) {
    const sidecar = { question, title: "A headline", timestamp: "2026-01-01T00:00:00Z", report, citations: [], analysis: { claims: [] }, ...saved };
    await page.route("**/reports/" + name, route => route.fulfill({ json: sidecar }));
    await page.route("**/api/revision/" + name, route => route.fulfill({ json: { html: report ? "<p>" + report + "</p>" : "", ...(reshape ? { reshape } : {}) } }));
  }
}
const at = ms => new Date(Date.now() + ms).toISOString();

test("[reshape] the form starts on the report's shape, sends one launch, and opens the new report", async ({ page }) => {
  await serve(page, 1);
  await serveReports(page, {
    "grid.json": { report: "The long one.", reshape: shapeSettings },
    "grid-2.json": { report: "The short one.", reshape: shapeSettings },
  });
  const launched = [];
  await page.route("**/api/run", route => { launched.push(route.request().postDataJSON()); return route.fulfill({ status: 202, body: "" }); });
  await page.evaluate(t => handle({ type: "done", time: t, status: "complete", artifacts: ["reports/grid.json"] }), at(5000));
  await expect(page.locator("#report")).toContainText("The long one.");
  await expect(page.locator("#reshape")).toBeHidden();
  await page.locator("#reshape-btn").click();
  await expect(page.locator("#reshape")).toContainText("1 model call");
  await expect(page.locator("#r-format-detailed")).toBeChecked();
  await expect(page.locator("#r-tables-auto")).toBeChecked();
  await page.locator("label[for=r-format-brief]").click();
  await page.locator("#reshape select").selectOption("300");
  await page.locator("#reshape button[type=submit]").click();
  await expect.poll(() => launched.length).toBe(1);
  expect(launched[0]).toMatchObject({ reshape: "grid.json", settings: { format: "brief", words: "300", tables: "auto" } });

  // Its run has the report's phase alone.
  await page.evaluate(t => {
    handle({ type: "start", time: t, reshape: "grid.json" });
    handle({ type: "phase", time: t, phase: "Summarize", detail: "Writing the report" });
  }, at(6000));
  await expect(page.locator("#run-title")).toHaveText("Reshaping the report");
  await expect(page.locator("#stepper .step")).toHaveText(["▸ Summarize"]);
  await expect(page.locator("#reshape")).toBeHidden();
  await expect(page.locator("#reshape-btn")).toBeHidden();
  await page.evaluate(t => handle({ type: "done", time: t, status: "complete", artifacts: ["reports/grid-2.json"] }), at(7000));
  await expect(page.locator("#report")).toContainText("The short one.");
  await expect(page.locator("#question")).toHaveText("A headline");
  await expect(page.locator("#stepper .step")).toHaveText(["✓ Summarize"]);
});

test("[reshape] a refused launch says why, and a run that cannot be reshaped has no button", async ({ page }) => {
  await serve(page, 1);
  await serveReports(page, { "grid.json": { report: "The long one.", reshape: shapeSettings }, "instant.json": { report: "Quick.", saved: { instant: true } } });
  await page.route("**/api/run", route => route.fulfill({ status: 409, body: "a run is already going" }));
  const open = (name, ms) => page.evaluate(([n, t]) => { handle({ type: "start", time: t }); handle({ type: "done", time: t, status: "complete", artifacts: ["reports/" + n] }); }, [name, at(ms)]);
  await open("grid.json", 5000);
  await page.locator("#reshape-btn").click();
  await page.locator("#reshape button[type=submit]").click();
  await expect(page.locator("#reshape-msg")).toHaveText("a run is already going");
  await expect(page.locator("#report")).toContainText("The long one.");
  await open("instant.json", 6000);
  await expect(page.locator("#report")).toContainText("Quick.");
  await expect(page.locator("#reshape-btn")).toBeHidden();
  await expect(page.locator("#compare-btn")).toBeHidden();
});

// openChat opens a run whose conversation the server keeps in log, as drsh
// serve does: GET /api/chat reads it and each question adds to it.
async function openChat(page, log, asked = []) {
  await page.route("**/api/chat/ice.json", route => Array.isArray(log) ? route.fulfill({ json: log }) : route.fulfill({ status: 500, body: log }));
  await page.route("**/api/ask", route => {
    const req = route.request().postDataJSON();
    asked.push(req);
    const turn = { question: req.question, answer: "It is **lighter**.", html: "<p>It is <strong>lighter</strong>.</p>" };
    if (Array.isArray(log)) log.push(turn);
    return route.fulfill({ json: turn });
  });
}
// openSavedChat is openSaved with openChat's routes, added after its
// catch-all so that they come before it.
async function openSavedChat(page, log, asked) {
  await openSaved(page, {});
  await openChat(page, log, asked);
  await page.reload();
  await expect(page.locator("#report")).toContainText("Ice floats.");
}

test("[chat-history] a report opens with its saved questions, and one asked here is there after a reload", async ({ page }) => {
  const asked = [], log = [
    { question: "Say it shorter", answer: "Done.", edit: "proposed an edit; saved revision 1", html: '<p>Done.</p><img src="https://t.example/x.png"><script>window.pwned = 1</script>' },
    { question: "And now?", answer: "Proposed.", edit: "proposed an edit", html: "<p>Proposed.</p>" },
  ];
  await openSavedChat(page, log, asked);
  const turns = page.locator("#chat > li");
  await expect(turns).toHaveCount(2);
  await expect(turns.nth(0).locator(".q")).toHaveText("Say it shorter");
  await expect(turns.nth(0).locator(".note")).toHaveText("Proposed an edit; saved revision 1.");
  await expect(turns.nth(1).locator(".note")).toHaveText("Proposed an edit.");
  // An earlier proposal is said, not offered; the answers are untrusted.
  await expect(page.locator("#chat button, #chat img")).toHaveCount(0);
  expect(await page.evaluate(() => window.pwned)).toBeUndefined();

  await page.locator("#ask-q").fill("Why?");
  await page.locator("#ask-go").click();
  await expect(turns).toHaveCount(3);
  await expect(turns.nth(2)).toContainText("It is lighter.");
  expect(asked[0].turns.map(t => [t.question, t.edit])).toEqual([["Say it shorter", "proposed an edit; saved revision 1"], ["And now?", "proposed an edit"]]);
  expect(asked[0].proposal).toBe("");
  await page.reload();
  await expect(turns).toHaveCount(3);
  await expect(turns.nth(2).locator(".q")).toHaveText("Why?");
  await expect(turns.nth(2).locator("strong")).toHaveText("lighter");
});

test("[chat-history] a long saved conversation is shown whole and sent cut", async ({ page }) => {
  const asked = [], log = Array.from({ length: 12 }, (_, i) => ({ question: "q" + i, answer: "a".repeat(200000), html: "<p>a</p>" }));
  await openSavedChat(page, log, asked);
  await expect(page.locator("#chat > li")).toHaveCount(12);
  await page.locator("#ask-q").fill("Why?");
  await page.locator("#ask-go").click();
  await expect(page.locator("#chat > li")).toHaveCount(13);
  expect(asked[0].turns.map(t => t.question)).toEqual(["q4", "q5", "q6", "q7", "q8", "q9", "q10", "q11"]);
  expect(JSON.stringify(asked[0]).length).toBeLessThan(100000);
});

test("[chat-history] a conversation that cannot be read says so, and the report still takes questions", async ({ page }) => {
  await openSavedChat(page, "path escapes from parent", []);
  await expect(page.locator("#ask-msg")).toHaveText("The earlier questions could not be read.");
  await page.locator("#ask-q").fill("Why?");
  await page.locator("#ask-go").click();
  await expect(page.locator("#chat > li")).toContainText("It is lighter.");
  await expect(page.locator("#ask-msg")).toHaveText("");
});

test("[chat-history] what was done to the report before a tab's first question goes with that question", async ({ page }) => {
  const asked = [], undone = "undid revision 1; the original report is in effect";
  const replies = [
    { answer: "", html: "", error: "the provider refused", edit: { note: "proposed an edit", noteId: "n2", pending: true, proposal: "p1" }, waiting: [] },
    { answer: "It was.", html: "<p>It was.</p>", waiting: [] },
    { answer: "Yes.", html: "<p>Yes.</p>", waiting: [] },
  ];
  await openSaved(page, {});
  await page.route("**/api/chat/ice.json", route => route.fulfill({ json: [] }));
  await page.route("**/api/revision/ice.json", route => route.fulfill({ json: { revision: 1, html: "<p>Ice floats.</p>", markdown: "Ice floats." } }));
  await page.route("**/api/edit", route => route.fulfill({ json: { edit: { note: undone, noteId: "n1", revision: 0 }, waiting: ["n1"] } }));
  await page.route("**/api/ask", route => { asked.push(route.request().postDataJSON()); return route.fulfill({ json: replies[asked.length - 1] }); });
  await page.reload();
  await page.locator("#undo").click();
  await expect(page.locator("#chat .note")).toHaveText("Undid revision 1; the original report is in effect.");
  for (const q of ["Say it shorter", "Was it undone?", "Sure?"]) {
    await expect(page.locator("#ask-go")).toBeEnabled();
    await page.locator("#ask-q").fill(q);
    await page.locator("#ask-go").click();
    await expect.poll(() => asked.at(-1) && asked.at(-1).question).toBe(q);
  }
  expect(asked[0]).toMatchObject({ turns: [], before: [{ id: "n1", edit: undone, told: false }] });
  // The question that failed has no turn either, but its edit is kept: both
  // are sent though saved, as the log may be replaced before the next write.
  expect(asked[1]).toMatchObject({ turns: [], before: [{ id: "n1", edit: undone, told: false }, { id: "n2", edit: "proposed an edit", told: false }] });
  expect(asked[2].before).toEqual([]);
  expect(asked[2].turns).toEqual([{ question: "Was it undone?", answer: "It was.", edit: "before it, " + undone + "; proposed an edit" }]);
});

test("[chat-history] an edit that could not be saved goes with each question until one is", async ({ page }) => {
  const asked = [], undone = "undid revision 1; the original report is in effect";
  await openSaved(page, {});
  await page.route("**/api/chat/ice.json", route => route.fulfill({ json: [{ question: "First?", answer: "a", html: "<p>a</p>" }] }));
  await page.route("**/api/revision/ice.json", route => route.fulfill({ json: { revision: 1, html: "<p>Ice floats.</p>", markdown: "Ice floats." } }));
  await page.route("**/api/edit", route => route.fulfill({ json: { edit: { note: undone, noteId: "n1", revision: 0 }, waiting: ["n1"] } }));
  // The reply to the second question is lost, and the third is the first the
  // page learns was saved.
  await page.route("**/api/ask", route => {
    asked.push(route.request().postDataJSON());
    if (asked.length === 2) return route.abort();
    return route.fulfill({ json: { answer: "b", html: "<p>b</p>", waiting: asked.length > 2 ? [] : ["n1"] } });
  });
  await page.reload();
  await expect(page.locator("#chat .q")).toHaveText(["First?"]);
  await page.locator("#undo").click();
  await expect(page.locator("#chat .note")).toHaveText("Undid revision 1; the original report is in effect.");
  for (const q of ["Unsaved?", "Lost?", "Second?", "Third?"]) {
    await expect(page.locator("#ask-go")).toBeEnabled();
    await page.locator("#ask-q").fill(q);
    await page.locator("#ask-go").click();
    await expect.poll(() => asked.at(-1) && asked.at(-1).question).toBe(q);
  }
  // By its id the server knows one it saved before a reply was lost.
  const waiting = { id: "n1", edit: undone, told: true };
  expect(asked.map(a => a.before)).toEqual([[waiting], [waiting], [waiting], []]);
  // The model is told once, on the question it followed.
  expect(asked[3].turns.map(t => t.edit)).toEqual([undone, "", ""]);
});

// undoNote is the nth undo's note, of a length that 50 fill a request.
const undoNote = n => ("undo " + n).padEnd(920, ".");
// openOf opens ice.json with each response saying it is of the run that of
// has for it.
async function openOf(page, of) {
  const as = id => ({ "X-Drsh-Run": id });
  await openSaved(page, {});
  await page.route("**/reports/ice.json", route => route.fulfill({ headers: as(of.audit), json: { version: "1", question: "Why does ice float?",
    timestamp: "2026-01-01T00:00:00Z", report: "Ice floats.", citations: [] } }));
  await page.route("**/api/chat/ice.json", route => route.fulfill({ headers: as(of.chat), json: [{ question: "And steel?", answer: "a", html: "<p>It sinks.</p>" }] }));
  await page.route("**/api/revision/ice.json", route => route.fulfill({ headers: as(of.revision), json: { revision: 1, html: "<p>Report of " + of.revision + ".</p>", markdown: "Ice floats." } }));
  await page.reload();
}
const allOf = id => ({ audit: id, chat: id, revision: id });

for (const late of [["chat", "revision"], ["revision"], ["chat"]]) {
  test("[chat-history] a run replaced while the page loads is not shown with the other's " + late.join(", "), async ({ page }) => {
    const of = allOf("run1");
    for (const part of late) of[part] = "run2";
    await openOf(page, of);
    await expect(page.locator("#outcome-msg")).toContainText("was replaced by another run while it was loading; reload the page");
    await expect(page.locator("#chat li")).toHaveCount(0);
    await expect(page.locator("#ask-go")).toBeDisabled();
    await expect(page.locator("#audit")).toBeHidden();
    Object.assign(of, allOf("run2"));
    await page.reload();
    await expect(page.locator("#report")).toContainText("Report of run2.");
    await expect(page.locator("#chat li")).toHaveCount(1);
    await expect(page.locator("#ask-go")).toBeEnabled();
  });
}

test("[chat-history] a run replaced after an edit is not shown under the conversation", async ({ page }) => {
  const of = allOf("run1");
  await openOf(page, of);
  await expect(page.locator("#report")).toContainText("Report of run1.");
  await page.route("**/api/edit", route => {
    Object.assign(of, allOf("run2"));
    return route.fulfill({ json: { edit: { note: "undid revision 1", noteId: "n1", revision: 0 }, waiting: [] } });
  });
  await page.locator("#undo").click();
  await expect(page.locator("#ask-msg")).toHaveText("The report was replaced by another run; reload the page.");
  await expect(page.locator("#report")).toContainText("Report of run1.");
});

// The server found the run replaced while it read the revision: it answers with
// an error that names no run, and Copy had the other's Markdown.
for (const when of ["while the page loads", "after an edit"]) {
  test("[chat-history] a revision that could not be read " + when + " leaves Copy without the other run's report", async ({ page }) => {
    const of = allOf("run1"), loading = when === "while the page loads";
    let replaced = loading;
    await openOf(page, of);
    await page.route("**/reports/ice.md", route => route.fulfill({ body: replaced ? "Report of run2." : "Report of run1." }));
    await page.route("**/api/revision/ice.json", route => replaced ? route.fulfill({ status: 500, body: "replaced" })
      : route.fulfill({ headers: { "X-Drsh-Run": "run1" }, json: { revision: 1, html: "<p>Report of run1.</p>", markdown: "Report of run1." } }));
    await page.route("**/api/edit", route => {
      replaced = true;
      return route.fulfill({ json: { edit: { note: "undid revision 1", noteId: "n1", revision: 0 }, waiting: [] } });
    });
    await page.reload();
    if (loading) {
      await expect(page.locator("#outcome-msg")).toContainText("was replaced or could not be read again while it was loading; reload the page");
      await expect(page.locator("#ask-go")).toBeDisabled();
      expect(await page.evaluate(() => reportMd)).toBe(null);
      return;
    }
    await expect(page.locator("#report")).toContainText("Report of run1.");
    await page.locator("#undo").click();
    await expect(page.locator("#ask-msg")).toHaveText("The report was replaced or could not be read again; reload the page.");
    expect(await page.evaluate(() => reportMd)).toBe("Report of run1.");
  });
}

// The conversation that could not be read took the report, the audit and Copy
// with it.
for (const [how, run, opens] of [["cut short", "run1", true], ["failed by the server", "run1", true], ["not found", "", true], ["refused as no run's", "", true], ["dropped", "", true], ["never answered", "", true], ["never finished", "run1", true],
  ["cut short and another run's", "run2", false], ["never finished and another run's", "run2", false]]) {
  test("[chat-history] a conversation " + how + (opens ? " leaves the report usable" : " is refused"), async ({ page }) => {
    await openOf(page, allOf("run1"));
    await expect(page.locator("#chat li")).toHaveCount(1);
    await page.addInitScript(([how, run]) => {
      const real = window.fetch;
      window.fetch = (url, ...rest) => {
        if (!String(url).startsWith("/api/chat/")) return real(url, ...rest);
        if (how === "dropped") return Promise.reject(new TypeError("network"));
        // As the browser does: a request still open rejects when its signal fires.
        const signal = (rest[0] || {}).signal;
        const stall = fail => { if (signal) signal.addEventListener("abort", () => fail(signal.reason)); };
        if (how === "never answered") return new Promise((_, reject) => stall(reject));
        if (how === "not found") return Promise.resolve(new Response("no", { status: 404 }));
        if (how === "refused as no run's") return Promise.resolve(new Response("ice.json is not a finished research run", { status: 400 }));
        const headers = { "X-Drsh-Run": run };
        if (how === "failed by the server") return Promise.resolve(new Response("no", { status: 500, headers }));
        return Promise.resolve(new Response(new ReadableStream({ start(c) {
          c.enqueue(new TextEncoder().encode("["));
          if (how.startsWith("never finished")) stall(e => c.error(e)); else c.error(new Error("cut"));
        } }), { headers }));
      };
    }, [how, run]);
    await page.reload();
    // Over the page's wait for a conversation (chatWait).
    const waited = { timeout: 10000 };
    if (!opens) {
      await expect(page.locator("#outcome-msg")).toContainText("was replaced by another run while it was loading", waited);
      await expect(page.locator("#ask-go")).toBeDisabled();
      return;
    }
    await expect(page.locator("#report")).toContainText("Report of run1.", waited);
    await expect(page.locator("#outcome")).toBeHidden();
    await expect(page.locator("#ask-msg")).toHaveText("The earlier questions could not be read.");
    await expect(page.locator("#chat li")).toHaveCount(0);
    await expect(page.locator("#ask-go")).toBeEnabled();
    expect(await page.evaluate(() => reportMd)).toBe("Ice floats.");
  });
}

// The server's answers for a replay: TestAReplaysReportIsServedToThePage.
test("[chat-history] a replay opens from its permalink, without a conversation", async ({ page }) => {
  const as = { "X-Drsh-Run": "run1" };
  let revisionOf = as;
  await openSaved(page, {});
  await page.route("**/reports/replay%2Fice.json", route => route.fulfill({ headers: as, json: { version: "1", question: "Why does ice float again?",
    timestamp: "2026-01-01T00:00:00Z", report: "Ice still floats.", citations: [] } }));
  await page.route("**/api/revision/replay%2Fice.json", route => route.fulfill({ headers: revisionOf, json: { html: "<p>Ice still floats.</p>", markdown: "# Again" } }));
  await page.route("**/api/chat/replay%2Fice.json", route => route.fulfill({ status: 400, body: "chat takes a run's .json name" }));
  const url = "http://drsh.test/?run=" + encodeURIComponent("replay/ice.json");
  await page.goto(url);
  await expect(page.locator("#question")).toHaveText("Why does ice float again?");
  await expect(page.locator("#report")).toContainText("Ice still floats.");
  await expect(page.locator("#outcome")).toBeHidden();
  await expect(page.locator("#revised")).toBeHidden();
  await expect(page.locator("#reshape-btn")).toBeHidden();
  await expect(page.locator("#chat li")).toHaveCount(0);
  await expect(page.locator("#ask-msg")).toHaveText("");
  expect(await page.evaluate(() => reportMd)).toBe("# Again");
  // It is held to the run it loaded like any other.
  revisionOf = { "X-Drsh-Run": "run2" };
  await page.goto(url);
  await expect(page.locator("#outcome-msg")).toContainText("was replaced by another run while it was loading");
});

// Another tab or the terminal can save or undo at any moment. Asked for apart,
// the report shown was one revision's and what Copy gave another's.
test("[chat-history] the report shown and the one copied are one revision, whatever is saved meanwhile", async ({ page }) => {
  let revision = 0;
  await openSaved(page, {});
  await page.route("**/api/chat/ice.json", route => route.fulfill({ json: [] }));
  // Each answer is the last that has its revision: a save follows it at once.
  const next = () => ++revision;
  await page.route("**/api/revision/ice.json", route => { const n = next(); return route.fulfill({ json: { revision: n, html: "<p>Revision " + n + ".</p>", markdown: "Revision " + n + "." } }); });
  await page.route("**/api/report/ice.json", route => route.fulfill({ contentType: "text/html", body: "<p>Revision " + next() + ".</p>" }));
  await page.route("**/api/edit", route => route.fulfill({ json: { edit: { note: "undid a revision", noteId: "n" + next(), revision: 99 }, waiting: [] } }));
  await page.reload();
  const same = async () => {
    const copied = await page.evaluate(() => reportMd);
    expect(await page.locator("#report").innerText()).toContain(copied);
    await expect(page.locator("#revised-msg")).toContainText(copied.replace(".", ","));
    return copied;
  };
  await expect(page.locator("#report")).toContainText("Revision");
  const first = await same();
  await page.locator("#undo").click();
  await expect(page.locator("#report")).not.toContainText(first);
  const again = await same();
  expect(await page.evaluate(() => "Revision " + askRun.revision + ".")).toBe(again);
});

// A save had the report loaded again, and that load, slow, read a revision that
// another tab saved meanwhile and this one then undid. The undo named the
// revision the page took for shown, and the undone one was shown and copied.
test("[chat-history] a slow load does not show a revision undone since", async ({ page }) => {
  let active = 1, slow = null;
  await openSaved(page, {});
  await page.route("**/api/chat/ice.json", route => route.fulfill({ json: [] }));
  await page.route("**/api/revision/ice.json", async route => {
    const n = active, body = { revision: n, html: "<p>Revision " + n + ".</p>", markdown: "Revision " + n + "." };
    if (n === 3) await new Promise(r => { slow = r; });
    await route.fulfill({ json: body });
  });
  await page.route("**/api/ask", route => {
    active = 3; // another tab's, right after this one's save of revision 2
    return route.fulfill({ json: { answer: "Saved.", html: "<p>Saved.</p>", edit: { note: "saved revision 2", noteId: "n2", revision: 2 }, waiting: [] } });
  });
  await page.route("**/api/edit", route => {
    active = 2;
    return route.fulfill({ json: { edit: { note: "undid revision 3", noteId: "n3", revision: 2 }, waiting: [] } });
  });
  await page.reload();
  await expect(page.locator("#report")).toContainText("Revision 1.");
  await page.locator("#ask-q").fill("Save it");
  await page.locator("#ask-go").click();
  await expect.poll(() => !!slow).toBe(true);
  await expect(page.locator("#ask-go")).toBeEnabled();
  await page.locator("#undo").click();
  await expect(page.locator("#report")).toContainText("Revision 2.");
  const late = page.waitForResponse("**/api/revision/ice.json");
  slow();
  await (await late).finished();
  // The page's own handling of it is over once a later task has run.
  await page.evaluate(() => new Promise(r => setTimeout(r, 50)));
  await expect(page.locator("#report")).toContainText("Revision 2.");
  await expect(page.locator("#revised-msg")).toContainText("Revision 2,");
  expect(await page.evaluate(() => [reportMd, askRun.revision])).toEqual(["Revision 2.", 2]);
});

// The .md files do not say which run they are of, and one replaced ahead of its
// .json, or after the page had checked the rest, was what Copy gave.
for (const revision of [0, 1]) {
  test("[chat-history] Copy gives the open run's Markdown, not a replaced .md's, at revision " + revision, async ({ page }) => {
    await openOf(page, allOf("run1"));
    await page.route("**/reports/*.md", route => route.fulfill({ body: "Report of run2." }));
    await page.route("**/api/revision/ice.json", route => route.fulfill({ headers: { "X-Drsh-Run": "run1" },
      json: { revision, html: "<p>Report of run1.</p>", markdown: "# Ice\n\nReport of run1, revision " + revision + ".", md: revision ? "ice.r1.md" : undefined } }));
    await page.route("**/api/edit", route => route.fulfill({ json: { edit: { note: "undid revision 1", noteId: "n1", revision: 9 }, waiting: [] } }));
    await page.addInitScript(() => Object.defineProperty(navigator, "clipboard", { value: { writeText: async text => { window.copied = text; } } }));
    await page.reload();
    const copied = async () => {
      await page.evaluate(() => { window.copied = null; });
      await page.locator("#copy").click();
      return page.evaluate(() => window.copied);
    };
    await expect(page.locator("#report")).toContainText("Report of run1.");
    expect(await copied()).toBe("# Ice\n\nReport of run1, revision " + revision + ".");
    if (!revision) return;
    // And again once an edit has the report loaded anew.
    const again = page.waitForResponse("**/api/revision/ice.json");
    await page.locator("#undo").click();
    await again;
    await expect(page.locator("#undo")).toBeEnabled();
    expect(await copied()).toBe("# Ice\n\nReport of run1, revision 1.");
  });
}

// A revision that could not be read, from a server that names no run, said the
// report could not be loaded while Copy still gave the .json's report text.
for (const [how, fulfil] of [["fails", { status: 500, body: "no" }], ["is not JSON", { contentType: "text/plain", body: "not json" }]]) {
  test("[chat-history] Copy gives nothing when the report's revision " + how, async ({ page }) => {
    await openSaved(page, {});
    await page.route("**/api/revision/ice.json", route => route.fulfill(fulfil));
    await page.addInitScript(() => Object.defineProperty(navigator, "clipboard", { value: { writeText: async text => { window.copied = text; } } }));
    await page.reload();
    await expect(page.locator("#report")).toContainText("Could not load the report");
    await page.locator("#copy").click();
    await expect(page.locator("#copy")).toHaveText("copied");
    expect(await page.evaluate(() => window.copied)).toBe("");
  });
}

test("[chat-history] a question and an edit say which run the tab loaded", async ({ page }) => {
  const sent = [];
  await openSaved(page, {});
  await page.route("**/api/chat/ice.json", route => route.fulfill({ headers: { "X-Drsh-Run": "run1" }, json: [] }));
  await page.route("**/api/revision/ice.json", route => route.fulfill({ headers: { "X-Drsh-Run": "run1" }, json: { revision: 1, html: "<p>Ice floats.</p>", markdown: "Ice floats." } }));
  for (const url of ["**/api/ask", "**/api/edit"]) {
    await page.route(url, route => { sent.push(route.request().postDataJSON().loaded, route.request().postData().length < 1000); return route.fulfill({ status: 409, body: "reload the page" }); });
  }
  // However long the report is, what is sent of it is the name it came with.
  await page.route("**/reports/ice.json", route => route.fulfill({ headers: { "X-Drsh-Run": "run1" }, json: { version: "1",
    question: "Why does ice float?", timestamp: "2026-01-01T00:00:00Z", report: "Ice floats. ".repeat(200000), citations: [] } }));
  await page.reload();
  await page.locator("#undo").click();
  await expect(page.locator("#ask-msg")).toHaveText("reload the page");
  await expect(page.locator("#ask-go")).toBeEnabled();
  await page.locator("#ask-q").fill("Why?");
  await page.locator("#ask-go").click();
  await expect.poll(() => sent.length).toBe(4);
  expect(sent).toEqual(["run1", true, "run1", true]);
});

test("[chat-history] edits that cannot be saved never fill up a question, and saved ones are not sent again", async ({ page }) => {
  const asked = [];
  let undone = 0;
  await openSaved(page, {});
  await page.route("**/api/chat/ice.json", route => route.fulfill({ json: [{ question: "First?", answer: "a", html: "<p>a</p>" }] }));
  await page.route("**/api/revision/ice.json", route => route.fulfill({ json: { revision: 1, html: "<p>Ice floats.</p>", markdown: "Ice floats." } }));
  await page.route("**/api/edit", route => { undone++; return route.fulfill({ json: { edit: { note: undoNote(undone), noteId: "n" + undone, revision: 1 }, waiting: ["n" + undone, ...route.request().postDataJSON().before.map(b => b.id)] } }); });
  // Each question saves its own edit, and all it was sent but the first.
  await page.route("**/api/ask", route => { asked.push(route.request().postDataJSON()); return route.fulfill({ json: { answer: "b", html: "<p>b</p>", edit: { note: "proposed an edit", noteId: "q" + asked.length }, waiting: ["n1"] } }); });
  await page.reload();
  await expect(page.locator("#chat .q")).toHaveText(["First?"]);
  for (let i = 1; i <= 70; i++) {
    await page.locator("#undo").click();
    await expect(page.locator("#chat .note")).toHaveCount(i);
    await expect(page.locator("#undo")).toBeEnabled();
  }
  for (const q of ["Second?", "Third?", "Fourth?"]) {
    await page.locator("#ask-q").fill(q);
    await page.locator("#ask-go").click();
    await expect.poll(() => asked.at(-1) && asked.at(-1).question).toBe(q);
    await expect(page.locator("#ask-go")).toBeEnabled();
  }
  const ids = from => Array.from({ length: 70 }, (_, i) => "n" + (i + 1)).slice(from);
  expect(asked.map(a => a.before.map(b => b.id))).toEqual([ids(0).slice(0, 50), ["n1", ...ids(50)], ["n1"]]);
  // What was done to the report goes with its question too, cut to the latest.
  expect(asked[0].turns[0].edit.length).toBeLessThanOrEqual(8200);
});

test("[chat-history] edits that cannot be saved do not keep later ones from the model", async ({ page }) => {
  const asked = [];
  let undone = 0;
  await openSaved(page, {});
  await page.route("**/api/chat/ice.json", route => route.fulfill({ json: [] }));
  await page.route("**/api/revision/ice.json", route => route.fulfill({ json: { revision: 1, html: "<p>Ice floats.</p>", markdown: "Ice floats." } }));
  // Nothing is ever saved.
  const waiting = route => route.request().postDataJSON().before.map(b => b.id);
  await page.route("**/api/edit", route => { undone++; return route.fulfill({ json: { edit: { note: undoNote(undone), noteId: "n" + undone, revision: 1 }, waiting: ["n" + undone, ...waiting(route)] } }); });
  await page.route("**/api/ask", route => { asked.push(route.request().postDataJSON()); return route.fulfill({ json: { answer: "b", html: "<p>b</p>", waiting: waiting(route) } }); });
  await page.reload();
  for (let i = 1; i <= 70; i++) {
    await page.locator("#undo").click();
    await expect(page.locator("#chat .note")).toHaveCount(i);
    await expect(page.locator("#undo")).toBeEnabled();
  }
  for (const q of ["First?", "Second?", "Third?"]) {
    await page.locator("#ask-q").fill(q);
    await page.locator("#ask-go").click();
    await expect.poll(() => asked.at(-1) && asked.at(-1).question).toBe(q);
    await expect(page.locator("#ask-go")).toBeEnabled();
  }
  const ids = (from, to) => Array.from({ length: to - from + 1 }, (_, i) => "n" + (from + i));
  const told = a => a.before.filter(b => !b.told).map(b => b.id);
  // All are told with the first question, though only the oldest are for saving.
  expect(asked.map(told)).toEqual([ids(1, 70), [], []]);
  expect(asked[0].before.filter(b => !b.later).map(b => b.id)).toEqual(ids(1, 50));
  expect(asked[1].before.map(b => b.id)).toEqual(ids(1, 50));
  expect(asked[1].turns[0].edit.endsWith(undoNote(70))).toBe(true);
});

test("[chat-history] edits saved late are saved in the order they were made", async ({ page }) => {
  const log = [];
  let undone = 0, asked = 0;
  await openSaved(page, {});
  await page.route("**/api/chat/ice.json", route => route.fulfill({ json: [] }));
  await page.route("**/api/revision/ice.json", route => route.fulfill({ json: { revision: 1, html: "<p>Ice floats.</p>", markdown: "Ice floats." } }));
  const before = route => route.request().postDataJSON().before;
  await page.route("**/api/edit", route => { undone++; return route.fulfill({ json: { edit: { note: undoNote(undone), noteId: "n" + undone, revision: 1 }, waiting: ["n" + undone, ...before(route).map(b => b.id)] } }); });
  // The first question cannot be saved either; the later ones are, as the
  // server does it: what is for saving and not there yet, as it was sent.
  await page.route("**/api/ask", route => {
    const all = before(route), ok = ++asked > 1;
    if (ok) log.push(...all.filter(b => !b.later && !log.includes(b.id)).map(b => b.id));
    return route.fulfill({ json: { answer: "b", html: "<p>b</p>", waiting: all.filter(b => b.later || !ok).map(b => b.id) } });
  });
  await page.reload();
  for (let i = 1; i <= 70; i++) {
    await page.locator("#undo").click();
    await expect(page.locator("#chat .note")).toHaveCount(i);
    await expect(page.locator("#undo")).toBeEnabled();
  }
  for (const n of [1, 2, 3]) {
    await page.locator("#ask-q").fill("Question " + n + "?");
    await page.locator("#ask-go").click();
    await expect.poll(() => asked).toBe(n);
    await expect(page.locator("#ask-go")).toBeEnabled();
  }
  expect(log).toEqual(Array.from({ length: 70 }, (_, i) => "n" + (i + 1)));
});

// One click on "cancel run" after the research threw away nearly all of a
// run, as one Esc did in the terminal: a resume asks every model phase
// again. There the first click warns and only a second cancels; another
// click takes the warning back. Before the analysis one click cancels.
async function countCancels(page) {
  const posts = [];
  await page.route("**/api/cancel*", route => { posts.push(route.request().url()); return route.fulfill({ status: 200, body: "" }); });
  return posts;
}

test("[cancel-confirm] after the research, cancelling takes a second click", async ({ page }) => {
  await serve(page, before(e => e.type === "phase" && e.phase === "Analyze") + 1);
  const posts = await countCancels(page);
  const cancel = page.locator("#cancel"), warn = page.locator('[data-feature="cancel-confirm"]');
  await expect(cancel).toBeVisible();
  await cancel.click();
  await expect(warn).toBeVisible();
  await expect(warn).toContainText("a resume keeps the searches, the analysis and fact-check start over");
  await expect(cancel).toHaveText("confirm cancel");
  expect(posts).toHaveLength(0);
  // Another click is the reader moving on: the next one asks again.
  await page.locator("#question").click();
  await expect(warn).toBeHidden();
  await expect(cancel).toHaveText("cancel run");
  await cancel.click();
  expect(posts).toHaveLength(0);
  await cancel.click();
  await expect.poll(() => posts.length).toBe(1);
});

test("[cancel-confirm] during the research one click cancels", async ({ page }) => {
  await serve(page, before(e => e.type === "phase" && e.phase === "Analyze"));
  const posts = await countCancels(page);
  await page.locator("#cancel").click();
  await expect.poll(() => posts.length).toBe(1);
  await expect(page.locator('[data-feature="cancel-confirm"]')).toBeHidden();
});

test("[cancel-confirm] a reshape, which keeps no searches, cancels on one click", async ({ page }) => {
  const at = run[0].time;
  await serve(page, 0, [{ type: "start", time: at, question, reshape: true }, { type: "phase", time: at, phase: "Summarize", detail: "Writing the report" }]);
  const posts = await countCancels(page);
  await expect(page.locator("#cancel")).toBeVisible();
  await page.locator("#cancel").click();
  await expect.poll(() => posts.length).toBe(1);
  await expect(page.locator('[data-feature="cancel-confirm"]')).toBeHidden();
});

test("[report-images] only approved local image markup remains, with the image outcome in the header", async ({ page }) => {
  const hash = "a".repeat(64);
  const file = "ice.assets/image-" + hash + ".png";
  await openSaved(page, { images: { approved: [{ file, sha256: hash, verdict: "approved" }] } }, {
    html: '<p>Ice floats.</p><img src="' + file + '" alt="Ice illustration"><img src="https://example.org/tracker.png"><img src="other.assets/image-' + hash + '.png"><p>Illustration credit</p>'
  });
  await expect(page.locator("#image-status")).toHaveText("Images: 1 approved");
  await expect(page.locator("#report img")).toHaveCount(1);
  await expect(page.locator("#report img")).toHaveAttribute("src", "/reports/" + encodeURIComponent(file));
  await expect(page.locator("#report")).toContainText("Illustration credit");

  const spaced = "Bridge report.assets/image-" + hash + ".png";
  await openSaved(page, { images: { approved: [{ file: spaced, sha256: hash, verdict: "approved" }] } }, {
    html: '<p>Ice floats.</p><img src="Bridge%20report.assets/image-' + hash + '.png" alt="Spaced illustration">'
  });
  await expect(page.locator("#report img")).toHaveCount(1);
  await expect(page.locator("#report img")).toHaveAttribute("src", "/reports/" + encodeURIComponent(spaced));

  await openSaved(page, { images: { approved: [{ file, sha256: hash, verdict: "approved" }] } }, {
    images: { reason: "some captured images are missing or invalid" },
    html: "<p>Ice floats.</p>"
  });
  await expect(page.locator("#image-status")).toHaveText("Images: 0 approved; some captured images are missing or invalid");
  await expect(page.locator("#report img")).toHaveCount(0);

  await openSaved(page, { images: { approved: [{ file, sha256: hash, verdict: "approved" }] } }, {
    revision: 1,
    images: { reason: "some captured image anchors changed" },
    html: "<p>Ice floats. Edited paragraph without original image.</p>"
  });
  await expect(page.locator("#image-status")).toHaveText("Images: 0 approved; some captured image anchors changed");
  await expect(page.locator("#report img")).toHaveCount(0);
});

// The words are ui.searchChip's, tested on the same setups in
// TestSearchChipNamesEveryEngine (internal/ui).
test("[search-chip] the search chip names every engine without its host, and is never cut", async ({ page }) => {
  let info;
  await serve(page);
  await page.route("**/api/info", route => route.fulfill({ json: { model: "vendor/a-model-with-a-long-name", line: "m", settings: [], ...info } }));
  const chip = page.locator("#setup-search"), text = chip.locator(".v");
  const show = async (search, pages) => { info = { search, pages }; await page.evaluate(() => loadSetup()); };
  await page.setViewportSize({ width: 901, height: 800 });
  for (const [search, pages, want] of [
    ["searxng (127.0.0.1:7995), then openserp (127.0.0.1:7000)", "direct", "searxng, then openserp + direct"],
    ["searxng (127.0.0.1:7995), then exa", "direct", "searxng, then exa + direct"],
    ["searxng (127.0.0.1:7995), then exa, then openserp (127.0.0.1:7000)", "direct", "searxng, then exa, then openserp + direct"],
    ["searxng (a.example, b.example), then exa", "firecrawl (localhost:3002)", "searxng, then exa + firecrawl"],
  ]) {
    await show(search, pages);
    await expect(text).toHaveText(want);
    await expect(chip).toHaveAttribute("title", "Search: " + search + "\nPage text: " + pages);
    expect(await text.evaluate(v => v.scrollWidth <= v.clientWidth && v.scrollHeight <= v.clientHeight)).toBe(true);
  }
  // With no fallback the chip reads as it did, on one line.
  for (const [search, pages, want] of [
    ["searxng (a.example, b.example)", "snippets only", "searxng · snippets only"],
    ["exa", "page text included", "exa"],
    ["off (model suggests URLs)", "direct", "off + direct"],
  ]) {
    await show(search, pages);
    await expect(text).toHaveText(want);
    await expect(text).toHaveCSS("white-space", "nowrap");
  }
});

test("[evidence-strength] the Audit rates the evidence behind each claim and approved statement, and why", async ({ page }) => {
  await openSaved(page, {
    analysis: {
      claims: [{ id: "c1", claim: "Ice is less dense than water.", status: "supported" }, { id: "c2", claim: "Lakes freeze from the top.", status: "supported" }],
      conclusions: [{ statement: "Ice floats.", claims: ["c1", "c2"] }, { statement: "Ice sinks.", claims: ["c2"], blocked: "it does not follow" }],
    },
    evidence_strength: {
      claims: [{ id: "c1", score: 75, band: "strong", reasons: ["2 distinct sites or owners"] }, { id: "c2", score: 35, band: "weak", reasons: ["1 distinct site or owner", "only search snippets read"] }],
      units: [{ id: "k1", score: 35, band: "weak", reasons: ["set by c2, its weakest claim"] }],
    },
  });
  await page.locator("label[for=v-audit]").click();
  await expect(page.locator("#unit-k1 .strength")).toHaveText("Evidence strength: 35/100, weak (set by claim #2, its weakest claim)");
  await expect(page.locator("#unit-k2 .strength")).toHaveCount(0);
  await page.locator("#claims .claim-row").nth(1).click();
  await expect(page.locator("#inspector .strength")).toHaveText("Evidence strength: 35/100, weak (1 distinct site or owner; only search snippets read)");
  await expect(page.locator("#report")).not.toContainText("Evidence strength");
});

test("[evidence-strength] a run saved without scores shows none", async ({ page }) => {
  await openSaved(page, claimsOf("supported"));
  await page.locator("label[for=v-audit]").click();
  await page.locator("#claims .claim-row").click();
  await expect(page.locator("#inspector .lead")).toBeVisible();
  await expect(page.locator(".strength")).toHaveCount(0);
});
