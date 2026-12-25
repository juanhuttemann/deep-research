// Watching a run serve did not start (live_runs): one a harness launched
// with --jsonl, listed under Live runs and shown read-only. A deliberate
// difference from the terminal (docs/surfaces.md), so it lives outside
// parity.spec.js. Every request is answered here: nothing reaches a drsh.
import { test, expect } from "@playwright/test";
import { pageHTML, staticFile } from "./page.js";

const id = "0123456789abcdef0123456789abcdef";
const saved = { question: "How do tides work?", title: "Tides", timestamp: "2026-01-01T00:00:00Z", citations: [], report: "The moon.",
  analysis: { follow_up: ["spring tide height"] } };

// stream is a watched run's events as serve writes them: its start line,
// one phase and the done line with status, all at the time given or now.
function stream(status, at) {
  const now = () => at || new Date().toISOString();
  const lines = [
    { type: "start", time: now(), launch: "watch-" + id, question: "How do tides work?", watch: id },
    { type: "phase", time: now(), phase: "Research", detail: "Searching" },
  ];
  if (status) lines.push({ type: "done", time: now(), status, artifacts: ["/elsewhere/runs/tides.json", "/elsewhere/runs/tides.md"] });
  return lines.map((l, i) => "id: " + (i + 1) + "\ndata: " + JSON.stringify(l) + "\n\n").join("") + "retry: 86400000\n\n";
}

// serve answers the page as drsh serve with one live run does, and returns
// what the page asked for. events makes the stream when the page asks for
// it: a run that ended before the page opened is history, and opens home.
async function serve(page, events) {
  const st = { asked: [], watched: [], cancels: [] };
  await page.route("**/*", route => {
    const u = new URL(route.request().url()), p = decodeURIComponent(u.pathname);
    if (u.host !== "drsh.test") return route.abort();
    if (u.pathname.startsWith("/static/")) return route.fulfill(staticFile(u.pathname));
    st.asked.push(p);
    if (p === "/") return route.fulfill({ contentType: "text/html", body: pageHTML });
    if (p === "/api/info") return route.fulfill({ json: { model: "serve-model", line: "serve-model", search: "searxng", settings: [] } });
    if (p === "/api/runs") return route.fulfill({ json: [] });
    if (p === "/api/live") return route.fulfill({ json: [{ id, question: "How do tides work?", started: new Date().toISOString() }] });
    if (p === "/api/watch") { st.watched.push(route.request().postDataJSON().id); return route.fulfill({ status: 202, body: "" }); }
    if (p === "/api/cancel") { st.cancels.push(u.searchParams.get("launch")); return route.fulfill({ status: 202, body: "" }); }
    if (p === "/api/events") return route.fulfill({ headers: { "Content-Type": "text/event-stream" }, body: events ? events() : "retry: 86400000\n\n" });
    const headers = { "X-Drsh-Run": "ab12" };
    if (p.startsWith("/api/revision/")) return route.fulfill({ headers, json: { html: "<p>The moon pulls the sea.</p>" } });
    if (p.startsWith("/reports/") && p.endsWith(".json")) return route.fulfill({ headers, json: saved });
    if (p === "/reports/live/" + id + "/tides.md") return route.fulfill({ body: "The moon." });
    return route.fulfill({ status: 404, body: "" });
  });
  await page.goto("http://drsh.test/");
  return st;
}

test("the start screen lists live runs, and picking one watches it", async ({ page }) => {
  const st = await serve(page);
  const row = page.locator("#live-runs li", { hasText: "How do tides work?" });
  await expect(page.locator("#live-wrap")).toBeVisible();
  await row.locator("a").click();
  await expect.poll(() => st.watched).toEqual([id]);
});

test("a watched run says so in the setup's place, and its cancel only stops watching", async ({ page }) => {
  const st = await serve(page, () => stream(""));
  await expect(page.locator("#watching")).toBeVisible();
  await expect(page.locator("#setup")).toBeHidden();
  const cancel = page.locator("#cancel");
  await expect(cancel).toHaveText("stop watching");
  // One click, never the costly-cancel warning: the run goes on elsewhere.
  await cancel.click();
  await expect.poll(() => st.cancels).toEqual(["watch-" + id]);
  await expect(page.locator("#cancel-warn")).toBeHidden();
});

test("a finished watched run opens from its own folder, read-only", async ({ page }) => {
  const st = await serve(page, () => stream("complete"));
  await expect(page.locator("#report")).toContainText("The moon pulls the sea.");
  const name = "live/" + id + "/tides.json";
  expect(st.asked).toContain("/reports/" + name);
  expect(st.asked).toContain("/api/revision/" + name);
  await expect(page.locator("#files a", { hasText: "permalink" })).toHaveAttribute("href", "/?run=" + encodeURIComponent(name));
  const md = page.locator("#exports a", { hasText: "md" });
  await expect(md).toHaveAttribute("href", "/reports/" + encodeURIComponent("live/" + id + "/tides.md"));
  await expect(md).toHaveAttribute("download", "tides.md");
  await expect(page.locator("#ask-card")).toBeHidden();
  for (const tool of ["#again-btn", "#reshape-btn", "#compare-btn", "#delete-run"]) await expect(page.locator(tool)).toBeHidden();
  await page.locator("label[for=v-audit]").click();
  await expect(page.locator("#next li")).toHaveText(["spring tide height"]);
  await expect(page.locator("#next button")).toHaveCount(0);
  expect(st.asked.filter(p => p.startsWith("/api/chat/") || p.startsWith("/api/compare/"))).toEqual([]);
});

test("stopping watching goes back to the start screen", async ({ page }) => {
  await serve(page, () => stream("left"));
  await expect(page.locator("#home")).toBeVisible();
  await expect(page.locator("#watching")).toBeHidden();
  await expect(page.locator("#setup")).toBeVisible();
});

// A page of one run (/?watch=<id>), which drsh opens for a harness.
// serveOwn answers it: status is the run's end, "" while it goes, and
// refused a run no longer in the spool.
async function serveOwn(page, status, refused) {
  const st = { streams: [], cancels: 0, asked: [] };
  await page.route("**/*", route => {
    const u = new URL(route.request().url()), p = decodeURIComponent(u.pathname);
    if (u.host !== "drsh.test") return route.abort();
    if (p.startsWith("/static/")) return route.fulfill(staticFile(p));
    st.asked.push(p);
    if (p === "/") return route.fulfill({ contentType: "text/html", body: pageHTML });
    if (p === "/api/info") return route.fulfill({ json: { model: "serve-model", line: "serve-model", search: "searxng", settings: [] } });
    if (p === "/api/runs" || p === "/api/live") return route.fulfill({ json: [] });
    if (p === "/api/cancel") { st.cancels++; return route.fulfill({ status: 202, body: "" }); }
    if (p === "/api/events") {
      st.streams.push(u.search);
      if (refused) return route.fulfill({ status: 404, body: "no such run in the live spool" });
      // A run that ended before the page opened, and a short retry: a page
      // that did not close the stream would ask for it again.
      const body = u.search ? stream(status, "2026-01-01T00:00:00Z").replace("86400000", "50") : "retry: 86400000\n\n";
      return route.fulfill({ headers: { "Content-Type": "text/event-stream" }, body });
    }
    const headers = { "X-Drsh-Run": "ab12" };
    if (p.startsWith("/api/revision/")) return route.fulfill({ headers, json: { html: "<p>The moon pulls the sea.</p>" } });
    if (p.startsWith("/reports/") && p.endsWith(".json")) return route.fulfill({ headers, json: saved });
    return route.fulfill({ status: 404, body: "" });
  });
  await page.goto("http://drsh.test/?watch=" + id);
  return st;
}

test("a run's own page shows it though it ended long before, and leaves the report up", async ({ page }) => {
  const st = await serveOwn(page, "complete");
  await expect(page.locator("#report")).toContainText("The moon pulls the sea.");
  await expect(page.locator("#home")).toBeHidden();
  await page.waitForTimeout(400);
  expect(st.streams).toEqual(["?watch=" + id]);
  await expect(page.locator("#report")).toContainText("The moon pulls the sea.");
  await page.locator("#new").click();
  await expect(page).toHaveURL("http://drsh.test/");
});

test("a stopped run's own page says how it ended", async ({ page }) => {
  await serveOwn(page, "cancelled");
  await expect(page.locator("#outcome")).toBeVisible();
  await expect(page.locator("#run-title")).toHaveText("Research cancelled");
});

test("stop watching on a run's own page leaves that tab only", async ({ page }) => {
  const st = await serveOwn(page, "");
  await expect(page.locator("#cancel")).toHaveText("stop watching");
  await page.locator("#cancel").click();
  await expect(page).toHaveURL("http://drsh.test/");
  await expect(page.locator("#home")).toBeVisible();
  expect(st.cancels).toBe(0);
});

test("a run no longer kept says so on its own page", async ({ page }) => {
  await serveOwn(page, "", true);
  await expect(page.locator("#note")).toContainText("no longer kept");
  await expect(page.locator("#cancel")).toBeHidden();
});
