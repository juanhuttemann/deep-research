// "revisit in next run" on a source open in a finished run's Audit: it stages
// the source's saved capture on the start screen, for "run again" to launch
// with. A deliberate difference from the terminal (docs/surfaces.md), so it
// lives outside parity.spec.js. Every request is answered here.
import { test, expect } from "@playwright/test";
import { pageHTML, staticFile } from "./page.js";

const tides = { question: "How do tide pools recover?", timestamp: "2026-01-01T00:00:00Z", report: "Slowly.", citations: [
  { title: "Barnacles", url: "https://tides.example/barnacles?a=1&b=2", status: "degraded", cited: true },
  { title: "Limpets", url: "https://tides.example/limpets", status: "ok", cited: true },
  { title: "A handbook", url: "handbook", status: "unverified" },
] };
const kelp = { question: "How do kelp forests spread?", timestamp: "2026-01-02T00:00:00Z", report: "Slowly.", citations: [
  { title: "Spores", url: "https://kelp.example/spores", status: "ok", cited: true },
] };
const saved = { "tides/tides.json": tides, "kelp.json": kelp, "live/x/tides.json": tides };
const idOf = (run, url) => "a1." + run + "." + url;
const settings = [{ key: "mode", label: "depth", value: "standard", start: true, choices: [{ value: "standard", label: "standard" }] }];

// serve answers the page as drsh serve does and returns the launches sent,
// each answered with refuse when set;
// capture replaces the knowledge base's answer, and events is the stream's
// body, made when asked for: a run that ended before the page loaded is history.
async function serve(page, path, { max = 10, capture, refuse, events = () => "" } = {}) {
  const sent = [], gone = new Set();
  await page.route("**/*", route => {
    const u = new URL(route.request().url()), p = decodeURIComponent(u.pathname);
    if (u.host !== "drsh.test") return route.abort();
    if (p.startsWith("/static/")) return route.fulfill(staticFile(p));
    if (p === "/") return route.fulfill({ contentType: "text/html", body: pageHTML });
    if (p === "/api/info") return route.fulfill({ json: { model: "m", search: "searxng", settings, max_revisits: max } });
    if (p === "/api/runs") return route.fulfill({ json: Object.keys(saved).filter(n => !n.startsWith("live/") && !gone.has(n))
      .map(name => ({ name, title: saved[name].question, modified: "2026-01-03T00:00:00Z", written: "w" })) });
    if (p.startsWith("/api/runs/") && route.request().method() === "DELETE") { gone.add(p.slice(10)); return route.fulfill({ status: 204, body: "" }); }
    if (p === "/api/live") return route.fulfill({ json: [] });
    if (p === "/api/kb/search") return route.fulfill({ json: { query: "spores", results: [{ captures_total: 1, best: {
      id: idOf("kelp.json", "https://kelp.example/spores"), short_id: "ef5678901234", url: "https://kelp.example/spores", title: "Spores", run: { path: "kelp.json" } } }] } });
    if (p === "/api/run") { sent.push(route.request().postDataJSON()); if (refuse) return route.fulfill(refuse); return route.fulfill({ status: 202, body: "" }); }
    if (p === "/api/events") return route.fulfill({ headers: { "Content-Type": "text/event-stream" }, body: "retry: 86400000\n\n" + events() });
    if (p === "/api/kb/capture") {
      if (capture) return route.fulfill(capture);
      const run = u.searchParams.get("run"), url = u.searchParams.get("url");
      if (!saved[run].citations.some(c => c.url === url) || !url.startsWith("https://")) return route.fulfill({ status: 404, body: "no source" });
      return route.fulfill({ headers: { "X-Drsh-Run": run }, json: { id: idOf(run, url), short_id: "abcd12345678" } });
    }
    if (p.startsWith("/api/revision/")) return route.fulfill({ headers: { "X-Drsh-Run": p.slice(14) }, json: { html: "<p>Slowly.</p>" } });
    if (p.startsWith("/reports/") && saved[p.slice(9)]) return route.fulfill({ headers: { "X-Drsh-Run": p.slice(9) }, json: saved[p.slice(9)] });
    return route.fulfill({ status: 404, body: "" });
  });
  await page.goto("http://drsh.test" + path);
  return sent;
}
async function openSource(page, i) {
  await expect(page.locator("#report")).toContainText("Slowly.");
  await page.locator("label[for=v-audit]").click();
  await page.locator("#srcs .row").nth(i).click();
  await expect(page.locator("#inspector .lead")).toBeVisible();
}
const toggle = page => page.locator("#inspector").getByRole("button", { name: /^revisit in next run/ });
const chips = page => page.locator("#revisit-chips .kb-chip");
const ids = i => idOf("tides/tides.json", tides.citations[i].url);

test("a source staged in a saved run's Audit is launched by run again", async ({ page }) => {
  const sent = await serve(page, "/?run=tides%2Ftides.json");
  await openSource(page, 0);
  await expect(toggle(page)).toHaveAttribute("aria-pressed", "false");
  await toggle(page).click();
  await expect(toggle(page)).toHaveAttribute("aria-pressed", "true");
  await expect(page.locator("#inspector")).toContainText("Staged on the start screen");

  // Another source has its own state; the first one's shows again.
  await openSource(page, 1);
  await expect(toggle(page)).toHaveAttribute("aria-pressed", "false");
  await toggle(page).click();
  await openSource(page, 0);
  await expect(toggle(page)).toHaveAttribute("aria-pressed", "true");

  await page.locator("#again-btn").click();
  await expect(page.locator("#home")).toBeVisible();
  await expect(chips(page)).toHaveText([/Barnacles/, /Limpets/]);
  await expect(page.locator("#q")).toHaveValue(tides.question);
  await page.locator("#q").press("Enter");
  await expect.poll(() => sent.length).toBe(1);
  expect(sent[0]).toMatchObject({ question: tides.question, revisit: [ids(0), ids(1)] });
});

test("a second click unstages the source", async ({ page }) => {
  const sent = await serve(page, "/?run=tides%2Ftides.json");
  await openSource(page, 0);
  await toggle(page).click();
  await toggle(page).click();
  await expect(toggle(page)).toHaveAttribute("aria-pressed", "false");
  await expect(toggle(page)).toBeFocused();
  await page.locator("#again-btn").click();
  await expect(page.locator("#home")).toBeVisible();
  await expect(page.locator("#revisit-chips")).toBeHidden();
  await page.locator("#q").press("Enter");
  await expect.poll(() => sent.length).toBe(1);
  expect(sent[0]).not.toHaveProperty("revisit");
});

test("it stages from a run that just ended, and a chip removed there unstages it", async ({ page }) => {
  const line = (id, e) => `id: ${id}\ndata: ${JSON.stringify({ time: new Date().toISOString(), ...e })}\n\n`;
  await serve(page, "/", { events: () => line(0, { type: "start", question: kelp.question }) + line(1, { type: "done", status: "complete", artifacts: ["reports/kelp.json"] }) });
  await openSource(page, 0);
  await toggle(page).click();
  await page.locator("#again-btn").click();
  await expect(chips(page)).toHaveText([/Spores/]);
  await page.getByRole("button", { name: "Remove revisit Spores" }).click();
  await page.evaluate(() => show("run"));
  await expect(toggle(page)).toHaveAttribute("aria-pressed", "false");
});

test("the limit counts the pages staged from every run, and says so", async ({ page }) => {
  await serve(page, "/?run=kelp.json", { max: 2 });
  await openSource(page, 0);
  await toggle(page).click();
  await page.goto("http://drsh.test/?run=tides%2Ftides.json");
  await openSource(page, 0);
  await toggle(page).click();
  await openSource(page, 1);
  await expect(toggle(page)).toBeDisabled();
  await expect(page.locator("#inspector")).toContainText("At most 2 pages can be staged");
  // A staged one can still be taken back, which makes room.
  await openSource(page, 0);
  await toggle(page).click();
  await openSource(page, 1);
  await expect(toggle(page)).toBeEnabled();
});

test("a source the knowledge base does not have, and a watched run's, have no toggle", async ({ page }) => {
  await serve(page, "/?run=tides%2Ftides.json");
  for (const [path, i] of [["/?run=tides%2Ftides.json", 2], ["/?run=live%2Fx%2Ftides.json", 0]]) {
    let asked = 0;
    page.on("request", r => { if (r.url().includes("/api/kb/capture")) asked++; });
    await page.goto("http://drsh.test" + path);
    await openSource(page, i);
    await page.waitForLoadState("networkidle");
    expect(asked).toBe(i ? 1 : 0);
    await expect(toggle(page)).toHaveCount(0);
    await expect(page.locator("#inspector")).not.toContainText("knowledge base");
    page.removeAllListeners("request");
  }
});

for (const [what, capture, says] of [
  ["another run written over it", { headers: { "X-Drsh-Run": "other" }, json: { id: "a1.other", short_id: "abcd12345678" } }, "was replaced by another run"],
  ["a lookup that failed", { status: 500, body: "disk" }, "could not be looked up in the knowledge base"],
]) {
  test(what + " is said, with nothing to stage", async ({ page }) => {
    await serve(page, "/?run=tides%2Ftides.json", { capture });
    await openSource(page, 0);
    await expect(page.locator("#inspector")).toContainText(says);
    await expect(toggle(page)).toHaveCount(0);
  });
}

// A deleted run's pages stayed staged, and the next research failed on them
// after its clarifying step was paid for.
for (const from of ["its report", "Recent runs"]) {
  test("deleting a run from " + from + " unstages its pages and no other run's", async ({ page }) => {
    await serve(page, "/?run=tides%2Ftides.json");
    await openSource(page, 0);
    await toggle(page).click();
    await openSource(page, 1);
    await toggle(page).click();
    // The other run's page is staged from the knowledge base.
    await page.goto("http://drsh.test/");
    await page.locator("#kb-btn").click();
    await page.locator("#kb-q").fill("spores");
    await page.locator("#kb-q").press("Enter");
    await page.getByRole("checkbox", { name: "Stage Spores for revisit" }).check();
    await expect(chips(page)).toHaveText([/Barnacles/, /Limpets/, /Spores/]);
    let box = page.locator("#runs li", { hasText: tides.question });
    if (from === "its report") {
      await page.goto("http://drsh.test/?run=tides%2Ftides.json");
      box = page.locator("#delete-run");
    }
    await box.getByRole("button", { name: "Delete " + tides.question }).click();
    await box.getByRole("button", { name: "delete", exact: true }).click();
    await expect(page.locator("#home")).toBeVisible();
    await expect(chips(page)).toHaveText([/Spores/]);
    // Kept so across a load.
    await page.goto("http://drsh.test/");
    await expect(chips(page)).toHaveText([/Spores/]);
  });
}

test("deleting a run unstages a page staged from the knowledge base", async ({ page }) => {
  await serve(page, "/");
  await page.locator("#kb-btn").click();
  await page.locator("#kb-q").fill("spores");
  await page.locator("#kb-q").press("Enter");
  const box = page.getByRole("checkbox", { name: "Stage Spores for revisit" });
  await box.check();
  const row = page.locator("#runs li", { hasText: kelp.question });
  await row.getByRole("button", { name: "Delete " + kelp.question }).click();
  await row.getByRole("button", { name: "delete", exact: true }).click();
  await expect(page.locator("#revisit-chips")).toBeHidden();
  await expect(box).not.toBeChecked();
});

test("a launch refused for a page that is gone says so and keeps the question and the staged pages", async ({ page }) => {
  const says = "The saved copy of a page staged to revisit is gone: " + tides.citations[1].url + ". Remove it.";
  const sent = await serve(page, "/?run=tides%2Ftides.json", { refuse: { status: 422, body: says + "\n" } });
  for (const i of [0, 1]) { await openSource(page, i); await toggle(page).click(); }
  await page.locator("#again-btn").click();
  await page.locator("#q").fill("Do tide pools recover faster in winter?");
  await page.locator("#q").press("Enter");
  await expect(page.locator("#msg")).toHaveText(says);
  await expect(page.locator("#home")).toBeVisible();
  await expect(page.locator("#q")).toHaveValue("Do tide pools recover faster in winter?");
  await expect(chips(page)).toHaveText([/Barnacles/, /Limpets/]);
  // Removing the page named is all it takes to launch the rest.
  await page.getByRole("button", { name: "Remove revisit Limpets" }).click();
  await page.locator("#q").press("Enter");
  await expect.poll(() => sent.length).toBe(2);
  expect(sent[1].revisit).toEqual([ids(0)]);
});

// Before a staged page was kept with its run, only its capture ID named it.
test("deleting a run unstages the pages an earlier version staged from it", async ({ page }) => {
  saved["marées/marées.json"] = { ...tides, question: "How do tides turn?" };
  try {
    await serve(page, "/");
    const b64 = s => Buffer.from(s).toString("base64url");
    const old = (run, url, title) => ({ id: ["a1", b64(run), "0".repeat(64), b64(url)].join("."), shortId: "abcd12345678", url, title });
    await page.evaluate(kept => sessionStorage.setItem("staged-revisits", JSON.stringify(kept)), [
      old("marées/marées.json", "https://tides.example/limpets", "Limpets"),
      old("kelp.json", "https://kelp.example/spores", "Spores"),
      { id: "abcd12345678", shortId: "abcd12345678", url: "https://dune.example/", title: "Dunes" },
    ]);
    await page.reload();
    await expect(chips(page)).toHaveText([/Limpets/, /Spores/, /Dunes/]);
    const row = page.locator("#runs li", { hasText: "How do tides turn?" });
    await row.getByRole("button", { name: /^Delete/ }).click();
    await row.getByRole("button", { name: "delete", exact: true }).click();
    await expect(chips(page)).toHaveText([/Spores/, /Dunes/]);
  } finally { delete saved["marées/marées.json"]; }
});
