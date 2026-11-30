// The knowledge base of saved runs: `drsh kb search|show|check --json`, read offline.
// It needs a drsh new enough to have the command, and nothing else: no
// model, no bridge, no search service. Its results are what earlier runs
// saved, kept apart from a live run's (result.ts).

import type { PlainResult } from "./runner.ts";

// maxModelChars bounds what one kb call hands the model, on top of the
// CLI's own bounds: runPlain buffers all of stdout, and a show carries a
// page's whole saved text (up to 40000 bytes).
export const maxModelChars = 12_000;

export type KBRequest = { action: "search"; query: string; limit?: number } | { action: "show"; id: string } | { action: "check"; question: string };

// kbArgs is the drsh command line for r against the runs under root.
export function kbArgs(r: KBRequest, root: string): string[] {
	// The value goes after "--": a query starting with "-" is not a flag.
	if (r.action === "show") return ["kb", "show", `--reports=${root}`, "--json", "--", r.id];
	if (r.action === "check") return ["kb", "check", `--reports=${root}`, "--json", "--", r.question];
	const args = ["kb", "search", `--reports=${root}`, "--json"];
	if (r.limit !== undefined) args.push(`--limit=${r.limit}`);
	return [...args, "--", r.query];
}

type RunInfo = { path: string; question: string; title: string | null; run_date: string | null; instant: boolean; fact_checked: boolean };

type Hit = {
	id: string | null;
	url: string | null;
	title: string | null;
	search_query: string | null;
	status: string | null;
	cited: boolean | null;
	text_kind: string | null;
	match: { metadata: boolean; page: boolean; coverage: number };
	excerpt: string | null;
	run: RunInfo;
};

export type SearchResult = {
	kb: 1;
	query: string;
	root: string;
	results: { url: string | null; best: Hit; other_captures: { id: string; path: string; run_date: string | null; matched: boolean }[]; captures_total: number }[];
	skipped: { path: string; reason: string }[];
	error: KBError | null;
};

type Passage = { quote: string; located: boolean; verdict: { id: string; status: string; reason?: string } | null; claim: { id: string; claim: string; status: string } | null };

export type Capture = {
	id: string;
	path: string;
	url: string;
	title: string | null;
	search_query: string | null;
	status: string | null;
	cited: boolean | null;
	text_kind: string | null;
	text: string | null;
	run: RunInfo;
	passages_available: boolean;
	passages: Passage[];
};

export type ShowResult = { kb: 1; capture: Capture | null; error: KBError | null };

// An earlier run of the same question: complete, failed (saved with an
// error, its report incomplete) or stopped (a checkpoint, resumable).
type Asked = { path: string; question: string; title: string | null; run_date: string | null; state: "complete" | "failed" | "stopped" };

export type CheckResult = { kb: 1; question: string; root: string; runs: Asked[]; total: number; skipped: { path: string; reason: string }[]; error: KBError | null };

type Answer = SearchResult | ShowResult | CheckResult;

type KBError = { code: string; message: string };

// readKB is drsh's answer, or the reason there is none, in the order
// that tells them apart: a stop, a drsh without the command, a usage error
// (no JSON on stdout), the envelope's own error, then an envelope this
// extension does not know.
export function readKB<T extends Answer>(r: PlainResult, action: KBRequest["action"]): T {
	if (r.aborted) throw new Error("research_kb was cancelled");
	const stdout = r.stdout.trim();
	if (r.code !== 0 && /unknown command "kb"/.test(r.stderr)) {
		throw new Error("this drsh has no kb command: run `drsh update` (drsh 0.44.0 or newer).");
	}
	if (stdout === "") {
		throw new Error(`drsh kb: ${r.stderr.trim().replace(/^Error: /, "") || `exit ${r.code}`}`);
	}
	let out: T;
	try {
		out = JSON.parse(stdout) as T;
	} catch {
		throw new Error(`drsh kb printed something that is not its JSON: ${stdout.slice(0, 200)}`);
	}
	if (out?.kb !== 1) {
		throw new Error(`drsh kb answered in a format this extension does not know (kb ${String(out?.kb)}): update the extension.`);
	}
	if (out.error) {
		const again = out.error.code === "stale_capture" ? " Search again for a current ID." : "";
		throw new Error(`drsh kb: ${out.error.message} (${out.error.code}).${again}`);
	}
	// An answer must be whole: the formatters read every field below.
	const whole = action === "search" ? wholeSearch(out as SearchResult) : action === "check" ? wholeCheck(out as CheckResult) : wholeCapture((out as ShowResult).capture);
	if (r.code !== 0 || !whole) {
		throw new Error(`drsh kb gave an incomplete answer (exit ${r.code}): ${stdout.slice(0, 200)}`);
	}
	return out;
}

const isObject = (v: unknown): v is Record<string, unknown> => typeof v === "object" && v !== null;
const wholeRun = (v: unknown) => isObject(v) && typeof v.question === "string" && typeof v.path === "string";

function wholeSearch(s: SearchResult): boolean {
	return (
		Array.isArray(s.results) &&
		Array.isArray(s.skipped) &&
		s.results.every((g) => isObject(g) && isObject(g.best) && wholeRun(g.best.run) && isObject(g.best.match) && Array.isArray(g.other_captures))
	);
}

const states = new Set(["complete", "failed", "stopped"]);

function wholeCheck(c: CheckResult): boolean {
	return (
		typeof c.question === "string" &&
		typeof c.root === "string" &&
		Array.isArray(c.runs) &&
		Array.isArray(c.skipped) &&
		Number.isInteger(c.total) &&
		c.total >= c.runs.length &&
		c.runs.every((r) => wholeRun(r) && states.has(r.state) && (r.run_date === null || typeof r.run_date === "string"))
	);
}

// unread is what a check could not read, said beside its answer: a run
// among those files may be of this question, so "none" is not certain.
function unread(res: CheckResult): string | undefined {
	const n = res.skipped.length;
	return n ? `${n} saved file${n === 1 ? "" : "s"} could not be read, so a run among them may be missed` : undefined;
}

function wholeCapture(c: unknown): boolean {
	return isObject(c) && typeof c.url === "string" && wholeRun(c.run) && Array.isArray(c.passages);
}

const date = (d: string | null) => (d ? d.slice(0, 10) : "date unknown");

function textLabel(kind: string | null): string {
	switch (kind) {
		case "page_text":
			return "page text saved";
		case "search_snippet":
			return "only a search snippet saved (the page could not be read)";
		case null:
			return "no text saved";
	}
	return "saved text of unknown kind";
}

function excerptLabel(kind: string | null): string {
	if (kind === "page_text") return "saved page text";
	if (kind === "search_snippet") return "saved search snippet";
	return "saved text of unknown kind";
}

function citedLabel(c: boolean | null): string {
	if (c === null) return "cited: unknown";
	return c ? "cited in that run's report" : "retrieved, not cited";
}

// searchText is a search's results as the model reads them: each page with
// its run and date, what was saved, and the ID to show it by.
export function searchText(res: SearchResult): string {
	if (res.results.length === 0) {
		return `No saved run under ${res.root} has a source mentioning "${res.query}". Only runs saved under that folder are searched.`;
	}
	const lines = [
		`Saved sources mentioning "${res.query}" (from earlier runs under ${res.root}; text is what the page said at the run date, not now):`,
	];
	res.results.forEach((g, i) => {
		const h = g.best;
		lines.push("", `${i + 1}. ${h.title ?? h.url ?? "(untitled)"}${h.url ? ` — ${h.url}` : ""}`);
		lines.push(`   run: ${h.run.question} · run date ${date(h.run.run_date)}${h.run.fact_checked ? "" : " · not fact-checked"}`);
		lines.push(`   ${citedLabel(h.cited)} · ${textLabel(h.text_kind)}`);
		if (h.excerpt) lines.push(`   excerpt (${excerptLabel(h.text_kind)}, not a verified quote): ${h.excerpt.replace(/\s+/g, " ").slice(0, 400)}`);
		if (h.id) lines.push(`   id: ${h.id}`);
		if (g.captures_total > 1) lines.push(`   saved by ${g.captures_total} runs; others: ${g.other_captures.map((o) => `${date(o.run_date)} ${o.id}`).join(", ")}`);
	});
	if (res.skipped.length) lines.push("", `${res.skipped.length} file(s) could not be read and were skipped.`);
	return cap(lines.join("\n"));
}

// showText is one capture as the model reads it: provenance, the
// fact-check's quotes with verdict and claim status kept apart, then the
// saved text, cut to what is left of the cap.
export function showText(res: ShowResult): string {
	const c = res.capture!;
	const lines = [
		`${c.title ?? c.url}\n${c.url}`,
		`From an earlier run: ${c.run.question} · run date ${date(c.run.run_date)} · ${c.path}`,
		`${citedLabel(c.cited)} · status ${c.status ?? "unknown"} · ${textLabel(c.text_kind)}${c.run.fact_checked ? "" : " · not fact-checked"}`,
	];
	if (!c.passages_available) lines.push("", "This run predates linking fact-check quotes to sources.");
	else if (c.passages.length === 0) lines.push("", "The fact-check quoted nothing from this source.");
	else lines.push("", "Fact-check quotes from this source:");
	for (const p of c.passages) {
		lines.push(`- "${p.quote}" (${p.located ? "found in the saved text" : "NOT found in the saved text"})`);
		if (!p.verdict) {
			lines.push("  (its verdict is not linked in this run)");
			continue;
		}
		lines.push(`  checker's verdict on ${p.verdict.id}: ${p.verdict.status}`);
		lines.push(p.claim ? `  claim: ${p.claim.claim} — the run concluded: ${p.claim.status || "unknown"}` : "  (the claim it judged is not linked in this run)");
	}
	const head = lines.join("\n");
	if (c.text === null) return cap(`${head}\n\nNo text was saved for this source.`);
	const label =
		c.text_kind === "page_text"
			? "Saved page text (what the page said at the run date)"
			: c.text_kind === "search_snippet"
				? "Saved search snippet (the page itself could not be read)"
				: "Saved text of unknown kind";
	return cap(`${head}\n\n${label}:\n${c.text}`);
}

const stateLabel = { complete: "complete", failed: "failed, report incomplete", stopped: "stopped, can be resumed" } as const;

function askedLine(r: Asked): string {
	return `${date(r.run_date)} · ${stateLabel[r.state] ?? r.state} · ${r.path}`;
}

// checkText is a check as the model reads it: whether this exact question
// was researched before, and each run, newest first.
export function checkText(res: CheckResult): string {
	const note = unread(res);
	if (res.total === 0) {
		const scope = `(the same question; a reworded one is found by action search)`;
		if (!note) return `"${res.question}" was not researched before under ${res.root} ${scope}.`;
		return `No earlier run of "${res.question}" under ${res.root} ${scope}. But ${note}.`;
	}
	const lines = [`"${res.question}" was researched before: ${res.total} run(s) under ${res.root}, newest first:`];
	for (const r of res.runs) lines.push(`- ${askedLine(r)}`);
	if (res.total > res.runs.length) lines.push(`- and ${res.total - res.runs.length} older`);
	if (note) lines.push(`(${note}.)`);
	return cap(lines.join("\n"));
}

// earlierLines is a check as the plan review shows it, under the plan:
// nothing when the question is new, otherwise the count and the newest
// runs. It informs, before the user approves; the run searches afresh
// either way, and nothing of the earlier runs reaches it.
export function earlierLines(res: CheckResult, most = 3): string[] {
	const note = unread(res);
	if (res.total === 0) return note ? ["", `No earlier run of this question found, but ${note}`] : [];
	const lines = ["", `Researched before: ${res.total} earlier run${res.total === 1 ? "" : "s"} of this question (this run searches afresh)`];
	for (const r of res.runs.slice(0, most)) lines.push(`  ${askedLine(r)}`);
	if (res.total > Math.min(most, res.runs.length)) lines.push(`  and ${res.total - Math.min(most, res.runs.length)} more`);
	if (note) lines.push(`  (${note})`);
	return lines;
}

function cap(text: string): string {
	if (text.length <= maxModelChars) return text;
	return `${text.slice(0, maxModelChars)}\n…[cut at ${maxModelChars} characters]`;
}
