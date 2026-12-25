import assert from "node:assert/strict";
import { test } from "node:test";
import type { Theme } from "@earendil-works/pi-coding-agent";
import { planLines, planRows, planView, subTopicNames, tooMany, withSubTopics, type Plan } from "../src/plan.ts";
import { events } from "./helpers.ts";

const plan: Plan = {
	question: "What is the meaning of life?",
	depth: { key: "standard" },
	clarifications: [{ question: "Which sense?", answer: "Religious" }],
	sub_topics: [
		{ id: "1", name: "Abrahamic traditions", query: "meaning of life judaism christianity islam", terms: ["purpose"] },
		{ id: "2", name: "Buddhism", query: "buddhism meaning of life", terms: ["dukkha"] },
	],
};

// The review showed the names alone: not the depth, the pages each topic
// reads, the follow-up round, or what each would search for.
test("the review shows what the plan runs at and each sub-topic's search, not its JSON", () => {
	const lines = planLines({ ...plan, depth: { key: "standard", label: "Standard" }, max_sources: 9 });
	assert.equal(lines[0], 'Plan: 2 sub-topics for "What is the meaning of life?"');
	assert.deepEqual(lines.slice(1), [
		"  standard depth · 4 pages per topic · follow-ups on",
		"  read as: Which sense? Religious",
		"  1. Abrahamic traditions",
		"     search: meaning of life judaism christianity islam",
		"  2. Buddhism",
		"     search: buddhism meaning of life",
	]);
	assert.ok(!lines.join("\n").includes("{"), "no JSON on screen");
});

test("an edit that changes the count says the budget is worked out again; a new topic has no search yet", () => {
	const edited = withSubTopics({ ...plan, max_sources: 8, no_follow_ups: true }, "Buddhism\nStoicism\nAbsurdism");
	const lines = planLines(edited, 2);
	assert.equal(lines[1], "  pages per topic recalculated when the run starts · follow-ups off");
	assert.ok(lines.includes("     search worded when the run starts"), lines.join("\n"));
});

// drsh refuses a plan past its topics setting's maximum, and said so only
// after the review, once the run had started.
test("a plan past drsh's sub-topic limit is refused in the review", () => {
	const nine = withSubTopics(plan, Array.from({ length: 9 }, (_, i) => `Topic ${i}`).join("\n"));
	assert.equal(tooMany(nine, 8), "A plan has at most 8 sub-topics; this one has 9");
	assert.equal(tooMany(plan, 8), undefined);
	assert.equal(tooMany(nine, undefined), undefined, "no limit known, none applied");
});

test("an unchanged line keeps its planned query; a new or changed one is a name alone", () => {
	const edited = withSubTopics(plan, "Buddhism\n2. Hinduism\n\n- Abrahamic religions\n");
	assert.deepEqual(subTopicNames(edited), ["Buddhism", "Hinduism", "Abrahamic religions"]);
	assert.equal(edited.sub_topics?.[0].query, "buddhism meaning of life");
	assert.deepEqual(edited.sub_topics?.[1], { name: "Hinduism" });
	assert.deepEqual(edited.sub_topics?.[2], { name: "Abrahamic religions" }, "a renamed topic drops the old query");
	assert.deepEqual(edited.clarifications, plan.clarifications, "the rest of the plan rides along");
	assert.deepEqual(edited.depth, plan.depth);
});

// The list markers a reader may type were stripped from every line, so an
// untouched "3.5 vs 4 throughput" came back as "5 vs 4 throughput" and lost
// the planner's query.
test("an unchanged name that starts like a list marker keeps its sub-topic", () => {
	const p: Plan = {
		sub_topics: [
			{ name: "3.5 vs 4 throughput", query: "q1" },
			{ name: "-O2 vs -O3 builds", query: "q2" },
		],
	};
	const edited = withSubTopics(p, "3.5 vs 4 throughput\n-O2 vs -O3 builds\n1. New one");
	assert.deepEqual(edited.sub_topics, [{ name: "3.5 vs 4 throughput", query: "q1" }, { name: "-O2 vs -O3 builds", query: "q2" }, { name: "New one" }]);
});

// The exception above covered only names left as they were: a new or
// renamed "3.5 vs 4 throughput" still lost its "3." and "-O2 builds" its
// dash.
test("a new name that starts like a list marker keeps its prefix; a real marker goes", () => {
	const edited = withSubTopics(plan, "3.5 vs 4 throughput\n-O2 builds\n- Hinduism\n2) Jainism\n•Sikhism\n* Taoism");
	assert.deepEqual(subTopicNames(edited), ["3.5 vs 4 throughput", "-O2 builds", "Hinduism", "Jainism", "Sikhism", "Taoism"]);
});

test("deleting every line leaves no sub-topics, which the review refuses", () => {
	assert.equal(withSubTopics(plan, "\n  \n").sub_topics?.length, 0);
});

// A plan drsh made with --revisit carries the pages it reads again; Pi's
// review edits only the sub-topics, and an edited plan sent back without
// them would read none.
test("editing the sub-topics keeps the pages the plan revisits", () => {
	const revisit = [{ id: "a1.x", url: "https://ice.example/a", run_date: "2026-03-01T10:00:00Z" }];
	const plan: Plan = { question: "q", sub_topics: [{ name: "Flow" }], revisit };
	assert.deepEqual(withSubTopics(plan, "Flow\nSpeed").revisit, revisit);
});

// An answer typed at the questions left no sign in the review that it had
// been taken.
test("the review shows the reading: each answer, the changes asked for, or that it is a guess", () => {
	const reading = (p: Partial<Plan>) => planLines({ ...plan, ...p }).filter((l) => /read as|refined/.test(l));
	assert.deepEqual(reading({ clarifications: [{ question: "Which?", answer: "own words" }, { question: "", answer: "cover Stoics" }] }), [
		"  read as: Which? own words",
		"  refined: cover Stoics",
	]);
	assert.deepEqual(reading({ questions: [{}], clarifications: [] }), ["  read as: the research's guess (no question answered)"]);
	assert.deepEqual(reading({ questions: undefined, clarifications: undefined }), []);
});

// In the terminal the plan was one block of text: a long reading wrapped
// back to the screen's edge, under the sub-topics' numbers, and nothing
// set the sub-topics apart from the notes above them.
test("the plan in the terminal hangs each wrapped line under its text, a blank line between groups", () => {
	const t = { fg: (_c: string, s: string) => s, bold: (s: string) => s } as unknown as Theme;
	const long = { ...plan, clarifications: [{ question: "Which sense of the question should the run take?", answer: "word ".repeat(30).trim() }] };
	const lines = planView(planRows(long), [], t).render(50);
	const read = lines.findIndex((l) => l.includes("read as:"));
	const label = lines[read].indexOf("read as:") + "read as: ".length;
	const topics = lines.findIndex((l) => l.includes("1. Abrahamic"));
	assert.equal(lines[read - 1].trim(), "", "no blank line before the reading");
	assert.equal(lines[topics - 1].trim(), "", "no blank line before the sub-topics");
	for (const l of lines.slice(read + 1, topics - 1)) {
		assert.equal(l.length - l.trimStart().length, label, `not under the reading's text: ${JSON.stringify(l)}`);
	}
	assert.ok(lines.every((l) => l.length <= 50), lines.join("\n"));
	// The plain lines are the same rows, without the gaps.
	assert.deepEqual(planLines(long), planRows(long).filter((r) => r.kind !== "gap").map((r) => " ".repeat(r.indent) + r.label + r.text));
});

// On a narrow terminal a long label ("revisits 1 page first: ") left its
// URL a column: a line a letter, pushing the plan out of view.
test("a row with too little room beside its label wraps at the full width", () => {
	const t = { fg: (_c: string, s: string) => s, bold: (s: string) => s } as unknown as Theme;
	const url = "https://pages.example/a-long-path";
	const lines = planView(planRows({ ...plan, revisit: [{ id: "x", url }] }), [], t).render(28);
	const at = lines.findIndex((l) => l.includes("revisits 1 page first:"));
	assert.ok(at >= 0, lines.join("\n"));
	const end = lines.findIndex((l, i) => i > at && !l.trim());
	assert.ok(end > at, "no blank line after the row");
	const row = lines.slice(at, end).map((l) => l.trim()).join("");
	assert.ok(row.includes(url), `the URL was not drawn whole: ${row}`);
	assert.ok(end - at <= 3, lines.slice(at, end).join("\n"));
	assert.ok(lines.every((l) => l.length <= 28), lines.join("\n"));
});


// The budget line counts the pages each sub-topic reads; the PDF length
// asked for with --pages was nowhere in the review. The plan is one drsh
// made with --pages=10.
test("the review shows the PDF page target on a line of its own, and nothing for a plan with none", () => {
	const t = { fg: (_c: string, s: string) => s, bold: (s: string) => s } as unknown as Theme;
	const made = events("plan-pages.jsonl").find((e) => e.type === "plan")?.plan as Plan;
	const lines = planLines(made);
	assert.match(lines[1], /pages per topic/);
	assert.equal(lines[2], "  pdf about 10 pages");
	for (const width of [28, 40, 80, 120]) {
		const drawn = planView(planRows(made), [], t).render(width).map((l) => l.trim());
		assert.equal(drawn.filter((l) => l === "pdf about 10 pages").length, 1, `at ${width}:\n${drawn.join("\n")}`);
	}
	assert.equal(planLines({ ...made, report: { pages: 1 } })[2], "  pdf about 1 page");
	const without = lines.filter((l) => !l.includes("pdf"));
	assert.deepEqual(planLines({ ...made, report: { pages: 0 } }), without);
	assert.deepEqual(planLines({ ...made, report: undefined }), without);
});
