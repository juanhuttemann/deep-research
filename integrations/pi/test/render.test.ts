import assert from "node:assert/strict";
import { test } from "node:test";
import { initialState, reduce } from "../src/events.ts";
import { Text } from "@earendil-works/pi-tui";
import { clock, costText, count, filesLines, outcomeLines, progressLines, type ResearchDetails, sourcesLine, statusLabel, tickMs } from "../src/render.ts";
import { digest } from "../src/result.ts";
import { plain } from "./helpers.ts";

function running(): ResearchDetails {
	let s = initialState();
	s = reduce(s, { type: "phase", phase: "Research" });
	s = reduce(s, { type: "subagent", sub_id: "1", sub_name: "Causes", sub_state: "running" });
	s = reduce(s, { type: "thinking", status: "start", detail: "However, the search results reveal" });
	return { question: "q", stage: "run", started: 1_000_000, state: s };
}

test("clock reads as drsh writes times: m:ss, then h:mm:ss", () => {
	assert.equal(clock(0), "0:00");
	assert.equal(clock(65_900), "1:05");
	assert.equal(clock(3_725_000), "1:02:05");
	assert.equal(clock(-5), "0:00");
});

// The live view had no spinner and no clock: through a model call that sends
// no events for a minute it stood still and read as hung.
test("the live view moves with no new event: the spinner turns and the clock counts", () => {
	const d = running();
	const at = (ms: number) => progressLines(d, plain, d.started! + ms);
	assert.match(at(12_000)[0], /^. Research · 0:12$/);
	assert.notEqual(at(12_000)[0][0], at(12_000 + tickMs)[0][0], "the phase spinner did not turn");
	const agent = (lines: string[]) => lines.find((l) => l.includes("Causes")) ?? "";
	assert.notEqual(agent(at(0)), agent(at(tickMs)), "a running sub-agent's spinner did not turn");
	assert.match(at(75_000)[0], /1:15$/);
});

test("the planning stage, before any run state, has its spinner and clock", () => {
	const d: ResearchDetails = { question: "q", stage: "plan", started: 5_000 };
	assert.match(progressLines(d, plain, 8_000)[0], /^. Planning · 0:03$/);
});

test("each resource's latest limit is a line of the view, model calls first, in drsh's words", () => {
	const d = running();
	const limit = (resource: string, detail: string) => ({ type: "throttle", detail, throttle: { resource, from: 3, to: 2, reason: "rate-limited" } });
	d.state = reduce(d.state!, limit("papers", "arxiv requests: 1 at once (rate-limited; pausing 10s)"));
	d.state = reduce(d.state!, limit("search", "searches: 2 at once, down from 3 (rate-limited; pausing 2s)"));
	d.state = reduce(d.state!, limit("model", "model calls: 6 at once, down from 8 (rate-limited; pausing 2s)"));
	const lines = progressLines(d, plain, 1_000_000).filter((l) => l.includes("⇣"));
	assert.deepEqual(lines, ["  ⇣ model calls: 6 at once, down from 8 (rate-limited; pausing 2s)", "  ⇣ searches: 2 at once, down from 3 (rate-limited; pausing 2s)", "  ⇣ arxiv requests: 1 at once (rate-limited; pausing 10s)"]);
	assert.ok(!progressLines(running(), plain, 1_000_000).some((l) => l.includes("⇣")), "a run with no change shows none");
});

test("the streaming reasoning is not shown", () => {
	const lines = progressLines(running(), plain, 1_000_000);
	assert.ok(!lines.some((l) => l.includes("search results reveal") || l.startsWith("…")), lines.join("\n"));
});

// While the plan waited on the user's review, "Planning" kept spinning and
// its clock kept counting the user's time as the model's.
test("a stage waiting on the user neither spins nor counts", () => {
	const d: ResearchDetails = { question: "q", stage: "plan" };
	assert.equal(progressLines(d, plain, 8_000)[0], "Planning");
});

test("counts past a thousand are abbreviated: 1K, 10.1K, 1.5M", () => {
	const cases: Array<[number, string]> = [
		[999, "999"],
		[1000, "1K"],
		[10063, "10.1K"],
		[999_949, "999.9K"],
		[999_950, "1M"],
		[1_500_000, "1.5M"],
		[2_000_000, "2M"],
	];
	for (const [n, want] of cases) assert.equal(count(n), want, `count(${n})`);
	const d = running();
	d.state!.tokens = 10063;
	assert.ok(progressLines(d, plain, d.started!).some((l) => l.endsWith("10.1K tokens")));
});

// Before the run nothing is searched: "0 searches · 0 pages · 0 sources"
// stood under the clarifier and the planner.
test("before the run, the view counts tokens only", () => {
	const s = reduce(initialState(), { type: "token", tokens: 641 });
	const d: ResearchDetails = { question: "q", stage: "plan", started: 0, state: s };
	const lines = progressLines(d, plain, 0);
	assert.ok(!lines.some((l) => l.includes("searches")), lines.join("\n"));
	assert.ok(lines.includes("641 tokens"), lines.join("\n"));
	assert.equal(progressLines({ ...d, state: initialState() }, plain, 0).length, 1, "no counts at all before any token");
});

function searched(): ResearchDetails {
	let s = initialState();
	s = reduce(s, { type: "phase", phase: "Research" });
	s = reduce(s, { type: "subagent", sub_id: "1", sub_name: "Causes", sub_state: "done", progress: 100 });
	s = reduce(s, { type: "subagent", sub_id: "2", sub_name: "Timeline", sub_state: "running", progress: 40 });
	s = reduce(s, { type: "subagent", sub_id: "f1", sub_name: "Open question", sub_state: "queued" });
	return { question: "q", stage: "run", started: 0, state: s };
}

test("while searching, a follow-up is marked and a finished row drops its 100%", () => {
	const lines = progressLines(searched(), plain, 0);
	const row = (name: string) => lines.find((l) => l.includes(name)) ?? "";
	assert.match(row("Causes"), /● Causes$/);
	assert.match(row("Timeline"), /Timeline 40%$/);
	assert.match(row("Open question"), /follow-up · Open question/);
});

test("the searches for contradicted claims are marked and counted apart", () => {
	const d = searched();
	let s = reduce(d.state!, { type: "subagent", sub_id: "x1", sub_name: "Rated capacity", sub_state: "running" });
	assert.match(progressLines({ ...d, state: s }, plain, 0).find((l) => l.includes("Rated capacity")) ?? "", /contradiction · Rated capacity/);
	for (const id of ["1", "2", "f1", "x1"]) s = reduce(s, { type: "subagent", sub_id: id, sub_state: "done" });
	s = reduce(s, { type: "phase", phase: "Fact-Check" });
	const lines = progressLines({ ...d, state: s }, plain, 0);
	assert.ok(lines.includes("  ● 4 sub-topics searched (2 planned, 1 follow-up, 1 to settle contradictions)"), lines.join("\n"));
});

// Finished rows at 100% stayed through the analysis, the fact-check and the
// report, pushing the phase's own lines down.
test("once the search is over, its rows are one line, a failed one kept", () => {
	const d = searched();
	let s = d.state!;
	s = reduce(s, { type: "subagent", sub_id: "2", sub_state: "error" });
	s = reduce(s, { type: "subagent", sub_id: "f1", sub_state: "done" });
	s = reduce(s, { type: "phase", phase: "Analyze" });
	const lines = progressLines({ ...d, state: s }, plain, 0);
	assert.ok(lines.includes("  ● 3 sub-topics searched (2 planned, 1 follow-up), 1 with errors"), lines.join("\n"));
	assert.ok(lines.some((l) => l.includes("✗ Timeline")), "the failed row is kept");
	assert.ok(!lines.some((l) => l.includes("Causes")), lines.join("\n"));
});

// A failed search is an error event naming the sub-agent, which still ends
// done: folded, it was counted under a green dot with the rest.
test("a sub-agent that ended with errors keeps its row when the rest fold", () => {
	let s = searched().state!;
	s = reduce(s, { type: "error", sub_id: "1", detail: "search failed: rate-limited" });
	for (const id of ["2", "f1"]) s = reduce(s, { type: "subagent", sub_id: id, sub_state: "done" });
	s = reduce(s, { type: "phase", phase: "Analyze" });
	const lines = progressLines({ question: "q", stage: "run", started: 0, state: s }, plain, 0);
	assert.ok(lines.some((l) => l.endsWith("3 sub-topics searched (2 planned, 1 follow-up), 1 with errors")), lines.join("\n"));
	assert.ok(lines.some((l) => l.includes("Causes 1 error")), lines.join("\n"));
});

test("a view saved before the fact-check's notes were kept still draws", () => {
	const { checked: _, ...old } = initialState();
	assert.doesNotThrow(() => progressLines({ question: "q", stage: "clarify", state: old as never }, plain, 0));
});

// In the fact-check the status line read "analyzing — … · 0:08" under a
// header with its own clock at 3:52: the repair pass's analyzer call, with a
// second clock.
test("the status is under the header, with no clock of its own; in the fact-check an analyzer call is the revision", () => {
	let s = reduce(initialState(), { type: "phase", phase: "Fact-Check", detail: "Revising 2 statements the check did not approve" });
	s = reduce(s, { type: "info", transient: true, detail: "analyzing — listing what the sources show · 6 claims · 0:08" });
	s = reduce(s, { type: "info", phase: "Fact-Check", detail: "11 of 12 claims supported" });
	const lines = progressLines({ question: "q", stage: "run", started: 1_000, state: s }, plain, 233_000);
	assert.match(lines[0], /^. Fact-Check · Revising 2 statements the check did not approve · 3:52$/);
	assert.equal(lines[1], "  revising — listing what the sources show · 6 claims");
	assert.equal(lines.at(-1), "fact-check: 11 of 12 claims supported");
});

test("the footer names each stage in one case", () => {
	assert.equal(statusLabel({ question: "q", stage: "clarify" }), "Clarifying");
	assert.equal(statusLabel({ question: "q", stage: "plan", state: initialState() }), "Planning");
	const run = (phase: string) => statusLabel({ question: "q", stage: "run", state: { ...initialState(), phase } });
	assert.equal(run("Research"), "Searching");
	assert.equal(run("Fact-Check"), "Fact-checking");
	assert.equal(run(""), "Starting");
	assert.equal(run("Something New"), "Something New", "a phase not known is shown as drsh names it");
});

test("a zero cost is not shown; one that rounds to zero is bounded", () => {
	assert.equal(costText(0), "");
	assert.equal(costText(0.00004), " (<$0.0001)");
	assert.equal(costText(0.0031), " ($0.0031)");
	assert.equal(costText(1.234), " ($1.23)");
});

test("the live view gives the estimated cost beside the tokens, and none when unknown", () => {
	const d = running();
	const counts = () => progressLines(d, plain, d.started!).find((l) => l.includes(" tokens"));
	d.state = reduce(d.state!, { type: "token", tokens: 1200 });
	assert.match(counts()!, / · 1\.2K tokens$/);
	d.state = reduce(d.state!, { type: "token", tokens: 2300, cost_usd: 0.14 });
	assert.match(counts()!, / · 2\.3K tokens \(\$0\.14\)$/);
});

test("a run's files name their folder once; expanded, each path in full", () => {
	const dir = "/r/2026-run-abc";
	const paths = [`${dir}/Why-it-went-1f2e.md`, `${dir}/Why-it-went-1f2e.pdf`, `${dir}/Why-it-went-1f2e.json`];
	assert.deepEqual(filesLines(paths, false, plain), [`files in ${dir}/`, "  Why-it-went-1f2e .md .pdf .json"]);
	assert.deepEqual(filesLines(paths, true, plain), paths);
	assert.deepEqual(filesLines([], false, plain), []);
});

// The card said "1 sources, 0 cited": one source is a source, and a cited
// count that cannot be told is left out (see the digest's).
test("the card counts sources as words read, and cited ones only when known", () => {
	assert.equal(sourcesLine(1, undefined), "1 source");
	assert.equal(sourcesLine(3, 1), "3 sources, 1 cited");
	assert.equal(sourcesLine(2, 2), "2 sources, 2 cited");
});

// The fact-check's calls took the status line in turn, several times a
// second: it read as one call starting over.
test("the fact-check's parallel calls have a row each, in place, instead of the status line", () => {
	const at = new Date(10_000).toISOString();
	let s = reduce(initialState(), { type: "phase", phase: "Fact-Check", detail: "Verifying claims against sources" });
	const call = (part: string, call: object) => (s = reduce(s, { type: "call", phase: "Fact-Check", time: at, part, call: call as never }));
	for (const p of ["claims c1-c6", "claims c7-c13", "recommendations r1-r2, conclusion k1", "conclusions k2-k4"]) call(p, { state: "waiting", attempt: 1, asked: 3 });
	call("conclusions k2-k4", { state: "done", judged: 3, asked: 3 });
	call("claims c7-c13", { state: "stalled", attempt: 1, judged: 3, asked: 7, seconds: 10 });
	call("claims c1-c6", { state: "waiting", attempt: 2, attempts: 3, asked: 6 });
	call("recommendations r1-r2, conclusion k1", { state: "failed", asked: 3 });
	s = reduce(s, { type: "info", transient: true, detail: "fact-checking claims c7-c13 — 3 judged · 1:38" });
	const view = () => progressLines({ question: "q", stage: "run", started: 1_000, state: s }, plain, 37_000);
	assert.deepEqual(view().slice(1, 5), [
		"  ○ claims c1-c6                           attempt 2 · waiting 0:27",
		"  ○ claims c7-c13                          ~3 of 7 judged · no new output 0:37",
		"  ✗ recommendations r1-r2, conclusion k1   failed, not checked",
		"  ✓ conclusions k2-k4                      3 of 3 judged",
	]);
	assert.ok(!view().some((l) => l.includes("fact-checking")));
	// The revision is one call, with the status line to itself.
	s = reduce(s, { type: "phase", phase: "Fact-Check", detail: "Revising 2 statements the check did not approve" });
	s = reduce(s, { type: "info", transient: true, detail: "analyzing — thinking · 0:03" });
	assert.equal(view()[1], "  revising — thinking");
});

test("a view saved before the calls had rows still draws", () => {
	const { calls: _, ...old } = initialState();
	assert.doesNotThrow(() => progressLines({ question: "q", stage: "run", started: 0, state: old as never }, plain, 0));
});

test("the card explains every insufficient claim, including rows hidden when collapsed", () => {
	const claims = [
		{ id: "a", claim: "One", status: "insufficient", note: "fact_check_unavailable: retry failed" },
		{ id: "b", claim: "Two", status: "insufficient", note: "quote_not_located: passage missing" },
		{ id: "c", claim: "Three", status: "partial", note: "Only the first part is supported." },
		{ id: "d", claim: "Four", status: "insufficient", note: "The source omits the year." },
		{ id: "e", claim: "Five", status: "insufficient", note: "the fact-check gave it conflicting verdicts" },
		{ id: "f", claim: "Six", status: "insufficient" },
	];
	const g = digest({ analysis: { claims }, fact_check: { verdicts: [
		{ id: "b", status: "supported" },
		{ id: "d", status: "insufficient", reason: claims[3].note },
		{ id: "e", status: "insufficient", reason: "First verdict" },
	] } });
	const card: ResearchDetails = { question: "q", stage: "done", outcome: { status: "complete", artifacts: [], digest: g } };
	const short = outcomeLines(card, false, plain);
	assert.ok(short.includes("insufficient: 1 check unavailable · 1 quote not found · 1 evidence judged insufficient · 1 other · 1 reason unavailable"));
	assert.ok(short.some(l => l.includes("3 more unconfirmed")));
	assert.ok(!short.some(l => l.includes("retry failed")));
	const full = outcomeLines(card, true, plain);
	for (const [claim, reason] of [["One", "Check unavailable: retry failed"], ["Two", "Quote not found: passage missing"],
		["Three", claims[2].note], ["Four", claims[3].note], ["Five", claims[4].note]]) {
		const row = full.findIndex(l => l.trimEnd().endsWith(" " + claim));
		assert.ok(row >= 0);
		assert.equal(full[row + 1].trim(), reason);
	}
});

test("a whole failed check still explains its claims and an instant card has no breakdown", () => {
	const g = digest({ depth: "quick", analysis: { claims: [
		{ id: "a", claim: "One", status: "insufficient", note: "fact_check_unavailable" },
	] } });
	const card: ResearchDetails = { question: "q", stage: "done", outcome: { status: "complete", artifacts: [], digest: g } };
	assert.ok(outcomeLines(card, true, plain).includes("    Check unavailable"));
	g.instant = true;
	assert.ok(!outcomeLines(card, true, plain).some(l => l.includes("insufficient")));
});

test("supported claim text leads both views even when unconfirmed claims came first", () => {
	const claims = [
		{ id: "c1", claim: "Unresolved", status: "insufficient", note: "quote_not_located: missing" },
		...["First", "Second", "Third", "Fourth"].map((claim, i) => ({ claim, id: "s" + i, status: "supported" })),
	];
	const g = digest({ analysis: { claims }, fact_check: { verdicts: [{ id: "c1", status: "supported" }] } });
	const card: ResearchDetails = { question: "q", stage: "done", outcome: { status: "complete", artifacts: [], digest: g } };
	for (const expanded of [false, true]) {
		const rows = outcomeLines(card, expanded, plain);
		assert.deepEqual(rows.slice(2, 5), ["  supported First", "  supported Second", "  supported Third"]);
		assert.equal(rows[5], expanded ? "  supported Fourth" : "  … 1 more supported");
		assert.equal(rows[6], "insufficient: 1 quote not found");
		assert.equal(rows[7], "  insufficient Unresolved");
	}
	delete g.supported;
	assert.ok(outcomeLines(card, true, plain).includes("  insufficient Unresolved"), "older transcript card");
});

test("the card says the PDF's pages whether or not the run was fact-checked", () => {
	const checked = digest({ depth: "quick", fact_check: { verdicts: [] }, analysis: { claims: [] }, pdf_pages: 6, report_spec: { pages: 10 } });
	const instant = digest({ depth: "instant", pdf_pages: 1, report_cut_off: true });
	for (const [g, want] of [[checked, "pdf: 6 pages, about 10 asked"], [instant, "pdf: 1 page · the report was cut off at the model's output limit"]] as const) {
		const card: ResearchDetails = { question: "q", stage: "done", outcome: { status: "complete", artifacts: [], digest: g } };
		assert.ok(outcomeLines(card, false, plain).includes(want), `${g.depth}: no "${want}"`);
	}
});

// Each row was cut at 400 characters with the outcome after the address, so
// a long address left no room for how the page went.
test("the expanded card shows how each revisited page went, however long its address", () => {
	const prefix = `https://ice.example/archive?path=${"glacier/".repeat(60)}`;
	const g = digest({ depth: "quick", revisits: [
		{ url: `${prefix}north`, outcome: "gone", code: "http_404" },
		{ url: `${prefix}south`, outcome: "read", read_url: `${prefix}moved` },
		{ url: "https://ice.example/fjord", outcome: "read" },
	] });
	const card: ResearchDetails = { question: "q", stage: "done", outcome: { status: "complete", artifacts: [], digest: g } };
	const full = outcomeLines(card, true, plain);
	const at = full.indexOf("Revisit: 3 pages approved, 2 read.");
	assert.deepEqual(full.slice(at + 1, at + 4), [
		`- ${prefix}north: gone (http_404)`,
		`- ${prefix}south: read, now at ${prefix}moved`,
		"- https://ice.example/fjord: read",
	]);
	// Drawn as the card draws it: wrapped to the terminal, nothing lost.
	const drawn = new Text(full.join("\n"), 0, 0).render(80).map((l) => l.trimEnd()).join("").replace(/\s/g, "");
	for (const row of full.slice(at + 1, at + 4)) assert.ok(drawn.includes(row.replace(/\s/g, "")), row.slice(-40));

	const short = outcomeLines(card, false, plain);
	assert.ok(short.includes("Revisit: 3 pages approved, 2 read."));
	assert.ok(!short.some((l) => l.includes("ice.example")), "the collapsed card lists no pages");
});
