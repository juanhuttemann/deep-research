// "run again" on a finished run: the start screen filled in with its question
// and sites, from the run's own page and from one that just ended. A
// deliberate difference from the terminal (docs/surfaces.md), so it lives
// outside parity.spec.js. Every request is answered here.
import { test, expect } from "@playwright/test";
import { pageHTML, staticFile } from "./page.js";

const plain = { question: "How do tide pools recover?", timestamp: "2026-01-01T00:00:00Z", citations: [], report: "Slowly." };
const scoped = { ...plain, question: "How do kelp forests spread?", domains: ["kelp.example", "tides.example"] };
const saved = { "plain.json": plain, "scoped.json": scoped };
const idle = "retry: 86400000\n\n";
const stream = events => idle + events.map((e, i) => `id: ${i}\ndata: ${JSON.stringify({ time: new Date().toISOString(), ...e })}\n\n`).join("");
const ended = name => stream([{ type: "start", question: saved[name].question }, { type: "done", status: "complete", artifacts: ["reports/" + name] }]);

// serve answers the page as drsh serve does; events is the stream's body, and
// the launches sent are returned.
async function serve(page, path, events = () => idle) {
  const sent = [];
  await page.route("**/*", route => {
    const u = new URL(route.request().url()), p = decodeURIComponent(u.pathname);
    if (u.host !== "drsh.test") return route.abort();
    if (p.startsWith("/static/")) return route.fulfill(staticFile(p));
    if (p === "/") return route.fulfill({ contentType: "text/html", body: pageHTML });
    if (p === "/api/info") return route.fulfill({ json: { model: "m", search: "searxng", settings: [] } });
    if (p === "/api/runs" || p === "/api/live") return route.fulfill({ json: [] });
    if (p === "/api/run") { sent.push(route.request().postDataJSON()); return route.fulfill({ status: 202, body: "" }); }
    if (p === "/api/events") return route.fulfill({ headers: { "Content-Type": "text/event-stream" }, body: events(sent) });
    if (p.startsWith("/api/revision/")) return route.fulfill({ json: { html: "<p>Slowly.</p>" } });
    if (p.startsWith("/reports/") && saved[p.slice(9)]) return route.fulfill({ json: saved[p.slice(9)] });
    return route.fulfill({ status: 404, body: "" });
  });
  await page.goto("http://drsh.test" + path);
  return sent;
}
async function runAgain(page) {
  await expect(page.locator("#report")).toContainText("Slowly.");
  await page.locator("#again-btn").click();
  await expect(page.locator("#home")).toBeVisible();
}
async function filled(page, run) {
  await expect(page.locator("#q")).toHaveValue(run.question);
  await expect(page.locator("#q")).toBeFocused();
  await expect(page.locator(run.domains ? "#s-sites" : "#s-web")).toBeChecked();
  await expect(page.locator("#changed")).toHaveText(run.domains ? "only these sites" : "");
  if (run.domains) await expect(page.locator("#domains")).toHaveValue(run.domains.join(", "));
}
async function cleared(page, own = "") {
  await expect(page.locator("#home")).toBeVisible();
  await expect(page.locator("#q")).toHaveValue("");
  await expect(page.locator("#s-web")).toBeChecked();
  await expect(page.locator("#changed")).toHaveText("");
  await expect(page.locator("#domains")).toHaveValue(own);
}

for (const name of ["plain.json", "scoped.json"]) {
  test("a saved run's page fills the start screen in once: " + name, async ({ page }) => {
    const sent = await serve(page, "/?run=" + name);
    await runAgain(page);
    expect(page.url()).toBe("http://drsh.test/");
    await filled(page, saved[name]);
    expect(sent).toEqual([]);
    await page.locator("#q").press("Enter");
    await expect.poll(() => sent.length).toBe(1);
    expect(sent[0]).toMatchObject({ question: saved[name].question, domains: saved[name].domains || [] });
    await page.goto("http://drsh.test/");
    await cleared(page);
  });

  test("a run that just ended fills it in, and new research clears it: " + name, async ({ page }) => {
    await serve(page, "/", () => ended(name));
    await runAgain(page);
    await filled(page, saved[name]);
    await page.evaluate(() => show("run"));
    await page.locator("#new").click();
    await cleared(page);
  });
}

test("a question edited after run again stays on new research", async ({ page }) => {
  await serve(page, "/", () => ended("scoped.json"));
  await runAgain(page);
  await page.locator("#q").fill("How do kelp forests shrink?");
  await page.evaluate(() => show("run"));
  await page.locator("#new").click();
  await expect(page.locator("#q")).toHaveValue("How do kelp forests shrink?");
  await expect(page.locator("#s-sites")).toBeChecked();
});

test("a run of the whole web puts the scope back from sites chosen before", async ({ page }) => {
  await serve(page, "/", () => ended("plain.json"));
  await expect(page.locator("#report")).toContainText("Slowly.");
  await page.evaluate(() => { document.getElementById("domains").value = "mine.example"; pickScope(true); });
  await runAgain(page);
  await filled(page, plain);
  await expect(page.locator("#domains")).toHaveValue("mine.example");
});

// step is a launch's stream up to where it waits for the reader: its
// questions, or its plan.
const steps = {
  "the plan": req => [{ type: "start", question: req.question, plan_only: true, launch: req.launch },
    { type: "plan", plan: { question: req.question, sub_topics: [{ name: "Spores", query: "kelp spores" }] } }],
  "the questions": req => [{ type: "start", question: req.question, clarify_only: true, launch: req.launch },
    { type: "clarify", questions: [{ text: "Which coast?", options: ["north", "south"] }] }],
};
for (const [what, step] of Object.entries(steps)) {
  const button = what === "the plan" ? "#discard" : "#clarify-back";
  const open = async (page, question) => {
    await page.addInitScript(() => { if (!localStorage.getItem("sites")) localStorage.setItem("sites", "mine.example"); });
    let release;
    const launched = new Promise(r => { release = r; });
    const sent = await serve(page, "/?run=scoped.json");
    await page.route("**/api/events", async route => {
      const req = await launched;
      await route.fulfill({ headers: { "Content-Type": "text/event-stream" }, body: stream([...step(req), { type: "done", status: "complete" }]) });
    });
    await runAgain(page);
    await filled(page, scoped);
    if (question) release({ question, launch: "other" });
    else {
      await page.locator("#go").click();
      await expect.poll(() => sent.length).toBe(1);
      release(sent[0]);
    }
    await page.locator(button).click();
  };
  test("discarding " + what + " of a question run again clears it, and keeps the reader's own sites", async ({ page }) => {
    await open(page);
    await cleared(page, "mine.example");
    expect(await page.evaluate(() => localStorage.getItem("sites"))).toBe("mine.example");
  });
  test("discarding " + what + " of another tab's question keeps the one filled in", async ({ page }) => {
    await open(page, "How do dunes move?");
    await filled(page, scoped);
  });
}

// The server sends a page the last step's events again. A plan or questions
// still waiting there opened over the question just filled in.
for (const [what, step] of Object.entries(steps)) {
  test(what + " left from before do not cover the question filled in, and a reload opens them", async ({ page }) => {
    const time = new Date(Date.now() - 60000).toISOString();
    const events = [...step({ question: "How do dunes move?", launch: "other" }), { type: "done", status: "complete" }].map(e => ({ time, ...e }));
    await serve(page, "/?run=scoped.json", () => stream(events));
    await runAgain(page);
    await expect.poll(() => page.evaluate(() => finished)).toBe(true);
    await filled(page, scoped);
    await page.reload();
    await expect(page.locator(what === "the plan" ? "#brief" : "#clarify")).toBeVisible();
  });
}

test("run again waits for a launch on its way", async ({ page }) => {
  await serve(page, "/?run=plain.json");
  await expect(page.locator("#again-btn")).toBeEnabled();
  await page.evaluate(() => { launching = { id: "x" }; drawState(); });
  await expect(page.locator("#again-btn")).toBeDisabled();
  await page.evaluate(() => { launching = null; drawState(); });
  await expect(page.locator("#again-btn")).toBeEnabled();
});
