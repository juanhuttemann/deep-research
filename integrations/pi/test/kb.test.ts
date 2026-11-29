import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { kbArgs, maxModelChars, readKB, searchText, showText, type SearchResult, type ShowResult } from "../src/kb.ts";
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
