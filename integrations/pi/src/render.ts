// How a research call looks in Pi's transcript: the run's progress while it
// goes (phase with a spinner and its clock, one line per sub-agent, counts,
// the latest status), then what it found. As in drsh's own live frame, the
// streaming reasoning is not shown: its latest words, replaced as they
// streamed, were too hard to read and follow.

import { homedir } from "node:os";
import { basename, dirname, sep } from "node:path";
import type { Theme } from "@earendil-works/pi-coding-agent";
import type { Call, RunState, SubAgent } from "./events.ts";
import { imageLines, revisitCount, revisitLines, type Digest, type Unconfirmed } from "./result.ts";

export interface OutcomeDetails {
	status: string;
	detail?: string;
	artifacts: string[];
	checkpoint?: string;
	digest?: Digest;
}

// ResearchDetails is a research call's tool-result details: plain JSON, the
// state the view is drawn from.
export interface ResearchDetails {
	question: string;
	model?: string;
	stage: "clarify" | "plan" | "run" | "done";
	// started is when the stage began, in ms since the epoch: the clock
	// beside the spinner counts from it. Unset, nothing is working (the
	// user is answering or reviewing): no spinner and no clock.
	started?: number;
	// watch is how to see the run in the browser, on its live view only: the
	// command that opens it, then the page's address.
	watch?: string;
	state?: RunState;
	// effortNote is the bridge's word that effort "none" did not turn the
	// model's thinking off, and the level it asked for instead.
	effortNote?: string;
	outcome?: OutcomeDetails;
	// usage is what a run spent, shown on its card, when Pi does not count it
	// itself: a /research run's, sent as a message, and any run's on drsh's
	// own model, which Pi never sees. A tool call's on a Pi model is Pi's.
	usage?: { tokens: number; cost: number };
}

// spinnerFrames and tickMs are drsh's (spinnerFrames, tickInterval in
// internal/ui/render.go): the frame is the time over tickMs, so every view
// drawn at the same moment shows the same one.
const spinnerFrames = ["⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"];
export const tickMs = 120;

function spinner(now: number, t: Theme): string {
	return t.fg("accent", spinnerFrames[Math.floor(now / tickMs) % spinnerFrames.length]);
}

// clock is a duration as drsh writes it (formatDuration): m:ss, and h:mm:ss
// past an hour.
export function clock(ms: number): string {
	const total = Math.max(0, Math.floor(ms / 1000));
	const h = Math.floor(total / 3600);
	const m = Math.floor((total % 3600) / 60);
	const s = String(total % 60).padStart(2, "0");
	return h > 0 ? `${h}:${String(m).padStart(2, "0")}:${s}` : `${m}:${s}`;
}

// count abbreviates a large count: 10063 is 10.1K, 1500000 is 1.5M, and
// below a thousand the number as is. One decimal, as drsh's formatCount,
// dropped when it is .0 (1K, not 1.0K).
export function count(n: number): string {
	// From 999,950 the thousands round to 1000.0: that is 1M, not 1000K.
	const [div, unit] = n >= 999_950 ? [1e6, "M"] : n >= 1_000 ? [1e3, "K"] : [1, ""];
	if (!unit) return String(n);
	return `${(n / div).toFixed(1).replace(/\.0$/, "")}${unit}`;
}

function glyph(a: SubAgent, t: Theme, now: number): string {
	switch (a.state) {
		case "done":
			return t.fg("success", "●");
		case "error":
			return t.fg("error", "✗");
		case "running":
			return spinner(now, t);
		default:
			return t.fg("dim", "○");
	}
}

function oneLine(s: string, max: number): string {
	const flat = s.replace(/\s+/g, " ").trim();
	return flat.length > max ? `${flat.slice(0, max - 1)}…` : flat;
}

const stageLabel: Record<ResearchDetails["stage"], string> = {
	clarify: "Asking what the question leaves open",
	plan: "Planning",
	run: "Starting",
	done: "Done",
};

// statusWords names a stage in Pi's footer, in one case throughout: the
// footer showed drsh's internal stage IDs ("clarify") beside its display
// names ("Fact-Check"), and "research: Research" said nothing.
const statusWords: Record<string, string> = {
	clarify: "Clarifying",
	plan: "Planning",
	run: "Starting",
	done: "Done",
	Plan: "Planning",
	Research: "Searching",
	Analyze: "Analyzing",
	"Fact-Check": "Fact-checking",
	Summarize: "Writing the report",
	Answer: "Answering",
	Report: "Writing the report",
};

// statusLabel is the footer's word for where a run is: the stage before the
// run, then drsh's phase, a phase this does not know shown as drsh names it.
export function statusLabel(d: ResearchDetails): string {
	const key = (d.stage === "run" && d.state?.phase) || d.stage;
	return statusWords[key] ?? key;
}

// isFollowUp is a sub-agent of the follow-up round: drsh numbers the planned
// sub-topics and opens a follow-up's ID with "f" (followUpPrefix in
// internal/ui/driver.go), which is how its own tree tells the two apart.
function isFollowUp(a: SubAgent): boolean {
	return a.id.startsWith("f");
}

// isConflict is a sub-agent of the conflict round, whose searches are to
// settle contradicted claims ("x", conflictPrefix in internal/ui/conflicts.go).
function isConflict(a: SubAgent): boolean {
	return a.id.startsWith("x");
}

const finished = (a: SubAgent) => a.state === "done" || a.state === "error";

// troubled is a sub-agent that failed, or ended with errors: its row stays
// when the rest fold into one line.
const troubled = (a: SubAgent) => a.state === "error" || Boolean(a.errors);

// agentLines is one line per sub-agent while the search goes. Once it is
// over and the run has moved on, the finished rows are one line: four green
// rows at 100% through the analysis and the fact-check repeated what that
// line says, and pushed the phase's own lines down. A failed one is kept.
function agentLines(s: RunState, t: Theme, now: number): string[] {
	const agents = s.subagents;
	if (agents.length && s.phase !== "Research" && agents.every(finished)) {
		const follow = agents.filter(isFollowUp).length;
		const conflict = agents.filter(isConflict).length;
		const parts = [`${agents.length - follow - conflict} planned`];
		if (follow) parts.push(`${follow} follow-up${follow === 1 ? "" : "s"}`);
		if (conflict) parts.push(`${conflict} to settle contradictions`);
		const split = parts.length > 1 ? ` (${parts.join(", ")})` : "";
		const bad = agents.filter(troubled).length;
		const issues = bad ? `, ${bad} with errors` : "";
		const lines = [`  ${t.fg(bad ? "warning" : "success", "●")} ${t.fg("muted", `${agents.length} sub-topic${agents.length === 1 ? "" : "s"} searched${split}${issues}`)}`];
		for (const a of agents.filter(troubled)) lines.push(agentLine(a, t, now));
		return lines;
	}
	return agents.map((a) => agentLine(a, t, now));
}

function agentLine(a: SubAgent, t: Theme, now: number): string {
	const done = finished(a);
	const pct = a.progress && !done ? t.fg("muted", ` ${a.progress}%`) : "";
	const line = a.line && !done ? t.fg("dim", ` ${oneLine(a.line, 70)}`) : "";
	const tag = isFollowUp(a) ? t.fg("muted", "follow-up · ") : isConflict(a) ? t.fg("muted", "contradiction · ") : "";
	const errs = a.errors && a.state !== "error" ? t.fg("warning", ` ${a.errors} error${a.errors === 1 ? "" : "s"}`) : "";
	return `  ${glyph(a, t, now)} ${tag}${oneLine(a.name, 50)}${pct}${errs}${line}`;
}

// statusText is the latest transient line as the view shows it. Its
// trailing clock is the call's, beside the stage's in the header: two
// clocks that disagreed. In the fact-check, an analyzer call is the repair
// pass revising what the check refused, not the analysis again.
function statusText(s: RunState): string {
	let text = s.status.replace(/ · \d+:\d{2}(?::\d{2})?$/, "");
	if (s.phase === "Fact-Check") text = text.replace(/^analyzing\b/, "revising");
	return text;
}

// callText is what a call is doing, in the words of drsh's own views
// (callText, internal/ui/calls.go).
function callText(c: Call, now: number): string {
	const judged = `${c.judged ?? 0} of ${c.asked ?? 0} judged`;
	const time = clock(now - c.since);
	switch (c.state) {
		case "done":
			return judged;
		case "failed":
			return "failed, not checked";
		case "retrying":
			return `retrying, attempt ${c.attempt} of ${c.attempts}`;
	}
	const text =
		c.state === "thinking"
			? `thinking ${time}`
			: c.state === "writing"
				? `~${judged}`
				: c.state === "stalled"
					? `${c.judged ? `~${judged} · ` : ""}no new output ${time}`
					: `waiting ${time}`;
	return (c.attempt ?? 1) > 1 ? `attempt ${c.attempt} · ${text}` : text;
}

function callMark(state: string, t: Theme): string {
	switch (state) {
		case "done":
			return t.fg("success", "✓");
		case "failed":
			return t.fg("error", "✗");
		case "thinking":
		case "writing":
			return t.fg("accent", "●");
		case "stalled":
		case "retrying":
			return t.fg("warning", "○");
		default:
			return t.fg("dim", "○");
	}
}

// callLines are the fact-check's parallel calls, a row each that never
// moves. They took the status line in turn, several times a second, which
// read as one call starting over.
function callLines(calls: Call[], t: Theme, now: number): string[] {
	const width = Math.max(...calls.map((c) => c.part.length));
	return calls.map((c) => `  ${callMark(c.state, t)} ${t.fg("muted", c.part.padEnd(width))}   ${t.fg("dim", callText(c, now))}`);
}

// progressLines is the live view at now: the spinner's frame and the clock
// are read from it, so a view redrawn with no new event still moves. What is
// happening now (the status, an error) comes right under the header, before
// the list of sub-agents that can run long.
export function progressLines(d: ResearchDetails, t: Theme, now = Date.now(), o: { spin?: boolean } = {}): string[] {
	const s = d.state;
	const lines: string[] = [];
	const phase = s?.phase || stageLabel[d.stage];
	const time = d.started ? t.fg("muted", ` · ${clock(now - d.started)}`) : "";
	const spin = d.started && o.spin !== false ? `${spinner(now, t)} ` : "";
	lines.push(`${spin}${t.fg("accent", phase)}${s?.phaseDetail ? t.fg("muted", ` · ${s.phaseDetail}`) : ""}${time}`);
	const effort = d.effortNote ? [t.fg("warning", `! ${d.effortNote}`)] : [];
	// The first call can be made before drsh's first event.
	if (!s) {
		return [...lines, ...effort];
	}
	// A view saved before calls had rows has none.
	const calls = s.calls ?? [];
	const status = statusText(s);
	if (calls.length) {
		lines.push(...callLines(calls, t, now));
	} else if (status) {
		lines.push(t.fg("dim", `  ${oneLine(status, 110)}`));
	}
	for (const e of s.errors.slice(-2)) {
		lines.push(t.fg("error", `! ${oneLine(e, 110)}`));
	}
	if (s.capNote) lines.push(t.fg("warning", `! ${s.capNote}`));
	lines.push(...effort);
	// Model calls first, as drsh's terminal and page show them.
	for (const r of ["model", "search", "papers"]) {
		const line = s.throttles?.[r];
		if (line) lines.push(t.fg("dim", `  ⇣ ${oneLine(line, 110)}`));
	}
	for (const c of s.domains) {
		const ok = c.status === "ok";
		lines.push(`  ${ok ? t.fg("success", "✓") : t.fg("warning", "!")} ${c.domain} ${t.fg("dim", c.status + (c.detail ? `: ${oneLine(c.detail, 60)}` : ""))}`);
	}
	lines.push(...agentLines(s, t, now));
	// Before the run, nothing is searched: "0 searches · 0 pages · 0
	// sources" under the clarifier and the planner was noise.
	const counts = d.stage === "run" || d.stage === "done" ? [`${s.searches} searches`, `${s.reads} pages`, `${s.sources} sources`] : [];
	if (s.tokens) counts.push(`${count(s.tokens)} tokens${costText(s.cost ?? 0)}`);
	if (counts.length) lines.push(t.fg("muted", counts.join(" · ")));
	// A view saved before notes were kept has none.
	for (const c of s.checked ?? []) {
		lines.push(t.fg("muted", `fact-check: ${oneLine(c, 110)}`));
	}
	if (d.watch) lines.push(t.fg("dim", `Watch in browser: ${d.watch}`));
	return lines;
}

// costText is a run's cost beside its tokens: none when the estimate is
// zero (a local model, or one with no known price), where "$0.0000" read
// as a figure, and a bound when it rounds to zero.
export function costText(cost: number): string {
	if (!(cost > 0)) return "";
	if (cost < 0.0001) return " (<$0.0001)";
	return ` ($${cost.toFixed(cost < 0.01 ? 4 : 2)})`;
}

function tilde(p: string): string {
	const home = homedir();
	return home && p.startsWith(home + sep) ? `~${p.slice(home.length)}` : p;
}

// filesLines names a run's files. The paths share a long directory and a
// long name and differ in the extension: three of them in full filled three
// lines. Collapsed, the directory is named once and the files after it;
// expanded, each path in full, to copy.
export function filesLines(paths: string[], expanded: boolean, t: Theme): string[] {
	if (!paths.length) return [];
	if (expanded) return paths.map((p) => t.fg("dim", p));
	const dir = dirname(paths[0]);
	if (!paths.every((p) => dirname(p) === dir)) return paths.map((p) => t.fg("dim", p));
	const names = paths.map((p) => basename(p));
	const md = names.find((n) => n.endsWith(".md"));
	const stem = md ? md.slice(0, -".md".length) : "";
	const files =
		stem && names.every((n) => n.startsWith(`${stem}.`))
			? `${stem} ${names.map((n) => n.slice(stem.length)).join(" ")}`
			: names.join("  ");
	return [t.fg("dim", `files in ${tilde(dir)}${sep}`), t.fg("dim", `  ${files}`)];
}

function header(o: OutcomeDetails, model: string | undefined, t: Theme): string {
	const mark =
		o.status === "complete"
			? t.fg("success", "✓")
			: o.status === "incomplete"
				? t.fg("warning", "◑")
				: o.status === "cancelled"
					? t.fg("muted", "⊘")
					: t.fg("error", "✗");
	const parts = [o.status];
	if (o.digest?.factChecked && o.digest.confidence) parts.push(`confidence ${o.digest.confidence}`);
	if (o.digest && !o.digest.factChecked) parts.push("not fact-checked");
	if (model) parts.push(model);
	return `${mark} ${t.fg("toolTitle", parts.join(" · "))}`;
}

function insufficientCause(u: Unconfirmed): string {
	const code = u.reason?.split(":", 1)[0];
	if (code === "fact_check_unavailable") return "check unavailable";
	if (code === "quote_not_located") return "quote not found";
	if (u.checkerInsufficient) return "evidence judged insufficient";
	return u.reason?.trim() ? "other" : "reason unavailable";
}

function insufficientBreakdown(claims: Unconfirmed[]): string {
	const counts = new Map<string, number>();
	for (const u of claims) {
		if (u.status !== "insufficient") continue;
		const cause = insufficientCause(u);
		counts.set(cause, (counts.get(cause) ?? 0) + 1);
	}
	return Array.from(counts, ([cause, n]) => `${n} ${cause}`).join(" · ");
}

export function outcomeLines(d: ResearchDetails, expanded: boolean, t: Theme): string[] {
	const o = d.outcome;
	if (!o) {
		return [];
	}
	const lines = [header(o, d.model, t)];
	if (o.detail) {
		lines.push(t.fg(o.status === "complete" ? "muted" : "warning", oneLine(o.detail, expanded ? 2000 : 160)));
	}
	const g = o.digest;
	if (g && (g.factChecked || (!g.instant && g.unconfirmed.length > 0))) {
		const counts = Object.entries(g.verdicts).map(([k, n]) => `${n} ${k}`);
		// The claims as the run concluded them: the fact-check's verdicts,
		// the quote check after it, and the program's arithmetic.
		lines.push(t.fg("muted", `claims: ${counts.join(", ") || "none checked"} · ${sourcesLine(g.sources, g.cited)}`));
		const supported = g.supported ?? [];
		const positives = expanded ? supported : supported.slice(0, 3);
		for (const claim of positives) {
			lines.push(`  ${t.fg("success", "supported")} ${oneLine(claim, expanded ? 400 : 100)}`);
		}
		if (positives.length < supported.length) {
			lines.push(t.fg("dim", `  … ${supported.length - positives.length} more supported`));
		}
		const breakdown = insufficientBreakdown(g.unconfirmed);
		if (breakdown) lines.push(t.fg("muted", `insufficient: ${breakdown}`));
		const shown = expanded ? g.unconfirmed : g.unconfirmed.slice(0, 3);
		for (const u of shown) {
			lines.push(`  ${t.fg("warning", u.status)} ${oneLine(u.claim, expanded ? 400 : 100)}`);
			if (expanded && u.reason?.trim()) {
				const reason = u.reason.replace(/^fact_check_unavailable\b/, "Check unavailable")
					.replace(/^quote_not_located\b/, "Quote not found").replace(/\s+/g, " ").trim();
				lines.push(t.fg("muted", `    ${reason}`));
			}
		}
		if (shown.length < g.unconfirmed.length) {
			lines.push(t.fg("dim", `  … ${g.unconfirmed.length - shown.length} more unconfirmed`));
		}
		for (const b of g.blocked) {
			lines.push(`  ${t.fg("error", `blocked ${b.kind}`)} ${oneLine(b.text, expanded ? 400 : 100)}`);
		}
	}
	// Every run with a count says it, an instant one included.
	if (g?.pdf) lines.push(t.fg("muted", `pdf: ${g.pdf}`));
	if (g) for (const line of imageLines(g)) lines.push(t.fg("muted", line));
	if (g?.revisits?.length) {
		for (const line of revisitCount(o)) lines.push(t.fg("muted", line));
		if (expanded) {
			// Whole, for the terminal to wrap: the outcome follows the address,
			// and two addresses may differ only at their end.
			for (const line of revisitLines(g.revisits)) lines.push(t.fg("muted", oneLine(line, Infinity)));
		}
	}
	if (o.checkpoint) {
		// The card is all a /research run shows after a stop (no agent turn
		// follows one): it says how to go on, as the text did.
		lines.push(t.fg("muted", `checkpoint: ${o.checkpoint}`));
		lines.push(t.fg("muted", "/research-resume continues it without repeating finished searches"));
	}
	if (d.usage?.tokens) {
		lines.push(t.fg("muted", `used ${count(d.usage.tokens)} tokens${costText(d.usage.cost)}`));
	}
	lines.push(...filesLines(o.artifacts, expanded, t));
	return lines;
}

// sourcesLine is the card's count of sources, and of those the report
// cites when that can be told (see citedCount in result.ts).
export function sourcesLine(sources: number, cited: number | undefined): string {
	const n = `${sources} ${sources === 1 ? "source" : "sources"}`;
	return cited === undefined ? n : `${n}, ${cited} cited`;
}
