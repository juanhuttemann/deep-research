// The knowledge base of saved runs: `drsh kb search|show|check|list --json`, read offline.
// It needs a drsh new enough to have the command, and nothing else: no
// model, no bridge, no search service. Its results are what earlier runs
// saved, kept apart from a live run's (result.ts).

import { resolve } from "node:path";
import type { PlainResult } from "./runner.ts";
import { parseBool } from "./settings.ts";

// maxModelChars bounds what one kb call hands the model, on top of the
// CLI's own bounds: runPlain buffers all of stdout, and a show carries a
// page's whole saved text (up to 40000 bytes).
export const maxModelChars = 12_000;

// KBFilter narrows a search to the sources that pass every filter set.
export type KBFilter = { domains?: string[]; cited?: boolean; full_text?: boolean };

// searchDefault matches drsh kb search's default --limit, searchMaxLimit its ceiling.
const searchDefault = 10;
export const searchMaxLimit = 100;

// latest asks for the newest run in place of run: the extension puts its path
// in run before the search (index.ts), so drsh never sees it.
export type KBSearch = { action: "search"; query?: string; run?: string; latest?: boolean; limit?: number } & KBFilter;

// runStates are the states drsh saves a run in: finished, saved with an
// error, or stopped before its report (a checkpoint, resumable).
export const runStates = ["complete", "failed", "stopped"] as const;
export type RunState = (typeof runStates)[number];

export const runModes = ["quick", "standard", "deep", "instant"] as const;
export const runConfidences = ["high", "medium", "low", "unchecked", "unknown"] as const;

export type KBList = {
	action: "list";
	state?: RunState;
	limit?: number;
	query?: string;
	model?: string;
	mode?: (typeof runModes)[number];
	confidence?: (typeof runConfidences)[number];
	blocked?: boolean;
};

export type KBRequest = KBSearch | KBList | { action: "show"; id: string } | { action: "check"; question: string };

// kbArgs is the drsh command line for r against the runs under root.
export function kbArgs(r: KBRequest, root: string): string[] {
	// The value goes after "--": a query starting with "-" is not a flag.
	if (r.action === "show") return ["kb", "show", `--reports=${root}`, "--json", "--", r.id];
	if (r.action === "check") return ["kb", "check", `--reports=${root}`, "--json", "--", r.question];
	if (r.action === "list") {
		// The limit is always named: without a flag of its own, a drsh before
		// `kb list` prints kb's help and succeeds, and noList could not tell.
		const args = ["kb", "list", `--reports=${root}`, "--json"];
		if (r.state) args.push(`--state=${r.state}`);
		if (r.query?.trim()) args.push(`--query=${r.query.trim()}`);
		if (r.model?.trim()) args.push(`--model=${r.model.trim()}`);
		if (r.mode) args.push(`--mode=${r.mode}`);
		if (r.confidence) args.push(`--confidence=${r.confidence}`);
		if (r.blocked) args.push("--blocked");
		return [...args, `--limit=${r.limit ?? listDefault}`];
	}
	const args = ["kb", "search", `--reports=${root}`, "--json"];
	if (r.run?.trim()) args.push(`--run=${r.run.trim()}`);
	const limit = r.limit ?? (r.run?.trim() && !r.query?.trim() ? searchMaxLimit : undefined);
	if (limit !== undefined) args.push(`--limit=${limit}`);
	// Only what is set is named: a drsh without the filters still searches.
	if (r.domains?.length) args.push(`--domains=${r.domains.join(",")}`);
	if (r.cited) args.push("--cited");
	if (r.full_text) args.push("--full-text");
	return r.query?.trim() ? [...args, "--", r.query] : args;
}

// listLimit is the most runs drsh lists in one answer, listDefault how many
// it lists unasked.
export const listLimit = 100;
const listDefault = 20;

// listNeeds is the first drsh with `kb list`.
export const listNeeds = "0.76.0";

// noList says that drsh has no `kb list`: 0.44 to 0.75 stop at
// its flag, older ones do not know kb.
export function noList(r: PlainResult): boolean {
	return r.code !== 0 && r.stdout.trim() === "" && /unknown flag: --(state|limit)\b|unknown command "(kb|list)"/.test(r.stderr);
}

const searchOptions = "the options are --run, --latest, --domains, --cited and --full-text, before the query (-- ends them)";

// parseSearch reads `/research-kb --run path --domains a,b --cited --full-text words`.
// Options come first; from the first other word, or past a "--", the text
// is the query as typed. Query may be omitted when --run or --latest is given.
export function parseSearch(input: string): KBSearch {
	const r: KBSearch = { action: "search", query: "" };
	let rest = input.trim();
	// next takes the first word off what is left.
	const next = () => {
		const w = /^\S*/.exec(rest)![0];
		rest = rest.slice(w.length).trimStart();
		return w;
	};
	const takeRun = (raw: string, joined: boolean): string => {
		if (!raw || /^\s/.test(raw) || (!joined && raw.startsWith("--"))) {
			throw new Error("--run needs a run folder or .json path");
		}
		const q = raw[0];
		if (q === '"' || q === "'") {
			const end = raw.indexOf(q, 1);
			if (end < 0) throw new Error("--run needs a closing quote");
			if (end + 1 < raw.length && !/\s/.test(raw[end + 1])) {
				throw new Error("--run needs whitespace after the closing quote");
			}
			const path = raw.slice(1, end).trim();
			if (!path) throw new Error("--run needs a run folder or .json path");
			rest = raw.slice(end + 1).trimStart();
			return path;
		}
		const path = /^\S+/.exec(raw)![0];
		rest = raw.slice(path.length).trimStart();
		return path;
	};
	while (rest.startsWith("--")) {
		const before = rest;
		const w = next();
		if (w === "--") break;
		const eq = w.indexOf("=");
		const name = eq < 0 ? w : w.slice(0, eq);
		const value = eq < 0 ? undefined : w.slice(eq + 1);
		if (name === "--run") {
			r.run = takeRun(eq < 0 ? rest : before.slice(eq + 1), eq >= 0);
		} else if (name === "--domains") {
			// An option after it is not its value.
			const list = value ?? (rest.startsWith("--") ? "" : next());
			const sites = list.split(",").map((d) => d.trim()).filter(Boolean);
			if (!sites.length) throw new Error("--domains needs one or more sites, comma-separated: --domains go.dev,github.com");
			r.domains = [...(r.domains ?? []), ...sites];
		} else if (name === "--cited" || name === "--full-text" || name === "--latest") {
			const on = value === undefined ? "true" : parseBool(value);
			if (!on) throw new Error(`${name}: ${JSON.stringify(value)} is not true or false`);
			r[name === "--cited" ? "cited" : name === "--latest" ? "latest" : "full_text"] = on === "true";
		} else {
			throw new Error(`unknown option ${name}; ${searchOptions}`);
		}
	}
	if (r.latest && r.run) throw new Error("use either --latest or --run, not both");
	if (!rest && !r.run && !r.latest) throw new Error("the search needs words to look for, after its options");
	r.query = rest;
	return r;
}

const listOptions = "the options are --state, --limit, --query (-q), --model, --mode, --confidence and --blocked (to search for the word, /research-kb -- list)";

function listChoice<T extends string>(name: string, value: string, choices: readonly T[]): T {
	const choice = choices.find((s) => s === value.toLowerCase());
	if (!choice) throw new Error(`${name} needs one of ${choices.join(", ")}`);
	return choice;
}

// "list" followed by another word is a search.
export function parseList(input: string): KBList | undefined {
	const [head, ...words] = input.trim().split(/\s+/);
	const nextIsOption = () => words[0]?.startsWith("--") || /^-q(?:=|$)/.test(words[0] ?? "");
	if (head !== "list" || (words.length && !nextIsOption())) return undefined;
	// Pi passes the command as text. unquoted keeps the words of a value that
	// opens with a quote together up to the closing one, and drops both; a
	// value without a quote gives undefined.
	const unquoted = (name: string, value: string): string | undefined => {
		const quote = /^["']/.exec(value)?.[0];
		if (!quote) return undefined;
		let text = value.slice(1);
		while (words.length && !text.endsWith(quote)) text += ` ${words.shift()}`;
		if (!text.endsWith(quote)) throw new Error(`${name} needs a closing quote`);
		return text.slice(0, -1).trim();
	};
	const r: KBList = { action: "list" };
	while (words.length) {
		const [, name, joined] = /^([^=]*)(?:=(.*))?$/.exec(words.shift()!)!;
		const value = joined ?? (nextIsOption() ? "" : (words.shift() ?? ""));
		if (name === "--query" || name === "-q") {
			let query = unquoted(name, value);
			if (query === undefined) {
				// Without quotes, the words up to the next option are the query.
				query = value;
				while (words.length && !nextIsOption()) query += ` ${words.shift()}`;
				query = query.trim();
			}
			if (!query) throw new Error(`${name} needs words to look for`);
			r.query = query;
		} else if (name === "--model") {
			const model = unquoted(name, value) ?? value.trim();
			// A quote left open runs on to a later option's quote: no model name has one.
			if (/^["']/.test(value) && model.includes(value[0])) throw new Error("--model needs a closing quote");
			if (!model) throw new Error("--model needs a model name or part of one");
			r.model = model;
		} else if (name === "--blocked") {
			const on = joined === undefined && !value ? "true" : parseBool(value);
			if (!on) throw new Error("--blocked needs true or false");
			r.blocked = on === "true";
		} else if (name === "--state") {
			r.state = listChoice(name, value, runStates);
		} else if (name === "--mode") {
			r.mode = listChoice(name, value, runModes);
		} else if (name === "--confidence") {
			r.confidence = listChoice(name, value, runConfidences);
		} else if (name === "--limit") {
			const n = /^\d+$/.test(value) ? Number(value) : 0;
			if (n < 1 || n > listLimit) throw new Error(`--limit needs a number from 1 to ${listLimit}`);
			r.limit = n;
		} else {
			throw new Error(`list does not take ${name}; ${listOptions}`);
		}
	}
	return r;
}

// filterNote names the filters a search used, "" for none.
function filterNote(f: KBFilter): string {
	const on: string[] = [];
	if (f.domains?.length) on.push(`on ${f.domains.join(", ")}`);
	if (f.cited) on.push("cited in its run's report");
	if (f.full_text) on.push("saved with the page's text");
	return on.join(", ");
}

// Skip is a file drsh passed over, and why.
type Skip = { path: string; reason: string };

type RunInfo = { path: string; question: string; title: string | null; run_date: string | null; instant: boolean; fact_checked: boolean };

type Hit = {
	id: string | null;
	short_id?: string | null;
	url: string | null;
	title: string | null;
	search_query: string | null;
	status: string | null;
	cited: boolean | null;
	text_kind: string | null;
	match: { metadata: boolean; page: boolean; coverage: number; missing?: string[] };
	excerpt: string | null;
	run: RunInfo;
};

export type SearchResult = {
	kb: 1;
	query: string;
	root: string;
	results: { url: string | null; best: Hit; other_captures: { id: string; short_id?: string; path: string; run_date: string | null; matched: boolean }[]; captures_total: number }[];
	skipped: Skip[];
	unread?: number;
	error: KBError | null;
};

type Passage = { quote: string; located: boolean; verdict: { id: string; status: string; reason?: string } | null; claim: { id: string; claim: string; status: string } | null };

export type Capture = {
	id: string;
	short_id?: string;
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
// depth, confidence and blocked (the conclusions and recommendations the
// fact-check did not approve) are null where the run's file does not say,
// and absent from a drsh older than them.
export type Asked = {
	path: string;
	question: string;
	title: string | null;
	run_date: string | null;
	state: RunState;
	model?: string | null;
	depth?: string | null;
	confidence?: string | null;
	blocked?: number | null;
};

export type CheckResult = { kb: 1; question: string; root: string; runs: Asked[]; total: number; related?: Asked[]; skipped: Skip[]; unread?: number; error: KBError | null };

// ListResult is the saved runs in the state asked for: total counts them
// all, runs holds the newest.
export type ListResult = { kb: 1; root: string; runs: Asked[]; total: number; skipped: Skip[]; unread?: number; error: KBError | null };

type Answer = SearchResult | ShowResult | CheckResult | ListResult;

type KBError = { code: string; message: string };

// readKB is drsh's answer, or the reason there is none, in the order
// that tells them apart: a stop, a drsh without the command, its list or
// the search filters, a usage error (no JSON on stdout), the envelope's
// own error, then an envelope this extension does not know.
export function readKB<T extends Answer>(r: PlainResult, action: KBRequest["action"]): T {
	if (r.aborted) throw new Error("research_kb was cancelled");
	if (action === "list" && noList(r)) {
		throw new Error(`this drsh cannot list saved runs: run \`drsh update\` (drsh ${listNeeds} or newer).`);
	}
	const stdout = r.stdout.trim();
	if (action === "list" && r.code !== 0 && stdout === "" && /unknown flag: --model\b/.test(r.stderr)) {
		throw new Error("this drsh cannot filter saved runs by model: run `drsh update`, or list without --model.");
	}
	if (action === "list" && r.code !== 0 && stdout === "" && /unknown flag: --(query|mode|confidence|blocked)\b/.test(r.stderr)) {
		throw new Error("this drsh cannot filter saved runs by query, mode, confidence or blocked claims: run `drsh update` (drsh 0.78.0 or newer), or list without these filters.");
	}
	if (r.code !== 0 && /unknown command "kb"/.test(r.stderr)) {
		throw new Error("this drsh has no kb command: run `drsh update` (drsh 0.44.0 or newer).");
	}
	if (r.code !== 0 && stdout === "" && /unknown flag: --run\b/.test(r.stderr)) {
		throw new Error("this drsh cannot search or list a single run: run `drsh update` (drsh 0.86.0 or newer).");
	}
	if (r.code !== 0 && stdout === "" && /unknown flag: --(domains|cited|full-text)\b/.test(r.stderr)) {
		throw new Error("this drsh cannot filter saved sources by site, cited or full text: run `drsh update` (drsh 0.75.0 or newer), or search without the filters.");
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
	const whole = isWhole(out, action);
	if (r.code !== 0 || !whole) {
		throw new Error(`drsh kb gave an incomplete answer (exit ${r.code}): ${stdout.slice(0, 200)}`);
	}
	return out;
}

function isWhole(out: Answer, action: KBRequest["action"]): boolean {
	if (action === "search") return wholeSearch(out as SearchResult);
	if (action === "check") return wholeCheck(out as CheckResult);
	if (action === "list") return wholeRuns(out as ListResult);
	return wholeCapture((out as ShowResult).capture);
}

const isObject = (v: unknown): v is Record<string, unknown> => typeof v === "object" && v !== null;
const wholeRun = (v: unknown) => isObject(v) && typeof v.question === "string" && typeof v.path === "string";

const wholeCount = (n: unknown) => n === undefined || (Number.isInteger(n) && (n as number) >= 0);

function wholeSearch(s: SearchResult): boolean {
	return (
		Array.isArray(s.results) &&
		Array.isArray(s.skipped) &&
		wholeCount(s.unread) &&
		s.results.every((g) => isObject(g) && isObject(g.best) && wholeRun(g.best.run) && isObject(g.best.match) && Array.isArray(g.other_captures))
	);
}

const states = new Set<string>(runStates);
const optional = (v: unknown, ok: (v: unknown) => boolean) => v === undefined || v === null || ok(v);
const isString = (v: unknown) => typeof v === "string";
const wholeAsked = (r: unknown) =>
	wholeRun(r) &&
	states.has((r as Asked).state) &&
	((r as Asked).run_date === null || typeof (r as Asked).run_date === "string") &&
	optional((r as Asked).model, isString) &&
	optional((r as Asked).depth, isString) &&
	optional((r as Asked).confidence, isString) &&
	optional((r as Asked).blocked, wholeCount);

function wholeCheck(c: CheckResult): boolean {
	return (
		typeof c.question === "string" &&
		(c.related === undefined || (Array.isArray(c.related) && c.related.every(wholeAsked))) &&
		wholeRuns(c)
	);
}

function wholeRuns(c: CheckResult | ListResult): boolean {
	return (
		typeof c.root === "string" &&
		Array.isArray(c.runs) &&
		Array.isArray(c.skipped) &&
		wholeCount(c.unread) &&
		Number.isInteger(c.total) &&
		c.total >= c.runs.length &&
		c.runs.every(wholeAsked)
	);
}

// unread counts the files that may be runs and could not be read: drsh's
// own count, or every skipped file from a drsh that gives none (0.44.0,
// whose not_a_run held runs of another version too).
const unread = (res: SearchResult | CheckResult | ListResult) => res.unread ?? res.skipped.length;

// unreadNote says that beside an answer: a run among those files may be
// missed, so "none" is not certain.
export function unreadNote(res: SearchResult | CheckResult | ListResult): string | undefined {
	const n = unread(res);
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
// its run and date, what was saved, and the ID to show it by, as ref names
// it. Only whole results that fit the cap are shown, and only theirs are
// named: cut to size afterwards, a name could lose its last digit and be
// another capture's, and one past the cut was given and never seen. An
// empty answer names the filters: without them it reads as nothing saved.
export type KBSearchScope = KBFilter & { run?: string; limit?: number };

export function searchText(res: SearchResult, ref: (id: string) => string = identity, filter: KBSearchScope = {}): string {
	if (res.results.length === 0) {
		const note = unreadNote(res);
		const only = filterNote(filter);
		const suffix = only ? ` that is ${only}. A search without the filters may find others` : "";
		if (filter.run) {
			const what = res.query ? ` mentions "${res.query}"` : "";
			return `No saved source in ${filter.run}${what}${suffix}.${note ? ` But ${note}.` : ""}`;
		}
		if (!res.query) {
			return `No saved source under ${res.root}${suffix}. Only runs saved under that folder are searched.${note ? ` But ${note}.` : ""}`;
		}
		return `No saved run under ${res.root} has a source mentioning "${res.query}"${suffix}. Only runs saved under that folder are searched.${note ? ` But ${note}.` : ""}`;
	}
	const n = shownCount(res, ref !== identity, filter);
	// Each result's own capture is named first, in order, so the results
	// read r1, r2, r3 and their other captures come after.
	for (const g of res.results.slice(0, n)) if (g.best.id) ref(g.best.id);
	// Not one fits: a page of no use to the model, said rather than cut.
	if (n > 0) return searchLines(res, n, ref, filter);
	return res.query
		? `The results for that query are too long to show: search for something narrower. ${res.results.length} page(s) matched.`
		: `The saved sources in that run are too long to show: search with a query or filter. ${res.results.length} page(s) matched.`;
}

const identity = (id: string) => id;

// shownCount is how many of a search's results fit the cap, measured, when
// they are named, with a name longer than any given.
function shownCount(res: SearchResult, named: boolean, filter: KBSearchScope = {}): number {
	let n = res.results.length;
	while (n > 0 && searchLines(res, n, named ? () => "r999999" : identity, filter).length > maxModelChars) n--;
	return n;
}

// shownPages are the pages a search showed the agent under names, each by
// its result's own capture: what it could have been asked to revisit.
// coverage is the share of the query's words the page held.
export function shownPages(res: SearchResult, filter: KBSearchScope = {}): { id: string; url: string; position: number; coverage: number }[] {
	return res.results.slice(0, shownCount(res, true, filter)).flatMap((g, i) =>
		g.best.id && g.best.url ? [{ id: g.best.id, url: g.best.url, position: i + 1, coverage: res.query ? (g.best.match?.coverage ?? 1) : 1 }] : [],
	);
}

// Only affirmative commands trigger the reread picker. A mention of a
// page or a phrase like "do not reread" is not a selection.
export function rereadTargets(text: string, hasOffer: boolean): string[] {
	const prose = text.replace(/```[\s\S]*?```|^\s*>[^\n]*/gm, "");
	return [...prose.matchAll(/(?:^\s*|[.!?;\n,]\s*|\band\s+)(?:(?:also|then|please)\s+)*(?:revisit|reread|read again)(?:\s*:\s*|\s+)([^.!?;\n]+?)(?=[.!?;\n]|\band\s+(?:(?:also|then|please)\s+)*(?:revisit|reread|read again)\b|$)/gi)]
		.filter((match) => {
			const prior = prose.slice(0, match.index).split(/[.!?;\n]/).at(-1) ?? "";
			return !/^(?:and\b|,)/i.test(match[0]) || !/^\s*(?:if\s|(?:please\s+)?(?:do not|don't|never)\b)/i.test(prior);
		})
		.map((match) => match[1].trim())
		.filter((target) => /^\W*r\d+\b|\b(?:pages?|sources?|results?|captures?)\b/i.test(target) || (hasOffer && /^(?:them|those|these)$/i.test(target)));
}

const ordinals = ["first", "second", "third", "fourth", "fifth", "sixth", "seventh", "eighth", "ninth", "tenth"];

export function rereadPositions(target: string): number[] | undefined {
	if (!/\b(?:first|second|third|fourth|fifth|sixth|seventh|eighth|ninth|tenth|last|\d+(?:st|nd|rd|th))\b/i.test(target)) return undefined;
	const subject = /^the\s+(.+?)\s+(?:results?|pages?)(?:\s+from\s+(?:that|the last)\s+search)?$/i.exec(target)?.[1];
	if (!subject) return [];
	return subject.toLowerCase().split(/\s*,\s*(?:and\s+)?|\s+and\s+/).map((word) => ordinals.indexOf(word) + 1);
}

function searchLines(res: SearchResult, n: number, ref: (id: string) => string, filter: KBSearchScope = {}): string {
	const run = filter.run;
	const head = res.query
		? run
			? `Saved sources matching "${res.query}" in ${run} (text is what the page said at the run date, not now):`
			: `Saved sources matching "${res.query}" (from earlier runs under ${res.root}; text is what the page said at the run date, not now):`
		: `Saved sources from ${run ?? res.results[0]?.best.run.path ?? res.root} (in citation order; text is what the page said at the run date, not now):`;
	const lines = [head];
	res.results.slice(0, n).forEach((g, i) => {
		const h = g.best;
		lines.push("", `${i + 1}. ${h.title ?? h.url ?? "(untitled)"}${h.url ? ` — ${h.url}` : ""}`);
		if (res.query && h.match.coverage < 1) {
			const missing = h.match.missing?.length ? ` · missing: ${h.match.missing.join(", ")}` : "";
			lines.push(`   partial match · ${Math.round(h.match.coverage * 100)}% of query terms${missing}`);
		}
		lines.push(`   run: ${h.run.question} · run date ${date(h.run.run_date)}${h.run.fact_checked ? "" : " · not fact-checked"}`);
		lines.push(`   ${citedLabel(h.cited)} · ${textLabel(h.text_kind)}`);
		if (h.excerpt) lines.push(`   excerpt (${excerptLabel(h.text_kind)}, not a verified quote): ${h.excerpt.replace(/\s+/g, " ").slice(0, 400)}`);
		if (h.id) lines.push(`   id: ${ref(h.id)}`);
		if (g.captures_total > 1) lines.push(`   saved by ${g.captures_total} runs; others: ${g.other_captures.map((o) => `${date(o.run_date)} ${ref(o.id)}`).join(", ")}`);
	});
	const left = res.results.length - n;
	const capLimit = filter.limit ?? (run ? (res.query ? searchDefault : searchMaxLimit) : undefined);
	const hitLimit = capLimit !== undefined && res.results.length >= capLimit;
	if (left > 0) {
		const extra = hitLimit ? ` (plus any beyond the ${capLimit}-source limit)` : "";
		lines.push(
			"",
			!res.query && run
				? `${left} more page(s) in this run are not shown${extra}: search with a query or filter.`
				: `${left} more page(s) matched and are not shown${extra}: search for something narrower.`,
		);
	} else if (hitLimit) {
		const where = run ? "in this run " : "";
		const hint = filter.limit !== undefined || res.query ? "raise limit, or search with a query or filter" : "search with a query or filter";
		lines.push("", `Reached the ${capLimit}-source limit; more captures may exist ${where}(${hint}).`);
	}
	const note = unreadNote(res);
	if (note) lines.push("", `${note}.`);
	return lines.join("\n");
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

// qualityNote is a run's confidence and, when the fact-check blocked any,
// how many of its conclusions and recommendations, in drsh's words
// (ui.QualityNote): "medium confidence · 2 blocked", "" where its file
// says neither. Depth is left out, as the serve page leaves it out.
export function qualityNote(r: Asked): string {
	const parts: string[] = [];
	if (r.confidence) parts.push(`${r.confidence} confidence`);
	if (r.blocked) parts.push(`${r.blocked} blocked`);
	return parts.join(" · ");
}

function askedLine(r: Asked): string {
	const note = [r.model?.trim(), qualityNote(r)].filter(Boolean).join(" · ");
	return `${date(r.run_date)} · ${stateLabel[r.state] ?? r.state}${note ? ` · ${note}` : ""} · ${r.path}`;
}

// checkText is a check as the model reads it: whether this exact question
// was researched before, and each run, newest first; when there is no exact
// match, any closely related past runs are listed with their verbatim questions.
export function checkText(res: CheckResult): string {
	const note = unreadNote(res);
	if (res.total === 0) {
		const related = res.related ?? [];
		// With related runs listed below, "a reworded one is found by action
		// search" would contradict them; an older drsh sends none and keeps it.
		const scope =
			related.length === 0
				? `(the same question; a reworded one is found by action search)`
				: `(the same question; related wordings are listed below, and action search looks more broadly)`;
		const head = note
			? `No earlier run of "${res.question}" under ${res.root} ${scope}. But ${note}.`
			: `"${res.question}" was not researched before under ${res.root} ${scope}.`;
		if (related.length === 0) return head;
		const lines = [head, "", "Related past runs (different wording; check whether any covers the question):"];
		for (const r of related) lines.push(`- ${askedLine(r)} · "${r.question.replace(/\s+/g, " ").trim()}"`);
		return cap(lines.join("\n"));
	}
	const lines = [`"${res.question}" was researched before: ${res.total} run(s) under ${res.root}, newest first:`];
	for (const r of res.runs) lines.push(`- ${askedLine(r)}`);
	if (res.total > res.runs.length) lines.push(`- and ${res.total - res.runs.length} older`);
	if (note) lines.push(`(${note}.)`);
	return cap(lines.join("\n"));
}

type ListFilter = Omit<KBList, "action" | "limit">;

// listNote names the filters a list used besides the state, "" for none, by
// the same tests kbArgs sends them.
function listNote(f: ListFilter): string {
	const on: string[] = [];
	if (f.query?.trim()) on.push(`query "${f.query.replace(/\s+/g, " ").trim()}"`);
	if (f.model?.trim()) on.push(`model "${f.model.trim()}"`);
	if (f.mode) on.push(`mode ${f.mode}`);
	if (f.confidence) on.push(`confidence ${f.confidence}`);
	if (f.blocked) on.push("blocked");
	return on.join(", ");
}

// listText is the saved runs as the model reads them, newest first, each with
// the full path the tools that take a run need. Only whole runs that fit the
// cap are shown: a path cut short is no path. The filter is the one the list
// was asked with: drsh's total counts only the runs that pass it, so without
// it a filter that left none would read as an empty folder.
export function listText(res: ListResult, filter: ListFilter = {}): string {
	const note = unreadNote(res);
	const kind = filter.state ? `${filter.state} run` : "run";
	if (res.total === 0) {
		const by = listNote(filter);
		return cap(`No saved ${kind} under ${res.root}${by ? ` matches the filters (${by})` : ""}.${note ? ` But ${note}.` : ""}`);
	}
	let n = res.runs.length;
	while (n > 0 && listLines(res, n, kind, note).length > maxModelChars) n--;
	return n > 0 ? listLines(res, n, kind, note) : `The saved runs under ${res.root} are too long to show: ${res.total} found.`;
}

function listLines(res: ListResult, n: number, kind: string, note: string | undefined): string {
	const lines = [`Saved ${kind}s under ${res.root}, newest first (${n} of ${res.total}):`];
	for (const r of res.runs.slice(0, n)) {
		const about = [date(r.run_date), stateLabel[r.state], r.depth, r.model?.trim(), qualityNote(r)].filter(Boolean).join(" · ");
		// A question can be a page long; its start tells the run.
		const name = (r.title?.trim() || r.question).replace(/\s+/g, " ").trim();
		lines.push("", `- ${name.length > 300 ? `${name.slice(0, 300)}…` : name}`, `  ${about}`, `  ${resolve(res.root, r.path)}`);
	}
	if (res.total > n) lines.push("", `${res.total - n} older not shown.`);
	if (note) lines.push("", `${note}.`);
	return lines.join("\n");
}

// earlierLines is a check as the plan review shows it, under the plan:
// nothing when the question is new, otherwise the count and the newest
// runs. It informs, before the user approves; the run searches afresh
// either way, and nothing of the earlier runs reaches it.
export function earlierLines(res: CheckResult, most = 3): string[] {
	const note = unreadNote(res);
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

// Refs are short names for capture IDs, "r1", "r2", …, which research_kb
// search shows in their place. A capture ID is a few hundred characters of
// base64, which an agent had to copy whole from one turn's search into the
// next turn's call; a short name is one it cannot get wrong. A name is the session's: each new capture gets the next
// number, one seen again keeps its own, and a name never changes meaning.
export class Refs {
	private byID = new Map<string, string>();
	private byRef = new Map<string, string>();
	private fresh: [string, string][] = [];

	// Recognize explicit lists in an affirmative reread clause. A page
	// mentioned elsewhere in the question is not a request to reread it.
	requested(target: string): string[] {
		if (!/^`?r\d+\b/i.test(target)) return [];
		const list = /^(?:r\d+\b|`r\d+`)(?:(?:\s*,\s*(?:and\s+)?|\s+and\s+)(?:r\d+\b|`r\d+`))*/i.exec(target)![0];
		const tail = target.slice(list.length);
		if (/^\s*[-/&]|\br\d+\b|\b(?:or|through|to)\s+\d/i.test(tail)) {
			throw new Error('The saved page list is unclear. Ask the user to write "revisit r1 and r3" with the exact IDs.');
		}
		return [...new Set([...list.matchAll(/r\d+/gi)].map(([name]) => this.resolve(name)))];
	}

	// restore takes the names an earlier instance of the extension gave in
	// this conversation: a reload rebuilds the extension and keeps the
	// conversation, where the names still stand.
	restore(pairs: unknown): void {
		if (!Array.isArray(pairs)) return;
		for (const p of pairs) {
			if (!Array.isArray(p) || typeof p[0] !== "string" || typeof p[1] !== "string") continue;
			this.byRef.set(p[0], p[1]);
			this.byID.set(p[1], p[0]);
		}
	}

	// take is the names given since the last take, for saving.
	take(): [string, string][] {
		const out = this.fresh;
		this.fresh = [];
		return out;
	}

	// label is id's name when it has one, else id: naming a capture the
	// agent passed by its full ID would show it a name it never saw.
	label(id: string): string {
		return this.byID.get(id) ?? id;
	}

	// ref is id's short name, given one the first time.
	ref(id: string): string {
		let r = this.byID.get(id);
		if (!r) {
			r = `r${this.byRef.size + 1}`;
			this.byID.set(id, r);
			this.byRef.set(r, id);
			this.fresh.push([r, id]);
		}
		return r;
	}

	// resolve is the capture ID a short name stands for, or x itself when it
	// is a capture ID. A short name this session never gave is an error:
	// guessed, or from another session, it names no capture here.
	resolve(x: string): string {
		const s = x.trim();
		if (!/^r\d+$/i.test(s)) return s;
		const id = this.byRef.get(s.toLowerCase());
		if (!id) throw new Error(`${s} is not an id from this session's research_kb searches: search again for its current id`);
		return id;
	}
}
