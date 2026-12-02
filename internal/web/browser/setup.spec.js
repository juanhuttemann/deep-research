// The serve page's setup line: what a run will use, as /api/info describes
// it. Not a run feature shared with the terminal (docs/surfaces.md), so it
// lives outside parity.spec.js. Hermetic like it: every request is answered
// here.
import { test, expect } from "@playwright/test";
import { readFileSync } from "node:fs";

const pageHTML = readFileSync(new URL("../index.html", import.meta.url), "utf8");
const base = { search: "searxng (public instances)", pages: "snippets only", settings: [] };

async function serve(page, info) {
  await page.route("**/*", route => {
    const u = new URL(route.request().url());
    if (u.host !== "drsh.test") return route.abort();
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
