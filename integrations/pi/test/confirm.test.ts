import assert from "node:assert/strict";
import { readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { test } from "node:test";
import { askDefault, heavier, readAskFirst, requestsConfirmationChange, skips, startScreen, stepAskFirst, writeAskFirst, type Call } from "../src/confirm.ts";
import { tempDir } from "./helpers.ts";

test("only explicit standalone research approval requests authorize the chat picker", () => {
	for (const text of [
		"Please open the research confirmation picker.",
		"Could you show me the research approval picker?",
		"Change my research approval preference to always",
		"Set the research confirmation policy to don’t ask me",
		"Change when research asks me first",
		"Always ask me before research",
		"Never ask me before agent research",
		"Only ask me for big research",
	]) assert.equal(requestsConfirmationChange(text), true, text);
	for (const text of [
		"", "Research web servers", "Yes", "Don't ask me", "Confirm the plan",
		"Don't ask me before this run", "What is my research approval policy?",
		"Don't change my research approval preference",
		"Explain: open the research confirmation picker",
		"Change my research approval preference and then research web servers",
		"Open the research confirmation picker if needed",
		"Which workload? Open the research confirmation picker",
	]) assert.equal(requestsConfirmationChange(text), false, text);
});

test("the default asks only for big research", () => {
	assert.equal(askDefault, "big");
});

test("the confirmation choices step in both directions and wrap", () => {
	assert.equal(stepAskFirst("always", 1), "big");
	assert.equal(stepAskFirst("big", 1), "never");
	assert.equal(stepAskFirst("never", 1), "always");
	assert.equal(stepAskFirst("always", -1), "never");
	assert.equal(stepAskFirst("never", -1), "big");
	assert.equal(stepAskFirst("big", -1), "always");
});

test("each setting skips the screens at the depths it names", () => {
	const want: Record<string, Record<string, boolean>> = {
		always: { instant: false, quick: false, standard: false, deep: false },
		big: { instant: true, quick: true, standard: false, deep: false },
		never: { instant: true, quick: true, standard: true, deep: true },
	};
	for (const [v, depths] of Object.entries(want)) {
		for (const [depth, skip] of Object.entries(depths)) {
			assert.equal(skips(v as Call["setting"], depth), skip, `${v} at ${depth}`);
		}
	}
	// A depth drsh may add later is not one "big" knows to be light.
	assert.equal(skips("big", "ultra"), false);
});

// drsh lists the depths in menu order, instant last: read as weight, an
// instant default made every depth "lighter".
test("depths are weighed instant, quick, standard, deep, not in drsh's menu order", () => {
	assert.equal(heavier("quick", "standard"), false);
	assert.equal(heavier("standard", "standard"), false);
	assert.equal(heavier("deep", "standard"), true);
	assert.equal(heavier("quick", "instant"), true);
	assert.equal(heavier("instant", "quick"), false);
	// Unknown on either side: the screen.
	assert.equal(heavier("ultra", "deep"), true);
	assert.equal(heavier("quick", ""), true);
});

test("the start screen comes back for what the user has not approved, whatever the setting", () => {
	const base: Call = { setting: "never", depth: "quick", configured: "standard", revisit: false, otherModel: false, raisesCap: false, confirm: true };
	assert.deepEqual(startScreen(base), { start: false, reasons: [] });
	assert.equal(startScreen({ ...base, revisit: true }).start, true);
	assert.equal(startScreen({ ...base, otherModel: true }).start, true);
	assert.equal(startScreen({ ...base, depth: "deep" }).start, true);
	assert.equal(startScreen({ ...base, raisesCap: true, confirm: false }).start, true);
	assert.match(startScreen({ ...base, depth: "deep" }).reasons.join(), /depth above the user's default \(standard\)/);
	// confirm_settings false skips it on "Always ask me", but not past those.
	assert.equal(startScreen({ ...base, setting: "always", confirm: false }).start, false);
	assert.equal(startScreen({ ...base, setting: "always", confirm: false, revisit: true }).start, true);
	assert.deepEqual(startScreen({ ...base, setting: "always" }), { start: true, reasons: [] });
});

test("the setting is read back as written, and a missing or broken file is no setting", () => {
	const dir = tempDir("pi-dr-confirm-");
	const file = join(dir, "nested", "ask-first.json");
	assert.equal(readAskFirst(file), undefined);
	writeAskFirst(file, "never");
	assert.equal(readAskFirst(file), "never");
	assert.deepEqual(JSON.parse(readFileSync(file, "utf8")), { ask_first: "never" });
	writeFileSync(file, "{not json");
	assert.equal(readAskFirst(file), undefined);
	writeFileSync(file, JSON.stringify({ ask_first: "sometimes" }));
	assert.equal(readAskFirst(file), undefined);
});
