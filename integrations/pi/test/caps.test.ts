import assert from "node:assert/strict";
import { test } from "node:test";
import { capList, capsFromParams, capValue, capWords, parseCaps, raisesCap } from "../src/caps.ts";
import { initialState, reduce } from "../src/events.ts";
import { progressLines } from "../src/render.ts";
import { completions, parseCommandArgs } from "../src/settings.ts";
import { plain, settings } from "./helpers.ts";

const s = settings();
const [tokens, cost] = capList;

test("/research takes the spending caps, a dollar sign or not", () => {
	const a = parseCommandArgs(s, "--max-tokens 40000 --max-cost-usd 0.50 why do tides differ?");
	assert.deepEqual(a.caps, { max_tokens: 40000, max_cost_usd: 0.5 });
	assert.equal(a.question, "why do tides differ?");
	assert.deepEqual(parseCommandArgs(s, "--max-cost-usd=$1.5 q").caps, { max_cost_usd: 1.5 });
	assert.deepEqual(parseCommandArgs(s, "q").caps, {});
});

test("an amount drsh would refuse is refused as typed, with what the cap takes", () => {
	for (const v of ["1.5", "-5", "many", "99999999999999999999"]) {
		assert.throws(() => parseCommandArgs(s, `--max-tokens ${v} q`), /--max-tokens: .* is not a whole number of tokens/, v);
	}
	for (const v of ["five", "-1", "1e3", "$", "NaN"]) {
		assert.throws(() => parseCommandArgs(s, `--max-cost-usd ${v} q`), /--max-cost-usd: .* is not an amount in US dollars/, v);
	}
	assert.throws(() => parseCommandArgs(s, "--max-tokens"), /needs a value/);
	assert.throws(() => parseCommandArgs(s, "--colour red q"), /--max-tokens, --max-cost-usd/);
});

test("the caps are completed as flags, and their amount is left to type", () => {
	assert.deepEqual(completions(s, "--max").map((c) => c.value), ["--max-tokens ", "--max-cost-usd "]);
	assert.deepEqual(completions(s, "--topics 2 --max-c").map((c) => c.value), ["--topics 2 --max-cost-usd "]);
	assert.deepEqual(completions(s, "--max-tokens "), []);
});

test("a tool call's caps are checked, and 0 keeps the configured one", () => {
	assert.deepEqual(capsFromParams({ max_tokens: 40000, max_cost_usd: 0.5 }), { max_tokens: 40000, max_cost_usd: 0.5 });
	assert.deepEqual(capsFromParams({ max_tokens: 0, max_cost_usd: null }), {});
	for (const p of [{ max_tokens: 1.5 }, { max_tokens: -1 }, { max_cost_usd: -0.1 }, { max_cost_usd: Infinity }, { max_cost_usd: "lots" }]) {
		assert.throws(() => capsFromParams(p), /is not/, JSON.stringify(p));
	}
});

test("a cap raises the configured one only above it, or where drsh did not say it", () => {
	const configured = { max_tokens: 90000, max_cost_usd: 0 };
	assert.equal(raisesCap({ max_tokens: 90001 }, configured), true);
	assert.equal(raisesCap({ max_tokens: 90000 }, configured), false);
	assert.equal(raisesCap({ max_cost_usd: 100 }, configured), false, "no configured cap to raise");
	assert.equal(raisesCap({ max_tokens: 1 }, {}), true, "not known: asked");
	assert.equal(raisesCap(undefined, {}), false);
});

test("a cap is shown as set, configured, none, or not known", () => {
	assert.equal(capValue(tokens, { max_tokens: 40000 }, { max_tokens: 90000 }), "40000");
	assert.equal(capValue(tokens, {}, { max_tokens: 90000 }), "90000 (configured)");
	assert.equal(capValue(tokens, {}, { max_tokens: 0 }), "no cap");
	assert.equal(capValue(tokens, {}, parseCaps('{"settings":[]}')), "as configured");
	assert.equal(capValue(cost, { max_cost_usd: 0.5 }, {}), "$0.50");
	assert.equal(capValue(cost, { max_cost_usd: 0.125 }, {}), "$0.125");
	assert.deepEqual(capWords({ max_tokens: 40000, max_cost_usd: 2 }), ["max tokens 40000", "max cost $2.00"]);
});

test("drsh's word that a dollar cap may not stop the run stays in the live view", () => {
	const detail = "max_cost_usd is set, but this model's price is unknown: only max_tokens can stop the run";
	let state = reduce(initialState(), { type: "info", phase: "Plan", code: "unpriced-cap", detail });
	state = reduce(state, { type: "phase", phase: "Research" });
	assert.ok(progressLines({ question: "q", stage: "run", state }, plain).includes(`! ${detail}`));
});
