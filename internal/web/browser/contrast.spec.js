// The stylesheet's own rule (page.css): text measures at least 4.5:1 on its
// surface, in both themes. The setting notes and the buttons' ↵ once broke it
// through opacity, which a computed colour does not show, so contrast is
// measured here with every ancestor's opacity applied. Hermetic: every request
// is answered here.
import { test, expect } from "@playwright/test";
import { pageHTML, staticFile } from "./page.js";

const settings = [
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
    key: "format", label: "format", help: "Report format.", value: "standard", default: "standard",
    choices: [
      { value: "standard", label: "standard" },
      { value: "brief", label: "brief", note: "≈300 words" },
      { value: "detailed", label: "detailed", note: "≈1500 words" },
      { value: "table", label: "table", note: "tables first" },
    ],
    start: true, review: true, flag: "format",
  },
];
const notes = ["≤3", "≤4", "≤6", "not fact-checked", "≈300 words", "≈1500 words", "tables first"];
const plan = {
  question: "Compare municipal ferry operating costs",
  depth: { key: "standard", label: "Standard" },
  max_sources: 8,
  sub_topics: [{ id: "1", name: "Hull maintenance", query: "municipal ferry hull maintenance cost" }],
};

async function serve(page) {
  await page.route("**/*", route => {
    const u = new URL(route.request().url());
    if (u.host !== "drsh.test") return route.abort();
    if (u.pathname.startsWith("/static/")) return route.fulfill(staticFile(u.pathname));
    switch (u.pathname) {
    case "/": return route.fulfill({ contentType: "text/html", body: pageHTML });
    case "/api/info": return route.fulfill({ json: { settings } });
    case "/api/runs": return route.fulfill({ json: [] });
    case "/api/events": return route.fulfill({ headers: { "Content-Type": "text/event-stream" }, body: "retry: 86400000\n\n" });
    case "/api/plan": return route.fulfill({ json: { ...route.request().postDataJSON().plan, per_topic: 4, settings } });
    }
    return route.fulfill({ status: 404, body: "" });
  });
  await page.goto("http://drsh.test/");
}

// contrasts gives each matched element's text and its contrast ratio as
// painted: from the page's canvas down, each ancestor's background and then
// the text are blended in, weakened by the opacity of everything around them.
const contrasts = locator => locator.evaluateAll(nodes => {
  const ctx = Object.assign(document.createElement("canvas"), { width: 1, height: 1 }).getContext("2d", { willReadFrequently: true });
  const rgba = c => {
    ctx.clearRect(0, 0, 1, 1); ctx.fillStyle = c; ctx.fillRect(0, 0, 1, 1);
    const [r, g, b, a] = ctx.getImageData(0, 0, 1, 1).data;
    return [r, g, b, a / 255];
  };
  const over = ([r, g, b, a], under, opacity) => [r, g, b].map((v, i) => v * a * opacity + under[i] * (1 - a * opacity));
  const luminance = c => {
    const [r, g, b] = c.map(v => (v /= 255) <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4);
    return 0.2126 * r + 0.7152 * g + 0.0722 * b;
  };
  return nodes.map(n => {
    const chain = [];
    for (let e = n; e; e = e.parentElement) chain.unshift(getComputedStyle(e));
    let bg = [255, 255, 255], opacity = 1;
    for (const s of chain) {
      opacity *= +s.opacity;
      bg = over(rgba(s.backgroundColor), bg, opacity);
    }
    const text = over(rgba(getComputedStyle(n).color), bg, opacity);
    const [hi, lo] = [luminance(text), luminance(bg)].sort((a, b) => b - a);
    return { text: n.textContent, ratio: (hi + 0.05) / (lo + 0.05) };
  });
});

async function expectReadable(locator, texts) {
  const got = await contrasts(locator);
  expect(got.map(g => g.text)).toEqual(texts);
  for (const g of got) expect.soft(g.ratio, `contrast of "${g.text}"`).toBeGreaterThanOrEqual(4.5);
}

for (const theme of ["dark", "light"]) {
  test(`setting notes and the buttons' ↵ measure at least 4.5:1 in the ${theme} theme`, async ({ page }) => {
    await page.emulateMedia({ colorScheme: theme });
    await serve(page);

    await page.locator("#more").click();
    await expect(page.locator("#launch small:visible")).toHaveCount(notes.length);
    await expectReadable(page.locator("#launch small"), notes);
    await expectReadable(page.locator("#go kbd"), ["↵"]);

    // Each note selected in turn: the chosen one is in reverse video.
    for (const note of notes) {
      await page.locator("#launch label", { has: page.locator("small", { hasText: note }) }).click();
      await expectReadable(page.locator("#launch input:checked + label small", { hasText: note }), [note]);
    }

    await page.evaluate(plan => {
      const time = new Date(Date.now() + 5000).toISOString();
      handle({ type: "start", time, plan_only: true, question: plan.question });
      handle({ type: "plan", plan });
      handle({ type: "done", time, status: "complete" });
    }, plan);
    await expect(page.locator("#brief small:visible")).toHaveCount(notes.length);
    await expectReadable(page.locator("#brief small"), notes);

    // The follow-up question's button, on a finished run's page: measured
    // where it sits, shown or not, since neither changes its colours.
    await expectReadable(page.locator("#ask-go kbd"), ["↵"]);
  });
}
