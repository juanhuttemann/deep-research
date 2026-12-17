// The reading view's "citations" button, on a saved report that this file
// answers for: nothing reaches a network or a drsh.
import { test, expect } from "@playwright/test";
import { pageHTML, staticFile } from "./page.js";

const source = "https://tides.example/pools";
// What /api/revision sends of revision n. The server leaves no javascript:
// link in; the page must not rely on it.
const revision = n => ({ revision: n, markdown: "Pools refill.",
  html: "<p>Pools refill, revision " + n + ".</p>",
  cited: "<p>Pools refill, revision " + n + "<span class=\"source-group\"> (<a href=\"" + source + "\" onclick=\"window.pwned=1\">Pools</a>, <a href=\"javascript:window.pwned=1\">bad</a>)</span>.</p>" });

// group is a source group as the server marks it, each link named by its address.
const group = (...urls) => "<span class=\"source-group\"> (" + urls.map(u => "<a href=\"" + u + "\">" + u + "</a>").join(", ") + ")</span>";

// open serves the report, answer() being /api/revision's response, and
// returns the API requests made. saved adds to the run's .json.
async function open(page, answer = () => revision(1), saved = {}) {
  const asked = [];
  await page.route("**/*", route => {
    const u = new URL(route.request().url());
    if (u.host !== "drsh.test") return route.abort();
    if (u.pathname.startsWith("/static/")) return route.fulfill(staticFile(u.pathname));
    asked.push(u.pathname);
    switch (u.pathname) {
    case "/": return route.fulfill({ contentType: "text/html", body: pageHTML });
    case "/api/info": return route.fulfill({ json: {} });
    case "/api/runs": return route.fulfill({ json: [] });
    case "/api/chat/tides.json": return route.fulfill({ json: [{ question: "How fast?", answer: "Fast.", html: "<p>Fast.</p>" }] });
    case "/api/revision/tides.json": return route.fulfill({ json: answer() });
    case "/api/edit": return route.fulfill({ json: { edit: { note: "undid revision 2", noteId: "n1", revision: 1 }, waiting: [] } });
    case "/reports/tides.json": return route.fulfill({ json: { version: "1", question: "Do tide pools refill?",
      timestamp: "2026-01-01T00:00:00Z", report: "Pools refill.", citations: [], ...saved } });
    }
    return route.fulfill({ status: 404, body: "" });
  });
  await page.goto("http://drsh.test/?run=tides.json");
  await expect(page.locator("#audit")).toBeVisible();
  return asked;
}

test("the button shows and hides the report's source links, with no request and the chat kept", async ({ page }) => {
  const asked = await open(page);
  const cite = page.locator("#cite"), links = page.locator("#report a");
  await expect(page.locator("#report")).toHaveText("Pools refill, revision 1.");
  await expect(cite).toHaveAttribute("aria-pressed", "false");
  await page.locator("#ask-q").fill("A question being typed");
  const before = asked.length;

  await cite.click();
  await expect(cite).toHaveAttribute("aria-pressed", "true");
  // On shows at once, with the pointer still on the button.
  await expect(cite).toHaveCSS("color", await page.evaluate(() => {
    const s = document.createElement("span"); s.style.color = "var(--cyan)"; document.body.append(s);
    const c = getComputedStyle(s).color; s.remove(); return c;
  }));
  await expect(page.locator("#report")).toHaveText("Pools refill, revision 1 (Pools, bad).");
  // Only the http(s) link is one, rebuilt with nothing of the original's.
  await expect(links).toHaveCount(1);
  await expect(links).toHaveAttribute("href", source);
  await expect(links).toHaveAttribute("rel", "noopener noreferrer");
  await expect(links).toHaveAttribute("target", "_blank");
  expect(await links.getAttribute("onclick")).toBeNull();

  await cite.click();
  await expect(cite).toHaveAttribute("aria-pressed", "false");
  await expect(page.locator("#report")).toHaveText("Pools refill, revision 1.");
  await expect(page.locator("#chat")).toContainText("How fast?");
  await expect(page.locator("#ask-q")).toHaveValue("A question being typed");
  expect(asked.length).toBe(before);
});

test("the choice is kept across reloads and when an edit is undone", async ({ page }) => {
  let n = 2;
  await open(page, () => revision(n));
  await page.locator("#cite").click();
  await page.reload();
  await expect(page.locator("#report")).toHaveText("Pools refill, revision 2 (Pools, bad).");
  await expect(page.locator("#cite")).toHaveAttribute("aria-pressed", "true");
  n = 1;
  await page.locator("#undo").click();
  await expect(page.locator("#report")).toHaveText("Pools refill, revision 1 (Pools, bad).");
  await page.locator("#cite").click();
  await page.reload();
  await expect(page.locator("#report")).toHaveText("Pools refill, revision 1.");
});

test("the button is in the reading view only, and only with source links to show", async ({ page }) => {
  let answer = revision(1);
  await open(page, () => answer);
  await expect(page.locator("#cite")).toBeVisible();
  await page.locator("label[for=v-audit]").click();
  await expect(page.locator("#cite")).toBeHidden();
  await page.locator("label[for=v-report]").click();
  await page.locator("#cite").click();

  answer = { html: "<p>Pools refill.</p>" };
  await page.reload();
  await expect(page.locator("#report")).toHaveText("Pools refill.");
  await expect(page.locator("#cite")).toBeHidden();

  // Nor when the page opens none of the links: their groups go.
  answer = { html: "<p>Pools refill.</p>", cited: "<p>Pools refill" + group("/pools", "javascript:alert(1)") + group("https://tides.example:65536/") + ".</p>" };
  await page.reload();
  await expect(page.locator("#report")).toHaveText("Pools refill.");
  await expect(page.locator("#cite")).toBeHidden();

  // With nothing else to read either, the audit is all there is.
  answer = { html: "<p></p>", cited: "<p>" + group("/pools") + "</p>" };
  await page.reload();
  await expect(page.locator("#audit-body")).toBeVisible();
  await expect(page.locator("#view-bar")).toBeHidden();
});

// Without its citations such a report is empty, and an empty one opens on the
// audit alone, which left no way to its links.
test("a report of only citations keeps its reading view, citations on or off", async ({ page }) => {
  await open(page, () => ({ html: "<p></p>", cited: "<p><span class=\"source-group\">(<a href=\"" + source + "\">Pools</a>)</span></p>" }));
  const report = page.locator("#report"), cite = page.locator("#cite");
  const off = async () => {
    await expect(report).toHaveText("This report has only citations. Turn on citations to see them.");
    await expect(cite).toBeVisible();
    await expect(page.locator("#audit-body")).toBeHidden();
  };
  await off();
  await cite.click();
  await expect(report).toHaveText("(Pools)");
  await page.reload();
  await expect(report).toHaveText("(Pools)");
  await expect(report.locator("a")).toHaveAttribute("href", source);
  await cite.click();
  await off();
});

// The plain report can have an ID left in, so neither state is drawn from it.
for (const on of ["0", "1"]) test("a claim ID left in the plain report is not shown, citations " + (on === "1" ? "on" : "off"), async ({ page }) => {
  await page.addInitScript(on => localStorage.setItem("citations", on), on);
  let answer = { html: "<p>Pools refill. <a href=\"" + source + "\">c1</a></p>", cited: "<p>Pools refill. <a href=\"" + source + "\">tides.example</a></p>" };
  await open(page, () => answer);
  await expect(page.locator("#report")).toHaveText("Pools refill. tides.example");
  // A link in the text is no source group, so there is nothing to switch.
  await expect(page.locator("#cite")).toBeHidden();
  const link = "<a href=\"" + source + "\">Pools</a>";
  answer = { html: "<p>Pools refill (" + link + ", c1).</p>", cited: "<p>Pools refill (" + link + ").</p>" };
  await page.reload();
  await expect(page.locator("#report")).toHaveText("Pools refill (Pools).");
  await expect(page.locator("#cite")).toBeHidden();
  // Nor does text that a link the page rejects adds bring the ID back.
  answer.cited += "<p>Read on" + group("https://tides.example:65536/a-longer-label-than-the-ID") + ".</p>";
  await page.reload();
  await expect(page.locator("#report")).toContainText("Pools refill (Pools).");
  await expect(page.locator("#report")).toContainText("Read on.");
  await expect(page.locator("#report")).not.toContainText("c1");
  await expect(page.locator("#cite")).toBeHidden();
});

// The server's parser and the browser's disagree on some addresses, so the
// page's own is the one that decides.
test("a source group stays for any link the browser opens", async ({ page }) => {
  await page.addInitScript(() => localStorage.setItem("citations", "1"));
  await open(page, () => ({ html: "<p>Pools refill.</p>", cited: "<p>Pools refill" + group("https://%65xample.org/source") + group("https://example.org:65536/source") + group("/a", source) + ".</p>" }));
  await expect(page.locator("#report")).toHaveText("Pools refill (https://%65xample.org/source) (/a, " + source + ").");
  await expect(page.locator("#report a")).toHaveCount(2);
  await expect(page.locator("#report a").first()).toHaveAttribute("href", "https://example.org/source");
  await page.locator("#cite").click();
  await expect(page.locator("#report")).toHaveText("Pools refill.");
});

// As the server marks "(**[Source](https://example.org:65536/source)**, c1)".
test("a source group with emphasis goes with its link", async ({ page }) => {
  await page.addInitScript(() => localStorage.setItem("citations", "1"));
  const bad = "<strong><a href=\"https://example.org:65536/source\">Source</a></strong>";
  await open(page, () => ({ html: "<p>Ice floats (" + bad + ", c1).</p>", cited: "<p>Ice floats<span class=\"source-group\"> (" + bad + ")</span>.</p>" }));
  await expect(page.locator("#report")).toHaveText("Ice floats.");
  await expect(page.locator("#cite")).toBeHidden();
});

// As it sends "(**[Source](https://example.org:65536/source)**)", where the mark
// is all that the two differ in.
test("a source group goes with its link when only its mark tells the reports apart", async ({ page }) => {
  await page.addInitScript(() => localStorage.setItem("citations", "1"));
  const bad = "(<strong><a href=\"https://example.org:65536/source\">Source</a></strong>)";
  await open(page, () => ({ html: "<p>Ice floats " + bad + ".</p>", cited: "<p>Ice floats<span class=\"source-group\"> " + bad + "</span>.</p>" }));
  await expect(page.locator("#report")).toHaveText("Ice floats.");
  await expect(page.locator("#cite")).toBeHidden();
});

// A plain report in which a group is left was all that the view without
// citations had, so its links stayed and there was no button to hide them.
test("a source group left in the plain report is shown and hidden by the button", async ({ page }) => {
  const link = (name, u) => "<a href=\"" + u + "\">" + name + "</a>";
  // As the server sends "([Pools](...),  \n[Sea](...))" and "(**[Pools](...)**)".
  const groups = ["(" + link("Pools", source) + ",<br>\n" + link("Sea", "https://sea.example/") + ")", "(<strong>" + link("Pools", source) + "</strong>)"];
  for (const [i, g] of groups.entries()) {
    await page.unrouteAll();
    await open(page, () => ({ html: "<p>Pools refill " + g + ".</p>", cited: "<p>Pools refill<span class=\"source-group\"> " + g + "</span>.</p>" }));
    const report = page.locator("#report"), cite = page.locator("#cite");
    await expect(report).toHaveText("Pools refill.");
    await expect(report.locator("a")).toHaveCount(0);
    await cite.click();
    await expect(report.locator("a")).toHaveCount(2 - i);
    await expect(report).toContainText("(Pools");
    await cite.click();
    await expect(report).toHaveText("Pools refill.");
    await expect(cite).toBeVisible();
  }
});

// Whether there is a report to read was asked of the plain one, so an empty one
// was shown, and the audit was not.
test("a report of only a source that does not open leaves the audit alone", async ({ page }) => {
  const bad = "(<strong><a href=\"https://example.org:65536/source\">Source</a></strong>)";
  await open(page, () => ({ html: "<p>" + bad + "</p>", cited: "<p><span class=\"source-group\">" + bad + "</span></p>" }));
  for (const on of ["0", "1"]) {
    await page.evaluate(on => localStorage.setItem("citations", on), on);
    await page.reload();
    await expect(page.locator("#audit-body")).toBeVisible();
    await expect(page.locator("#report")).toBeHidden();
    await expect(page.locator("#view-bar")).toBeHidden();
  }
});

// The check for links to show read their text, which a chart has none of.
test("a source link on a chart counts as one to show, and one on a dropped image does not", async ({ page }) => {
  const image = name => "<p>Pools refill.<span class=\"source-group\"> (<a href=\"" + source + "\"><img src=\"" + name + "\" alt=\"Results\"></a>)</span></p>";
  let html = "<p>Pools refill.</p>", cited = image("chart-0123456789abcdef.svg");
  await open(page, () => ({ html, cited }), { analysis: { charts: [{ file: "chart-0123456789abcdef.svg" }] } });
  await expect(page.locator("#report img")).toHaveCount(0);
  await page.locator("#cite").click();
  await expect(page.locator("#report a[href=\"" + source + "\"] img.chart")).toHaveCount(1);
  // Nor is a report of one linked chart taken for one with nothing shown.
  const note = page.locator("#report", { hasText: "Turn on citations" });
  html = "<p></p>";
  cited = "<p><span class=\"source-group\">(<a href=\"" + source + "\"><img src=\"chart-0123456789abcdef.svg\" alt=\"Results\"></a>)</span></p>";
  await page.reload();
  await expect(page.locator("#report a img.chart")).toHaveCount(1);
  await expect(note).toHaveCount(0);
  await page.locator("#cite").click();
  await expect(note).toHaveCount(1);
  await page.locator("#cite").click();
  await expect(note).toHaveCount(0);
  html = "<p>Pools refill.</p>";
  cited = image("https://elsewhere.example/beacon.png");
  await page.reload();
  await expect(page.locator("#report")).toHaveText("Pools refill.");
  await expect(page.locator("#cite")).toBeHidden();
});

// The plain report has the link too, but with no label, so nothing to click.
test("a link in the text that only the cited report labels is shown without citations", async ({ page }) => {
  await open(page, () => ({ html: "<p>Pools refill<a href=\"" + source + "\"></a>.</p>", cited: "<p>Pools refill<a href=\"" + source + "\">tides.example</a>.</p>" }));
  await expect(page.locator("#report a")).toHaveText("tides.example");
  await expect(page.locator("#cite")).toBeHidden();
});
