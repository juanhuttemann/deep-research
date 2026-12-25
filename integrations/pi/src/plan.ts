// The plan review as text: its sub-topics are what a reader changes, one
// per line, and the rest of the plan (depth, budget, the clarifications)
// rides along unseen. The plan is the --plan-only output that --plan reads
// back (ui.ReadPlan), which needs only a name per sub-topic and enforces
// the count itself.

import type { Theme } from "@earendil-works/pi-coding-agent";
import { Container, Spacer } from "@earendil-works/pi-tui";
import { Hanging } from "./menu.ts";

export interface SubTopic {
	name: string;
	query?: string;
	[k: string]: unknown;
}

export interface Plan {
	question?: string;
	revisit?: { id: string; url: string; run_date?: string }[];
	depth?: { key?: string; label?: string };
	max_sources?: number;
	no_follow_ups?: boolean;
	report?: { images?: boolean; pages?: number };
	sub_topics?: SubTopic[];
	questions?: unknown[];
	clarifications?: { question?: string; answer: string }[];
	[k: string]: unknown;
}

// perTopic is the pages each sub-topic reads: the plan's max_sources is
// the run's total, which drsh shares equally among the sub-topics, floored
// (ui.Plan.PerTopic). undefined when the plan gives no total.
export function perTopic(plan: Plan): number | undefined {
	const n = subTopicNames(plan).length;
	return plan.max_sources && n ? Math.max(Math.floor(plan.max_sources / n), 1) : undefined;
}

export function subTopicNames(plan: Plan): string[] {
	return (plan.sub_topics ?? []).map((t) => t.name);
}

// withSubTopics is plan with its sub-topics replaced by lines, one name
// each. An unchanged line keeps its sub-topic, the planner's query and
// terms included; a changed or new one is a sub-topic of that name alone,
// whose query the run derives, since the old query searched for something
// else. A list marker a reader typed ("1. ", "- ", "•") is dropped, but not
// from a line that is a sub-topic's name as it stands; and a number or a
// dash is a marker only with a space after it: "3.5 vs 4 throughput" or
// "-O2 builds", typed new, is that sub-topic, not "5 vs 4" or "O2 builds".
export function withSubTopics(plan: Plan, text: string): Plan {
	const old = new Map((plan.sub_topics ?? []).map((t) => [t.name.trim(), t]));
	const names = text
		.split("\n")
		.map((l) => l.trim())
		.map((l) => (old.has(l) ? l : l.replace(/^(?:(?:\d+[.)]|[-*])\s+|•\s*)/, "").trim()))
		.filter(Boolean);
	return { ...plan, sub_topics: names.map((n) => old.get(n) ?? { name: n }) };
}

// tooMany is why an edited plan cannot run, or undefined when it can: drsh
// refuses a plan of more sub-topics than its topics setting goes to
// (ReadPlan), and said so only once the run had started. max is that
// setting's own maximum, from drsh settings, not a copy of the number.
export function tooMany(plan: Plan, max: number | undefined): string | undefined {
	const n = subTopicNames(plan).length;
	return max && n > max ? `A plan has at most ${max} sub-topics; this one has ${n}` : undefined;
}

// PlanRow is one line of the plan as the review shows it: its indent, a
// label before its text ("search: ", "2. "), and what it is, which the
// terminal draws it by; a gap is a blank line between groups there.
export interface PlanRow {
	kind: "title" | "budget" | "note" | "topic" | "search" | "gap";
	indent: number;
	label: string;
	text: string;
}

const row = (kind: PlanRow["kind"], indent: number, label: string, text: string): PlanRow => ({ kind, indent, label, text });

// planRows is the plan as the review shows it: what it runs at (the depth,
// the pages each sub-topic reads, the follow-up round), then each sub-topic
// with the search it starts from. Names alone left what the plan would do
// unsaid. planned is the count the planner gave: an edit that changes it
// changes the budget, which drsh derives again when the run starts.
export function planRows(plan: Plan, planned?: number): PlanRow[] {
	const names = subTopicNames(plan);
	const n = names.length;
	const budget: string[] = [];
	if (plan.depth?.label) budget.push(`${plan.depth.label.toLowerCase()} depth`);
	if (planned !== undefined && planned !== n) {
		budget.push("pages per topic recalculated when the run starts");
	} else {
		const per = perTopic(plan);
		if (per !== undefined) budget.push(`${per} page${per === 1 ? "" : "s"} per topic`);
	}
	budget.push(`follow-ups ${plan.no_follow_ups ? "off" : "on"}`);
	if (plan.report?.images) budget.push("images on");
	const rows = [row("title", 0, "Plan: ", `${n} sub-topic${n === 1 ? "" : "s"}${plan.question ? ` for "${plan.question}"` : ""}`), row("budget", 2, "", budget.join(" · "))];
	// The PDF's length asked for (--pages), worded as drsh's own reviews
	// word it. On a line of its own, as in the terminal brief: the budget
	// line counts pages too, the ones each sub-topic reads.
	const pages = plan.report?.pages ?? 0;
	if (pages > 0) rows.push(row("budget", 2, "", `pdf about ${pages} page${pages === 1 ? "" : "s"}`));
	// The reading the plan was made for: without it an answer typed at the
	// questions left no sign of having been taken. One with no question is a
	// change asked of the plan.
	const notes: PlanRow[] = [];
	const reading = plan.clarifications ?? [];
	const answers = reading.filter((c) => c.question);
	if (answers.length === 0 && plan.questions?.length) notes.push(row("note", 2, "read as: ", "the research's guess (no question answered)"));
	for (const c of answers) notes.push(row("note", 2, "read as: ", `${c.question} ${c.answer}`));
	for (const c of reading) if (!c.question) notes.push(row("note", 2, "refined: ", c.answer));
	// The pages read again first, which the user approved on the start
	// screen: the plan says so where it is reviewed.
	if (plan.revisit?.length) {
		notes.push(row("note", 2, `revisits ${plan.revisit.length} page${plan.revisit.length === 1 ? "" : "s"} first: `, plan.revisit.map((r) => r.url).join(", ")));
	}
	if (notes.length) rows.push(row("gap", 0, "", ""), ...notes);
	rows.push(row("gap", 0, "", ""));
	(plan.sub_topics ?? []).forEach((t, i) => {
		rows.push(row("topic", 2, `${i + 1}. `, t.name));
		rows.push(t.query ? row("search", 5, "search: ", t.query) : row("search", 5, "", "search worded when the run starts"));
	});
	return rows;
}

// planLines is planRows as plain text, a line each, the gaps left out:
// what a review with no terminal shows.
export function planLines(plan: Plan, planned?: number): string[] {
	return planRows(plan, planned)
		.filter((r) => r.kind !== "gap")
		.map((r) => `${" ".repeat(r.indent)}${r.label}${r.text}`);
}

// planView is the review's plan in the terminal: the rows of planRows,
// each wrapped under its own text, not back to the screen's edge (a long
// reading ran under the sub-topics' numbers), the title in the accent,
// the sub-topics bold, labels and searches quiet, and a blank line between
// the groups. extra is the lines under the plan (earlier runs of the
// question): a heading at the edge, its items indented.
export function planView(rows: PlanRow[], extra: string[], t: Theme): Container {
	const c = new Container();
	const at = (indent: number, label: string) => " ".repeat(indent) + label;
	for (const r of rows) {
		if (r.kind === "gap") {
			c.addChild(new Spacer(1));
			continue;
		}
		const [label, text] = {
			title: [t.fg("accent", t.bold(r.label)), t.fg("accent", t.bold(r.text))],
			budget: [t.fg("muted", r.label), t.fg("muted", r.text)],
			note: [t.fg("muted", r.label), t.fg("text", r.text)],
			topic: [t.fg("muted", r.label), t.bold(t.fg("text", r.text))],
			search: [t.fg("dim", r.label), t.fg("muted", r.text)],
		}[r.kind];
		c.addChild(new Hanging(at(r.indent, label), text));
	}
	for (const l of extra) {
		if (!l.trim()) {
			c.addChild(new Spacer(1));
			continue;
		}
		const indent = l.length - l.trimStart().length;
		c.addChild(new Hanging(at(indent, ""), t.fg(indent ? "muted" : "warning", l.trimStart())));
	}
	return c;
}

