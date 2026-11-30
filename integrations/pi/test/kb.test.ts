import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { checkText, earlierLines, kbArgs, maxModelChars, readKB, searchText, showText, type CheckResult, type SearchResult, type ShowResult } from "../src/kb.ts";
import { fixture } from "./helpers.ts";

// The fixtures are drsh kb's own output, written by its Go test
// (TestKBPiFixturesMatchTheOutput): a field renamed there fails here.
const searchJSON = () => readFileSync(fixture("kb-search.json"), "utf8").replaceAll('"REPORTS"', '"/runs"');
const showJSON = () => readFileSync(fixture("kb-show.json"), "utf8").replaceAll('"REPORTS"', '"/runs"');
const ok = (stdout: string) => ({ stdout, stderr: "", code: 0, aborted: false });

test("kb arguments carry the root and the limit", () => {
	assert.deepEqual(kbArgs({ action: "search", query: "-glacier valley", limit: 3 }, "/runs"), [
		"kb",
		"search",
		"--reports=/runs",
		"--json",
		"--limit=3",
		"--",
		"-glacier valley",
	]);
	assert.deepEqual(kbArgs({ action: "show", id: "a1.x" }, "/runs"), ["kb", "show", "--reports=/runs", "--json", "--", "a1.x"]);
	assert.deepEqual(kbArgs({ action: "check", question: "-Why?" }, "/runs"), ["kb", "check", "--reports=/runs", "--json", "--", "-Why?"]);
});

test("readKB tells a stop, an old drsh, a usage error and an envelope error apart", () => {
	assert.throws(() => readKB({ stdout: "", stderr: "", code: null, aborted: true }, "search"), /cancelled/);
	assert.throws(() => readKB({ stdout: "", stderr: 'Error: unknown command "kb" for "drsh"', code: 1, aborted: false }, "search"), /drsh update/);
	assert.throws(() => readKB({ stdout: "", stderr: 'Error: "?!" has no words to search for', code: 1, aborted: false }, "search"), /has no words to search for/);
	const stale = JSON.stringify({ kb: 1, capture: null, error: { code: "stale_capture", message: "x.json has changed" } });
	assert.throws(() => readKB({ stdout: stale, stderr: "", code: 1, aborted: false }, "search"), /stale_capture.*Search again/);
	assert.throws(() => readKB(ok("not json"), "search"), /not its JSON/);
	assert.throws(() => readKB(ok(JSON.stringify({ kb: 2 })), "search"), /does not know/);
	assert.throws(() => readKB(ok(JSON.stringify({ kb: 1, error: null })), "search"), /incomplete answer/);
	assert.throws(() => readKB(ok(JSON.stringify({ kb: 1, capture: null, error: null })), "show"), /incomplete answer/);
	assert.throws(() => readKB(ok(JSON.stringify({ kb: 1, capture: {}, error: null })), "show"), /incomplete answer/);
	const hollow = { kb: 1, query: "x", root: "/r", results: [{}], skipped: [], error: null };
	assert.throws(() => readKB(ok(JSON.stringify(hollow)), "search"), /incomplete answer/);
	assert.throws(() => readKB({ stdout: searchJSON(), stderr: "", code: 1, aborted: false }, "search"), /incomplete answer/);
});

test("a search reads as pages with their run, date, what was saved and the id", () => {
	const text = searchText(readKB<SearchResult>(ok(searchJSON()), "search"));
	assert.match(text, /1\. Fjord formation — https:\/\/ice\.example\/fjord/);
	assert.match(text, /run date 2026-03-01/);
	assert.match(text, /cited in that run's report · page text saved/);
	assert.match(text, /excerpt \(saved page text, not a verified quote\)/);
	assert.match(text, /only a search snippet saved/);
	assert.match(text, /id: a1\./);
});

test("an empty search says only that folder was searched", () => {
	const empty = JSON.stringify({ kb: 1, query: "x", root: "/runs", results: [], skipped: [], error: null });
	assert.match(searchText(readKB<SearchResult>(ok(empty), "search")), /No saved run under \/runs .* Only runs saved under that folder/);
});

test("a shown capture keeps the quote, the checker's verdict and the run's conclusion apart", () => {
	const text = showText(readKB<ShowResult>(ok(showJSON()), "show"));
	assert.match(text, /"a glacier erodes a valley" \(found in the saved text\)/);
	assert.match(text, /checker's verdict on c1: supported/);
	assert.match(text, /the run concluded: supported/);
	assert.match(text, /Saved page text \(what the page said at the run date\):\nA fjord forms/);
});

test("a shown capture's text is cut to the model's share", () => {
	const res = readKB<ShowResult>(ok(showJSON()), "show");
	res.capture!.text = "x".repeat(maxModelChars * 2);
	const text = showText(res);
	assert.ok(text.length < maxModelChars + 100, `length ${text.length}`);
	assert.match(text, /cut at 12000 characters/);
});

const checkJSON = () => readFileSync(fixture("kb-check.json"), "utf8").replaceAll('"REPORTS"', '"/runs"');

test("a check reads as each earlier run of the question, or as none", () => {
	const res = readKB<CheckResult>(ok(checkJSON()), "check");
	assert.match(checkText(res), /was researched before: 1 run\(s\) under \/runs[\s\S]*2026-03-01 · complete · run-1\/How-do-glaciers\.json/);
	const lines = earlierLines(res);
	assert.equal(lines[1], "Researched before: 1 earlier run of this question (this run searches afresh)");
	const many: CheckResult = {
		...res,
		total: 5,
		runs: [
			{ ...res.runs[0], state: "stopped" },
			{ ...res.runs[0], state: "failed", run_date: null },
			res.runs[0],
			res.runs[0],
		],
	};
	const shown = earlierLines(many);
	assert.match(shown.join("\n"), /stopped, can be resumed[\s\S]*date unknown · failed, report incomplete/);
	assert.equal(shown.at(-1), "  and 2 more");
	assert.deepEqual(earlierLines({ ...res, runs: [], total: 0 }), []);
	assert.match(checkText({ ...res, runs: [], total: 0 }), /was not researched before/);
	const unreadable = { ...res, runs: [], total: 0, skipped: [{ path: "x.json", reason: "unreadable" }] };
	assert.match(checkText(unreadable), /No earlier run[\s\S]*But 1 saved file could not be read/);
	assert.match(earlierLines(unreadable).join("\n"), /No earlier run of this question found, but 1 saved file could not be read/);
	for (const bad of [
		{ kb: 1, question: "q", root: "/r", runs: [{}], total: 1, skipped: [], error: null },
		{ ...res, runs: [{ ...res.runs[0], state: "done" }] },
		{ ...res, total: 0 },
		{ ...res, total: 1.5 },
		{ ...res, question: undefined },
	]) {
		assert.throws(() => readKB(ok(JSON.stringify(bad)), "check"), /incomplete answer/, JSON.stringify(bad));
	}
});

// drsh 0.44 names the reader that saved a capture's text; a capture from
// an earlier run has none, and both are captures.
test("a shown capture reads with its reader named or unrecorded", () => {
	const named = readKB<ShowResult>(ok(showJSON()), "show");
	assert.equal((named.capture as unknown as { reader: string | null }).reader, "direct/1");
	const legacy = JSON.parse(showJSON());
	legacy.capture.reader = null;
	assert.match(showText(readKB<ShowResult>(ok(JSON.stringify(legacy)), "show")), /Saved page text/);
});
