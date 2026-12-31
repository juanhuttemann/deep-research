import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { Refs, checkText, earlierLines, kbArgs, listText, maxModelChars, parseList, parseSearch, readKB, rereadPositions, rereadTargets, searchText, shownPages, showText, type CheckResult, type ListResult, type SearchResult, type ShowResult } from "../src/kb.ts";
import { fixture } from "./helpers.ts";

// The fixtures are drsh kb's own output, written by its Go test
// (TestKBPiFixturesMatchTheOutput): a field renamed there fails here.
const searchJSON = () => readFileSync(fixture("kb-search.json"), "utf8").replaceAll('"REPORTS"', '"/runs"');
const showJSON = () => readFileSync(fixture("kb-show.json"), "utf8").replaceAll('"REPORTS"', '"/runs"');
const ok = (stdout: string) => ({ stdout, stderr: "", code: 0, aborted: false });

test("reread lists reject unknown names and incomplete syntax", () => {
	const refs = new Refs();
	refs.ref("capture-one");
	refs.ref("capture-two");
	assert.deepEqual(refs.requested("r1 and `r2`"), ["capture-one", "capture-two"]);
	assert.deepEqual(refs.requested("r1 and r2 before answering"), ["capture-one", "capture-two"]);
	assert.throws(() => refs.requested("r1 and r99"), /r99 is not an id/);
	assert.throws(() => refs.requested("r1-r2"), /exact IDs/);
	assert.deepEqual(rereadTargets("Do not start researching and reread r1.", true), []);
	assert.deepEqual(rereadTargets("> Reread r1.", true), []);
	assert.deepEqual(rereadTargets("Revisit the causes of the crisis.", false), []);
	assert.deepEqual(rereadTargets("Research q, reread r1. Also revisit r2.", true), ["r1", "r2"]);
	assert.deepEqual(rereadTargets("Research q but don't use forums and reread r1.", true), ["r1"]);
});

test("ordinal rereads retain the displayed number across an unavailable result", () => {
	const result = readKB<SearchResult>(ok(searchJSON()), "search");
	const unavailable = { ...result.results[0], best: { ...result.results[0].best, id: null } };
	result.results.splice(1, 0, unavailable);
	assert.deepEqual(rereadPositions("the first and third results"), [1, 3]);
	assert.deepEqual(shownPages(result).map((page) => page.position), [1, 3]);
});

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

test("a search passes the filters that are set, and only those", () => {
	const plain = ["kb", "search", "--reports=/runs", "--json", "--", "fjord"];
	// A drsh before 0.75.0 refuses the flags: unset, none may be named.
	assert.deepEqual(kbArgs({ action: "search", query: "fjord" }, "/runs"), plain);
	assert.deepEqual(kbArgs({ action: "search", query: "fjord", domains: [], cited: false, full_text: false }, "/runs"), plain);
	assert.deepEqual(kbArgs({ action: "search", query: "--cited", limit: 3, domains: ["ice.example", "sea.example"], cited: true, full_text: true }, "/runs"), [
		"kb",
		"search",
		"--reports=/runs",
		"--json",
		"--limit=3",
		"--domains=ice.example,sea.example",
		"--cited",
		"--full-text",
		"--",
		"--cited",
	]);
	assert.deepEqual(kbArgs({ action: "search", run: "/runs/ice" }, "/runs"), [
		"kb",
		"search",
		"--reports=/runs",
		"--json",
		"--run=/runs/ice",
		"--limit=100",
	]);
	assert.deepEqual(kbArgs({ action: "search", run: "/runs/ice/ice.json", query: "  ", domains: ["ice.example"], cited: true }, "/runs"), [
		"kb",
		"search",
		"--reports=/runs",
		"--json",
		"--run=/runs/ice/ice.json",
		"--limit=100",
		"--domains=ice.example",
		"--cited",
	]);
	assert.deepEqual(kbArgs({ action: "search", run: "/runs/ice/ice.json", limit: 5 }, "/runs"), [
		"kb",
		"search",
		"--reports=/runs",
		"--json",
		"--run=/runs/ice/ice.json",
		"--limit=5",
	]);
	assert.deepEqual(kbArgs({ action: "search", run: "/runs/ice/ice.json", query: "glacier", limit: 5 }, "/runs"), [
		"kb",
		"search",
		"--reports=/runs",
		"--json",
		"--run=/runs/ice/ice.json",
		"--limit=5",
		"--",
		"glacier",
	]);
});

test("the command's search takes its options before the query", () => {
	const search = (more: object) => ({ action: "search", ...more });
	assert.deepEqual(parseSearch("  glacier  valley "), search({ query: "glacier  valley" }));
	assert.deepEqual(parseSearch("-glacier --cited"), search({ query: "-glacier --cited" }));
	assert.deepEqual(parseSearch("--cited --domains a.example,b.example --domains=c.example --full-text glacier valley"), search({ query: "glacier valley", domains: ["a.example", "b.example", "c.example"], cited: true, full_text: true }));
	assert.deepEqual(parseSearch("--cited=false --full-text=true fjord"), search({ query: "fjord", cited: false, full_text: true }));
	assert.deepEqual(parseSearch("--cited -- --full-text flag"), search({ query: "--full-text flag", cited: true }));
	assert.deepEqual(parseSearch("--run /runs/ice"), search({ query: "", run: "/runs/ice" }));
	assert.deepEqual(parseSearch("--run=/runs/ice/ice.json"), search({ query: "", run: "/runs/ice/ice.json" }));
	assert.deepEqual(parseSearch('--run "/runs/my run/ice.json" glacier valley'), search({ query: "glacier valley", run: "/runs/my run/ice.json" }));
	assert.deepEqual(parseSearch("--cited --run='/runs/my run/ice.json' --full-text"), search({ query: "", run: "/runs/my run/ice.json", cited: true, full_text: true }));
	assert.deepEqual(parseSearch("--run=/runs/ice -- --cited"), search({ query: "--cited", run: "/runs/ice" }));
	assert.deepEqual(parseSearch("--latest"), search({ query: "", latest: true }));
	assert.deepEqual(parseSearch("--cited --latest --domains ice.example glacier"), search({ query: "glacier", latest: true, cited: true, domains: ["ice.example"] }));
	assert.deepEqual(parseSearch("--latest=false --run /runs/ice"), search({ query: "", run: "/runs/ice", latest: false }));
	for (const [input, want] of [
		["--latest --run /runs/ice", /either --latest or --run, not both/],
		["--run=/runs/ice --latest glacier", /either --latest or --run, not both/],
		["--latest=false", /needs words to look for/],
		["--latest=maybe", /--latest: "maybe" is not true or false/],
		["--citd fjord", /unknown option --citd; the options are --run, --latest, --domains, --cited and --full-text/],
		["--cited=maybe fjord", /--cited: "maybe" is not true or false/],
		["--domains --cited fjord", /--domains needs one or more sites/],
		["--domains= fjord", /--domains needs one or more sites/],
		["--domains , fjord", /--domains needs one or more sites/],
		["--domains", /--domains needs one or more sites/],
		["--domains ice.example", /needs words to look for/],
		["--cited --", /needs words to look for/],
		["--run", /--run needs a run folder or \.json path/],
		["--run=", /--run needs a run folder or \.json path/],
		["--run= glacier", /--run needs a run folder or \.json path/],
		['--run ""', /--run needs a run folder or \.json path/],
		['--run="" glacier', /--run needs a run folder or \.json path/],
		["--run --cited glacier", /--run needs a run folder or \.json path/],
		['--run "unclosed path', /--run needs a closing quote/],
		['--run="/runs/my run"extra', /whitespace after the closing quote/],
	] as const) {
		assert.throws(() => parseSearch(input), want, input);
	}
});

test("an empty filtered search names its filters", () => {
	const empty = JSON.stringify({ kb: 1, query: "x", root: "/runs", results: [], skipped: [], error: null });
	const res = readKB<SearchResult>(ok(empty), "search");
	assert.match(
		searchText(res, undefined, { domains: ["ice.example"], cited: true, full_text: true }),
		/mentioning "x" that is on ice\.example, cited in its run's report, saved with the page's text\. A search without the filters may find others\. Only runs saved/,
	);
	assert.doesNotMatch(searchText(res, undefined, { domains: [], cited: false }), /filters/);
});

test("a drsh without the search filters or --run asks for drsh update", () => {
	for (const flag of ["--domains", "--cited", "--full-text"]) {
		assert.throws(() => readKB({ stdout: "", stderr: `Error: unknown flag: ${flag}\n`, code: 1, aborted: false }, "search"), /drsh update.*0\.75\.0/);
	}
	assert.throws(() => readKB({ stdout: "", stderr: "Error: unknown flag: --run\n", code: 1, aborted: false }, "search"), /drsh update.*0\.86\.0/);
	assert.throws(() => readKB({ stdout: "", stderr: "Error: unknown flag: --json", code: 1, aborted: false }, "search"), /drsh kb: unknown flag: --json/);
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
	assert.match(text, /partial match · 67% of query terms · missing: valley/);
	assert.doesNotMatch(text, /Saved sources mentioning/);
	assert.match(text, /id: a1\./);
});

test("an empty search says only that folder or run was searched", () => {
	const empty = JSON.stringify({ kb: 1, query: "x", root: "/runs", results: [], skipped: [], error: null });
	assert.match(searchText(readKB<SearchResult>(ok(empty), "search")), /No saved run under \/runs .* Only runs saved under that folder/);
	const runEmpty = JSON.stringify({ kb: 1, query: "", root: "/runs", results: [], skipped: [], error: null });
	const runRes = readKB<SearchResult>(ok(runEmpty), "search");
	assert.equal(searchText(runRes, undefined, { run: "/runs/ice" }), "No saved source in /runs/ice.");
	assert.match(
		searchText(runRes, undefined, { run: "/runs/ice", cited: true }),
		/No saved source in \/runs\/ice that is cited in its run's report\. A search without the filters may find others\./,
	);
	assert.equal(
		searchText(readKB<SearchResult>(ok(empty), "search"), undefined, { run: "/runs/ice" }),
		'No saved source in /runs/ice mentions "x".',
	);
});

test("an empty-query --run listing formats cleanly without partial match and assigns full coverage", () => {
	const raw = JSON.parse(searchJSON());
	raw.query = "";
	for (const g of raw.results) g.best.match = { metadata: false, page: false, coverage: 0 };
	const res = readKB<SearchResult>(ok(JSON.stringify(raw)), "search");
	const refs = new Refs();
	const text = searchText(res, (id) => refs.ref(id), { run: "/runs/run-1" });
	assert.match(text, /^Saved sources from \/runs\/run-1 \(in citation order; text is what the page said at the run date, not now\):/);
	assert.doesNotMatch(text, /matching ""/);
	assert.doesNotMatch(text, /partial match/);
	assert.match(text, /id: r1\b/);
	const pages = shownPages(res, { run: "/runs/run-1" });
	assert.ok(pages.length > 0 && pages.every((p) => p.coverage === 1));
	const many = { ...raw, results: Array.from({ length: 90 }, (_, i) => ({ ...raw.results[0], best: { ...raw.results[0].best, id: `a1.${i}` } })) } as SearchResult;
	const clipped = searchText(many, (id) => refs.ref(id), { run: "/runs/run-1" });
	assert.match(clipped, /more page\(s\) in this run are not shown: search with a query or filter/);
	const atMax = { ...raw, results: Array.from({ length: 100 }, (_, i) => ({ ...raw.results[0], best: { ...raw.results[0].best, id: `a1.${i}` } })) } as SearchResult;
	assert.match(searchText(atMax, (id) => refs.ref(id), { run: "/runs/run-1" }), /plus any beyond the 100-source limit/);
	const compact = { ...raw.results[0], best: { ...raw.results[0].best, title: "a", url: "https://a.co/1", cited: null, text_kind: null, excerpt: null, run: { ...raw.results[0].best.run, question: "q" } } };
	const exactMax = { ...raw, results: Array.from({ length: 100 }, (_, i) => ({ ...compact, best: { ...compact.best, id: `a1.${i}` } })) } as SearchResult;
	assert.match(searchText(exactMax, (id) => new Refs().ref(id), { run: "/runs/run-1" }), /Reached the 100-source limit; more captures may exist in this run/);
	const capped = { ...raw, results: Array.from({ length: 5 }, (_, i) => ({ ...compact, best: { ...compact.best, id: `a1.${i}` } })) } as SearchResult;
	assert.match(searchText(capped, (id) => new Refs().ref(id), { run: "/runs/run-1", limit: 5 }), /Reached the 5-source limit; more captures may exist in this run \(raise limit/);
	assert.doesNotMatch(searchText(capped, (id) => new Refs().ref(id), { run: "/runs/run-1" }), /limit/);
	const huge = { ...raw, results: [{ ...raw.results[0], best: { ...raw.results[0].best, title: "x".repeat(13_000) } }] } as SearchResult;
	assert.match(searchText(huge, (id) => refs.ref(id), { run: "/runs/run-1" }), /saved sources in that run are too long to show/);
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
	const unreadable = { ...res, runs: [], total: 0, skipped: [{ path: "x.json", reason: "unreadable" }], unread: 1 };
	// drsh counts what may be a run; one that gives no count had runs among
	// its not_a_run, so all it skipped count.
	const notRuns = { ...res, runs: [], total: 0, skipped: [{ path: "x.json", reason: "not_a_run" }], unread: undefined as number | undefined };
	assert.match(checkText(notRuns), /But 1 saved file could not be read/);
	assert.match(checkText({ ...notRuns, unread: 0 }), /was not researched before/);
	assert.deepEqual(earlierLines({ ...notRuns, unread: 0 }), []);
	const none = { kb: 1, query: "x", root: "/r", results: [], skipped: notRuns.skipped, error: null } as const;
	assert.match(searchText({ ...none, results: [], unread: 1 } as never), /No saved run[\s\S]*But 1 saved file could not be read/);
	assert.ok(!/could not be read/.test(searchText({ ...none, results: [], unread: 0 } as never)));
	assert.match(checkText(unreadable), /No earlier run[\s\S]*But 1 saved file could not be read/);
	assert.match(earlierLines(unreadable).join("\n"), /No earlier run of this question found, but 1 saved file could not be read/);
	for (const bad of [
		{ kb: 1, question: "q", root: "/r", runs: [{}], total: 1, skipped: [], error: null },
		{ ...res, runs: [{ ...res.runs[0], state: "done" }] },
		{ ...res, related: "not-an-array" },
		{ ...res, related: [{}] },
		{ ...res, related: [{ ...res.runs[0], state: "done" }] },
		{ ...res, total: 0 },
		{ ...res, total: 1.5 },
		{ ...res, unread: "1" },
		{ ...res, question: undefined },
	]) {
		assert.throws(() => readKB(ok(JSON.stringify(bad)), "check"), /incomplete answer/, JSON.stringify(bad));
	}
	// Legacy drsh without the related field still parses cleanly.
	const legacy = JSON.parse(checkJSON());
	delete legacy.related;
	assert.equal(readKB<CheckResult>(ok(JSON.stringify(legacy)), "check").total, 1);

	// Related past runs appear in checkText when there is no exact match (including alongside unread warnings),
	// stay out of checkText when exact matches exist, and leave plan-review earlierLines exact-only.
	const rel = { ...res.runs[0], path: "run-2/Glaciers.json", question: "Glacier carving\nof fjords", state: "stopped" as const };
	const withRel: CheckResult = { ...res, question: "How do glaciers form fjords?", runs: [], total: 0, related: [rel] };
	const relText = checkText(withRel);
	assert.match(relText, /was not researched before[\s\S]*Related past runs[\s\S]*2026-03-01 · stopped, can be resumed · run-2\/Glaciers\.json · "Glacier carving of fjords"/);
	assert.match(checkText({ ...withRel, skipped: [{ path: "x.json", reason: "unreadable" }], unread: 1 }), /But 1 saved file could not be read[\s\S]*Related past runs/);
	assert.ok(!/Related past runs/.test(checkText({ ...res, related: [rel] })));
	// The scope line must not send the model to search for rewordings it lists right below;
	// with nothing related (or an older drsh) it still points there.
	assert.match(relText, /\(the same question; related wordings are listed below, and action search looks more broadly\)/);
	assert.ok(!/a reworded one is found by action search/.test(relText));
	const noRel = checkText({ ...withRel, related: [] });
	assert.match(noRel, /\(the same question; a reworded one is found by action search\)/);
	const { related: _omit, ...legacyNone } = withRel;
	assert.equal(checkText(legacyNone), noRel);
	assert.deepEqual(earlierLines(withRel), []);
});

// drsh 0.58 gives each run its depth, confidence and blocked count, null
// where the run's file does not say; the check copy names them in drsh's
// words, and a drsh without them still reads.
test("a check names each run's confidence and blocked count where its file has them", () => {
	const res = readKB<CheckResult>(ok(checkJSON()), "check");
	// The fixture's run has null confidence and 0 blocked: nothing extra.
	assert.match(checkText(res), /2026-03-01 · complete · run-1\/How-do-glaciers\.json/);
	const rated = { ...res.runs[0], depth: "standard", model: "vendor/Atlas-2", confidence: "medium", blocked: 2 };
	const both: CheckResult = { ...res, runs: [rated, { ...rated, model: null, confidence: null, blocked: 1 }, { ...rated, model: "", blocked: 0 }] };
	const text = checkText(both);
	assert.match(text, /- 2026-03-01 · complete · vendor\/Atlas-2 · medium confidence · 2 blocked · run-1\/How-do-glaciers\.json/);
	assert.match(text, /- 2026-03-01 · complete · 1 blocked · run-1/);
	assert.match(text, /- 2026-03-01 · complete · medium confidence · run-1/);
	assert.ok(!/standard/.test(text), "depth is not shown");
	assert.equal(earlierLines(both)[2], "  2026-03-01 · complete · vendor/Atlas-2 · medium confidence · 2 blocked · run-1/How-do-glaciers.json");
	const related: CheckResult = { ...res, runs: [], total: 0, related: [{ ...rated, question: "Glacier carving of fjords", state: "stopped" }] };
	assert.match(checkText(related), /- 2026-03-01 · stopped, can be resumed · vendor\/Atlas-2 · medium confidence · 2 blocked · run-1\/How-do-glaciers\.json · "Glacier carving of fjords"/);

	// An older drsh sends none of the fields.
	const legacy = JSON.parse(checkJSON());
	for (const r of legacy.runs) {
		delete r.depth;
		delete r.confidence;
		delete r.blocked;
	}
	assert.equal(checkText(readKB<CheckResult>(ok(JSON.stringify(legacy)), "check")), checkText(res));
	for (const bad of [{ blocked: "2" }, { blocked: -1 }, { blocked: 1.5 }, { confidence: 3 }, { depth: 1 }]) {
		const env = { ...res, runs: [{ ...res.runs[0], ...bad }] };
		assert.throws(() => readKB(ok(JSON.stringify(env)), "check"), /incomplete answer/, JSON.stringify(bad));
		const rel = { ...res, runs: [], total: 0, related: [{ ...res.runs[0], ...bad }] };
		assert.throws(() => readKB(ok(JSON.stringify(rel)), "check"), /incomplete answer/, JSON.stringify(bad));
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

// A capture ID is a few hundred characters, which an agent had to copy whole
// from one turn's search into the next turn's call. A search shows short
// names, and they stand for the IDs.
test("a search names captures r1, r2, … and the names stand for their ids", () => {
	const refs = new Refs();
	const res = readKB<SearchResult>(ok(searchJSON()), "search");
	const text = searchText(res, (id) => refs.ref(id));
	const best = res.results[0].best.id!;
	assert.match(text, /id: r1\b/);
	assert.ok(!text.includes(best), "the full id is still in the text");
	assert.equal(refs.resolve("r1"), best);
	assert.equal(refs.resolve(" R1 "), best);
	assert.equal(refs.ref(best), "r1", "a capture seen again keeps its name");
	assert.equal(refs.resolve(best), best, "a full id passes through");
	assert.throws(() => refs.resolve("r99"), /search again/);
	// The results are r1, r2, … in their order, their other captures after.
	const two = JSON.parse(searchJSON());
	two.results = [{ ...two.results[0], other_captures: [{ id: "a1.alt", path: "p", run_date: null, matched: true }], captures_total: 2 }, { ...two.results[0], best: { ...two.results[0].best, id: "a1.second" } }];
	const fresh = new Refs();
	const listed = searchText(two as SearchResult, (id) => fresh.ref(id));
	assert.equal(fresh.resolve("r2"), "a1.second");
	assert.equal(fresh.resolve("r3"), "a1.alt");
	assert.match(listed, /others: date unknown r3/);
});

test("names survive a restore, and a search too long shows whole results only", () => {
	const first = new Refs();
	first.ref("a1.one");
	first.ref("a1.two");
	const saved = first.take();
	assert.deepEqual(first.take(), []);
	const again = new Refs();
	again.restore(JSON.parse(JSON.stringify(saved)));
	again.restore("junk");
	assert.equal(again.resolve("r1"), "a1.one");
	assert.equal(again.ref("a1.three"), "r3", "the next capture is not an old name");
	assert.equal(again.label("a1.two"), "r2");
	assert.equal(again.label("a1.never"), "a1.never");
	// Past the cap only whole results are shown, and only they are named:
	// none is cut short, and none is given that was never shown.
	const one = JSON.parse(searchJSON()).results[0];
	const many = { ...JSON.parse(searchJSON()), results: Array.from({ length: 90 }, (_, i) => ({ ...one, best: { ...one.best, id: `a1.${i}` } })) } as SearchResult;
	for (let pad = 0; pad < 900; pad += 7) {
		const refs = new Refs();
		const text = searchText({ ...many, query: "x".repeat(pad) }, (id) => refs.ref(id));
		assert.ok(text.length <= maxModelChars, `${text.length} characters`);
		const ids = [...text.matchAll(/^   id: (\S+)$/gm)].map((m) => m[1]);
		assert.ok(ids.length > 0 && ids.length < 90);
		assert.deepEqual(ids, ids.map((_, i) => `r${i + 1}`));
		assert.equal(refs.take().length, ids.length, "a name was given that was never shown");
		assert.match(text, new RegExp(`${90 - ids.length} more page\\(s\\) matched`));
	}
	const huge = new Refs();
	assert.match(searchText({ ...many, query: "x".repeat(13_000) }, (id) => huge.ref(id)), /too long to show/);
	assert.equal(huge.take().length, 0);
});

const listJSON = () => readFileSync(fixture("kb-list.json"), "utf8").replaceAll('"REPORTS"', '"/runs"');

test("a list names its limit always, so a drsh without it fails rather than print help", () => {
	assert.deepEqual(kbArgs({ action: "list" }, "/runs"), ["kb", "list", "--reports=/runs", "--json", "--limit=20"]);
	assert.deepEqual(kbArgs({ action: "list", state: "failed", limit: 3 }, "/runs"), ["kb", "list", "--reports=/runs", "--json", "--state=failed", "--limit=3"]);
	for (const stderr of ["Error: unknown flag: --limit\n", "Error: unknown flag: --state\n", 'Error: unknown command "kb" for "drsh"\n']) {
		assert.throws(() => readKB({ stdout: "", stderr, code: 1, aborted: false }, "list"), /cannot list saved runs: run `drsh update` \(drsh 0\.76\.0 or newer\)/);
	}
});

test("list filters travel together, and omitted filters need no new drsh flags", () => {
	const filters = { action: "list", query: "ice blue", mode: "deep", confidence: "low", blocked: true } as const;
	assert.deepEqual(parseList('list -q "ice blue" --mode DEEP --confidence=low --blocked'), filters);
	assert.deepEqual(parseList('list --query "ice --blue"'), { action: "list", query: "ice --blue" });
	assert.throws(() => parseList('list -q "ice blue'), /closing quote/);
	assert.deepEqual(parseList("list --blocked --query=ice blue --mode=deep --confidence low"), filters);
	assert.deepEqual(kbArgs(filters, "/runs"), ["kb", "list", "--reports=/runs", "--json", "--query=ice blue", "--mode=deep", "--confidence=low", "--blocked", "--limit=20"]);
	assert.deepEqual(parseList("list --model=Atlas"), { action: "list", model: "Atlas" });
	assert.deepEqual(kbArgs({ action: "list", model: "  " }, "/runs"), kbArgs({ action: "list" }, "/runs"));
	assert.deepEqual(kbArgs(parseList("list --blocked=false")!, "/runs"), kbArgs({ action: "list" }, "/runs"));
	for (const flag of ["query", "mode", "confidence", "blocked"]) {
		const error = { stdout: "", stderr: `Error: unknown flag: --${flag}`, code: 1, aborted: false };
		assert.throws(() => readKB(error, "list"), /drsh update.*0\.78\.0/);
	}
});

test("a quoted --model is one value without its quotes, and an open quote is refused", () => {
	for (const typed of ["--model Atlas", "--model=Atlas", '--model "Atlas"', '--model="Atlas"', "--model 'Atlas'", "--model='Atlas'", '--model " Atlas "']) {
		assert.deepEqual(parseList(`list ${typed}`), { action: "list", model: "Atlas" }, typed);
	}
	for (const typed of ['--model "Atlas 2"', "--model='Atlas 2'"]) {
		const r = parseList(`list ${typed} --mode deep -q "ice blue"`)!;
		assert.deepEqual(r, { action: "list", model: "Atlas 2", mode: "deep", query: "ice blue" }, typed);
		assert.ok(kbArgs(r, "/runs").includes("--model=Atlas 2"), typed);
	}
	for (const typed of ['--model "Atlas', "--model='Atlas 2 --mode deep", '--model "', '--model "Atlas --query "ice blue"', `--model "Atlas'`]) {
		assert.throws(() => parseList(`list ${typed}`), /--model needs a closing quote/, typed);
	}
	for (const typed of ['--model ""', "--model=' '"]) assert.throws(() => parseList(`list ${typed}`), /--model needs a model name/, typed);
	assert.throws(() => parseList("list --model Atlas 2"), /list does not take 2/);
});

test("list alone or before options lists runs; before other words it is searched", () => {
	assert.deepEqual(parseList(" list "), { action: "list" });
	assert.deepEqual(parseList("list --state failed --limit=5"), { action: "list", state: "failed", limit: 5 });
	for (const search of ["-- list", "list comprehensions", "listing", "--cited list", "glacier list"]) assert.equal(parseList(search), undefined, search);
	assert.deepEqual(parseSearch("-- list"), { action: "search", query: "list" });
	for (const [input, want] of [
		["list --state done", /--state needs one of complete, failed, stopped/],
		["list --state --limit 3", /--state needs one of/],
		["list --state", /--state needs one of/],
		["list --limit 0", /--limit needs a number from 1 to 100/],
		["list --limit 101", /--limit needs a number/],
		["list --limit 1e1", /--limit needs a number/],
		["list --limit", /--limit needs a number/],
		["list --cited", /list does not take --cited; the options are --state, --limit, --query/],
		["list --limit 3 fjord", /list does not take fjord/],
	] as const) {
		assert.throws(() => parseList(input), want, input);
	}
});

test("a list reads as each run with its date, state, depth, quality and full path", () => {
	const res = readKB<ListResult>(ok(listJSON()), "list");
	assert.match(listText(res), /^Saved runs under \/runs, newest first \(1 of 1\):\n\n- .+\n  2026-03-01 · complete.*\n  \S*[\\/]runs[\\/]run-1[\\/]How-do-glaciers\.json$/);
	const rated = { ...res.runs[0], title: "Fjords", depth: "deep", model: "vendor/Atlas-2", confidence: "medium", blocked: 2 };
	const text = listText({ ...res, total: 7, unread: 1, runs: [rated, { ...rated, title: null, question: "Why\nice?", state: "stopped", run_date: null, depth: null, model: null, confidence: null, blocked: null }] });
	assert.match(text, /- Fjords\n  2026-03-01 · complete · deep · vendor\/Atlas-2 · medium confidence · 2 blocked\n/);
	assert.match(text, /- Why ice\?\n  date unknown · stopped, can be resumed\n/);
	assert.match(text, /5 older not shown\.\n\n1 saved file could not be read/);
	assert.equal(listText({ ...res, runs: [], total: 0 }), "No saved run under /runs.");
	assert.match(listText({ ...res, runs: [], total: 0, unread: 2 }, { state: "failed" }), /^No saved failed run under \/runs\. But 2 saved files could not be read/);
});

test("a list its filters left empty says no run matches, not that the folder is empty", () => {
	const none = { ...readKB<ListResult>(ok(listJSON()), "list"), runs: [], total: 0 };
	for (const [filter, named] of [
		[{ query: " blue\n ice " }, 'query "blue ice"'],
		[{ model: "Atlas" }, 'model "Atlas"'],
		[{ mode: "deep" }, "mode deep"],
		[{ confidence: "high" }, "confidence high"],
		[{ blocked: true }, "blocked"],
		[{ query: "ice", model: "Atlas", mode: "deep", confidence: "high", blocked: true }, 'query "ice", model "Atlas", mode deep, confidence high, blocked'],
	] as const) {
		assert.equal(listText(none, filter), `No saved run under /runs matches the filters (${named}).`);
		assert.equal(listText(none, { ...filter, state: "failed" }), `No saved failed run under /runs matches the filters (${named}).`);
		assert.match(listText({ ...none, unread: 2 }, filter), /matches the filters \(.+\)\. But 2 saved files could not be read/);
	}
	// What kbArgs does not send is no filter.
	assert.equal(listText(none, { query: " ", model: "", blocked: false }), "No saved run under /runs.");
});

test("a list too long for the model shows whole runs only, and counts the rest", () => {
	const res = readKB<ListResult>(ok(listJSON()), "list");
	const runs = Array.from({ length: 100 }, (_, i) => ({ ...res.runs[0], title: "x".repeat(1000), path: `run-${i}/r.json` }));
	const text = listText({ ...res, runs, total: 120, unread: 1 });
	assert.ok(text.length <= maxModelChars, `${text.length} characters`);
	const shown = text.match(/run-\d+[\\/]r\.json$/gm)!.length;
	assert.ok(shown > 10 && shown < 100, `${shown} shown`);
	assert.match(text, new RegExp(`\\(${shown} of 120\\)[\\s\\S]*${120 - shown} older not shown[\\s\\S]*could not be read`));
});
