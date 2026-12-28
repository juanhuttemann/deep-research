// Writing a finished run's report again in another shape: `drsh reshape`, one
// model call on the run's checked findings. drsh keeps the run and saves the
// new report beside it.

import { isAbsolute, join, sep } from "node:path";
import { initialState, reduce } from "./events.ts";
import type { ResearchDetails } from "./render.ts";
import { kbArgs, listLimit, listNeeds, noList, qualityNote, readKB, unreadNote, type Asked, type ListResult } from "./kb.ts";
import { datedRows, finish, readJSON, written, type Result } from "./research.ts";
import { content, type Outcome } from "./result.ts";
import { runJsonl, runPlain, type JsonlResult } from "./runner.ts";
import { excludedBy, fromParams, settingArg, type Setting } from "./settings.ts";

// reshapeKeys are the settings drsh reshape takes: the shape, in the order
// drsh asks for it (ui.ShapeSettings), then the cap on the call's reasoning,
// which is no part of a report and so is not picked.
const shapeKeys = ["format", "words", "pages", "tables"];
const reshapeKeys = [...shapeKeys, "effort"];

export const reshapeUsage = "Usage: /research-reshape [--format F] [--words N | --pages N] [--tables T] [--effort E] [run-folder | run.json]";

// reshapeSettings are those of drsh's settings a reshape takes: a drsh
// without one (pages, before 0.66) does not offer it here either.
export function reshapeSettings(settings: Setting[]): Setting[] {
	return reshapeKeys.flatMap((k) => settings.filter((s) => s.key === k));
}

// checkShape refuses a length asked two ways, as drsh does, before a model
// or the session's slot is taken for it.
export function checkShape(values: Record<string, string>): Record<string, string> {
	if (Number(values.words ?? 0) > 0 && Number(values.pages ?? 0) > 0) {
		throw new Error("words and pages are one length asked two ways: give one of them");
	}
	return values;
}

// parseReshapeArgs reads what is typed after /research-reshape: the flags,
// before or after the run's path, which can hold spaces and may be quoted.
export function parseReshapeArgs(shape: Setting[], input: string): { values: Record<string, string>; run?: string } {
	const given: Record<string, string> = {};
	const rest = input.replace(/(^|\s)--([^\s=]*)(?:=(\S*)|\s+(\S+))?(?=\s|$)/g, (_m, _lead, name: string, joined?: string, next?: string) => {
		const s = shape.find((x) => x.key === name);
		if (!s) throw new Error(`unknown option --${name}. ${reshapeUsage}`);
		const typed = joined ?? next;
		if (!typed) throw new Error(`--${name} needs a value`);
		// The label a choice is shown by is taken too: --words auto.
		given[s.key] = s.choices.find((c) => c.label === typed)?.value ?? typed;
		return " ";
	});
	const run = rest.trim().replace(/^(["'])(.*)\1$/, "$2");
	return { values: checkShape(fromParams(shape, given)), run: run || undefined };
}

// runShape is the shape the run at path was written in, by setting; undefined
// for one that cannot be read or that drsh will refuse to reshape
// (ui.CanReshape): there is nothing to pick a shape for.
export async function runShape(shape: Setting[], path: string): Promise<Record<string, string> | undefined> {
	const j = (await readJSON(path)) as { instant?: boolean; analysis?: unknown; pages?: object; report_spec?: Record<string, unknown> } | undefined;
	if (!j || j.instant || !j.analysis || !Object.keys(j.pages ?? {}).length) return undefined;
	const out: Record<string, string> = {};
	for (const s of shape) {
		// A part the file leaves out is at its built-in value.
		if (shapeKeys.includes(s.key)) out[s.key] = String(j.report_spec?.[s.key] ?? s.default);
	}
	return out;
}

// SavedReports are the finished runs a user can pick, by path and
// by the row that shows each. note says what the list leaves out, or why it
// is empty; "" for nothing.
export interface SavedReports {
	paths: string[];
	rows: string[];
	note: string;
}

// ReportPurpose is what a report is picked for.
export type ReportPurpose = "reshape" | "watch" | "audit";

// Only reshape needs to read each file to check whether drsh can reshape it.
export async function savedReports(bin: string, root: string, signal: AbortSignal, purpose: ReportPurpose = "reshape"): Promise<SavedReports> {
	const none = (note: string): SavedReports => ({ paths: [], rows: [], note });
	const r = await runPlain(bin, kbArgs({ action: "list", state: "complete", limit: listLimit }, root), { signal });
	if (r.aborted || signal.aborted) return none("");
	if (noList(r)) return none(`picking a saved report needs \`drsh update\` (${listNeeds} or newer)`);
	const res = readKB<ListResult>(r, "list");
	const found: { path: string; run: Asked }[] = [];
	for (const run of res.runs) {
		const path = join(root, run.path);
		if (purpose !== "reshape" || (await runShape([], path))) found.push({ path, run });
		if (signal.aborted) return none("");
	}
	const older = res.total > res.runs.length ? `only the newest ${res.runs.length} were checked, older ones need a path` : "";
	if (!found.length) {
		const report = purpose === "reshape" ? "saved report that can be reshaped" : "saved report";
		return none([`no ${report} was found in ${root}`, older, unreadNote(res)].filter(Boolean).join("; "));
	}
	return { paths: found.map((f) => f.path), rows: datedRows(found.map((f) => ({ at: ranAt(f.run), text: savedText(f.run) }))), note: older };
}

const ranAt = (r: Asked) => (r.run_date ? Date.parse(r.run_date) : undefined);

function savedText(r: Asked): string {
	const about = [r.depth, r.model?.trim(), qualityNote(r)].filter(Boolean).join(" · ");
	return `${r.title?.trim() || r.question}${about ? ` — ${about}` : ""}`;
}

// withShape is the shape with s at v, and what v excludes put at auto.
export function withShape(shape: Record<string, string>, s: Setting, v: string): Record<string, string> {
	return { ...shape, ...excludedBy(s, v), [s.key]: v };
}

// shapeChanges is what the shape picked differs in from the run's own: a
// flag not given keeps the run's.
export function shapeChanges(own: Record<string, string>, picked: Record<string, string>): Record<string, string> {
	return Object.fromEntries(Object.entries(picked).filter(([k, v]) => own[k] !== v));
}

export interface ReshapeCall {
	bin: string;
	settings: Setting[];
	env: Record<string, string>;
	signal?: AbortSignal;
	run: string;
	values: Record<string, string>;
	model?: string;
	update(d: ResearchDetails): void;
}

export function reshapeArgs(settings: Setting[], run: string, values: Record<string, string>): string[] {
	const flags = settings.filter((s) => values[s.key] !== undefined).map((s) => settingArg(s, values[s.key]));
	return ["reshape", "--jsonl", ...flags, "--", run];
}

// failure is how a reshape with no done line ended.
function failure(r: JsonlResult): Pick<Outcome, "status" | "detail"> {
	if (r.aborted) return { status: "cancelled", detail: "stopped before the report was written" };
	const said = r.stderr.trim().slice(-1500);
	if (/unknown command|unknown flag/.test(said)) {
		return { status: "failed", detail: `this drsh cannot do this: run \`drsh update\` (reshape needs 0.56 or newer, pages 0.66). ${said}` };
	}
	return { status: "failed", detail: `drsh exited (code ${r.code}) without a done line${said ? `: ${said}` : ""}` };
}

// reshape runs the call. Only a report that was written has a record: a
// failed or stopped one leaves the session's last report as it was.
export async function reshape(c: ReshapeCall): Promise<Result> {
	// The files drsh names are beside the path it is given: absolute, they
	// are still found when the session is resumed from another directory. Not
	// normalized, which would drop a symlink before a "..".
	const run = isAbsolute(c.run) ? c.run : process.cwd() + sep + c.run;
	const saved = (await readJSON(run)) as { question?: unknown } | undefined;
	const question = typeof saved?.question === "string" && saved.question ? saved.question : `reshape ${c.run}`;
	const details: ResearchDetails = { question, model: c.model, stage: "run", started: Date.now(), state: initialState() };
	c.update(details);
	const r = await runJsonl(c.bin, reshapeArgs(c.settings, run, c.values), {
		env: c.env,
		signal: c.signal,
		onEvent: (e) => {
			details.state = reduce(details.state ?? initialState(), e);
			c.update(details);
		},
	});
	const { o, isError } = r.done
		? await written(r, r.done, { model: c.model, reshaped: run })
		: { o: { ...failure(r), artifacts: [], model: c.model, reshaped: run } as Outcome, isError: !r.aborted };
	const done = finish(details, o, question);
	const wrote = Boolean(o.jsonPath && o.report && !isError && o.status !== "cancelled");
	return { text: content(o), isError, details: done.details, record: wrote ? { ...done.record!, reshaped: true } : undefined };
}
