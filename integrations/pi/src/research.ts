// One research call, stage by stage: the clarifying questions, the plan
// review when asked for, the run, then what it wrote. Each stage is its own
// drsh process on the same endpoint; drsh decides whether there is anything
// to ask (clarify off, instant), so this knows no setting by name.

import { existsSync } from "node:fs";
import { lstat, readdir, readFile, realpath, stat, writeFile } from "node:fs/promises";
import { basename, join, normalize } from "node:path";
import type { Caps } from "./caps.ts";
import { newRunArgs, planRunArgs, refineArgs, resumeArgs, type Answer, type NewRun } from "./args.ts";
import { initialState, reduce, type DrshEvent, type Question } from "./events.ts";
import type { ResearchDetails } from "./render.ts";
import { content, digest, type Digest, type Outcome } from "./result.ts";
import { runJsonl, type JsonlResult } from "./runner.ts";
import type { Setting } from "./settings.ts";

export type Request = { kind: "new"; run: NewRun; review: boolean } | { kind: "resume"; checkpoint: string; caps?: Caps };

export interface Hooks {
	update(d: ResearchDetails): void;
	// ask puts the clarifying questions to the user; absent with no UI, when
	// they go back to the model instead.
	ask?(qs: Question[]): Promise<Answer[] | "stop">;
	// review shows the plan for editing; absent unless a review was asked for.
	// refine has drsh change the plan given as text asks.
	review?(plan: unknown, refine: (plan: unknown, text: string) => Promise<Refined>): Promise<unknown | "stop">;
	// show shows the plan of a run not reviewed, as it starts, so the user
	// sees what it searches and can stop it: a run that started without
	// asking. Not called when a review is.
	show?(plan: unknown): void;
}

// Refined is the changed plan, or why there is none: the review goes on with
// the plan it has.
// A failed change may still have been billed: kept is then the plan as it
// was, carrying what the change took, for the review to go on with.
export type Refined = { plan: unknown } | { failed: string; kept?: unknown };

export interface Call {
	bin: string;
	settings: Setting[];
	env: Record<string, string>;
	signal?: AbortSignal;
	reports: string;
	model?: string;
	req: Request;
	hooks: Hooks;
}

// RunRecord is a finished run, kept for research_ask and resume.
export interface RunRecord {
	question: string;
	json?: string;
	md?: string;
	checkpoint?: string;
	// reports is the folder of a run that got to its research, which
	// /research-watch opens it by.
	reports?: string;
	status: string;
	// request is a run that ended before drsh's first checkpoint, which it
	// writes once the plan is taken: nothing was searched, so resuming it is
	// asking it again, with the settings, answers and approved plan it had.
	request?: NewRun;
	// model is the model picked for this run on the start screen, or named
	// by the agent, when it was not the user's default (provider/id): a
	// resume goes on it, not on the default, another provider or price tier
	// than the user confirmed.
	model?: string;
	// caps are the spending caps the run was given: its checkpoint has none,
	// and resumed without them it ran uncapped.
	caps?: Caps;
	// checkpointFile is checkpoint through any symlink, as it was when the
	// run ended: what a resume's checkpoint is matched to.
	checkpointFile?: string;
	// reshaped marks a finished run's report written again: the last report,
	// but not the last run, so a run stopped before it can still be resumed.
	reshaped?: boolean;
}

export interface Result {
	text: string;
	details: ResearchDetails;
	isError: boolean;
	record?: RunRecord;
	// The extension holds this bill until the agent brings back answers.
	clarifierCost?: unknown;
}

// questionOf is the question a call researches. A resumed run's is in its
// checkpoint, which drsh refuses to resume without one: named by the path,
// the card of a resumed run was titled "resume" and a path it wrapped.
async function questionOf(req: Request): Promise<string> {
	if (req.kind === "new") return req.run.question;
	const saved = (await readJSON(req.checkpoint)) as { question?: unknown } | undefined;
	return typeof saved?.question === "string" && saved.question.trim() ? saved.question : `resume ${req.checkpoint}`;
}

// stage runs one drsh process, folding its events into the view.
async function stage(c: Call, details: ResearchDetails, args: string[]): Promise<JsonlResult> {
	return runJsonl(c.bin, args, {
		env: c.env,
		signal: c.signal,
		onEvent: (e) => {
			details.state = reduce(details.state ?? initialState(), e);
			c.hooks.update(details);
		},
	});
}

function stopped(details: ResearchDetails, why: string): Result {
	details.stage = "done";
	details.outcome = { status: "cancelled", detail: `${why}; web research did not start`, artifacts: [] };
	// Every stop here is before the run: the clarifier or the planner was
	// paid for, the searches were not. "Nothing more was spent" read as
	// nothing spent at all, beside the tokens the planning had used.
	return { text: `deep-research run cancelled: ${why}. Web research did not start. ${noRetry}`, details, isError: false };
}

// noRetry is what the agent is told of a run the user stopped before its
// search: they meant to stop it, and an agent that read a cancellation as a
// failure to work around called deep_research again.
const noRetry = "The user stopped it: do not start or resume it again unless they ask.";

// declined is a run the user stopped before any drsh process started (the
// settings screen closed): not even the planning was paid for.
export function declined(question: string, why: string): Result {
	const details: ResearchDetails = { question, stage: "done", outcome: { status: "cancelled", detail: `${why}; nothing was spent`, artifacts: [] } };
	return { text: `deep-research run cancelled: ${why}. Nothing was spent and web research did not start. ${noRetry}`, details, isError: false };
}

// settingUpSearch is a run held for the local search the user chose to set
// up first: the setup is their next message, read after this result, and
// ends on calling deep_research again.
export function settingUpSearch(question: string): Result {
	const details: ResearchDetails = { question, stage: "done", outcome: { status: "cancelled", detail: "held for the local web search the user chose to set up first; nothing was spent", artifacts: [] } };
	return {
		text: "deep-research did not start: the user chose to set up local web search first. Their request with the steps follows this result; once the search check it names prints `✓ search` with the local SearXNG's address, call deep_research again with the same question.",
		details,
		isError: false,
	};
}

// failedStage is a stage that ended without the output it exists for.
function failedStage(details: ResearchDetails, r: JsonlResult, what: string): Result | undefined {
	if (r.aborted && r.done?.status !== "failed") {
		return stopped(details, `stopped while ${what}`);
	}
	if (r.done?.status === "complete") {
		return undefined;
	}
	const detail = r.done?.detail || `drsh ended without finishing while ${what}${r.stderr ? `: ${r.stderr.trim().slice(-1500)}` : ""}`;
	details.stage = "done";
	details.outcome = { status: "failed", detail, artifacts: [] };
	return { text: `deep-research run failed while ${what}: ${detail}`, details, isError: true };
}

// enter starts a stage of the call: the view's clock counts from here.
function enter(details: ResearchDetails, stage: "clarify" | "plan" | "run"): void {
	details.stage = stage;
	details.started = Date.now();
}

// waiting is the view while the user answers the questions or reviews the
// plan: nothing is working, so no spinner and no clock counting their time.
function waiting(c: Call, details: ResearchDetails): void {
	details.started = undefined;
	c.hooks.update(details);
}

async function clarify(c: Call, run: NewRun, details: ResearchDetails): Promise<Result | undefined> {
	if (run.answers || run.plan) {
		return undefined;
	}
	enter(details, "clarify");
	c.hooks.update(details);
	const r = await stage(c, details, newRunArgs(c.settings, run, c.reports, "clarify"));
	const failed = failedStage(details, r, "asking the clarifying questions");
	if (failed) return failed;
	const qs = r.questions ?? [];
	if (qs.length === 0) {
		// Nothing to ask, but the check was paid for: its cost goes on with
		// no answers, as the page sends it, for the run to count.
		if (r.cost !== undefined) run.answers = { questions: [], answers: [], cost: r.cost };
		return undefined;
	}
	if (!c.hooks.ask) {
		// A finished call: Pi redraws it from these details, and a clock
		// left set would spin there.
		details.started = undefined;
		const list = qs.map((q, i) => `${i + 1}. ${q.text}${q.options?.length ? ` (for example: ${q.options.join(" / ")})` : ""}`);
		return {
			text: [
				"The question leaves open what to research. Nothing was searched yet. These are scope questions. Continue the research through deep_research. Use research_confirm only for an explicit request to open the global approval preference picker.",
				// Answered from the conversation where the user already said
				// it: put to them again, a run that started without asking
				// would stop them for what their request had answered.
				"Answer each of these questions from what the user already said in this conversation where it does; ask the user only the rest. Do not guess an answer they did not give. Then call deep_research again with the same parameters and answers set to [{question, answer}] (an answer may be left out, or use answers: [] to continue without answers):",
				...list,
			].join("\n"),
			details,
			isError: false,
			clarifierCost: r.cost,
		};
	}
	waiting(c, details);
	const answers = await c.hooks.ask(qs);
	if (answers === "stop") {
		return stopped(details, "the clarifying questions were dismissed");
	}
	// The questions' cost goes back with the answers: the run of the plan
	// counts it in its Plan stage.
	run.answers = r.cost === undefined ? { questions: qs, answers } : { questions: qs, answers, cost: r.cost };
	return undefined;
}

// planned is the command line for the run itself: as asked, or the plan the
// user reviewed and maybe edited, which is kept on run.plan.
async function planned(c: Call, run: NewRun, review: boolean, details: ResearchDetails): Promise<string[] | Result> {
	if (run.plan !== undefined) {
		return withPlan(c, run, run.plan);
	}
	const reviewer = review ? c.hooks.review : undefined;
	if (!reviewer && !c.hooks.show) {
		return newRunArgs(c.settings, run, c.reports, "run");
	}
	enter(details, "plan");
	c.hooks.update(details);
	const r = await stage(c, details, newRunArgs(c.settings, run, c.reports, "plan"));
	const failed = failedStage(details, r, "planning");
	if (failed) return failed;
	// Planned as its own step, to be shown before it runs: the run then
	// goes on that plan, so nothing is planned twice.
	if (!reviewer) {
		c.hooks.show?.(r.plan);
		return withPlan(c, run, r.plan);
	}
	// An instant plan is not reviewed, as drsh's own brief does not ask: it
	// searches the question as asked, and drsh puts any plan marked instant
	// back to that, so an edited sub-topic did nothing.
	if ((r.plan as { instant?: unknown } | undefined)?.instant === true) {
		return withPlan(c, run, r.plan);
	}
	waiting(c, details);
	const plan = await reviewer(r.plan, (p, text) => refine(c, details, p, text));
	if (plan === "stop") {
		return stopped(details, "the plan was declined");
	}
	run.plan = plan;
	return withPlan(c, run, plan);
}

// refine is one change asked of the plan under review, on the call's own
// endpoint. A drsh that does not change the plan leaves the review's as it
// was: nothing here ends the call.
async function refine(c: Call, details: ResearchDetails, plan: unknown, text: string): Promise<Refined> {
	const file = join(c.reports, "refine.json");
	try {
		await writeFile(file, JSON.stringify(plan, null, 2));
		enter(details, "plan");
		c.hooks.update(details);
		const r = await stage(c, details, refineArgs(file, c.reports, text, c.req.kind === "new" ? c.req.run.caps : undefined));
		if (r.done?.status === "complete" && r.plan) return { plan: r.plan };
		// The change's calls were billed though it made no plan.
		const kept = r.cost === undefined ? {} : { kept: { ...(plan as object), cost: r.cost } };
		if (r.aborted) return { failed: "stopped", ...kept };
		const why = r.done?.detail || r.stderr.trim().slice(-300) || "drsh ended without a plan";
		// drsh 0.45 and older have no --refine.
		return { failed: /unknown flag: --refine/.test(why) ? "this drsh cannot change a plan in words: run `drsh update` (0.46 or newer)" : why, ...kept };
	} catch (err) {
		return { failed: (err as Error).message };
	} finally {
		waiting(c, details);
	}
}

async function withPlan(c: Call, run: NewRun, plan: unknown): Promise<string[]> {
	const file = join(c.reports, "plan.json");
	await writeFile(file, JSON.stringify(plan, null, 2));
	return planRunArgs(file, c.reports, run.trace, run.caps);
}

// Match drsh's runFile: only a folder's own regular JSON file counts.
// Resolve dot segments before joining so a ".." after a link stays meaningful.
export async function runInFolder(path: string): Promise<string | undefined> {
	const info = await stat(path).catch(() => undefined);
	if (!info?.isDirectory()) return undefined;
	const name = basename(path);
	const dir = normalize(path) !== path || name === ".." || name === "." ? await realpath(path) : path;
	const file = join(dir, basename(dir) + ".json");
	const artifact = await lstat(file).catch(() => undefined);
	if (!artifact?.isFile()) throw new Error(`Expected a regular run file at ${file}`);
	return file;
}

export async function readJSON(path: string | undefined): Promise<unknown> {
	if (!path || !existsSync(path)) return undefined;
	try {
		return JSON.parse(await readFile(path, "utf8"));
	} catch {
		return undefined;
	}
}

// checkpointLeft is the checkpoint a run that ended with no done line left
// on disk. drsh saves it after each step, as <reports>/*.partial.json, and
// names it only in the done line, which a killed run never writes: on
// Windows, where stopping a child process kills it outright, that is every
// stopped run. Each run has a reports directory of its own, so a checkpoint
// there is this run's; a resumed run saves to the checkpoint it resumed. A
// file that is not one drsh can resume from (no question or no plan, as
// replay.Load refuses) is not offered.
async function checkpointLeft(c: Call): Promise<string | undefined> {
	let candidates: string[];
	if (c.req.kind === "resume") {
		candidates = [c.req.checkpoint];
	} else {
		const names = await readdir(c.reports).catch(() => [] as string[]);
		candidates = names.filter((n) => n.endsWith(".partial.json")).map((n) => join(c.reports, n));
	}
	const valid: { path: string; mtime: number }[] = [];
	for (const path of candidates) {
		// A file can go between the read and the stat (a cleanup, an
		// antivirus on Windows): it is then not one to offer.
		const mtime = await stat(path).then((st) => st.mtimeMs, () => undefined);
		if (mtime !== undefined && resumable(await readJSON(path))) {
			valid.push({ path, mtime });
		}
	}
	return valid.sort((a, b) => b.mtime - a.mtime)[0]?.path;
}

function resumable(raw: unknown): boolean {
	const t = raw as { question?: unknown; plan?: unknown } | null | undefined;
	return typeof t?.question === "string" && t.question.trim() !== "" && Array.isArray(t.plan) && t.plan.length > 0;
}

// StoppedRun is a checkpoint found in the runs folder: its question, and
// when it was last saved (ms).
export interface StoppedRun {
	path: string;
	question: string;
	saved: number;
}

// stoppedRuns is the checkpoints under root, one folder deep as the
// extension saves them, newest first: what a new session, or one whose last
// run finished, can resume. A file that is not a checkpoint drsh can resume
// from is passed over, as is a link, which drsh refuses. A run going in
// another session is listed too: the lock file beside a checkpoint outlives
// its run and only the OS lock on it, which Node cannot test, says the run
// is going. drsh tests it and refuses that resume.
export async function stoppedRuns(root: string, signal?: AbortSignal): Promise<StoppedRun[]> {
	const out: StoppedRun[] = [];
	const folders = await readdir(root, { withFileTypes: true }).catch(() => []);
	for (const dir of folders.filter((d) => d.isDirectory())) {
		const names = await readdir(join(root, dir.name)).catch(() => [] as string[]);
		for (const name of names.filter((n) => n.endsWith(".partial.json"))) {
			if (signal?.aborted) return [];
			const path = join(root, dir.name, name);
			const st = await lstat(path).catch(() => undefined);
			if (!st?.isFile()) continue;
			const raw = await readJSON(path);
			if (resumable(raw)) out.push({ path, question: (raw as { question: string }).question, saved: st.mtimeMs });
		}
	}
	return out.sort((a, b) => b.saved - a.saved);
}

// stoppedRows is a line for each run: when it was saved, and its question.
export function stoppedRows(runs: StoppedRun[]): string[] {
	return datedRows(runs.map((r) => ({ at: r.saved, text: r.question })));
}

// datedRows is a line for each run: when, in local time, and its text on one
// line. The list gives back the line picked, so a line already used is
// numbered.
export function datedRows(runs: { at: number | undefined; text: string }[]): string[] {
	const two = (n: number) => String(n).padStart(2, "0");
	const used = new Map<string, number>();
	return runs.map((r) => {
		const d = new Date(r.at ?? NaN);
		const when = Number.isNaN(d.getTime()) ? "date unknown" : `${d.getFullYear()}-${two(d.getMonth() + 1)}-${two(d.getDate())} ${two(d.getHours())}:${two(d.getMinutes())}`;
		const text = r.text.replace(/[\s\p{Cc}]+/gu, " ").trim();
		const n = (used.get(when + text) ?? 0) + 1;
		used.set(when + text, n);
		return `${when}${n > 1 ? ` (${n})` : ""}  ${text}`;
	});
}

// outcome reads what a run's done line says it wrote.
async function outcome(c: Call, r: JsonlResult): Promise<{ o: Outcome; isError: boolean }> {
	const model = c.model;
	const approved = c.req.kind === "new" ? (c.req.run.revisit?.length ?? 0) : undefined;
	if (!r.done) {
		const status = r.aborted ? "cancelled" : "failed";
		const detail = r.aborted
			? "the run was stopped before it could end cleanly"
			: `drsh exited (code ${r.code}) without a done line, so it was killed or crashed${r.stderr ? `: ${r.stderr.trim().slice(-1500)}` : ""}`;
		const checkpoint = await checkpointLeft(c);
		return { o: { status, detail, artifacts: [], model, checkpoint, approved }, isError: !r.aborted };
	}
	return written(r, r.done, { model, approved });
}

// written reads the files a done line names.
export async function written(r: JsonlResult, done: DrshEvent, about: Pick<Outcome, "model" | "approved" | "reshaped">): Promise<{ o: Outcome; isError: boolean }> {
	const artifacts = done.artifacts ?? [];
	const md = artifacts.find((p) => p.endsWith(".md"));
	const json = artifacts.find((p) => p.endsWith(".json") && !p.endsWith(".trace.json"));
	const o: Outcome = {
		status: done.status ?? "failed",
		detail: done.detail,
		artifacts,
		checkpoint: done.checkpoint,
		reportPath: md,
		jsonPath: json,
		...about,
	};
	if (md && existsSync(md)) o.report = await readFile(md, "utf8");
	const raw = await readJSON(json);
	if (raw) o.digest = digest(raw);
	const written = Boolean(o.report && o.digest);
	if (o.status === "complete" && !written) {
		// An export failure only warns; a complete run with no report is a
		// failure to the caller all the same.
		o.status = "failed";
		o.detail = `the run finished but its report files were not written${r.stderr ? `: ${r.stderr.trim().slice(-1500)}` : ""}`;
	}
	return { o, isError: o.status === "failed" };
}

export function finish(details: ResearchDetails, o: Outcome, question: string): Pick<Result, "details" | "record"> {
	details.stage = "done";
	const d: Digest | undefined = o.digest;
	details.outcome = { status: o.status, detail: o.detail, artifacts: o.artifacts, checkpoint: o.checkpoint, digest: d };
	return {
		details,
		record: { question, json: o.jsonPath, md: o.reportPath, checkpoint: o.checkpoint, status: o.status },
	};
}

// ownUsage is what drsh counted for a run on its own configured model, which
// no bridge meters: the saved run's totals, else the event stream's (a run
// stopped or failed saves none).
export function ownUsage(d: ResearchDetails): ResearchDetails["usage"] {
	const g = d.outcome?.digest;
	const from = g?.tokens ? g : d.state;
	return from?.tokens ? { tokens: from.tokens, cost: from.cost ?? 0 } : undefined;
}

// beforeRun records a run that ended before its plan, stopped or failed,
// with the request that asks it again. It recorded nothing, and
// /research-resume after a stop while planning said no run had happened.
// Questions handed back to the agent are not an end: they record nothing.
function beforeRun(r: Result, run: NewRun): Result {
	const status = r.details.outcome?.status;
	if (!status) return r;
	return { ...r, record: { question: run.question, status, request: structuredClone(run) } };
}

export async function research(c: Call): Promise<Result> {
	const details: ResearchDetails = { question: await questionOf(c.req), model: c.model, stage: "run" };
	let args: string[];
	if (c.req.kind === "resume") {
		args = resumeArgs(c.req.checkpoint, c.reports, c.req.caps);
	} else {
		const asked = await clarify(c, c.req.run, details);
		if (asked) return beforeRun(asked, c.req.run);
		const p = await planned(c, c.req.run, c.req.review, details);
		if (!Array.isArray(p)) return beforeRun(p, c.req.run);
		args = p;
	}
	enter(details, "run");
	details.state = initialState();
	c.hooks.update(details);
	const r = await stage(c, details, args);
	const { o, isError } = await outcome(c, r);
	const done = finish(details, o, details.question);
	// Ended before drsh's first checkpoint, at the step into the run: a
	// plan approved here was only in plan.json, and /research-resume found
	// neither a checkpoint nor a request and said nothing was left. drsh's
	// own status, not the outcome's: a run that searched to the end and
	// failed only to write its report is not one to search again.
	if (c.req.kind === "new" && done.record && !o.checkpoint && r.done?.status !== "complete") {
		done.record.request = structuredClone(c.req.run);
	}
	return { text: content(o), isError, ...done };
}
