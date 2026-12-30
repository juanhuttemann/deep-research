import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { closingOffer, content, digest, maxReport } from "../src/result.ts";
import { fixture } from "./helpers.ts";

const load = (name: string) => JSON.parse(readFileSync(fixture(name), "utf8"));

test("the digest lists what the fact-check did not confirm, and what was blocked", () => {
	const d = digest(load("run.json"));
	assert.equal(d.confidence, "medium");
	assert.equal(d.title, "Go vs Rust Web Server Speed");
	assert.ok(d.factChecked);
	assert.deepEqual(Object.entries(d.verdicts), [["supported", 2], ["partial", 1], ["contradicted", 1], ["insufficient", 1]]);
	assert.deepEqual(d.unconfirmed.map((u) => [u.id, u.status]), [["c2", "partial"], ["c3", "insufficient"], ["c5", "contradicted"]]);
	assert.equal(d.unconfirmed[0].claim, "Go uses twice the memory of Rust for the same service.", "a verdict with no claim text takes the claim's");
	assert.deepEqual(d.blocked.map((b) => b.kind), ["recommendation", "conclusion"]);
	assert.equal(d.sources, 2);
	assert.equal(d.cited, 1);
	assert.deepEqual([d.tokens, d.cost], [1200, 0.0036]);
	assert.equal(digest({ tokens: 1200 }).cost, undefined, "a model with no known price");
});

// The card listed every blocked unit in the .json, where the repair pass
// keeps the originals its approved revisions replaced: a run whose report
// named two conclusions as not established showed eight blocked rows.
test("the digest leaves out blocked units an approved revision replaced, and blocked revisions", () => {
	const j = load("run.json");
	j.analysis.recommendations = [
		{ choose: "Alpha", when: "you want everything", blocked: "it names no claim to rest on" },
		{ choose: "Beta", when: "you want the fastest", blocked: "it does not follow from its claims" },
		{ choose: "Alpha", when: "you want search and fetch", claims: ["c1"], revises: "r1" },
		{ choose: "Beta", when: "you want speed", claims: ["c2"], revises: "r2", blocked: "it does not follow from its claims" },
	];
	j.analysis.conclusions = [
		{ statement: "Alpha is the most adopted.", claims: ["c1"], blocked: "it does not follow from its claims" },
		{ statement: "Gamma is the lighter option.", claims: ["c3"], blocked: "c3 insufficient", failed: ["c3"] },
		{ statement: "Alpha is widely used.", claims: ["c1"], revises: "k1" },
	];
	const d = digest(j);
	assert.deepEqual(
		d.blocked.map((b) => [b.kind, b.text]),
		[
			["recommendation", "Beta when you want the fastest"],
			["conclusion", "Gamma is the lighter option."],
		],
	);
	assert.deepEqual(d.blocked[1].failed, ["c3"]);
});

// drsh blocks a revision that only repeats an approved statement, and its
// report does not name the original as not established.
test("the digest leaves out a blocked unit whose revision repeats an approved one", () => {
	const j = load("run.json");
	j.analysis.recommendations = [];
	j.analysis.conclusions = [
		{ statement: "Alpha is widely used.", claims: ["c1"] },
		{ statement: "Alpha is widely used and cheap.", claims: ["c1", "c3"], blocked: "c3 insufficient", failed: ["c3"] },
		{ statement: "Alpha is widely used.", claims: ["c1"], revises: "k2", blocked: "duplicate of approved k1" },
	];
	assert.deepEqual(digest(j).blocked, []);
});

// The card and the agent counted the checker's verdicts: a run whose claims
// drsh made insufficient after the check (a quote not in its page) counted
// them supported, beside the conclusions those claims had failed.
test("the digest counts claims as the run concluded them, not the checker's verdicts", () => {
	const j = load("run.json");
	j.analysis.claims[0].status = "insufficient";
	j.analysis.claims[0].note = "quote_not_located: a quoted passage is not in the page it cites; …";
	const d = digest(j);
	assert.equal(j.fact_check.verdicts[0].status, "supported", "the checker supported it");
	assert.deepEqual(d.verdicts, { supported: 1, partial: 1, insufficient: 2, contradicted: 1 });
	const c1 = d.unconfirmed.find((u) => u.id === "c1");
	assert.equal(c1?.status, "insufficient");
	assert.match(c1?.reason ?? "", /^quote_not_located/);
	const text = content({ status: "complete", artifacts: [], digest: d, report: "# R" });
	assert.match(text, /Claims, as the run concluded them after the fact-check: 1 supported, 1 partial, 1 contradicted, 2 insufficient\./);
});

test("a run whose claims carry no status is counted by its verdicts", () => {
	const j = load("run.json");
	for (const c of j.analysis.claims) delete c.status;
	assert.deepEqual(digest(j).verdicts, { supported: 2, partial: 1, insufficient: 1 });
});

// With no claims in the analysis, drsh turns down a supported prose verdict
// whose quote is not in its page, but the verdict in the .json keeps the
// checker's status: Pi counted it as supported.
const prose = (evidence: string[], located?: boolean[]) => ({
	question: "Does ice float?",
	depth: "quick",
	confidence: "low",
	analysis: { answer: "Ice floats." },
	fact_check: {
		unverified: ["Ice floats. — insufficient: quote_not_located: Confirmed"],
		verdicts: [
			{ id: "p1", claim: "Ice floats.", status: "supported", reason: "Confirmed", evidence: evidence.map((quote) => ({ source: "https://ice.example/", quote })) },
		],
	},
	pages: { "https://ice.example/": "Water freezes." },
	passages: located?.map((l, i) => ({ verdict: 0, page: "https://ice.example/", quote: evidence[i], located: l })),
});

test("a prose verdict whose quote is not in its page is insufficient", () => {
	const d = digest(prose(["Ice floats."], [false]));
	assert.deepEqual(d.verdicts, { insufficient: 1 });
	assert.deepEqual(d.supported, []);
	assert.deepEqual(d.unconfirmed, [
		{ id: "p1", claim: "Ice floats.", status: "insufficient", reason: "quote_not_located: Confirmed", checkerInsufficient: undefined },
	]);
	const text = content({ status: "complete", artifacts: [], digest: d, report: "# R" });
	assert.match(text, /after the fact-check: 1 insufficient\./);
	assert.match(text, /- p1 insufficient: Ice floats\. \(quote_not_located: Confirmed\)/);
});

test("a prose verdict is supported only when every quote was found", () => {
	const ok = digest(prose(["Ice floats.", "It is less dense."], [true, true]));
	assert.deepEqual([ok.verdicts, ok.supported, ok.unconfirmed], [{ supported: 1 }, ["Ice floats."], []]);

	for (const [name, run] of [
		["one quote of two not found", prose(["Ice floats.", "It sinks."], [true, false])],
		["no quote", prose([], [])],
	] as const) {
		const d = digest(run);
		assert.deepEqual([d.verdicts, d.supported], [{ insufficient: 1 }, []], name);
		assert.match(d.unconfirmed[0].reason ?? "", /^quote_not_located: Confirmed$/, name);
	}
	// No lookup saved for a quote: not said to be missing from its page.
	for (const run of [prose(["Ice floats."]), prose(["Ice floats.", "It is less dense."], [true])]) {
		const d = digest(run);
		assert.deepEqual([d.verdicts, d.supported], [{ insufficient: 1 }, []]);
		assert.equal(d.unconfirmed[0].reason, "the run saved no check of its quotes: Confirmed");
	}
});

test("each prose verdict is held to its own quotes", () => {
	const j = prose(["Ice floats."], [true]);
	j.fact_check.verdicts.push(
		{ id: "p2", claim: "Ice sinks.", status: "supported", reason: "Confirmed", evidence: [{ source: "#1", quote: "Ice sinks." }] },
		{ id: "p3", claim: "Ice is warm.", status: "contradicted", reason: "It is cold", evidence: [] },
	);
	j.passages?.push({ verdict: 1, page: "https://ice.example/", quote: "Ice sinks.", located: false });
	const d = digest(j);
	assert.deepEqual(d.supported, ["Ice floats."]);
	assert.deepEqual(d.unconfirmed.map((u) => [u.id, u.status, u.reason]), [
		["p2", "insufficient", "quote_not_located: Confirmed"],
		["p3", "contradicted", "It is cold"],
	]);
});

test("an instant run is said to be not fact-checked", () => {
	const d = digest(load("run-instant.json"));
	assert.equal(d.factChecked, false);
	assert.equal(d.title, undefined, "an instant run has no title");
	const text = content({ status: "complete", artifacts: [], digest: d, report: "Go 1.26" });
	assert.match(text, /NOT FACT-CHECKED/);
	assert.doesNotMatch(text, /Confidence:/);
});

// A standard run whose fact-check failed has no fact_check in its .json,
// and the model was told it was an instant run, one search and one answer,
// with its confidence and gaps dropped.
test("a run whose fact-check did not finish is not called instant", () => {
	const j = load("run.json");
	delete j.fact_check;
	const d = digest(j);
	assert.equal(d.factChecked, false);
	assert.equal(d.instant, false);
	const text = content({ status: "incomplete", detail: "fact-check failed", artifacts: [], digest: d, report: "# Report" });
	assert.match(text, /NOT FACT-CHECKED: the run \(quick\) ended before its fact-check/);
	assert.doesNotMatch(text, /instant/);
	assert.match(text, /Confidence: medium/);
	assert.match(text, /BLOCKED recommendation/);
});

test("the model is told the rules, the unconfirmed claims and where the files are", () => {
	const text = content({
		status: "complete",
		model: "testprov/test-model",
		artifacts: ["/r/run.md", "/r/run.json"],
		digest: digest(load("run.json")),
		report: "# Report",
	});
	assert.match(text, /on testprov\/test-model/);
	assert.match(text, /c3 insufficient: Go's GC pauses/);
	assert.match(text, /BLOCKED conclusion, not established/);
	assert.match(text, /do not present an unconfirmed claim/);
	assert.match(text, /gap the run could not close .* no proof it does not exist/);
	assert.match(text, /Artifacts: \/r\/run.md, \/r\/run.json/);
});

// Pi closed a report offering "a new deep_research" and follow-ups "via
// research_ask": the agent's tool names, which mean nothing to its user.
test("the offers after a report are in the Pi user's terms", () => {
	const text = content({ status: "complete", artifacts: [], digest: digest(load("run.json")), report: "# Report" });
	const d = digest(load("run.json"));
	assert.ok(text.includes(`End with this sentence, as written: "${closingOffer(d)}"`));
	for (const offer of [closingOffer(d), closingOffer({ ...d, instant: true }), closingOffer({ ...d, depth: "deep" })]) {
		assert.doesNotMatch(offer, /deep_research|research_ask/);
	}
	assert.doesNotMatch(text, /offer research_ask/);
});

// A standard run, fact-checked, closed offering a deep run as the one that
// "includes a fact-check step".
test("the closing offer is the run this one was not", () => {
	const d = digest(load("run.json"));
	assert.match(closingOffer(d), /\/research --mode deep\`\), which plans more sub-topics and reads more pages/);
	assert.doesNotMatch(closingOffer(d), /fact-check step/);
	assert.match(closingOffer({ ...d, instant: true }), /fact-checked answer.*\/research --mode standard/);
	const deep = closingOffer({ ...d, depth: "deep" });
	assert.doesNotMatch(deep, /--mode deep/);
	assert.match(deep, /^I can answer follow-ups/);
});

test("the model is told to name the run's folder once, not every full path", () => {
	const text = content({ status: "complete", artifacts: ["/r/a.md"], digest: digest(load("run.json")), report: "# R" });
	assert.match(text, /folder the run's files are in, once, then the file names/);
});

test("a stopped run says how to resume, or that it cannot", () => {
	const limited = content({ status: "incomplete", detail: "3 searches rate-limited", artifacts: [], checkpoint: "/r/x.partial.json" });
	assert.match(limited, /resume set to it/);
	assert.match(limited, /about ten minutes/);
	// With no checkpoint the run may have searched and lost its progress
	// (the save failed), so it is not said to have stopped before its plan.
	const none = content({ status: "cancelled", artifacts: [] });
	assert.match(none, /no checkpoint to resume from/);
	assert.match(none, /or its checkpoint could not be saved/);
	assert.match(none, /run it again/);
});

test("a long report is cut, and the model is told where the rest is", () => {
	const text = content({ status: "complete", artifacts: [], report: "x".repeat(maxReport + 10), reportPath: "/r/run.md" });
	assert.match(text, /whole report is \/r\/run.md/);
	assert.ok(text.length < maxReport + 2_000);
});

test("the digest gives the program's figures, the ones it could not compute and the ones the report left out", () => {
	const d = digest(load("run.json"));
	assert.deepEqual(d.figures, [
		{ id: "m1", label: "two-node throughput", value: "122400 req/s", formula: "c4 + c4" },
		{ id: "m2", label: "memory ratio", reason: "c2 is partial" },
		{
			id: "m3",
			label: "per-node throughput",
			value: "61200 req/s",
			formula: "(c4 + c5) / 2",
			omitted: "c5 is on the side of a disagreement the approved answer was decided against",
		},
	]);
	const text = content({ status: "complete", artifacts: [], digest: d, report: "# r" });
	assert.match(text, /COMPUTED by the program: m1 \(two-node throughput\) = 122400 req\/s, from c4 \+ c4/);
	assert.match(text, /NOT COMPUTED, not established: m2 \(memory ratio\): c2 is partial/);
	// Computed, and decided against: Pi's model was handed it as a COMPUTED fact.
	assert.match(text, /LEFT OUT of the report's Key figures, not a fact to state: m3 \(per-node throughput\) = 61200 req\/s, from \(c4 \+ c5\) \/ 2: c5 is on the side of a disagreement/);
	assert.doesNotMatch(text, /COMPUTED by the program: m3/);
	assert.match(text, /c5 contradicted: .*122,400/);
});

// drsh marks a source cited when the report body contains its URL. A report
// written with no links marked its one source uncited, and the card said
// "1 sources, 0 cited" beside a report that listed it as its citation;
// drsh's own export lists every source then rather than claim none was
// cited. The count is left out when it cannot be told.
test("a report that links no source does not count its sources as uncited", () => {
	const j = load("run.json");
	for (const c of j.citations) c.cited = false;
	const d = digest(j);
	assert.equal(d.sources, 2);
	assert.equal(d.cited, undefined);
	const text = content({ status: "complete", artifacts: [], digest: d });
	assert.match(text, /Sources: 2 retrieved\./);
	assert.doesNotMatch(text, /0 cited/);
});

// A run that revisited pages says how each went, in words that claim only
// what drsh compared: the extracted text, never the page.
test("the result says how each revisited page went", () => {
	const d = digest({
		question: "q",
		depth: "standard",
		fact_check: {},
		citations: [],
		revisits: [
			{ url: "https://ice.example/a", outcome: "read", text: "same" },
			{ url: "https://ice.example/b", outcome: "read", read_url: "https://ice.example/c", text: "differs" },
			{ url: "https://ice.example/d", outcome: "read", text: "not_comparable", text_reason: "reader_unknown" },
			{ url: "https://ice.example/e", outcome: "gone", code: "404" },
		],
	});
	const text = content({ status: "complete", artifacts: [], digest: d });
	assert.match(text, /https:\/\/ice\.example\/a: read; the extracted text matches the saved capture/);
	assert.match(text, /https:\/\/ice\.example\/b: read, now at https:\/\/ice\.example\/c; the extracted text differs from the saved capture/);
	assert.match(text, /https:\/\/ice\.example\/d: read; not compared with the saved capture \(reader unknown\)/);
	assert.match(text, /https:\/\/ice\.example\/e: gone \(404\)/);
	assert.match(text, /Revisit: 4 pages approved, 3 read\./);
	// None is said too: an agent that sent no pages said it had.
	assert.match(content({ status: "complete", artifacts: [], approved: 0, digest: digest({ question: "q", citations: [] }) }), /Revisit: 0 pages approved, 0 read\./);
	assert.match(content({ status: "complete", artifacts: [], approved: 3, digest: digest({ question: "q", citations: [] }) }), /Revisit: 3 pages approved; the run saved no record/);
	assert.doesNotMatch(content({ status: "complete", artifacts: [], digest: digest({ question: "q", citations: [] }) }), /Revisit:/);
	// Stopped before it saved how they went: what is known is said.
	assert.match(content({ status: "cancelled", artifacts: [], approved: 3 }), /Revisit: 3 pages approved; the run saved no record of which were read\./);
	assert.doesNotMatch(content({ status: "cancelled", artifacts: [] }), /Revisit:/);
	assert.doesNotMatch(content({ status: "complete", artifacts: [], digest: digest({ question: "q", citations: [] }) }), /read again/);
});

// The run knew what read every page and its result did not say: an agent
// wrote scripts against the .json to find out.
test("the result counts what read the pages, snippets apart", () => {
	const say = (citations: unknown[]) => content({ status: "complete", artifacts: [], digest: digest({ question: "q", citations }) });
	const read = (reader?: string) => ({ url: "https://ice.example/x", status: "ok", reader });
	const snippet = { url: "https://ice.example/s", status: "degraded" };
	assert.match(say([read("liteparse"), read("firecrawl"), read("firecrawl")]), /^Pages read by: firecrawl 2, liteparse 1\.$/m);
	assert.match(
		say([read(), read(), read("direct/3"), snippet, snippet, { url: "https://ice.example/n", status: "unverified" }]),
		/^Pages read by: built-in page reader \(direct\/3\) 1, reader not recorded 2; 2 kept as search snippets\.$/m,
	);
	// Saved before readers were recorded.
	assert.doesNotMatch(say([read(), snippet]), /Pages read by/);
	// The fixture is a run as saved, with one page of each kind.
	assert.match(content({ status: "complete", artifacts: [], digest: digest(load("run.json")) }), /^Pages read by: firecrawl 1; 1 kept as search snippets\.$/m);
	assert.doesNotMatch(content({ status: "complete", artifacts: [], digest: digest(load("run-instant.json")) }), /Pages read by/);
	// An instant run reads pages too, and its shorter result left the line out.
	const instant = { ...load("run-instant.json"), citations: [read("liteparse"), read("firecrawl"), read("firecrawl"), snippet] };
	assert.match(content({ status: "complete", artifacts: [], digest: digest(instant) }), /^Pages read by: firecrawl 2, liteparse 1; 1 kept as search snippets\.$/m);
});

// Two known readers were called "reader unknown".
test("a revisited page names its reader, and the two that could not be compared", () => {
	const say = (r: object, citations: unknown[] = []) =>
		content({ status: "complete", artifacts: [], digest: digest({ question: "q", citations, revisits: [{ url: "https://ice.example/a", outcome: "read", ...r }] }) });
	const unknown = { text: "not_comparable", text_reason: "reader_unknown" };
	assert.match(say({ text: "same", reader: "direct/3", saved_reader: "direct/3" }), /a: read by built-in page reader \(direct\/3\); the extracted text matches/);
	assert.match(
		say({ ...unknown, reader: "liteparse", saved_reader: "firecrawl" }),
		/a: read by liteparse; not compared: saved by firecrawl, read now by liteparse; only two reads by the built-in page reader are compared$/m,
	);
	assert.match(
		say({ text: "not_comparable", text_reason: "reader_differs", reader: "direct/3", saved_reader: "direct/2" }),
		/saved by built-in page reader \(direct\/2\), read now by built-in page reader \(direct\/3\); only two reads by the same version of the built-in page reader are compared$/m,
	);
	// The saved copy's reader really is not recorded.
	assert.match(say({ ...unknown, reader: "liteparse" }), /a: read by liteparse; not compared with the saved capture \(reader unknown\)$/m);
	// A drsh from before it recorded them: the citation has the page's.
	const old = say({ ...unknown, read_url: "https://ice.example/b" }, [{ url: "https://ice.example/b/", status: "ok", reader: "liteparse" }]);
	assert.match(old, /a: read by liteparse, now at https:\/\/ice\.example\/b; not compared: the two reads are not both known to be by the built-in page reader$/m);
	assert.doesNotMatch(old, /reader unknown/);
	// drsh names no redirect from http to https: the two are one page.
	for (const [read_url, url, found] of [
		["http://ice.example/b", "https://ice.example/b", true],
		["http://ice.example:8080/b", "https://ice.example:8080/b", false],
	] as const) {
		const text = say({ ...unknown, read_url }, [{ url, status: "ok", reader: "liteparse" }]);
		assert.equal(text.includes("read by liteparse"), found, text);
	}
});

test("an approved statement resting on one site or owner is said, as no fault", () => {
	const j = load("run.json");
	const say = (run: unknown) => content({ status: "complete", artifacts: [], digest: digest(run) });
	assert.match(say(j), /- Sources of approved recommendation r1: all from techempower\.com\. This is information, not a fault/);
	assert.equal(say(j).match(/all from/g)?.length, 1);

	j.source_clusters.units[0] = { id: "r1", count: 2, clusters: ["techempower.com", "github.com/ana"] };
	assert.doesNotMatch(say(j), /all from/);
	// A run from before drsh counted them.
	delete j.source_clusters;
	assert.equal(digest(j).oneCluster, undefined);
	assert.doesNotMatch(say(j), /all from/);
});

test("the digest says the PDF's pages, the target, and a cut-off report", () => {
	assert.equal(digest(load("run.json")).pdf, "6 pages");
	const j = { ...load("run.json"), pdf_pages: 4, report_spec: { pages: 10 }, report_cut_off: true };
	const d = digest(j);
	assert.equal(d.pdf, "4 pages, about 10 asked · the report was cut off at the model's output limit");
	const text = content({ status: "complete", artifacts: [], digest: d, report: "# R" });
	assert.match(text, /PDF: 4 pages, about 10 asked · the report was cut off at the model's output limit\./);
	const { pdf_pages: _, ...old } = load("run.json");
	assert.equal(digest(old).pdf, undefined);
});

test("the digest says when images moved the PDF off its page target", () => {
	const image = { file: "a.png", caption: "Ice", artist: "Example author", license: "CC0" };
	const pdf = (pages: number, used: number, planned?: number) =>
		digest({ ...load("run.json"), pdf_pages: pages, report_spec: { pages: 5 }, images: { approved: Array(used).fill(image), planned } }).pdf;
	assert.equal(pdf(6, 3, 3), "6 pages, about 5 asked · images take part of the pages asked");
	assert.equal(pdf(6, 1), "6 pages, about 5 asked · images take part of the pages asked");
	assert.equal(pdf(3, 1, 3), "3 pages, about 5 asked · room was kept for 3 images, 1 used");
	assert.equal(pdf(3, 0, 1), "3 pages, about 5 asked · room was kept for 1 image, 0 used");
	assert.equal(pdf(4, 3, 3), "4 pages, about 5 asked");
	assert.equal(pdf(5, 1, 3), "5 pages, about 5 asked");
});

test("an instant run says its PDF's pages too, and a cut-off answer", () => {
	const d = digest({ ...load("run-instant.json"), report_cut_off: true });
	assert.equal(d.pdf, "1 page · the report was cut off at the model's output limit");
	const text = content({ status: "complete", artifacts: [], digest: d, report: "Go 1.26" });
	assert.match(text, /NOT FACT-CHECKED/);
	assert.match(text, /PDF: 1 page · the report was cut off at the model's output limit\./);
});
