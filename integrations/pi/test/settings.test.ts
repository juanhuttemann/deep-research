import assert from "node:assert/strict";
import { test } from "node:test";
import {
	accepts,
	completions,
	describe,
	effective,
	excludedBy,
	fromParams,
	implied,
	paramName,
	parseCommandArgs,
	settingArg,
	step,
} from "../src/settings.ts";
import { settings } from "./helpers.ts";

const s = settings();
const get = (key: string) => {
	const x = s.find((y) => y.key === key);
	assert.ok(x, `no setting ${key} in drsh settings`);
	return x;
};

test("an option's arg is what drsh printed, follow-ups off included", () => {
	assert.equal(settingArg(get("follow-ups"), "off"), "--no-follow-ups=true");
	assert.equal(settingArg(get("mode"), "deep"), "--mode=deep");
});

test("a count takes any whole number in range, not only the choices", () => {
	const topics = get("topics");
	assert.equal(settingArg(topics, String(topics.max)), `--topics=${topics.max}`);
	assert.ok(accepts(get("sources"), "7"), "sources has no bound but takes 7");
	assert.throws(() => settingArg(topics, String((topics.max ?? 0) + 1)));
	assert.throws(() => settingArg(get("format"), "poem"));
});

test("a count with a least of 1 refuses 0 and does not call it auto", () => {
	const p = get("concurrency");
	assert.equal(p.min, 1);
	assert.ok(!accepts(p, "0"), "concurrency has no auto: 0 is not a value");
	assert.ok(accepts(p, "1"));
	assert.throws(() => settingArg(p, "0"));
	assert.throws(() => settingArg(p, String((p.max ?? 0) + 1)), /must be between 1 and/, "the configured value is a ceiling");
	assert.doesNotMatch(describe(p), /0 is auto/);
	assert.match(describe(p), /from 1 to/);
	assert.match(describe(get("topics")), /0 is auto/, "a count with auto still says so");
});

// A count's choices are only its common values: listing them as the only
// ones allowed sent people looking for a number they could not have, and
// said nothing of the bound they had crossed.
test("a refused count names its range or a whole number, never its choices", () => {
	const cases: [string, string, RegExp][] = [
		["sources", "-1", /: must be at least 0$/],
		["sources", "2.5", /: "2\.5" is not a whole number$/],
		["topics", "9", /: must be between 0 and 8$/],
		["concurrency", "0", /: must be between 1 and 3$/],
		["concurrency", "5", /: must be between 1 and 3$/],
		["words", "lots", /: "lots" is not a whole number$/],
	];
	for (const [key, v, want] of cases) {
		assert.throws(() => settingArg(get(key), v), want, `settingArg ${key} ${v}`);
		assert.throws(() => fromParams(s, { [paramName(key)]: v }), want, `fromParams ${key} ${v}`);
		assert.throws(() => parseCommandArgs(s, `--${key} ${v} q`), want, `/research --${key} ${v}`);
	}
	// Each entry point names the setting as its caller knows it.
	assert.throws(() => settingArg(get("sources"), "-1"), /Error: pages per topic: must be at least 0$/);
	assert.throws(() => fromParams(s, { sources: -1 }), /Error: sources: must be at least 0$/);
	assert.throws(() => parseCommandArgs(s, "--sources -1 q"), /Error: --sources: must be at least 0$/);
	assert.throws(() => fromParams(s, { topics: 2.5 }), /Error: topics: "2\.5" is not a whole number$/, "a number param");
	assert.throws(() => fromParams(s, { concurrency: 5 }), /Error: concurrency: must be between 1 and 3$/);
	const only = { ...get("topics"), min: 2, max: 2 };
	assert.throws(() => settingArg(only, "9"), /: must be 2$/, "a range of one value");
	for (const e of [() => settingArg(get("sources"), "-1"), () => fromParams(s, { sources: -1 })]) {
		assert.throws(e, (err: Error) => !/not one of|auto/.test(err.message));
	}
});

test("a refused setting that is not a count still lists its choices", () => {
	assert.throws(() => settingArg(get("format"), "poem"), /Error: format: "poem" is not one of standard, brief, detailed, table$/);
	assert.throws(() => fromParams(s, { format: "poem" }), /format: "poem" is not one of /);
	assert.throws(() => parseCommandArgs(s, "--clarify maybe q"), /Error: --clarify: "maybe" is not one of auto, off$/);
});

test("instant holds concurrency at 1", () => {
	assert.equal(implied(s, { mode: "instant" }).concurrency, "1");
});

test("effort offers auto and all provider levels, and is untouched by instant", () => {
	const e = get("effort");
	assert.equal(e.default, "auto");
	assert.equal(e.value, "auto");
	assert.deepEqual(
		e.choices.map((o) => o.value),
		["auto", "none", "minimal", "low", "medium", "high", "xhigh", "max"],
	);
	assert.equal(settingArg(e, "low"), "--effort=low");
	assert.throws(() => settingArg(e, "turbo"));
	assert.equal(implied(s, { mode: "instant" }).effort, undefined);
	assert.equal(effective(s, { mode: "instant", effort: "low" }).effort, "low");
	assert.equal(parseCommandArgs(s, "--effort low Is Go fast?").values.effort, "low");
});

test("instant holds the others at their least, and that is shown", () => {
	const held = implied(s, { mode: "instant" });
	assert.equal(held["follow-ups"], "off");
	assert.equal(effective(s, { mode: "instant", topics: "5" }).topics, held.topics, "instant wins over a chosen count");
	assert.match(describe(get("mode")), /not fact-checked/);
});

// The agent had sub-topic counts alone to match a request against: the
// depth's description says what a run does at each depth.
test("the depth's description says what a run does at each depth", () => {
	const d = describe(get("mode"));
	assert.match(d, /At quick, standard and deep a run is fact-checked: a planning call, up to 3, 4 or 6 sub-topics/);
	assert.match(d, /At instant a run is one search of 2 pages and one answer call, not fact-checked/);
	assert.doesNotMatch(d, /second|minute/);
});

test("tool parameters map back to setting values", () => {
	const v = fromParams(s, { [paramName("follow-ups")]: "off", topics: 3, mode: undefined });
	assert.deepEqual(v, { "follow-ups": "off", topics: "3" });
	assert.throws(() => fromParams(s, { format: "poem" }), /format/);
});

test("/research flags are the setting keys, labels as values, then the question", () => {
	const a = parseCommandArgs(s, "--topics 3 --follow-ups=off --domains go.dev,pkg.go.dev --mode deep Is Go fast?");
	assert.deepEqual(a.values, { topics: "3", "follow-ups": "off", mode: "deep" });
	assert.deepEqual(a.domains, ["go.dev", "pkg.go.dev"]);
	assert.equal(a.question, "Is Go fast?");
	assert.equal(parseCommandArgs(s, "--topics auto q").values.topics, "0", "auto is the label of 0");
	assert.equal(parseCommandArgs(s, "what does --mode mean").question, "what does --mode mean", "flags after the question are words");
	assert.throws(() => parseCommandArgs(s, "--colour red q"), /unknown option/);
	assert.throws(() => parseCommandArgs(s, "--mode"), /needs a value/);
});

test("/research takes repeated and comma-separated revisit IDs before the question", () => {
	const a = parseCommandArgs(s, "--revisit r1,a1.x --revisit=r2 --mode quick What does --revisit do?");
	assert.deepEqual(a.revisit, ["r1", "a1.x", "r2"]);
	assert.equal(a.question, "What does --revisit do?");
	for (const input of ["--revisit", "--revisit= q", "--revisit r1,,r2 q", "--revisit --mode quick q"]) {
		assert.throws(() => parseCommandArgs(s, input), /--revisit needs/);
	}
	assert.deepEqual(completions(s, "--rev").map((c) => c.value), ["--revisit "]);
	assert.deepEqual(completions(s, "--revisit "), []);
	assert.deepEqual(completions(s, "--rev", false), []);
});

test("completion offers the options, then a named option's choices", () => {
	assert.ok(completions(s, "--to").some((c) => c.label === "--topics"));
	const modes = completions(s, "--mode ").map((c) => c.label);
	assert.deepEqual(modes, get("mode").choices.map((o) => o.label));
	const byFlag = completions(s, "--no-follow-ups ").map((c) => c.label);
	assert.ok(!byFlag.includes("on") && !byFlag.includes("off"), "a setting named by its flag offers no on/off, which would read inverted");
});

// `--no-follow-ups on` read the value as the follow-ups setting's own, so
// it turned follow-ups on. Named by its CLI flag, a setting now means what
// the flag means to drsh.
test("/research reads a setting named by its CLI flag as drsh reads the flag", () => {
	const fu = (input: string) => parseCommandArgs(s, input).values["follow-ups"];
	assert.equal(fu("--no-follow-ups q"), "off", "alone, the flag is true");
	assert.equal(parseCommandArgs(s, "--no-follow-ups Is Go fast?").question, "Is Go fast?", "alone, it takes no word of the question");
	assert.equal(fu("--no-follow-ups=true q"), "off");
	assert.equal(fu("--no-follow-ups=false q"), "on");
	assert.equal(fu("--no-follow-ups=0 q"), "on", "bools are spelled as Go's flags take them");
	assert.throws(() => parseCommandArgs(s, "--no-follow-ups on q"), /takes no value; use --follow-ups/);
	assert.throws(() => parseCommandArgs(s, "--no-follow-ups=off q"), /not true or false/);
	assert.equal(fu("--follow-ups on q"), "on", "the setting's own name keeps on/off");
});

test("step walks a setting's choices both ways and wraps at the ends", () => {
	const mode = get("mode");
	const values = mode.choices.map((o) => o.value);
	const last = values[values.length - 1];
	assert.equal(step(mode, values[0], 1), values[1]);
	assert.equal(step(mode, values[1], -1), values[0]);
	assert.equal(step(mode, last, 1), values[0], "past the last comes the first");
	assert.equal(step(mode, values[0], -1), last, "before the first comes the last");
	const fu = get("follow-ups");
	assert.equal(step(fu, step(fu, "on", 1), 1), "on", "a two-way setting flips back");
});

test("step from a count no choice offers goes to the nearest choice on that side", () => {
	const words = get("words");
	const n = words.choices.map((o) => Number(o.value));
	const between = String(n[1] + 1);
	assert.equal(step(words, between, 1), String(n[2]));
	assert.equal(step(words, between, -1), String(n[1]));
	assert.equal(step(words, String(n[n.length - 1] + 1), 1), String(n[0]), "past every choice wraps to the first");
});

test("a length in pages puts words at auto, and words put pages back, as drsh refuses both", () => {
	const [words, pages] = [get("words"), get("pages")];
	assert.equal(pages.max, 20);
	assert.deepEqual(excludedBy(pages, "10"), { words: "0" });
	assert.deepEqual(excludedBy(words, "800"), { pages: "0" });
	assert.deepEqual(excludedBy(pages, "0"), {});
	assert.deepEqual(excludedBy(get("topics"), "3"), {});
	assert.equal(implied(s, { mode: "instant" }).pages, "0");
});

test("a length given puts the other's configured value at auto on screen, as drsh does", () => {
	const configured = s.map((x) => (x.key === "words" ? { ...x, value: "1000" } : x.key === "pages" ? { ...x, value: "5" } : x));
	assert.equal(effective(configured, { pages: "10" }).words, "0");
	assert.equal(effective(configured, { words: "800" }).pages, "0");
	assert.deepEqual([effective(configured, {}).words, effective(configured, {}).pages], ["1000", "5"]);
	assert.equal(effective(configured, { pages: "0" }).words, "1000");
	const both = effective(configured, { words: "800", pages: "10" });
	assert.deepEqual([both.words, both.pages], ["800", "10"]);
});

test("image setting is off by default and an explicit instant request is refused", () => {
	assert.equal(get("images").value, "off");
	assert.equal(settingArg(get("images"), "on"), "--images=on");
	assert.equal(parseCommandArgs(s, "--images on Bridge mechanics").values.images, "on");
	assert.equal(fromParams(s, { images: "on" }).images, "on");
	assert.throws(() => parseCommandArgs(s, "--mode instant --images on Bridge mechanics"), /text-only/);
	assert.throws(() => fromParams(s, { mode: "instant", images: "on" }), /text-only/);
});
