// The serve page's setup line: what a run will use, as /api/info describes
// it. Not a run feature shared with the terminal (docs/surfaces.md), so it
// lives outside parity.spec.js, but for the search chip, which is one. Hermetic like it: every request is answered
// here.
import { test, expect } from "@playwright/test";
import { pageHTML, staticFile } from "./page.js";

const base = { search: "searxng (public instances)", pages: "snippets only", settings: [] };

async function serve(page, info) {
  await page.route("**/*", route => {
    const u = new URL(route.request().url());
    if (u.host !== "drsh.test") return route.abort();
    if (u.pathname.startsWith("/static/")) return route.fulfill(staticFile(u.pathname));
    switch (u.pathname) {
    case "/": return route.fulfill({ contentType: "text/html", body: pageHTML });
    case "/api/info": return route.fulfill({ json: { ...base, ...info } });
    case "/api/runs": return route.fulfill({ json: [] });
    case "/api/events": return route.fulfill({ headers: { "Content-Type": "text/event-stream" }, body: "retry: 86400000\n\n" });
    }
    return route.fulfill({ status: 404, body: "" });
  });
  await page.goto("http://drsh.test/");
  await expect(page.locator("#setup")).toBeVisible();
}

// A run through the Pi extension's bridge was named "via 127.0.0.1", the
// bridge's address: the page names the harness, the model and its provider,
// as the report does.
test("under a harness the model reads as the report names it", async ({ page }) => {
  await serve(page, { model: "someprov/vendor/model-x", provider: "someprov", harness: "Pi", line: "Pi vendor/model-x (someprov)" });
  await expect(page.locator("#setup-model")).toHaveAttribute("title", "Model Pi vendor/model-x (someprov)");
});

test("a loopback endpoint names no provider", async ({ page }) => {
  await serve(page, { model: "model-x", provider: "", line: "model-x" });
  await expect(page.locator("#setup-model")).toHaveAttribute("title", "Model model-x");
});

test("a remote endpoint is named after via", async ({ page }) => {
  await serve(page, { model: "model-x", provider: "api.example.com", line: "model-x via api.example.com" });
  await expect(page.locator("#setup-model")).toHaveAttribute("title", "Model model-x via api.example.com");
});

// The model menu, on a server that keeps the saved models as drsh does.
async function serveModels(page, srv) {
  await page.route("**/*", async route => {
    const u = new URL(route.request().url());
    if (u.host !== "drsh.test") return route.abort();
    if (u.pathname.startsWith("/static/")) return route.fulfill(staticFile(u.pathname));
    switch (u.pathname) {
    case "/": return route.fulfill({ contentType: "text/html", body: pageHTML });
    case "/api/info":
      if (srv.broken) return route.fulfill({ status: 500, body: srv.broken + "\n" });
      return route.fulfill({ json: { ...base, settings: srv.settings || [], model: srv.models[0].model, line: srv.models[0].model } });
    case "/api/models": return route.fulfill({ json: { models: srv.models, note: srv.note } });
    case "/api/model": {
      if (srv.refuse) return route.fulfill({ status: 400, body: srv.refuse + "\n" });
      const { id } = route.request().postDataJSON();
      srv.picked = id;
      srv.models = [srv.models.find(m => m.id === id), ...srv.models.filter(m => m.id !== id)].map((m, i) => ({ ...m, current: i === 0 }));
      return route.fulfill({ json: { models: srv.models, note: srv.note } });
    }
    case "/api/runs": return route.fulfill({ json: [] });
    case "/api/events": return route.fulfill({ headers: { "Content-Type": "text/event-stream" }, body: srv.events || "retry: 86400000\n\n" });
    }
    return route.fulfill({ status: 404, body: "" });
  });
  await page.goto("http://drsh.test/");
  await expect(page.locator("#setup")).toBeVisible();
}
const saved = () => [{ id: "a", model: "model-a", provider: "prov-a", current: true }, { id: "b", model: "model-b", provider: "prov-b" }];
const depth = { key: "mode", label: "depth", start: true, value: "standard", default: "standard",
  choices: [{ value: "standard", label: "standard" }, { value: "deep", label: "deep" }] };

test("setting controls expose the server's help as tooltips", async ({ page }) => {
  const mode = { ...depth, help: "Description of research depth." };
  const topics = { key: "topics", label: "sub-topics", start: true, value: "0", default: "0",
    help: "Description of sub-topic counts.", choices: [0, 1, 2, 3, 4].map(n => ({ value: String(n), label: String(n) })) };
  await serve(page, { model: "test-model", settings: [mode, topics] });
  await expect(page.locator("#start-settings .group")).toHaveAttribute("title", mode.help);
  await expect(page.locator("#more-settings .field")).toHaveAttribute("title", topics.help);
});

test("a model picked in the menu is saved and shown, and the form keeps its choices", async ({ page }) => {
  const srv = { models: saved(), settings: [depth] };
  await serveModels(page, srv);
  await page.locator("#start-settings label", { hasText: "deep" }).click();
  await page.locator("#setup-model").click();
  const rows = page.locator(".model-row");
  await expect(rows).toHaveCount(2);
  await expect(rows.first()).toBeDisabled();
  await expect(rows.first()).toContainText("prov-a · current");
  await expect(page.locator("#model-panel")).toContainText("drsh model");
  await rows.nth(1).click();
  await expect(page.locator("#setup-model .v")).toHaveText("model-b");
  await expect(page.locator("#model-panel")).toBeHidden();
  expect(srv.picked).toBe("b");
  await expect(page.locator("#start-settings input[value=deep]")).toBeChecked();
});

test("a pick the environment overrides says so and stays open", async ({ page }) => {
  await serveModels(page, { models: saved(), note: "the environment overrides this choice" });
  await page.locator("#setup-model").click();
  await page.locator(".model-row").nth(1).click();
  await expect(page.locator(".model-row").first()).toContainText("model-b");
  await expect(page.locator("#model-panel .warn")).toHaveText("the environment overrides this choice");
});

test("a refused pick says why and leaves the model", async ({ page }) => {
  await serveModels(page, { models: saved(), refuse: "not one of the saved models" });
  await page.locator("#setup-model").click();
  await page.locator(".model-row").nth(1).click();
  await expect(page.locator("#model-panel .err")).toHaveText("not one of the saved models");
  await expect(page.locator(".model-row").nth(1)).toBeEnabled();
  await expect(page.locator("#setup-model .v")).toHaveText("model-a");
});

test("Esc and a click outside shut the menu", async ({ page }) => {
  await serveModels(page, { models: saved() });
  await page.locator("#setup-model").click();
  await expect(page.locator(".model-row")).toHaveCount(2);
  await page.keyboard.press("Escape");
  await expect(page.locator("#model-panel")).toBeHidden();
  await expect(page.locator("#setup-model")).toBeFocused();
  await page.locator("#setup-model").click();
  await expect(page.locator("#model-panel")).toBeVisible();
  await page.locator("h1.heading").click({ position: { x: 5, y: 5 } });
  await expect(page.locator("#model-panel")).toBeHidden();
});

test("during a run the menu says the run keeps its model", async ({ page }) => {
  const start = { type: "start", time: new Date().toISOString(), question: "q" };
  await serveModels(page, { models: saved(), events: "retry: 86400000\nid: 1\ndata: " + JSON.stringify(start) + "\n\n" });
  await expect(page.locator("#run")).toBeVisible();
  await page.locator("#setup-model").click();
  await expect(page.locator("#model-panel")).toContainText("The run in progress keeps its model");
});

// The form sent every setting as it was when the page loaded: with the
// ceiling lowered since, the launch was refused for a value nobody chose.
test("a launch from an open tab follows the configuration, and keeps what was chosen", async ({ page }) => {
  const conc = (value, ...values) => ({ key: "concurrency", label: "at once", start: true, value, default: value, choices: values.map(v => ({ value: v, label: v })) });
  const srv = { models: saved(), settings: [depth, conc("3", "1", "2", "3")] };
  await serveModels(page, srv);
  await page.locator("#start-settings label", { hasText: "deep" }).click();
  srv.settings = [depth, conc("1", "1")];
  const sent = page.waitForRequest("**/api/run");
  await page.locator("#q").fill("a question");
  await page.locator("#go").click();
  expect((await sent).postDataJSON().settings).toEqual({ mode: "deep", concurrency: "1" });
});

// A choice the configuration happened to match for a while is still a choice.
test("a chosen setting stays through two configuration changes", async ({ page }) => {
  const conc = (value, ...values) => ({ key: "concurrency", label: "at once", start: true, value, default: value, choices: values.map(v => ({ value: v, label: v })) });
  const srv = { models: saved(), settings: [depth, conc("3", "1", "2", "3")] };
  await serveModels(page, srv);
  await page.locator("#more").click();
  const sent = [];
  page.on("request", r => { if (r.url().endsWith("/api/run")) sent.push(r.postDataJSON().settings.concurrency); });
  const launch = async n => { await page.locator("#q").fill("a question"); await page.locator("#go").click(); await expect.poll(() => sent.length).toBe(n); };
  await page.evaluate(() => setStart("concurrency", "2"));
  srv.settings = [depth, conc("2", "1", "2")];
  await launch(1);
  srv.settings = [depth, conc("3", "1", "2", "3")];
  await launch(2);
  expect(sent).toEqual(["2", "2"]);
});

// 1200 was offered only as the configured value: chosen, it is still a count
// the server takes once the configuration names another.
test("a chosen count outside the presets stays, until the bounds exclude it", async ({ page }) => {
  const words = (value, max) => ({ key: "words", label: "words", start: true, count: true, max, value, default: "0",
    choices: ["0", "300", "600", "1000", value, "2500"].map(v => ({ value: v, label: v })) });
  const srv = { models: saved(), settings: [depth, words("1200", 5000)] };
  await serveModels(page, srv);
  await page.locator("#more").click();
  const select = page.locator("#more-settings select");
  await select.selectOption("1000");
  await select.selectOption("1200");
  const sent = [];
  page.on("request", r => { if (r.url().endsWith("/api/run")) sent.push(r.postDataJSON().settings.words); });
  const launch = async n => { await page.locator("#q").fill("a question"); await page.locator("#go").click(); await expect.poll(() => sent.length).toBe(n); };
  srv.settings = [depth, words("1500", 5000)];
  await launch(1);
  await expect(select).toHaveValue("1200");
  srv.settings = [depth, words("1100", 1150)];
  await launch(2);
  await expect(select).toHaveValue("1100");
  expect(sent).toEqual(["1200", "1100"]);
});

// Words and pages are one length asked two ways (ui.Setting.Excludes): a
// positive one chosen puts the other at auto, so the launch never sends the
// pair the run refuses, a configured length included.
test("a length in pages puts words at auto, and words put pages back", async ({ page }) => {
  const count = (key, value, ...values) => ({ key, label: key, start: true, count: true, value, default: "0",
    excludes: key === "words" ? "pages" : "words", choices: ["0", ...values].map(v => ({ value: v, label: v === "0" ? "auto" : v })) });
  const srv = { models: saved(), settings: [depth, count("words", "1000", "300", "600", "1000", "1500"), count("pages", "0", "5", "10", "15", "20")] };
  await serveModels(page, srv);
  await page.locator("#more").click();
  const sent = [];
  page.on("request", r => { if (r.url().endsWith("/api/run")) sent.push(r.postDataJSON().settings); });
  const launch = async n => { await page.locator("#q").fill("a question"); await page.locator("#go").click(); await expect.poll(() => sent.length).toBe(n); };
  const [words, pages] = [page.locator("#more-settings select").nth(0), page.locator("#more-settings select").nth(1)];
  await pages.selectOption("10");
  await expect(words).toHaveValue("0");
  await launch(1);
  await words.selectOption("300");
  await expect(pages).toHaveValue("0");
  await launch(2);
  expect(sent.map(s => [s.words, s.pages])).toEqual([["0", "10"], ["300", "0"]]);
});

// A refresh overtaken by a later one settled without its answer, and the
// launch waiting on it went out with the settings from before both; waiting
// for both, it hung on the first after the later one was on the page.
test("a double-click launches once, with the configuration that came last", async ({ page }) => {
  const conc = (...values) => ({ key: "concurrency", label: "at once", start: true, count: true, min: 1, max: +values.at(-1),
    value: values.at(-1), default: values.at(-1), choices: values.map(v => ({ value: v, label: v })) });
  const info = settings => ({ json: { ...base, settings, model: "model-a", line: "model-a" } });
  await serveModels(page, { models: saved(), settings: [depth, conc("1", "2", "3")] });
  const sent = [], asked = [];
  await page.route("**/api/run", route => { sent.push(route.request().postDataJSON()); return route.fulfill({ status: 202, body: "" }); });
  await page.route("**/api/info", route => { asked.push(route); });
  await page.locator("#q").fill("a question");
  await page.locator("#go").dblclick();
  await expect.poll(() => asked.length).toBe(1);
  // Another refresh overtakes the launch's, as a switch of model does.
  await page.evaluate(() => { loadSetup(); });
  await expect.poll(() => asked.length).toBe(2);
  // It has the launch wait for its own answer, and the first is never given.
  await page.evaluate(() => new Promise(done => setTimeout(done, 50)));
  expect(sent).toEqual([]);
  await asked[1].fulfill(info([depth, conc("1")]));
  await expect.poll(() => sent.length).toBe(1);
  expect(sent[0].settings.concurrency).toBe("1");
  await page.evaluate(() => new Promise(done => setTimeout(done, 50)));
  expect(sent.length).toBe(1);
  // The next press is a launch of its own; unanswered, it says so.
  await page.locator("#go").click();
  await expect.poll(() => asked.length).toBe(3);
  await asked[2].abort();
  await expect(page.locator("#msg")).toHaveText("The server did not answer.");
  expect(sent.length).toBe(1);
});

// The server takes its run slot before it loads the configuration, which can
// wait on a password manager: the page looked idle, with no way to cancel.
test("a launch being prepared shows, and can be cancelled", async ({ page }) => {
  let launched, cancelled = 0;
  // A stream that stays open, for the test to speak on.
  await page.addInitScript(() => { window.EventSource = class extends EventTarget { constructor() { super(); window.stream = this; } }; });
  await serveModels(page, { models: saved(), settings: [depth] });
  const tell = on => page.evaluate(launch => { stream.dispatchEvent(new MessageEvent("preparing", { data: JSON.stringify({ launch }) })); }, on ? "theirs" : "");
  // A tab that launched nothing shows it too.
  await page.evaluate(() => stream.onopen());
  await tell(true);
  await expect(page.locator("#state-text")).toHaveText("starting");
  await expect(page.locator("#go")).toBeDisabled();
  await page.setViewportSize({ width: 390, height: 700 });
  await expect(page.locator("#setup-model")).toBeVisible();
  await expect(page.locator("#cancel-start")).toBeInViewport({ ratio: 1 });
  await expect(page.locator("#theme")).toBeInViewport({ ratio: 1 });
  await tell(false);
  await expect(page.locator("#state-text")).toHaveText("idle");
  await expect(page.locator("#cancel-start")).toBeHidden();
  await page.route("**/api/run", route => { launched = route; });
  await page.route("**/api/cancel*", route => { cancelled++; return route.fulfill({ status: 202, body: "" }); });
  await page.locator("#q").fill("a question");
  await page.locator("#go").click();
  await expect.poll(() => !!launched).toBe(true);
  await tell(true);
  await page.locator("#cancel-start").click();
  await expect.poll(() => cancelled).toBe(1);
  await launched.fulfill({ status: 503, body: "The run was cancelled before it started.\n" });
  await tell(false);
  await expect(page.locator("#msg")).toHaveText("The run was cancelled before it started.");
  await expect(page.locator("#cancel-start")).toBeHidden();
  await expect(page.locator("#go")).toBeEnabled();
  // Once the run starts, the end of the preparing leaves it running.
  await tell(true);
  await page.evaluate(() => handle({ type: "start", time: new Date().toISOString(), question: "q" }));
  await tell(false);
  await expect(page.locator("#state-text")).toHaveText("researching");
  await expect(page.locator("#cancel")).toBeVisible();
  await expect(page.locator("#cancel-start")).toBeHidden();
});

// The press first asks for the configuration now, which can wait on a password
// manager too, before the server has a launch to cancel.
test("a launch cancelled while the configuration is refreshed is never sent", async ({ page }) => {
  await serveModels(page, { models: saved(), settings: [depth] });
  const sent = [], held = [];
  let cancels = 0;
  await page.route("**/api/run", route => { sent.push(route.request().postDataJSON()); return route.fulfill({ status: 202, body: "" }); });
  await page.route("**/api/cancel*", route => { cancels++; return route.fulfill({ status: 409, body: "" }); });
  await page.route("**/api/info", route => { held.push(route); });
  await page.locator("#q").fill("a question");
  await page.locator("#go").click();
  await expect(page.locator("#state-text")).toHaveText("starting");
  await expect(page.locator("#go")).toBeDisabled();
  await page.locator("#cancel-start").click();
  await expect(page.locator("#msg")).toHaveText("The run was cancelled before it started.");
  await expect(page.locator("#cancel-start")).toBeHidden();
  await expect(page.locator("#go")).toBeEnabled();
  await held[0].fulfill({ json: { ...base, settings: [depth], model: "model-b", line: "model-b" } });
  await expect(page.locator("#setup-model")).toContainText("model-b");
  expect(sent).toEqual([]);
  expect(cancels).toBe(0);
  // The next press is a launch of its own.
  await page.locator("#go").click();
  await expect.poll(() => held.length).toBe(2);
  await held[1].fulfill({ json: { ...base, settings: [depth], model: "model-b", line: "model-b" } });
  await expect.poll(() => sent.length).toBe(1);
});

// A cancel can reach the server before its launch, which the server then
// refuses (TestACancelBeforeItsLaunchRefusesIt): it must name it, however
// often it is pressed.
test("a pending launch's cancel names it, every time", async ({ page }) => {
  await serveModels(page, { models: saved(), settings: [depth] });
  const cancels = [];
  let launched;
  await page.route("**/api/run", route => { launched = route; });
  await page.route("**/api/cancel*", route => { cancels.push(new URL(route.request().url()).searchParams.get("launch")); return route.fulfill({ status: 409, body: "" }); });
  await page.locator("#q").fill("a question");
  await page.locator("#go").click();
  await expect.poll(() => !!launched).toBe(true);
  const { launch } = launched.request().postDataJSON();
  for (let n = 1; n <= 2; n++) {
    await page.locator("#cancel-start").click();
    await expect.poll(() => cancels).toEqual(Array(n).fill(launch));
  }
  await launched.fulfill({ status: 503, body: "The run was cancelled before it started.\n" });
  await expect(page.locator("#msg")).toHaveText("The run was cancelled before it started.");
});

// Two tabs launched at once: the one the server refused cancelled the
// other's. The server here keeps one slot, by name, as drsh does.
test("the cancel of a refused launch leaves the other tab's", async ({ page, context }) => {
  const other = await context.newPage(), refused = [], cancels = [];
  let slot = null;
  for (const p of [other, page]) {
    await serveModels(p, { models: saved(), settings: [depth] });
    await p.route("**/api/run", route => {
      const { launch } = route.request().postDataJSON();
      if (slot) { refused.push(route); return; }
      slot = { launch, route };
    });
    await p.route("**/api/cancel*", async route => {
      const id = new URL(route.request().url()).searchParams.get("launch");
      cancels.push(id);
      if (id && id !== slot.launch) return route.fulfill({ status: 409, body: "that run is not active\n" });
      await slot.route.fulfill({ status: 503, body: "cancelled\n" });
      return route.fulfill({ status: 202, body: "" });
    });
    await p.locator("#q").fill("a question");
    await p.locator("#go").click();
    await expect.poll(() => !!slot).toBe(true);
  }
  await expect.poll(() => refused.length).toBe(1);
  await page.locator("#cancel-start").click();
  await expect.poll(() => cancels.length).toBe(1);
  expect(cancels[0]).not.toBe(slot.launch);
  await refused[0].fulfill({ status: 409, body: "a run is already active\n" });
  await expect(page.locator("#msg")).toHaveText("a run is already active");
  await expect(other.locator("#state-text")).toHaveText("starting");
  await expect(other.locator("#msg")).toHaveText("");
});

// A tab whose last launch was an instant one, or was refused, went on with
// the next questions step it saw: another tab's.
for (const [name, mode, status] of [["an instant run", "instant", 202], ["a refused launch", "standard", 409]]) {
  test(`after ${name} a tab leaves another tab's questions step to it`, async ({ page }) => {
    await page.addInitScript(() => { window.EventSource = class extends EventTarget { constructor() { super(); window.stream = this; } }; });
    const instant = { ...depth, value: mode, choices: [...depth.choices, { value: "instant", label: "instant" }] };
    await serveModels(page, { models: saved(), settings: [instant] });
    const sent = [];
    let answer;
    await page.route("**/api/run", route => { sent.push(route.request().postDataJSON()); answer = () => route.fulfill({ status, body: "a run is already active\n" }); });
    await page.locator("#q").fill("a question");
    await page.locator("#go").click();
    await expect.poll(() => sent.length).toBe(1);
    if (status === 202) await answer();
    await page.evaluate(async () => {
      const time = new Date(Date.now() + 1000).toISOString();
      for (const e of [{ type: "start", question: "theirs", clarify_only: true, launch: "theirs" }, { type: "clarify", questions: [] }, { type: "done", status: "complete" }]) {
        stream.onmessage({ data: JSON.stringify({ time, ...e }) });
        await new Promise(next => setTimeout(next));
      }
    });
    if (status === 409) await answer();
    await page.waitForTimeout(400);
    expect(sent.length).toBe(1);
  });
}

// The stream says the preparing is over only after the lines of the run: a
// questions step that ended within them had its plan dropped.
test("a questions step over at once goes on to its plan, once", async ({ page }) => {
  await page.addInitScript(() => { window.EventSource = class extends EventTarget { constructor() { super(); window.stream = this; } }; });
  await serveModels(page, { models: saved(), settings: [depth] });
  const sent = [];
  await page.route("**/api/run", route => { sent.push(route.request().postDataJSON()); return route.fulfill({ status: 202, body: "" }); });
  await page.locator("#q").fill("a question");
  await page.locator("#go").click();
  await expect.poll(() => sent.length).toBe(1);
  // Each in a task of its own, as a stream delivers them.
  await page.evaluate(async launch => {
    const now = new Date(Date.now() + 1000).toISOString(), preparing = launch => stream.dispatchEvent(new MessageEvent("preparing", { data: JSON.stringify({ launch }) }));
    preparing(launch);
    for (const e of [{ type: "start", question: "a question", clarify_only: true, launch }, { type: "clarify", questions: [] }, { type: "done", status: "complete" }]) {
      stream.onmessage({ data: JSON.stringify({ time: now, ...e }) });
      await new Promise(next => setTimeout(next));
    }
    preparing("");
  }, sent[0].launch);
  await expect.poll(() => sent.length).toBe(2);
  await page.waitForTimeout(300);
  expect(sent.map(b => [!!b.clarify_only, !!b.plan_only])).toEqual([[true, false], [false, true]]);
});

// Only Research and Start research were held while another tab's launch was
// prepared: Resume sent a second one, and showed the refusal.
test("no launch button works while another tab's launch is prepared", async ({ page }) => {
  await page.addInitScript(() => { window.EventSource = class extends EventTarget { constructor() { super(); window.stream = this; } }; });
  await serveModels(page, { models: saved(), settings: [depth] });
  const sent = [];
  await page.route("**/api/run", route => { sent.push(route.request().postDataJSON()); return route.fulfill({ status: 202, body: "" }); });
  await page.route("**/api/runs", route => route.fulfill({ json: [{ name: "q-1.ab12.partial.json", interrupted: true, modified: new Date().toISOString() }] }));
  const tell = on => page.evaluate(launch => { stream.dispatchEvent(new MessageEvent("preparing", { data: JSON.stringify({ launch }) })); }, on ? "theirs" : "");
  await tell(true);
  // Drawn while it is prepared, and there before it.
  await page.evaluate(() => loadRuns());
  const resume = page.getByRole("button", { name: "resume" });
  await expect(resume).toBeDisabled();
  await tell(false);
  await expect(resume).toBeEnabled();
  await tell(true);
  await expect(resume).toBeDisabled();
  for (const id of ["go", "start", "refine-go", "clarify-go"]) expect(await page.locator("#" + id).isDisabled(), id).toBe(true);
  await page.locator("#q").fill("a question");
  await page.locator("#q").press("Enter");
  await tell(false);
  expect(sent).toEqual([]);
  await resume.click();
  await expect.poll(() => sent).toEqual([{ resume: "q-1.ab12.partial.json", launch: expect.any(String) }]);
});

// The steps after the first carried its settings: with the ceiling lowered
// in between, the answers or the reviewed plan were refused.
test("the plan after the questions, and the run after the plan, fit a lowered ceiling", async ({ page }) => {
  const conc = (...values) => ({ key: "concurrency", label: "at once", start: true, count: true, min: 1, max: +values.at(-1),
    value: values.at(-1), default: values.at(-1), choices: values.map(v => ({ value: v, label: v })) });
  const srv = { models: saved(), settings: [depth, conc("1", "2", "3")] };
  await serveModels(page, srv);
  const sent = [];
  await page.route("**/api/run", route => { sent.push(route.request().postDataJSON()); return route.fulfill({ status: 202, body: "" }); });
  await page.route("**/api/plan", route => route.fulfill({ json: { ...route.request().postDataJSON().plan, per_topic: 3, settings: [] } }));
  const step = (start, event) => page.evaluate(([start, event]) => {
    const at = new Date(Date.now() + 5000).toISOString();
    handle({ type: "start", time: at, ...start });
    handle(event);
    handle({ type: "done", time: at, status: "complete" });
  }, [start, event]);
  const questions = [{ id: "q1", text: "Which coast?", options: ["east", "west"] }];
  await step({ question: "q", clarify_only: true, settings: { mode: "deep", concurrency: "3" } }, { type: "clarify", questions });
  await expect(page.locator("#clarify")).toBeVisible();
  srv.settings = [depth, conc("1", "2")];
  await page.locator("#clarify-go").dblclick();
  await expect.poll(() => sent.length).toBe(1);
  expect(sent[0].settings).toEqual({ mode: "deep", concurrency: "2" });
  expect(sent[0].answers.questions).toEqual(questions);
  const plan = { question: "q", depth: { key: "standard", label: "Standard" }, concurrency: 2, max_sources: 6,
    sub_topics: [{ id: "1", name: "Basins", query: "tidal basins" }] };
  await step({ question: "q", plan_only: true }, { type: "plan", plan });
  await expect(page.locator("#brief")).toBeVisible();
  srv.settings = [depth, conc("1")];
  await page.evaluate(() => { $("start").click(); $("start").click(); });
  await expect.poll(() => sent.length).toBe(2);
  expect(sent[1].plan.concurrency).toBe(1);
  await expect(page.locator("#start")).toBeEnabled();
  expect(sent.length).toBe(2);
});

for (const width of [390, 800]) {
  test("the model can be switched in a " + width + "px window", async ({ page }) => {
    await page.setViewportSize({ width, height: 700 });
    const srv = { models: saved() };
    srv.models[0].model = "vendor/a-long-model-name-for-a-narrow-bar";
    await serveModels(page, srv);
    await page.locator("#setup-model").click();
    const box = await page.locator("#model-panel").boundingBox();
    expect(box.x).toBeGreaterThanOrEqual(0);
    expect(box.x + box.width).toBeLessThanOrEqual(width);
    expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width);
    await page.screenshot({ path: "test-results/menu-" + width + ".png" });
    await page.locator(".model-row").nth(1).click();
    await expect(page.locator("#setup-model .v")).toHaveText("model-b");
    await expect(page.locator("#theme")).toBeInViewport();
  });
}

// serve used to refuse to start on a broken file; now one can break under it.
test("a configuration that no longer loads says why, and recovers", async ({ page }) => {
  const srv = { models: saved(), settings: [depth], broken: "read config.yaml: bad" };
  await serveModels(page, srv);
  await expect(page.locator("#msg")).toHaveText("read config.yaml: bad");
  await expect(page.locator("#setup-model .v")).toHaveText("not usable");
  srv.broken = "";
  await page.reload();
  await expect(page.locator("#setup-model .v")).toHaveText("model-a");
  await expect(page.locator("#msg")).toHaveText("");
});

test("serve brief validates vision when enabling images and when switching models", async ({ page }) => {
  const srv = { models: saved(), settings: [depth] };
  await serveModels(page, srv);
  await page.unroute("**/api/plan");
  await page.route("**/api/plan", route => {
    const req = route.request().postDataJSON();
    const p = { ...req.plan };
    if (req.key === "images") {
      if (req.value === "on" && srv.models[0].id === "b") {
        return route.fulfill({ status: 400, headers: unseen.headers, body: "vision unsupported for model-b\n" });
      }
      p.report = { ...(p.report || {}), images: req.value === "on" };
    }
    const imgVal = p.report?.images ? "on" : "off";
    return route.fulfill({
      json: {
        ...p,
        per_topic: 3,
        settings: [{ key: "images", label: "images", value: imgVal, choices: [{ value: "off", label: "off" }, { value: "on", label: "on" }] }],
      },
    });
  });

  const plan = { question: "q", depth: { key: "standard", label: "Standard" }, max_sources: 6, sub_topics: [{ id: "1", name: "Basins", query: "tidal basins" }] };
  await page.evaluate(p => {
    const at = new Date().toISOString();
    handle({ type: "start", time: at, question: "q", plan_only: true });
    handle({ type: "plan", plan: p });
    handle({ type: "done", time: at, status: "complete" });
  }, plan);
  await expect(page.locator("#brief")).toBeVisible();
  await page.locator("#review-settings label", { hasText: "on" }).click();
  await expect(page.locator("#b-images-on")).toBeChecked();

  await page.locator("#setup-model").click();
  await page.locator(".model-row").nth(1).click();
  await expect(page.locator("#setup-model .v")).toHaveText("model-b");
  await expect(page.locator("#brief-msg")).toHaveText("vision unsupported for model-b");
  await expect(page.locator("#b-images-off")).toBeChecked();

  await page.locator("#review-settings label", { hasText: "on" }).click();
  await expect(page.locator("#brief-msg")).toHaveText("vision unsupported for model-b");
  await expect(page.locator("#b-images-off")).toBeChecked();
});

// The image check a pick needs depends on the screen: a plan under review
// pays for it (/api/plan), the start screen's is setup spending
// (/api/vision), and it is made once, only where images are on. checks is
// each check asked, by the model it was asked of; one of a model in blind
// fails, and a review's is answered once held is.
const images = value => ({ key: "images", label: "images", start: true, review: true, value, default: "off",
  choices: [{ value: "off", label: "off" }, { value: "on", label: "on" }] });
const BLIND = "choose a vision-capable API model or turn images off";
// unseen is /api/plan's refusal by the image check, marked by drsh; an edit
// refused for another reason has no mark.
const unseen = { headers: { "X-Drsh-Image-Check": "failed" }, body: BLIND };
async function serveChecks(page, configured, blind = [], held = null) {
  const srv = { models: saved(), settings: [images(configured)] }, checks = [];
  await serveModels(page, srv);
  await page.route("**/api/vision", route => {
    const { model } = srv.models[0];
    checks.push("start " + model);
    return blind.includes(model) ? route.fulfill({ status: 400, body: BLIND + "\n" }) : route.fulfill({ status: 204 });
  });
  await page.route("**/api/plan", async route => {
    const { plan, key, value } = route.request().postDataJSON(), { model } = srv.models[0];
    const on = key === "images" ? value === "on" : !!plan.report?.images;
    const answer = on => ({ ...plan, report: { images: on }, per_topic: 3, settings: [images(on ? "on" : "off")] });
    if (key !== "images" || !on) return route.fulfill({ json: answer(on) });
    checks.push("review " + model);
    await held;
    const cost = { ...plan.cost, model_calls: plan.cost.model_calls + 1 };
    if (blind.includes(model)) return route.fulfill({ status: 422, headers: unseen.headers, json: { error: BLIND, plan: { ...answer(false), cost } } });
    return route.fulfill({ json: { ...answer(true), cost } });
  });
  return checks;
}
const review = (page, on) => page.evaluate(on => {
  const time = new Date(Date.now() + 5000).toISOString();
  handle({ type: "start", time, plan_only: true, question: "Why do tides differ?" });
  handle({ type: "plan", plan: { question: "Why do tides differ?", depth: { key: "standard" }, report: { images: on },
    sub_topics: [{ name: "Basins" }], cost: { name: "Plan", model_calls: 2 } } });
  handle({ type: "done", time, status: "complete" });
}, on);
// pickOther picks the model that is not current and waits for all it sets off.
async function pickOther(page) {
  await page.evaluate(() => {
    const pick = pickModel;
    pickModel = id => window.picked = pick(id);
  });
  await page.locator("#setup-model").click();
  await page.locator(".model-row:not(:disabled)").click();
  await page.evaluate(() => window.picked);
}

test("a pick on the start screen checks the model once, and only with images on", async ({ page }) => {
  const checks = await serveChecks(page, "on");
  await pickOther(page);
  expect(checks).toEqual(["start model-b"]);
  await page.locator("#more").click();
  await page.locator('label[for="m-images-off"]').click();
  await pickOther(page);
  expect(checks).toEqual(["start model-b"]);
});

test("a picked model that fails the start screen's check turns images off, asked once", async ({ page }) => {
  const checks = await serveChecks(page, "on", ["model-b"]);
  await pickOther(page);
  await expect(page.locator("#msg")).toHaveText(BLIND);
  await expect(page.locator("#m-images-off")).toBeChecked();
  expect(checks).toEqual(["start model-b"]);
});

test("a pick in the plan's review is checked as the plan's own spending", async ({ page }) => {
  const checks = await serveChecks(page, "on");
  await review(page, true);
  await expect(page.locator("#brief")).toBeVisible();
  await pickOther(page);
  expect(checks).toEqual(["review model-b"]);
  expect(await page.evaluate(() => brief.cost.model_calls)).toBe(3);
  await expect(page.locator("#b-images-on")).toBeChecked();
});

test("a picked model that fails the review's check turns the plan's images off", async ({ page }) => {
  const checks = await serveChecks(page, "on", ["model-b"]);
  await review(page, true);
  await expect(page.locator("#brief")).toBeVisible();
  await pickOther(page);
  await expect(page.locator("#brief-msg")).toHaveText(BLIND);
  await expect(page.locator("#b-images-off")).toBeChecked();
  expect(checks).toEqual(["review model-b"]);
  expect(await page.evaluate(() => brief.cost.model_calls)).toBe(3);
});

// A check that failed can pass when asked again: its error stayed beside
// images that were on. blind is emptied for the check to pass.
test("the review's image error goes once a later check passes", async ({ page }) => {
  const blind = ["model-a"];
  await serveChecks(page, "off", blind);
  await review(page, false);
  await page.locator('label[for="b-images-on"]').click();
  await expect(page.locator("#brief-msg")).toHaveText(BLIND);
  await expect(page.locator("#b-images-off")).toBeChecked();
  blind.length = 0;
  await page.locator('label[for="b-images-on"]').click();
  await expect(page.locator("#brief-msg")).toHaveText("");
  await expect(page.locator("#b-images-on")).toBeChecked();
  expect(await page.evaluate(() => brief.report.images)).toBe(true);
});

test("the start screen's image error goes once a later check passes", async ({ page }) => {
  const blind = ["model-a"];
  const checks = await serveChecks(page, "off", blind);
  await page.locator("#more").click();
  await page.locator('label[for="m-images-on"]').click();
  await expect(page.locator("#msg")).toHaveText(BLIND);
  await expect(page.locator("#m-images-off")).toBeChecked();
  blind.length = 0;
  await page.locator('label[for="m-images-on"]').click();
  await expect(page.locator("#msg")).toHaveText("");
  await expect(page.locator("#m-images-on")).toBeChecked();
  expect(checks).toEqual(["start model-a", "start model-a"]);
});

// Off can be chosen while a second check is still out: the first one's error
// goes with the images it was about.
test("turning images off by hand clears the image error, on both screens", async ({ page }) => {
  await serveChecks(page, "off", ["model-a"]);
  await page.locator("#more").click();
  await page.locator('label[for="m-images-on"]').click();
  await expect(page.locator("#msg")).toHaveText(BLIND);
  await page.route("**/api/vision", () => {});
  await page.locator('label[for="m-images-on"]').click();
  await page.locator('label[for="m-images-off"]').click();
  await expect(page.locator("#msg")).toHaveText("");

  await review(page, false);
  await page.locator('label[for="b-images-on"]').click();
  await expect(page.locator("#brief-msg")).toHaveText(BLIND);
  let answer;
  const held = new Promise(r => answer = r);
  await page.route("**/api/plan", async route => { await held; await route.fallback(); });
  await page.locator('label[for="b-images-on"]').click();
  await page.locator('label[for="b-images-off"]').click();
  answer();
  await page.evaluate(() => planEdits);
  await expect(page.locator("#brief-msg")).toHaveText("");
  await expect(page.locator("#b-images-off")).toBeChecked();
});

// With images on, any setting's edit checks the model again, one picked in a
// terminal meanwhile included, and leaves images on when it fails.
const rounds = value => ({ key: "follow-ups", label: "follow-ups", review: true, value, default: "on",
  choices: [{ value: "on", label: "on" }, { value: "off", label: "off" }] });
async function reviewRefusing(page, refusal) {
  await serveChecks(page, "off");
  const state = { refusal };
  await page.route("**/api/plan", route => {
    const { plan, key, value } = route.request().postDataJSON();
    const on = key === "images" ? value === "on" : !!plan.report?.images;
    if (key && on && state.refusal) return route.fulfill({ status: 400, ...state.refusal });
    const off = key === "follow-ups" ? value === "off" : !!plan.no_follow_ups;
    return route.fulfill({ json: { ...plan, report: { images: on }, no_follow_ups: off, per_topic: 3,
      settings: [images(on ? "on" : "off"), rounds(off ? "off" : "on")] } });
  });
  await review(page, true);
  await page.locator('label[for="b-follow-ups-off"]').click();
  await expect(page.locator("#brief-msg")).toHaveText(refusal.body);
  await expect(page.locator("#b-images-on")).toBeChecked();
  return state;
}

test("an image error from another setting's change goes when images are turned off", async ({ page }) => {
  await reviewRefusing(page, unseen);
  await page.locator('label[for="b-images-off"]').click();
  await expect(page.locator("#brief-msg")).toHaveText("");
  await expect(page.locator("#b-images-off")).toBeChecked();
});

test("an image error from another setting's change goes when that change's check passes", async ({ page }) => {
  const state = await reviewRefusing(page, unseen);
  state.refusal = null;
  await page.locator('label[for="b-follow-ups-off"]').click();
  await expect(page.locator("#brief-msg")).toHaveText("");
  await expect(page.locator("#b-follow-ups-off")).toBeChecked();
  await expect(page.locator("#b-images-on")).toBeChecked();
});

test("a setting refused for another reason keeps its message when images are turned off", async ({ page }) => {
  await reviewRefusing(page, { body: "follow-ups cannot change here" });
  await page.locator('label[for="b-images-off"]').click();
  await page.evaluate(() => planEdits);
  expect(await page.evaluate(() => brief.report.images)).toBe(false);
  await expect(page.locator("#brief-msg")).toHaveText("follow-ups cannot change here");
});

// A change asked of a plan with images on checks the model first.
async function refineRefused(page, message) {
  await page.locator("#refine-text").fill("add surges");
  await page.locator("#refine-go").click();
  await expect(page.locator("#brief-msg")).toHaveText(message);
  await expect(page.locator("#refine-go")).toBeEnabled();
}
test("a change's image error goes when images are turned off, or a check passes", async ({ page }) => {
  // Not the text the first refusal left, or that one's going would pass here.
  const state = await reviewRefusing(page, unseen), refused = n => ({ ...unseen, body: "vision probe failed " + n });
  state.refusal = refused(1);
  await refineRefused(page, "vision probe failed 1");
  state.refusal = null;
  await page.locator('label[for="b-follow-ups-off"]').click();
  await expect(page.locator("#brief-msg")).toHaveText("");
  state.refusal = refused(2);
  await refineRefused(page, "vision probe failed 2");
  await page.locator('label[for="b-images-off"]').click();
  await expect(page.locator("#brief-msg")).toHaveText("");
  await expect(page.locator("#b-images-off")).toBeChecked();
});

test("a change refused for another reason keeps its message when images are turned off", async ({ page }) => {
  const state = await reviewRefusing(page, unseen);
  state.refusal = null;
  await page.route("**/api/run", route => route.fulfill({ status: 409, body: "a run is already going" }));
  await refineRefused(page, "a run is already going");
  await page.locator('label[for="b-images-off"]').click();
  await page.evaluate(() => planEdits);
  expect(await page.evaluate(() => brief.report.images)).toBe(false);
  await expect(page.locator("#brief-msg")).toHaveText("a run is already going");
});

test("the check for new answers clears an earlier image error when it passes", async ({ page }) => {
  const state = await reviewRefusing(page, unseen);
  state.refusal = null;
  expect(await page.evaluate(() => checkAnswersImages({ req: { settings: {} } }))).toBe("");
  await expect(page.locator("#brief-msg")).toHaveText("");
  await expect(page.locator("#b-images-on")).toBeChecked();
});

// drsh refuses any edit of a plan with no named sub-topic before it checks
// the model: images asked for then did not fail the check.
test("a plan without a named sub-topic refuses turning images on with a message the image check leaves", async ({ page }) => {
  await serveChecks(page, "off");
  await refuseTopics(page);
  await review(page, false);
  await expect(page.locator("#b-images-off")).toBeChecked();
  await page.locator(".topic-name").fill("");
  await page.locator('label[for="b-images-on"]').click();
  await expect(page.locator("#brief-msg")).toHaveText("no sub-topics");
  await expect(page.locator("#b-images-off")).toBeChecked();
  await page.locator(".topic-name").fill("Basins");
  await page.locator('label[for="b-images-on"]').click();
  await page.evaluate(() => planEdits);
  expect(await page.evaluate(() => brief.report.images)).toBe(true);
  await expect(page.locator("#brief-msg")).toHaveText("no sub-topics");
});

// refuseTopics refuses a plan's list of sub-topics as drsh does, before
// anything else is done with the plan.
async function refuseTopics(page) {
  await page.route("**/api/plan", route => {
    const n = route.request().postDataJSON().plan.sub_topics.filter(t => t.name.trim()).length;
    if (!n) return route.fulfill({ status: 400, body: "no sub-topics\n" });
    return n > 8 ? route.fulfill({ status: 400, body: n + " sub-topics: at most 8\n" }) : route.fallback();
  });
}
// A picked model's check was refused for the plan's sub-topics, and images
// went off for a model that was never asked. said is what the review says of
// the list itself before any pick: adding a ninth is refused as it is made.
const refusedLists = [
  ["nine sub-topics", 9, "9 sub-topics: at most 8", async page => {
    for (let i = 2; i <= 9; i++) {
      await page.locator("#new-topic").fill("Basin " + i);
      await page.locator("#new-topic").press("Enter");
    }
  }],
  ["only a blank sub-topic", 1, "", page => page.locator(".topic-name").fill("")],
];
for (const [list, count, said, edit] of refusedLists) {
  for (const [where, pick] of [
    ["in the review", async page => { await review(page, true); await edit(page); await pickOther(page); }],
    ["in the answers", async page => { await pickInAnswers(page, true, edit); await page.locator("#clarify-back").click(); }],
  ]) {
    test(`a capable model picked ${where} with ${list} leaves images on`, async ({ page }) => {
      const checks = await serveChecks(page, "on");
      await refuseTopics(page);
      await pick(page);
      await expect.poll(() => page.evaluate(() => brief.cost.model_calls)).toBe(3);
      await page.evaluate(() => planEdits);
      expect(checks).toEqual(["review model-b"]);
      expect(await page.evaluate(() => [brief.report.images, brief.cost.model_calls])).toEqual([true, 3]);
      await expect(page.locator("#b-images-on")).toBeChecked();
      await expect(page.locator("#brief-msg")).toHaveText(said);
      await expect(page.locator(".topic-name")).toHaveCount(count);
    });

    test(`a model picked ${where} with ${list} that fails the check turns images off`, async ({ page }) => {
      const checks = await serveChecks(page, "on", ["model-b"]);
      await refuseTopics(page);
      await pick(page);
      await expect(page.locator("#brief-msg")).toHaveText(BLIND);
      await page.evaluate(() => planEdits);
      await expect(page.locator("#brief-msg")).toHaveText(BLIND);
      await expect(page.locator("#b-images-off")).toBeChecked();
      expect(checks).toEqual(["review model-b"]);
      expect(await page.evaluate(() => [brief.report.images, brief.cost.model_calls])).toEqual([false, 3]);
      await expect(page.locator(".topic-name")).toHaveCount(count);
    });
  }
}

// The message lines are shared: an image check clears only its own error.
test("an image check that passes leaves other messages", async ({ page }) => {
  const blind = ["model-a"], note = "The changed plan has 4 sub-topics, past its depth's 3.";
  await serveChecks(page, "off", blind);
  await page.locator("#more").click();
  await page.locator('label[for="m-images-on"]').click();
  await expect(page.locator("#msg")).toHaveText(BLIND);
  blind.length = 0;
  await page.evaluate(() => { $("msg").textContent = "Could not delete the run."; });
  await page.locator('label[for="m-images-on"]').click();
  await page.evaluate(() => visionCheck);
  await expect(page.locator("#msg")).toHaveText("Could not delete the run.");

  await page.evaluate(note => {
    const time = new Date(Date.now() + 5000).toISOString();
    handle({ type: "start", time, plan_only: true, refine: "add surges", question: "Why do tides differ?" });
    handle({ type: "info", time, phase: "Plan", code: "plan-grown", detail: note });
    handle({ type: "plan", plan: { question: "Why do tides differ?", depth: { key: "standard" },
      sub_topics: [{ name: "Basins" }], cost: { name: "Plan", model_calls: 2 } } });
    handle({ type: "done", time, status: "complete" });
  }, note);
  await expect(page.locator("#brief-msg")).toHaveText(note);
  await page.locator('label[for="b-images-on"]').click();
  await page.evaluate(() => planEdits);
  expect(await page.evaluate(() => brief.report.images)).toBe(true);
  await expect(page.locator("#brief-msg")).toHaveText(note);
});

// The start screen's images setting is not the plan's: a check for it
// during the review was counted in no plan.
test("a pick in a review without images waits for the start screen to be checked", async ({ page }) => {
  const checks = await serveChecks(page, "on");
  await review(page, false);
  await expect(page.locator("#brief")).toBeVisible();
  await pickOther(page);
  expect(checks).toEqual([]);
  await page.locator("#discard").click();
  await expect.poll(() => checks).toEqual(["start model-b"]);
});

async function deferredPick(page, configured, choice, blind = []) {
  const checks = await serveChecks(page, configured, blind);
  if (choice) {
    await page.locator("#more").click();
    await page.locator(`label[for="m-images-${choice}"]`).click();
    await page.evaluate(() => visionCheck);
    checks.length = 0;
  }
  await review(page, false);
  await pickOther(page);
  expect(checks).toEqual([]);
  return checks;
}

const infoWithImages = value => ({ json: { ...base, model: "model-b", settings: [images(value)] } });

for (const [before, after, choice] of [
  ["on", "off"], ["off", "on"], ["on", "on"],
  ["on", "on", "off"], ["off", "off", "on"],
]) {
  test(`deferred pick with images ${before} to ${after}, choice ${choice || "default"}`, async ({ page }) => {
    const checks = await deferredPick(page, before, choice);
    const asked = [];
    await page.route("**/api/info", route => { asked.push(route); });
    await page.locator("#discard").click();
    await expect.poll(() => asked.length).toBe(1);
    await page.evaluate(() => visionCheck);
    expect(checks).toEqual([]);
    await asked[0].fulfill(infoWithImages(after));
    await page.evaluate(async () => { await setupLatest; await visionCheck; });
    const shown = choice || after;
    await expect(page.locator("#m-images-" + shown)).toBeChecked();
    expect(checks).toEqual(shown === "on" ? ["start model-b"] : []);
  });
}

test("turning images on during a deferred refresh checks the pick once", async ({ page }) => {
  const checks = await deferredPick(page, "off");
  const asked = [];
  await page.route("**/api/info", route => { asked.push(route); });
  await page.locator("#discard").click();
  await expect.poll(() => asked.length).toBe(1);
  await page.locator("#more").click();
  await page.locator('label[for="m-images-on"]').click();
  await page.evaluate(() => visionCheck);
  await asked[0].fulfill(infoWithImages("off"));
  await page.evaluate(async () => { await setupLatest; await visionCheck; });
  await expect(page.locator("#m-images-on")).toBeChecked();
  expect(checks).toEqual(["start model-b"]);
});

test("a failed refresh leaves the deferred check for the next successful refresh", async ({ page }) => {
  const checks = await deferredPick(page, "off", null, ["model-b"]);
  await page.route("**/api/info", route => route.fulfill({ status: 500, body: "bad configuration" }), { times: 1 });
  await page.locator("#discard").click();
  await expect(page.locator("#msg")).toHaveText("bad configuration");
  expect(checks).toEqual([]);
  await page.route("**/api/info", route => route.fulfill(infoWithImages("on")));
  await page.locator("#q").fill("Why do tides differ?");
  const runs = await launches(page);
  await page.locator("#go").click();
  await expect(page.locator("#msg")).toHaveText(BLIND);
  await expect(page.locator("#m-images-off")).toBeChecked();
  expect(checks).toEqual(["start model-b"]);
  expect(runs).toEqual([]);
});

test("an immediate launch supersedes the home refresh and waits for the deferred check", async ({ page }) => {
  const checks = await deferredPick(page, "off");
  const runs = await launches(page), asked = [], probes = [];
  await page.route("**/api/info", route => { asked.push(route); });
  await page.route("**/api/vision", route => { probes.push(route); });
  await page.locator("#discard").click();
  await expect.poll(() => asked.length).toBe(1);
  await page.locator("#q").fill("Why do tides differ?");
  await page.locator("#go").click();
  await expect.poll(() => asked.length).toBe(2);
  await asked[1].fulfill(infoWithImages("on"));
  await expect.poll(() => probes.length).toBe(1);
  expect(runs).toEqual([]);
  await probes[0].fulfill({ status: 204 });
  await expect.poll(() => runs.length).toBe(1);
  expect(runs[0].settings.images).toBe("on");
  expect(probes.length).toBe(1);
  expect(checks).toEqual([]);
});

test("leaving home during refresh defers the check until home is shown again", async ({ page }) => {
  const checks = await deferredPick(page, "off");
  const asked = [];
  await page.route("**/api/info", route => { asked.push(route); });
  await page.locator("#discard").click();
  await expect.poll(() => asked.length).toBe(1);
  await page.evaluate(() => show("run"));
  await asked[0].fulfill(infoWithImages("on"));
  await page.evaluate(() => setupLatest);
  expect(checks).toEqual([]);
  await page.evaluate(() => show("home"));
  await expect.poll(() => asked.length).toBe(2);
  await asked[1].fulfill(infoWithImages("on"));
  await expect.poll(() => checks).toEqual(["start model-b"]);
});

// The plan stays in the page after its run is launched.
test("a pick on the start screen does not check a plan launched before", async ({ page }) => {
  const checks = await serveChecks(page, "off");
  await review(page, true);
  await expect(page.locator("#brief")).toBeVisible();
  await page.evaluate(() => show("home"));
  await pickOther(page);
  expect(checks).toEqual([]);
});

// The questions opened from a review lead back to it, not to the start
// screen: a model picked there was never checked, and Start failed the run
// and lost the plan.
async function pickInAnswers(page, on, edit = async () => {}) {
  await page.evaluate(on => {
    const time = new Date(Date.now() + 5000).toISOString();
    handle({ type: "start", time, plan_only: true, question: "Why do tides differ?" });
    handle({ type: "plan", plan: { question: "Why do tides differ?", depth: { key: "standard" }, report: { images: on },
      questions: [{ text: "Which coast?", options: ["Atlantic", "Pacific"] }], clarifications: [{ question: "Which coast?", answer: "Atlantic" }],
      sub_topics: [{ name: "Basins" }], cost: { name: "Plan", model_calls: 2 } } });
    handle({ type: "done", time, status: "complete" });
  }, on);
  await edit(page);
  await page.locator("#brief-reading button", { hasText: "change answers" }).click();
  await expect(page.locator("#clarify")).toBeVisible();
  await pickOther(page);
}
async function launches(page) {
  const runs = [];
  await page.route("**/api/run", route => { runs.push(route.request().postDataJSON()); return route.fulfill({ status: 202 }); });
  return runs;
}

test("a model picked while changing answers is checked back in the plan's review, once", async ({ page }) => {
  const checks = await serveChecks(page, "on");
  await pickInAnswers(page, true);
  expect(checks).toEqual([]);
  await page.locator("#clarify-back").click();
  await expect.poll(() => page.evaluate(() => brief.cost.model_calls)).toBe(3);
  await expect(page.locator("#b-images-on")).toBeChecked();
  await page.locator("#discard").click();
  await expect(page.locator("#home")).toBeVisible();
  await page.evaluate(() => Promise.all([planEdits, visionCheck]));
  expect(checks).toEqual(["review model-b"]);
});

test("a model picked while changing answers that fails the check leaves the plan, images off", async ({ page }) => {
  const checks = await serveChecks(page, "on", ["model-b"]);
  await pickInAnswers(page, true);
  await page.locator("#clarify-back").click();
  await expect(page.locator("#b-images-off")).toBeChecked();
  await expect(page.locator("#brief-msg")).toHaveText(BLIND);
  await expect(page.locator("#brief")).toBeVisible();
  expect(checks).toEqual(["review model-b"]);
  expect(await page.evaluate(() => brief.cost.model_calls)).toBe(3);
});

test("a model picked while changing the answers of a plan without images waits for the start screen", async ({ page }) => {
  const checks = await serveChecks(page, "on");
  await pickInAnswers(page, false);
  await page.locator("#clarify-back").click();
  await expect(page.locator("#brief")).toBeVisible();
  await page.evaluate(() => planEdits);
  expect(checks).toEqual([]);
  await page.locator("#discard").click();
  await expect.poll(() => checks).toEqual(["start model-b"]);
});

for (const blind of [false, true]) {
  test("start research waits for the check of a picked model that " + (blind ? "fails, and stays in the review" : "passes"), async ({ page }) => {
    let answer;
    const checks = await serveChecks(page, "on", blind ? ["model-b"] : [], new Promise(r => answer = r));
    const runs = await launches(page);
    await pickInAnswers(page, true);
    await page.locator("#clarify-back").click();
    await expect.poll(() => checks).toEqual(["review model-b"]);
    await page.locator("#start").click();
    await expect(page.locator("#start")).toBeDisabled();
    expect(runs).toEqual([]);
    answer();
    if (!blind) {
      await expect.poll(() => runs.length).toBe(1);
      expect(runs[0].plan.report.images).toBe(true);
      expect(runs[0].plan.cost.model_calls).toBe(3);
      return;
    }
    await expect(page.locator("#start")).toBeEnabled();
    await expect(page.locator("#brief-msg")).toHaveText(BLIND);
    await expect(page.locator("#b-images-off")).toBeChecked();
    expect(runs).toEqual([]);
    // Pressed again, the plan runs without images.
    await page.locator("#start").click();
    await expect.poll(() => runs.length).toBe(1);
    expect(runs[0].plan.report.images).toBe(false);
  });
}

// Stop a pick before it can queue the review's check. Hold that answer
// separately to see which requests the launch makes at each step.
async function pendingPick(page, endpoint, blind = []) {
  let answer, intercept;
  const checks = await serveChecks(page, "on", blind, new Promise(r => answer = r));
  const runs = await launches(page);
  await review(page, true);
  const held = new Promise(r => intercept = r);
  await page.route("**/api/" + endpoint, route => { intercept(route); }, { times: 1 });
  await page.locator("#setup-model").click();
  await page.locator(".model-row:not(:disabled)").click();
  const route = await held;
  return { checks, runs, route, answer };
}

for (const endpoint of ["model", "info"]) {
  for (const blind of [false, true]) {
    test(`start research during /api/${endpoint} waits for a ${blind ? "failed" : "successful"} check`, async ({ page }) => {
      const { checks, runs, route, answer } = await pendingPick(page, endpoint, blind ? ["model-b"] : []);
      await page.locator("#start").click();
      await expect(page.locator("#cancel-start")).toBeVisible();
      expect(runs).toEqual([]);
      await route.fallback();
      await expect.poll(() => checks).toEqual(["review model-b"]);
      expect(runs).toEqual([]);
      answer();
      if (blind) {
        await expect(page.locator("#brief-msg")).toHaveText(BLIND);
        await expect(page.locator("#brief")).toBeVisible();
        await expect(page.locator("#b-images-off")).toBeChecked();
        await expect(page.locator("#start")).toBeEnabled();
        expect(runs).toEqual([]);
      } else {
        await expect.poll(() => runs.length).toBe(1);
        expect(runs[0].plan.report.images).toBe(true);
        expect(runs[0].plan.cost.model_calls).toBe(3);
      }
    });
  }
}

test("a refused pick releases start research on the previous model", async ({ page }) => {
  const { checks, runs, route } = await pendingPick(page, "model");
  await page.locator("#start").click();
  await expect(page.locator("#cancel-start")).toBeVisible();
  await route.fulfill({ status: 400, body: "pick refused" });
  await expect(page.locator("#model-panel .err")).toHaveText("pick refused");
  await expect.poll(() => runs.length).toBe(1);
  expect(checks).toEqual([]);
  expect(runs[0].plan.report.images).toBe(true);
});

test("cancelling start research during a pick leaves the check to finish", async ({ page }) => {
  const { checks, runs, route, answer } = await pendingPick(page, "info");
  await page.locator("#start").click();
  await page.locator("#cancel-start").click();
  await expect(page.locator("#start")).toBeEnabled();
  await route.fallback();
  await expect.poll(() => checks).toEqual(["review model-b"]);
  answer();
  await expect.poll(() => page.evaluate(() => brief.cost.model_calls)).toBe(3);
  expect(runs).toEqual([]);
  await page.locator("#start").click();
  await expect.poll(() => runs.length).toBe(1);
});

test("refining during a pick waits for its check before changing the plan", async ({ page }) => {
  const { checks, runs, route, answer } = await pendingPick(page, "model", ["model-b"]);
  await page.locator("#refine-text").fill("add surges");
  await page.locator("#refine-go").click();
  await expect(page.locator("#cancel-start")).toBeVisible();
  expect(checks).toEqual([]);
  await route.fallback();
  await expect.poll(() => checks).toEqual(["review model-b"]);
  answer();
  await expect(page.locator("#brief-msg")).toHaveText(BLIND);
  await expect(page.locator("#refine-go")).toBeEnabled();
  await expect(page.locator("#b-images-off")).toBeChecked();
  expect(runs).toEqual([]);
});

// New answers launch a plan of their own, whose image check failed the run:
// the plan under review and the answers were lost with it.
const IMAGES_OFF = BLIND + ". Images are now off for this plan: make it without them, or turn them on again in its review.";
test("new answers with a picked model that reads images are planned with them, the check in the cost", async ({ page }) => {
  const checks = await serveChecks(page, "on");
  const runs = await launches(page);
  await pickInAnswers(page, true);
  await page.getByLabel("Pacific").check();
  await page.locator("#clarify-go").click();
  await expect.poll(() => runs.length).toBe(1);
  expect(checks).toEqual(["review model-b"]);
  expect(runs[0]).toMatchObject({ plan_only: true, reviewed: expect.any(String), settings: { images: "on" },
    answers: { answers: [{ question: "Which coast?", answer: "Pacific" }], cost: { model_calls: 3 } } });
});

test("new answers with a picked model that fails the check stay, with the plan, and plan again without images", async ({ page }) => {
  const checks = await serveChecks(page, "on", ["model-b"]);
  const runs = await launches(page);
  await pickInAnswers(page, true);
  await page.getByLabel("Pacific").check();
  await page.locator("#clarify-go").click();
  await expect(page.locator("#clarify-msg")).toHaveText(IMAGES_OFF);
  await expect(page.locator("#clarify")).toBeVisible();
  await expect(page.getByLabel("Pacific")).toBeChecked();
  expect(runs).toEqual([]);
  await page.locator("#clarify-go").click();
  await expect.poll(() => runs.length).toBe(1);
  expect(checks).toEqual(["review model-b"]);
  expect(runs[0]).toMatchObject({ settings: { images: "off" },
    answers: { answers: [{ question: "Which coast?", answer: "Pacific" }], cost: { model_calls: 3 } } });
});

test("after new answers fail the check, the plan is still in its review, where a capable model turns images on", async ({ page }) => {
  const checks = await serveChecks(page, "on", ["model-b"]);
  const runs = await launches(page);
  await pickInAnswers(page, true);
  await page.locator("#clarify-go").click();
  await expect(page.locator("#clarify-msg")).toHaveText(IMAGES_OFF);
  await page.locator("#clarify-back").click();
  await expect(page.locator("#brief")).toBeVisible();
  await expect(page.locator("#brief-msg")).toHaveText(BLIND);
  await expect(page.locator("#b-images-off")).toBeChecked();
  await pickOther(page);
  await page.locator('label[for="b-images-on"]').click();
  await expect(page.locator("#b-images-on")).toBeChecked();
  await page.locator("#brief-reading button", { hasText: "change answers" }).click();
  await page.getByLabel("Pacific").check();
  await page.locator("#clarify-go").click();
  await expect.poll(() => runs.length).toBe(1);
  expect(runs[0].settings.images).toBe("on");
  expect(runs[0].answers.cost.model_calls).toBe(2 + checks.length);
});

test("new answers of a plan without images are planned with no check", async ({ page }) => {
  const checks = await serveChecks(page, "on");
  const runs = await launches(page);
  await pickInAnswers(page, false);
  await page.locator("#clarify-go").click();
  await expect.poll(() => runs.length).toBe(1);
  expect(checks).toEqual([]);
  expect(runs[0].settings.images).toBe("off");
  expect(runs[0].answers.cost.model_calls).toBe(2);
});

test("a model picked while new answers wait for the check is checked before they are planned", async ({ page }) => {
  let answer;
  const checks = await serveChecks(page, "on", ["model-a"], new Promise(r => answer = r));
  const runs = await launches(page);
  await pickInAnswers(page, true);
  await page.locator("#clarify-go").click();
  await expect.poll(() => checks).toEqual(["review model-b"]);
  await pickOther(page);
  answer();
  await expect(page.locator("#clarify-msg")).toHaveText(IMAGES_OFF);
  expect(checks).toEqual(["review model-b", "review model-a"]);
  expect(runs).toEqual([]);
});

// The refresh of the configuration comes after the check, and the pick's own
// refresh can still be out when the launch's ends.
for (const slow of ["the launch's refresh", "the refreshes of both"]) {
  test("a model picked during " + slow + " is checked before new answers are planned", async ({ page }) => {
    const checks = await serveChecks(page, "on", ["model-a"]);
    const runs = await launches(page);
    await pickInAnswers(page, true);
    let asked = 0, go;
    const held = new Promise(r => go = r);
    await page.route("**/api/info", async route => {
      asked++;
      if (asked === 1 || slow !== "the launch's refresh") await held;
      await route.fallback().catch(() => {}); // a later refresh stops an earlier one
    });
    await page.locator("#clarify-go").click();
    await expect.poll(() => asked).toBe(1);
    expect(checks).toEqual(["review model-b"]);
    await page.locator("#setup-model").click();
    await page.locator(".model-row:not(:disabled)").click();
    await expect.poll(() => asked).toBe(2);
    go();
    await expect(page.locator("#clarify-msg")).toHaveText(IMAGES_OFF);
    expect(checks).toEqual(["review model-b", "review model-a"]);
    expect(await page.evaluate(() => brief.cost.model_calls)).toBe(4);
    expect(runs).toEqual([]);
  });
}

for (const press of ["before", "after"]) {
  test("new answers cancelled and sent again " + press + " the check fails say why before they go without images", async ({ page }) => {
    let answer;
    const checks = await serveChecks(page, "on", ["model-b"], new Promise(r => answer = r));
    const runs = await launches(page);
    await pickInAnswers(page, true);
    await page.getByLabel("Pacific").check();
    await page.locator("#clarify-go").click();
    await expect.poll(() => checks).toEqual(["review model-b"]);
    await page.locator("#cancel-start").click();
    await expect(page.locator("#clarify-msg")).toHaveText("The run was cancelled before it started.");
    if (press === "before") await page.locator("#clarify-go").click();
    answer();
    await expect(page.locator("#clarify-msg")).toHaveText(IMAGES_OFF);
    await expect(page.locator("#clarify-go")).toBeEnabled();
    expect(runs).toEqual([]);
    await page.locator("#clarify-go").click();
    await expect.poll(() => runs.length).toBe(1);
    expect(checks).toEqual(["review model-b"]);
    expect(runs[0]).toMatchObject({ settings: { images: "off" },
      answers: { answers: [{ question: "Which coast?", answer: "Pacific" }], cost: { model_calls: 3 } } });
  });
}

for (const leave of ["back", "cancel"]) {
  test("new answers left with " + leave + " while the check is out are not planned, and its failure is kept", async ({ page }) => {
    let answer;
    const checks = await serveChecks(page, "on", ["model-b"], new Promise(r => answer = r));
    const runs = await launches(page);
    await pickInAnswers(page, true);
    await page.locator("#clarify-go").click();
    await expect.poll(() => checks).toEqual(["review model-b"]);
    await page.locator(leave === "back" ? "#clarify-back" : "#cancel-start").click();
    if (leave === "cancel") {
      await expect(page.locator("#clarify-msg")).toHaveText("The run was cancelled before it started.");
      await page.locator("#clarify-back").click();
    }
    await expect(page.locator("#brief")).toBeVisible();
    answer();
    await expect(page.locator("#brief-msg")).toHaveText(BLIND);
    await expect(page.locator("#b-images-off")).toBeChecked();
    expect(await page.evaluate(() => brief.cost.model_calls)).toBe(3);
    expect(checks).toEqual(["review model-b"]);
    expect(runs).toEqual([]);
  });
}

// The server refuses a plan with no named sub-topic, or more than eight,
// before it checks the model: that read as a model that cannot see.
for (const [list, , , edit] of refusedLists) {
  for (const blind of [false, true]) {
    test("new answers for a plan with " + list + " are checked for a model that " + (blind ? "fails" : "passes") + ", its topics kept", async ({ page }) => {
      const checks = await serveChecks(page, "on", blind ? ["model-b"] : []);
      const runs = await launches(page);
      await refuseTopics(page);
      await pickInAnswers(page, true, edit);
      const before = await page.evaluate(() => brief.sub_topics.map(t => t.name));
      await page.locator("#clarify-go").click();
      if (blind) await expect(page.locator("#clarify-msg")).toHaveText(IMAGES_OFF);
      else await expect.poll(() => runs.length).toBe(1);
      expect(checks).toEqual(["review model-b"]);
      expect(runs.map(r => [r.settings.images, r.answers.cost.model_calls])).toEqual(blind ? [] : [["on", 3]]);
      expect(await page.evaluate(() => brief.sub_topics.map(t => t.name))).toEqual(before);
    });
  }
}

// The first questions come before any plan: the plan step's own check failed
// the run, and the answers were lost with it.
async function firstQuestions(page, on, pick = true) {
  await page.evaluate(on => {
    const time = new Date(Date.now() + 5000).toISOString();
    handle({ type: "start", time, clarify_only: true, question: "Why do tides differ?", max_tokens: 9000,
      settings: { mode: "deep", effort: "low", images: on ? "on" : "off" } });
    handle({ type: "clarify", questions: [{ text: "Which coast?", options: ["Atlantic", "Pacific"] }], cost: { name: "Plan", model_calls: 1 } });
    handle({ type: "done", time, status: "complete" });
  }, on);
  await expect(page.locator("#clarify")).toBeVisible();
  if (pick) await pickOther(page);
  await page.getByLabel("Pacific").check();
}
const firstRun = (images, calls) => ({ plan_only: true, max_tokens: 9000, settings: { mode: "deep", images },
  answers: { answers: [{ question: "Which coast?", answer: "Pacific" }], cost: { model_calls: calls } } });

test("first answers with a picked model that reads images are planned with them, the check counted once", async ({ page }) => {
  const checks = await serveChecks(page, "on");
  const runs = await launches(page);
  await firstQuestions(page, true);
  expect(checks).toEqual([]);
  const asked = page.waitForRequest("**/api/plan");
  await page.locator("#clarify-go").click();
  expect((await asked).postDataJSON()).toMatchObject({ key: "images", value: "on", run: expect.any(String), max_tokens: 9000,
    plan: { question: "Why do tides differ?", depth: { key: "deep" }, effort: "low", cost: { model_calls: 1 } } });
  await expect.poll(() => runs.length).toBe(1);
  expect(checks).toEqual(["review model-b"]);
  expect(runs[0]).toMatchObject({ ...firstRun("on", 2), reviewed: expect.any(String) });
});

for (const pick of [true, false]) {
  test("first answers with a model " + (pick ? "picked here" : "chosen elsewhere") + " that fails the check stay, and plan again without images", async ({ page }) => {
    const model = pick ? "model-b" : "model-a";
    const checks = await serveChecks(page, "on", [model]);
    const runs = await launches(page);
    await firstQuestions(page, true, pick);
    await page.locator("#clarify-go").click();
    await expect(page.locator("#clarify-msg")).toHaveText(IMAGES_OFF);
    await expect(page.locator("#clarify")).toBeVisible();
    await expect(page.getByLabel("Pacific")).toBeChecked();
    expect(runs).toEqual([]);
    await page.locator("#clarify-go").click();
    await expect.poll(() => runs.length).toBe(1);
    expect(checks).toEqual(["review " + model]);
    expect(runs[0]).toMatchObject({ ...firstRun("off", 2), reviewed: expect.any(String) });
  });
}

test("first answers without images are planned with no check", async ({ page }) => {
  const checks = await serveChecks(page, "on");
  const runs = await launches(page);
  await firstQuestions(page, false);
  await page.locator("#clarify-go").click();
  await expect.poll(() => runs.length).toBe(1);
  expect(checks).toEqual([]);
  expect(runs[0]).toMatchObject(firstRun("off", 1));
});

test("first answers sent while a pick is being saved wait for it and check that model", async ({ page }) => {
  const checks = await serveChecks(page, "on", ["model-b"]);
  const runs = await launches(page);
  await firstQuestions(page, true, false);
  let intercept;
  const held = new Promise(r => intercept = r);
  await page.route("**/api/model", route => { intercept(route); }, { times: 1 });
  await page.locator("#setup-model").click();
  await page.locator(".model-row:not(:disabled)").click();
  const route = await held;
  await page.locator("#clarify-go").click();
  await expect(page.locator("#cancel-start")).toBeVisible();
  expect(checks).toEqual([]);
  await route.fallback();
  await expect(page.locator("#clarify-msg")).toHaveText(IMAGES_OFF);
  expect(checks).toEqual(["review model-b"]);
  expect(runs).toEqual([]);
});

test("a model picked while first answers wait for the check is checked before they are planned", async ({ page }) => {
  let answer;
  const checks = await serveChecks(page, "on", ["model-a"], new Promise(r => answer = r));
  const runs = await launches(page);
  await firstQuestions(page, true);
  await page.locator("#clarify-go").click();
  await expect.poll(() => checks).toEqual(["review model-b"]);
  await pickOther(page);
  answer();
  await expect(page.locator("#clarify-msg")).toHaveText(IMAGES_OFF);
  expect(checks).toEqual(["review model-b", "review model-a"]);
  expect(runs).toEqual([]);
});

test("first answers cancelled and sent again while the check is out say why before they go without images", async ({ page }) => {
  let answer;
  const checks = await serveChecks(page, "on", ["model-b"], new Promise(r => answer = r));
  const runs = await launches(page);
  await firstQuestions(page, true);
  await page.locator("#clarify-go").click();
  await expect.poll(() => checks).toEqual(["review model-b"]);
  await page.locator("#cancel-start").click();
  await expect(page.locator("#clarify-msg")).toHaveText("The run was cancelled before it started.");
  await page.locator("#clarify-go").click();
  answer();
  await expect(page.locator("#clarify-msg")).toHaveText(IMAGES_OFF);
  await expect(page.locator("#clarify-go")).toBeEnabled();
  expect(runs).toEqual([]);
  await page.locator("#clarify-go").click();
  await expect.poll(() => runs.length).toBe(1);
  expect(checks).toEqual(["review model-b"]);
  expect(runs[0]).toMatchObject(firstRun("off", 2));
});

test("first questions discarded while the check is out are not planned, and the start screen checks the model", async ({ page }) => {
  let answer;
  const checks = await serveChecks(page, "on", ["model-b"], new Promise(r => answer = r));
  const runs = await launches(page);
  await firstQuestions(page, true);
  await page.locator("#clarify-go").click();
  await expect.poll(() => checks).toEqual(["review model-b"]);
  await page.locator("#clarify-back").click();
  await expect(page.locator("#home")).toBeVisible();
  answer();
  await expect(page.locator("#go")).toBeEnabled();
  await page.locator("#q").fill("Why do tides differ?");
  await page.locator("#go").click();
  await expect(page.locator("#msg")).toHaveText(BLIND);
  await expect(page.locator("#m-images-off")).toBeChecked();
  expect(checks).toEqual(["review model-b", "start model-b"]);
  expect(runs).toEqual([]);
});

// The same holds for a pick made while the plan itself is being made.
test("a model picked while a plan is made is checked in its review", async ({ page }) => {
  const checks = await serveChecks(page, "on");
  await page.evaluate(() => handle({ type: "start", time: new Date(Date.now() + 1000).toISOString(), plan_only: true, question: "Why do tides differ?" }));
  await expect(page.locator("#run")).toBeVisible();
  await pickOther(page);
  expect(checks).toEqual([]);
  await review(page, true);
  await expect.poll(() => checks).toEqual(["review model-b"]);
});

// The review's check waits for the edits before it: a plan discarded in that
// time was never checked, and the start screen took the pick as checked.
test("a plan discarded before its check is sent leaves it to the start screen", async ({ page }) => {
  const checks = await serveChecks(page, "on");
  let go;
  const held = new Promise(r => go = r);
  await page.route("**/api/plan", async route => { await held; await route.fallback(); });
  await page.evaluate(() => handle({ type: "start", time: new Date(Date.now() + 1000).toISOString(), plan_only: true, question: "Why do tides differ?" }));
  await pickOther(page);
  await review(page, true);
  await expect(page.locator("#brief")).toBeVisible();
  await page.locator("#discard").click();
  await expect.poll(() => checks).toEqual(["start model-b"]);
  go();
  await page.evaluate(() => planEdits);
  expect(checks).toEqual(["start model-b"]);
});

// The server refuses every edit of a plan with no named sub-topic, turning
// images off included.
test("a failed check turns images off while the plan's only sub-topic is blank", async ({ page }) => {
  let answer;
  const checks = await serveChecks(page, "on", ["model-b"], new Promise(r => answer = r));
  const runs = await launches(page);
  await page.route("**/api/plan", route => route.request().postDataJSON().plan.sub_topics.length
    ? route.fallback() : route.fulfill({ status: 400, body: "no sub-topics\n" }));
  await pickInAnswers(page, true);
  await page.locator("#clarify-back").click();
  await expect.poll(() => checks).toEqual(["review model-b"]);
  await page.locator(".topic-name").fill("");
  answer();
  await expect(page.locator("#brief-msg")).toHaveText(BLIND);
  await expect(page.locator("#b-images-off")).toBeChecked();
  await page.locator(".topic-name").fill("Basins");
  await page.locator("#start").click();
  await expect.poll(() => runs.length).toBe(1);
  expect(runs[0].plan.report.images).toBe(false);
});

test("an unanswered depth change restores the depth that start research sends", async ({ page }) => {
  await serve(page, { model: "model-x", line: "model-x", settings: [depth] });
  const runs = await launches(page);
  await page.route("**/api/plan", route => {
    const { plan, key } = route.request().postDataJSON();
    if (key === "mode") return route.abort();
    return route.fulfill({ json: { ...plan, per_topic: 4, settings: [depth] } });
  });
  await review(page, false);
  await expect(page.locator("#b-mode-standard")).toBeChecked();
  await page.locator('label[for="b-mode-deep"]').click();
  await page.evaluate(() => planEdits);
  await expect(page.locator("#brief-msg")).toHaveText("The server did not answer. The change was not applied.");
  await expect(page.locator("#b-mode-standard")).toBeChecked();
  await expect(page.locator("#brief-budget")).toContainText("up to 4 sources each");
  await page.unroute("**/api/plan");
  await page.locator("#start").click();
  await expect.poll(() => runs.length).toBe(1);
  expect(runs[0].plan.depth.key).toBe("standard");
});

test("a check the server does not answer leaves the plan, images off", async ({ page }) => {
  await serveChecks(page, "on");
  await pickInAnswers(page, true);
  await page.route("**/api/plan", route => route.abort());
  await page.locator("#clarify-back").click();
  await expect(page.locator("#brief-msg")).toHaveText("The server did not answer.");
  await expect(page.locator("#b-images-off")).toBeChecked();
  expect(await page.evaluate(() => brief.report.images)).toBe(false);
});

// The label column left the longest choices no room on a phone: they ran past
// the panel's border and the page scrolled sideways. From 390px they fit
// beside it, and stay there.
test.describe("the settings panel on a phone", () => {
  const choice = (value, note) => ({ value, label: value, note });
  const settings = [depth,
    { key: "sources", label: "pages per topic", start: true, value: "0", default: "0", choices: ["0", "2", "3", "4", "5"].map(v => choice(v)) },
    { key: "format", label: "format", start: true, value: "standard", default: "standard",
      choices: [choice("standard"), choice("brief", "≈300 words"), choice("detailed", "≈1500 words"), choice("table", "tables first")] },
    { key: "tables", label: "tables", start: true, value: "auto", default: "auto", choices: ["auto", "none", "some", "many"].map(v => choice(v)) }];
  // isMobile, as a phone: the page widens to what overflows it.
  test.use({ isMobile: true });
  for (const [width, stacked] of [[320, true], [360, true], [389, true], [390, false]]) {
    test("keeps every choice inside it at " + width + "px", async ({ page }) => {
      await page.setViewportSize({ width, height: 800 });
      await serve(page, { model: "model-x", line: "model-x", settings });
      await page.locator("#more").click();
      const panel = await page.locator("#more-panel").boundingBox();
      const controls = page.locator("#more-panel").locator(".segmented label, select, #caps input");
      expect(await controls.count()).toBe(13);
      for (const c of await controls.all()) {
        const box = await c.boundingBox();
        expect(box.x + box.width, await c.textContent()).toBeLessThanOrEqual(panel.x + panel.width);
      }
      expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(width);
      const label = await page.locator("#more-settings .k").first().boundingBox();
      const first = await page.locator("#more-settings .segmented").first().boundingBox();
      expect(first.y >= label.y + label.height).toBe(stacked);
    });
  }
});
