// The serve page's live frame, driven through a run's events, checked for
// each feature it shares with the terminal UI. docs/surfaces.md lists the
// features; every test names the one it covers in brackets, and
// TestSurfacesParity (internal/ui) fails when a listed feature has no test
// here. The page is the file in the tree, and every request it makes is
// answered below: nothing reaches a network or a drsh.
import { test, expect } from "@playwright/test";
import { readFileSync } from "node:fs";

const pageHTML = readFileSync(new URL("../index.html", import.meta.url), "utf8");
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

// openSaved opens a saved run on its own page.
async function openSaved(page, saved) {
  await page.route("**/*", route => {
    const u = new URL(route.request().url());
    if (u.host !== "drsh.test") return route.abort();
    switch (u.pathname) {
    case "/": return route.fulfill({ contentType: "text/html", body: pageHTML });
    case "/api/info": return route.fulfill({ json: {} });
    case "/api/runs": return route.fulfill({ json: [] });
    case "/api/report/ice.json": return route.fulfill({ contentType: "text/html", body: "<p>Ice floats.</p>" });
    case "/api/revision/ice.json": return route.fulfill({ json: {} });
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
    seen.push(`${route.request().method()} ${u.pathname}`);
    switch (u.pathname) {
    case "/": return route.fulfill({ contentType: "text/html", body: pageHTML });
    case "/api/info": return route.fulfill({ json: {} });
    case "/api/runs": return route.fulfill({ json: [] });
    case "/api/report/legacy.json": return route.fulfill({ contentType: "text/html", body: "<h2>Answer</h2><p>Legacy answer.</p>" });
    case "/api/report/empty-report.json": return route.fulfill({ status: 404, body: "this run has no report" });
    case "/api/report/server-rejected.json": return route.fulfill({ status: 400, body: "server-rejected.json is not a finished research run" });
    case "/api/revision/legacy.json":
    case "/api/revision/empty-report.json":
    case "/api/revision/server-rejected.json":
      return route.fulfill({ json: {} });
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

  // If the server still rejects /api/report/<name> with 400, show the error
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

  // A valid finished run whose summarizer wrote nothing (404 from /api/report)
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
    runs: [{ path: "fjords.json", question: "How do fjords form?", title: "Fjord Formation", run_date: "2026-04-01T00:00:00Z", state: "complete" }],
    related: [{ path: "glaciers.json", question: "How fast do glaciers erode rock?", title: "Glacial Erosion", run_date: "2026-04-02T00:00:00Z", state: "complete" }],
    skipped: [],
    unread: 0,
  };

  await page.route("**/*", route => {
    const u = new URL(route.request().url());
    if (u.host !== "drsh.test") return route.abort();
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
  await expect(page.locator("#kb-results")).toContainText("Related past runs (1)");
  await expect(page.locator('#kb-results a[href="/?run=fjords.json"]')).toBeVisible();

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
    await page.route("**/api/report/" + name, route => report ? route.fulfill({ contentType: "text/html", body: "<p>" + report + "</p>" }) : route.fulfill({ status: 404, body: "" }));
    await page.route("**/api/revision/" + name, route => route.fulfill({ json: reshape ? { reshape } : {} }));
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
