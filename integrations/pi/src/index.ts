// deep-research in Pi: the deep_research and research_ask tools, and the
// /research, /research-model, /research-doctor and /research-stop commands.
// drsh does the research; Pi's model answers its model calls through a local
// bridge (bridge.ts), so a run needs no model setup in drsh and its usage is
// counted in the session.

import { mkdir, mkdtemp } from "node:fs/promises";
import { homedir } from "node:os";
import { dirname, join } from "node:path";
import type { Api, Model } from "@earendil-works/pi-ai";
import { StringEnum } from "@earendil-works/pi-ai";
import { type ExtensionAPI, type ExtensionContext, ExtensionEditorComponent, type Theme } from "@earendil-works/pi-coding-agent";
import { Box, Container, Text, TruncatedText } from "@earendil-works/pi-tui";
import { Type, type TSchema } from "typebox";
import { checkAnswers, clip, maxAnswerChars, maxAnswers, type Answer, type NewRun } from "./args.ts";
import { startBridge, type Bridge } from "./bridge.ts";
import { findDrsh, installCommand, installedBin, runInstaller } from "./install.ts";
import type { Question } from "./events.ts";
import { planLines, subTopicNames, tooMany, withSubTopics, type Plan } from "./plan.ts";
import { outcomeLines, progressLines, type ResearchDetails, statusLabel, tickMs } from "./render.ts";
import { declined, research, type Hooks, type Request, type Result, type RunRecord } from "./research.ts";
import { runPlain } from "./runner.ts";
import {
	completions,
	describe,
	effective,
	fromParams,
	implied,
	paramName,
	parseCommandArgs,
	parseSettings,
	step,
	valueLabel,
	type Setting,
} from "./settings.ts";
import { type MenuResult, pick as pickWithNotice, pickFiltered, SettingsMenu, startLabel } from "./menu.ts";

const modelEntry = "deep-research-model";
const runEntry = "deep-research-run";

// ModelChoice is what /research-model picked: Pi's current model, one model
// from Pi's registry, or drsh's own configured model (no bridge).
type ModelChoice = { kind: "pi" } | { kind: "drsh" } | { kind: "model"; provider: string; id: string };

const installHelp = [
	"Install drsh, the deep-research CLI:",
	"  Linux, macOS, WSL2: curl -fsSL https://raw.githubusercontent.com/juanhuttemann/deep-research/main/scripts/install.sh | bash",
	"  Windows: iex (irm https://raw.githubusercontent.com/juanhuttemann/deep-research/main/scripts/install.ps1)",
	"or set DRSH_BIN to its path.",
].join("\n");

function reportsRoot(): string {
	if (process.env.DEEP_RESEARCH_PI_RUNS) return process.env.DEEP_RESEARCH_PI_RUNS;
	const cache =
		process.env.XDG_CACHE_HOME ||
		(process.platform === "win32" ? process.env.LOCALAPPDATA : undefined) ||
		join(homedir(), process.platform === "darwin" ? "Library/Caches" : ".cache");
	return join(cache ?? join(homedir(), ".cache"), "deep-research-pi", "runs");
}

// newReportsDir is a fresh directory for one run's files. It outlives the
// session, so research_ask and resume still work after a restart, and
// nothing is written into the user's project.
// mkdtemp's suffix makes it unique: two sessions asking the same question
// in the same second would otherwise share one, and run each other's plan.
async function newReportsDir(question: string): Promise<string> {
	const stamp = new Date().toISOString().replace(/[:.]/g, "-").slice(0, 19);
	const slug = question.toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-|-$/g, "").slice(0, 40) || "run";
	await mkdir(reportsRoot(), { recursive: true });
	return mkdtemp(join(reportsRoot(), `${stamp}-${slug}-`));
}

// ticker draws the live view every ms while live() holds, not only when
// drsh sends an event: a model call is a minute with no events, and the
// spinner and clock must keep moving through it. While the view is still
// (the user answering or reviewing) it draws on each update only, so a
// tool call does not send the same view ten times a second. cancel stops
// it: one firing after the run ended would redraw progress the run already
// cleared.
function ticker(f: () => void, ms: number, live: () => boolean): { call(): void; cancel(): void } {
	let timer: NodeJS.Timeout | undefined;
	return {
		call() {
			if (!timer) {
				timer = setInterval(() => live() && f(), ms);
				f();
			} else if (!live()) {
				f();
			}
		},
		cancel() {
			if (timer) clearInterval(timer);
			timer = undefined;
		},
	};
}

// untilAborted is p, or undefined once signal aborts: the editor takes no
// signal, and a run stopped (Esc, /research-stop) while it is open must not
// wait for it to be closed, its endpoint listening meanwhile.
function untilAborted<T>(p: Promise<T>, signal?: AbortSignal): Promise<T | undefined> {
	if (!signal) return p;
	if (signal.aborted) return Promise.resolve(undefined);
	return new Promise((resolve, reject) => {
		const stop = () => resolve(undefined);
		signal.addEventListener("abort", stop, { once: true });
		p.then(
			(v) => {
				signal.removeEventListener("abort", stop);
				resolve(v);
			},
			(e) => {
				signal.removeEventListener("abort", stop);
				reject(e);
			},
		);
	});
}

// showLines puts lines in a widget above the editor. Pi cuts a widget given
// as lines at ten, and a run's view (the sub-agents of a deep plan and its
// follow-ups, the counts, the fact-check's notes) runs past that, losing
// its last lines; the plan of a review the same. In the terminal they go in
// as a component, which is not cut; elsewhere as lines. A run's view is
// one line per row, cut to the terminal's width: wrapped, a sub-agent's
// search ran onto a line of its own, mid-word. The plan wraps, its names
// and searches whole.
function showLines(ctx: ExtensionContext, key: string, lines: string[] | undefined, o: { cut?: boolean } = {}): void {
	if (lines === undefined || ctx.mode !== "tui") {
		ctx.ui.setWidget(key, lines);
		return;
	}
	if (!o.cut) {
		const text = lines.join("\n");
		ctx.ui.setWidget(key, () => new Text(text, 1, 0));
		return;
	}
	ctx.ui.setWidget(key, () => {
		const c = new Container();
		for (const l of lines) c.addChild(new TruncatedText(l, 1, 0));
		return c;
	});
}

// Slot is the session's one research slot while a run holds it.
type Slot = { abort: AbortController; free(): void };

// ToolUpdate is the partial-result callback Pi gives a tool call.
type ToolUpdate = (u: { content: { type: "text"; text: string }[]; details: ResearchDetails }) => void;

// toRow draws a run's progress in its tool call's row: the details for Pi,
// the same lines as plain text for the model's partial content.
function toRow(onUpdate: ToolUpdate | undefined): ((d: ResearchDetails) => void) | undefined {
	return onUpdate && ((d) => onUpdate({ content: [{ type: "text", text: progressLines(d, plainTheme).join("\n") }], details: d }));
}

// o.installerBase stands in for where drsh's installer is downloaded from,
// in tests.
export default function deepResearch(pi: ExtensionAPI, o: { installerBase?: string } = {}) {
	// DRSH_BIN is read once, at load; the rest of the lookup on each use, so
	// a drsh installed mid-session (offerInstall, or by hand) is used from
	// then on, even where its installer put it off Pi's PATH.
	const binOverride = process.env.DRSH_BIN;
	// bin fails as a spawn of a missing file does (ENOENT), so where drsh is
	// not found every caller reports it as it reports a spawn that failed.
	const bin = (): string => {
		const found = findDrsh({ ...process.env, DRSH_BIN: binOverride });
		if (found) return found;
		throw Object.assign(new Error("drsh was not found"), { code: "ENOENT" });
	};
	let settings: Setting[] = [];
	let loadError = "";
	// missing is set while drsh could not be found at all, the case its
	// installer is offered for; a drsh that fails is not reinstalled.
	let missing = false;
	let choice: ModelChoice = { kind: "pi" };
	// lastReport is the last run that wrote a .json, what research_ask reads
	// by default: a run stopped or failed after it leaves none, and must not
	// hide the one before.
	let lastReport: RunRecord | undefined;
	// lastRun is the last run of any outcome: /research-resume continues it
	// when it left a checkpoint.
	let lastRun: RunRecord | undefined;
	let activeRun: AbortController | undefined;
	// activeEnded settles when activeRun's run has wound down.
	let activeEnded: Promise<void> = Promise.resolve();
	// session counts session starts. A run stopped by a session switch ends
	// after the next session has started; recorded there, it became that
	// session's last run, the one /research-resume picks.
	let session = 0;

	async function loadSettings(): Promise<Setting[]> {
		try {
			const r = await runPlain(bin(), ["settings"]);
			if (r.code !== 0) {
				const old = /unknown command|unknown flag/i.test(r.stderr);
				throw new Error(old ? `drsh is too old for this extension: run \`drsh update\`. (${r.stderr.trim()})` : r.stderr.trim() || `drsh settings exited ${r.code}`);
			}
			settings = parseSettings(r.stdout);
			loadError = "";
			missing = false;
			// Wherever drsh first answers (the session's start, /research,
			// /research-doctor, the stand-in), the real tools replace the
			// stand-in: drsh installed mid-session is usable from then on.
			registerTools(settings);
		} catch (err) {
			const e = err as NodeJS.ErrnoException;
			// Settings from a drsh that no longer loads are not kept: the
			// stand-in, ensureDrsh and the rest would take them for a drsh
			// that works.
			settings = [];
			missing = e.code === "ENOENT";
			loadError = missing ? `drsh was not found${binOverride ? ` (${binOverride})` : ""}.\n${installHelp}` : e.message;
			throw new Error(loadError);
		}
		return settings;
	}

	async function ensureSettings(): Promise<Setting[]> {
		return settings.length ? settings : loadSettings();
	}

	// installing is the offer or install under way. /research, the doctor
	// and the agent's call can all find drsh missing at once; they share one
	// offer and one installer. It has a stop of its own: each caller stops
	// waiting on its own signal, and the install stops only once every
	// caller waiting on it has.
	let installing: { done: Promise<Setting[]>; stop: AbortController; waiting: number } | undefined;
	// closing is set from session_shutdown to the next session_start: no
	// install is offered while the session winds down.
	let closing = false;

	// ensureDrsh is ensureSettings that, where drsh is not installed and the
	// user can be asked, offers to install it first. The gallery's install
	// command installs the extension only, and the first run ended on an
	// install command for drsh, where most users stopped.
	async function ensureDrsh(ctx: ExtensionContext, signal?: AbortSignal): Promise<Setting[]> {
		try {
			return await ensureSettings();
		} catch (err) {
			if (!missing || !ctx.hasUI || binOverride || closing || signal?.aborted) throw err;
			// One being stopped is waited out, not joined: a fresh offer
			// accepted while the stopped installer still ran would run two.
			// Then drsh is looked for again, as it may have been installed.
			if (installing?.stop.signal.aborted) {
				await untilAborted(
					installing.done.catch(() => undefined),
					signal,
				);
				if (signal?.aborted) throw err;
				return ensureDrsh(ctx, signal);
			}
			if (!installing) {
				const stop = new AbortController();
				const done = offerInstall(ctx, err as Error, stop.signal);
				const op = { done, stop, waiting: 0 };
				installing = op;
				done.then(
					() => installing === op && (installing = undefined),
					() => installing === op && (installing = undefined),
				);
			}
			const op = installing;
			op.waiting++;
			try {
				const s = await untilAborted(op.done, signal);
				if (s === undefined) throw err;
				return s;
			} finally {
				op.waiting--;
				// The last caller left: stop the install. It stays in installing
				// until it has ended, for a caller arriving meanwhile to wait out.
				if (op.waiting === 0 && signal?.aborted) op.stop.abort();
			}
		}
	}

	// offerInstall asks to run drsh's installer, runs it, and loads the
	// settings of the drsh it installed; declined or stopped, it fails with
	// notFound. "Not now" comes first: Enter alone does not run a script
	// from the network.
	async function offerInstall(ctx: ExtensionContext, notFound: Error, signal?: AbortSignal): Promise<Setting[]> {
		const where = installedBin();
		const install = "Install drsh";
		const pick = await ctx.ui.select(
			[
				"deep-research runs drsh, its command-line tool, which is not installed.",
				`Install it with its installer${where ? ` into ${dirname(where)}` : ""}${process.platform === "win32" ? ", which adds that folder to your user PATH" : ""}?`,
				`  ${installCommand()}`,
			].join("\n"),
			["Not now", install],
			{ signal },
		);
		if (pick !== install || signal?.aborted) throw notFound;
		ctx.ui.setStatus("deep-research", "installing drsh…");
		let r;
		try {
			r = await runInstaller({ signal, base: o.installerBase });
		} catch (err) {
			throw new Error(`drsh's installer did not run: ${(err as Error).message}\n${installHelp}`);
		} finally {
			ctx.ui.setStatus("deep-research", undefined);
		}
		if (r.aborted) throw notFound;
		if (r.code !== 0) {
			throw new Error(`drsh's installer failed (exit ${r.code}):\n${(r.stderr || r.stdout).trim()}\n${installHelp}`);
		}
		const s = await loadSettings();
		// The installer ends on how to start with drsh on its own (drsh
		// setup, a model and search), which Pi's runs do not need: only the
		// line saying what it installed where is kept.
		const said = r.stdout.split("\n").find((l) => /\b(installed|updated)\b/.test(l))?.replace(/^\s*✓\s*/, "").trim();
		ctx.ui.notify(said ? `drsh: ${said}` : `drsh installed: ${bin()}`, "info");
		return s;
	}

	// resolveModel is the model a run is answered by, or none when drsh's own
	// configured model was chosen.
	function resolveModel(ctx: ExtensionContext, named?: string): { model?: Model<Api>; label: string } {
		const want: ModelChoice = named
			? { kind: "model", provider: named.split("/")[0], id: named.split("/").slice(1).join("/") }
			: choice;
		if (want.kind === "drsh") {
			return { label: "drsh's configured model" };
		}
		const model = want.kind === "model" ? ctx.modelRegistry.find(want.provider, want.id) : ctx.model;
		if (!model) {
			throw new Error(
				want.kind === "model"
					? `no model ${want.provider}/${want.id} in Pi; pick one with /research-model`
					: "no model is selected in Pi; select one, or pick one with /research-model",
			);
		}
		return { model, label: `${model.provider}/${model.id}` };
	}

	// withEndpoint runs f with drsh pointed at Pi's model, and returns what
	// it returned with the usage the bridge counted.
	async function withEndpoint<T>(
		ctx: ExtensionContext,
		model: Model<Api> | undefined,
		signal: AbortSignal | undefined,
		f: (env: Record<string, string>) => Promise<T>,
	): Promise<{ value: T; bridge?: Bridge }> {
		if (!model) {
			return { value: await f({}) };
		}
		const bridge = await startBridge({
			model,
			signal,
			stream: (m, c, o) => ctx.modelRegistry.streamSimple(m, c, o),
		});
		try {
			return { value: await f(bridge.env), bridge };
		} finally {
			await bridge.close();
		}
	}

	function remember(rec: RunRecord | undefined): void {
		if (!rec) return;
		if (rec.json) lastReport = rec;
		lastRun = rec;
		pi.appendEntry(runEntry, rec);
	}

	// editText is Pi's editor dialog, closed when signal aborts. ctx.ui.editor
	// takes no signal: a run stopped while it was open (/research-stop, Esc
	// on the tool call) only stopped waiting for it, and the editor stayed on
	// the screen holding the keys after the run had ended and freed its
	// slot. In the terminal it is Pi's own editor component, in a dialog
	// this can close; elsewhere (RPC) the client owns the dialog, and only
	// the wait ends. Pi's own "externalEditor" setting is not one an
	// extension can read, so the component's external-editor key opens
	// $VISUAL or $EDITOR, its fallback, instead.
	async function editText(ctx: ExtensionContext, title: string, prefill: string, signal?: AbortSignal): Promise<string | undefined> {
		if (signal?.aborted) return undefined;
		if (ctx.mode !== "tui") return untilAborted(ctx.ui.editor(title, prefill), signal);
		let onAbort = () => {};
		const text = await ctx.ui.custom<string | undefined>((tui, _theme, kb, done) => {
			onAbort = () => done(undefined);
			signal?.addEventListener("abort", onAbort, { once: true });
			return new ExtensionEditorComponent(tui, kb, title, prefill, (v) => done(v), () => done(undefined));
		});
		signal?.removeEventListener("abort", onAbort);
		return text;
	}

	// askQuestions puts each clarifying question to the user: its options,
	// another answer typed in, or skip. Esc stops the run, as Ctrl-C at the
	// terminal's questions does.
	async function askQuestions(ctx: ExtensionContext, qs: Question[], signal?: AbortSignal): Promise<Answer[] | "stop"> {
		const other = "Other…";
		const skip = "Skip (let the run decide)";
		const out: Answer[] = [];
		for (const q of qs) {
			const pick = await ctx.ui.select(q.text, [...(q.options ?? []), other, skip], { signal });
			if (pick === undefined) return "stop";
			if (pick === skip) continue;
			const answer = pick === other ? await ctx.ui.input(q.text, "your answer", { signal }) : pick;
			if (answer === undefined) return "stop";
			if (answer.trim()) out.push({ question: q.text, answer: clip(answer) });
		}
		return out;
	}

	// reviewPlan shows the plan's sub-topics as a list, with a menu to run it,
	// edit the sub-topics as plain text (one per line), or stop. Esc stops.
	async function reviewPlan(ctx: ExtensionContext, raw: unknown, signal?: AbortSignal): Promise<unknown | "stop"> {
		const run = "▶ Run this plan";
		const edit = "Edit sub-topics";
		const stop = "Cancel";
		let plan = (raw ?? {}) as Plan;
		const planned = subTopicNames(plan).length;
		const max = settings.find((x) => x.key === "topics")?.max;
		// notice is why the last edit was not taken, shown under the options.
		let notice: string | undefined;
		try {
			for (;;) {
				showLines(ctx, "deep-research-plan", planLines(plan, planned));
				const pick = await pickWithNotice(ctx, "Review the plan", [run, edit, stop], { notice, signal });
				notice = undefined;
				if (pick === undefined || pick === stop) return "stop";
				if (pick === run) return plan;
				const text = await editText(ctx, "Sub-topics, one per line: change, add or delete lines", subTopicNames(plan).join("\n"), signal);
				if (text === undefined) continue;
				const edited = withSubTopics(plan, text);
				if (!edited.sub_topics?.length) {
					notice = "A plan needs at least one sub-topic";
					continue;
				}
				notice = tooMany(edited, max);
				if (notice) continue;
				plan = edited;
			}
		} finally {
			showLines(ctx, "deep-research-plan", undefined);
		}
	}

	async function run(
		ctx: ExtensionContext,
		req: Request,
		modelName: string | undefined,
		signal: AbortSignal | undefined,
		hooks: Hooks,
	): Promise<{ result: Result; bridge?: Bridge }> {
		const started = session;
		const s = await ensureSettings();
		const { model, label } = resolveModel(ctx, modelName);
		const reports = await newReportsDir(req.kind === "new" ? req.run.question : "resume");
		const { value, bridge } = await withEndpoint(ctx, model, signal, (env) =>
			research({ bin: bin(), settings: s, env, signal, reports, model: label, req, hooks }),
		);
		if (started === session) remember(value.record);
		return { result: value, bridge };
	}

	function schema(s: Setting[]): TSchema {
		const props: Record<string, TSchema> = {
			question: Type.Optional(
				Type.String({ description: "The question, the way the user means it, with its constraints (dates, region, versions, budget). The planner works from it alone." }),
			),
			resume: Type.Optional(
				Type.String({ description: "A checkpoint path a cancelled, failed or incomplete run reported: continues that run without repeating finished searches. Takes no other parameter." }),
			),
			answers: Type.Optional(
				Type.Array(Type.Object({ question: Type.String(), answer: Type.String({ maxLength: maxAnswerChars }) }), {
					maxItems: maxAnswers,
					description: `The user's answers to the clarifying questions an earlier call returned, at most ${maxAnswers}, each at most ${maxAnswerChars} characters. Given, no questions are asked.`,
				}),
			),
			domains: Type.Optional(
				Type.Array(Type.String(), { description: "Research only these sites, e.g. [\"go.dev\", \"pkg.go.dev\"]. Each is checked first; one that fails is dropped with a reason." }),
			),
			review_plan: Type.Optional(
				Type.Boolean({
					description:
						"With Pi's UI the user reviews and can edit the plan (sub-topics and queries) before searching, as /research does. Set false only when the user asks to skip that review. No effect without a UI.",
				}),
			),
			trace: Type.Optional(Type.Boolean({ description: "Also write a trace of every search result and model phase, for comparing models later." })),
			model: Type.Optional(
				Type.String({ description: "provider/id of a Pi model to research with. Leave unset: the user's /research-model choice, else the current model." }),
			),
		};
		for (const x of s) {
			const description = describe(x);
			props[paramName(x.key)] = Type.Optional(
				x.count
					? Type.Integer({ minimum: 0, ...(x.max ? { maximum: x.max } : {}), description })
					: StringEnum(x.choices.map((o) => o.value), { description }),
			);
		}
		return Type.Object(props);
	}

	function requestOf(s: Setting[], p: Record<string, unknown>): Request {
		if (typeof p.resume === "string" && p.resume) {
			return { kind: "resume", checkpoint: p.resume };
		}
		const question = typeof p.question === "string" ? p.question.trim() : "";
		if (!question) {
			throw new Error("deep_research needs a question (or resume with a checkpoint path)");
		}
		const answers = Array.isArray(p.answers) ? (p.answers as Answer[]) : undefined;
		if (answers) checkAnswers(answers);
		return {
			kind: "new",
			run: {
				question,
				values: fromParams(s, p),
				domains: Array.isArray(p.domains) ? (p.domains as string[]) : undefined,
				answers: answers ? { questions: [], answers } : undefined,
				trace: p.trace === true,
			},
			// Reviewed unless the user asked to skip it, as /research always
			// reviews; only a call with the UI has anyone to review it.
			review: p.review_plan !== false,
		};
	}

	function renderDetails(d: ResearchDetails | undefined, expanded: boolean, theme: Theme, fallback: string) {
		if (!d) return new Text(fallback, 0, 0);
		const lines = d.outcome ? outcomeLines(d, expanded, theme) : progressLines(d, theme);
		return new Text(lines.join("\n"), 0, 0);
	}

	// toolHeadless is a deep_research call with no UI (print and JSON
	// modes): nobody to confirm the settings or review the plan, the
	// clarifying questions go back to the agent, and the view is the call's
	// own partial result. It holds no slot: with no dialogs and no view
	// above the editor two such runs share nothing, and no command could
	// stop one.
	async function toolHeadless(
		ctx: ExtensionContext,
		req: Request,
		model: string | undefined,
		signal: AbortSignal | undefined,
		onUpdate: ToolUpdate | undefined,
	): Promise<{ result: Result; bridge?: Bridge }> {
		const view = liveView(ctx, toRow(onUpdate));
		try {
			return await run(ctx, req, model, signal, { update: (d) => view.update(d) });
		} finally {
			view.close();
		}
	}

	// toolWithUI is a deep_research call as /research runs: it holds the
	// session's one research slot, so /research-stop ends it as it ends
	// /research (Esc still does), the user confirms the question and
	// settings on the same start screen, the agent's choices marked, and
	// reviews the plan, and the run draws the same view above the editor.
	// The agent asking for research was the user asking, and the run spends
	// as much as one they typed: they got no say in what it searched. In the
	// terminal the call's row shows no progress of its own, which would be
	// the same view twice; elsewhere (RPC) it still does.
	async function toolWithUI(
		ctx: ExtensionContext,
		req: Request,
		model: string | undefined,
		signal: AbortSignal | undefined,
		onUpdate: ToolUpdate | undefined,
	): Promise<{ result: Result; bridge?: Bridge }> {
		const slot = await claim();
		if (!slot) return { result: busy(req) };
		const { abort } = slot;
		const stop = () => abort.abort();
		if (signal?.aborted) stop();
		signal?.addEventListener("abort", stop, { once: true });
		const going = (async () => {
			let r = req;
			if (r.kind === "new") {
				const asked = r.run.question;
				const confirmed = await confirmRun(ctx, await ensureSettings(), r.run, r.run.values, abort.signal);
				if (!confirmed) return { result: declined(asked, abort.signal.aborted ? "the run was stopped at the settings screen" : "the user closed the settings screen") };
				r = { ...r, run: confirmed };
			}
			const out = await runWithUI(ctx, r, model, abort.signal, ctx.mode === "tui" ? undefined : toRow(onUpdate));
			if (r.kind === "new" && req.kind === "new") out.result.text = changes(req.run, r.run) + out.result.text;
			return out;
		})();
		holdUntil(slot, going);
		try {
			return await going;
		} finally {
			signal?.removeEventListener("abort", stop);
		}
	}

	// changes is what the user changed on the start screen that the agent
	// must know to answer from the run: it asked one question and the report
	// is on another.
	function changes(asked: NewRun, ran: NewRun): string {
		const out: string[] = [];
		if (ran.question !== asked.question) out.push(`The user changed the question to: ${ran.question}`);
		const sites = (r: NewRun) => (r.domains ?? []).join(", ");
		if (sites(ran) !== sites(asked)) out.push(ran.domains?.length ? `The user changed the sites to: ${sites(ran)}` : "The user removed the site restriction.");
		return out.length ? `${out.join("\n")}\n\n` : "";
	}

	// busy is a deep_research call refused because a run already holds the
	// slot: not an error, and nothing the agent should retry on its own.
	function busy(req: Request): Result {
		const question = req.kind === "new" ? req.run.question : `resume ${req.checkpoint}`;
		return {
			text: "A research run is already going in this session, so this one did not start. Do not call deep_research again on your own: tell the user, who can wait for it or end it with /research-stop.",
			details: { question, stage: "done", outcome: { status: "cancelled", detail: "another research run is going; this one did not start", artifacts: [] } },
			isError: false,
		};
	}

	function registerTools(s: Setting[]): void {
		pi.registerTool({
			name: "deep_research",
			label: "Deep research",
			description:
				"Research a question across the web and return a fact-checked, cited report: plans sub-topics, searches them in parallel, analyzes the evidence, checks every claim against the fetched page text. One run takes minutes and spends model requests: run it once per question, not as a quick lookup.",
			promptSnippet: "Fact-checked, cited web research on a question (minutes per run)",
			promptGuidelines: [
				"Use deep_research when the user asks to research, investigate or survey a topic, compare options with sources, or wants a sourced answer that needs many web pages.",
				"Leave the settings unset unless the user asks for them: the user's configured defaults apply. Use mode deep only when the user asks for thoroughness; mode instant is not fact-checked and only for a fast lookup the user asks for.",
				"Pass the question as the user asked it, with their constraints; do not add names, authors or projects they did not give. With Pi's UI the user confirms the question and settings and reviews the plan before the search, as /research does.",
				"A run the user cancelled, or one refused because another research run is going, is not a failure to work around: tell the user, and do not call deep_research again unless they ask.",
				"When a run reports a checkpoint, offer to resume it rather than starting over.",
				"For a follow-up question the run's pages may answer, use research_ask instead of a new run.",
			],
			parameters: schema(s),
			async execute(_id, params, signal, onUpdate, ctx) {
				const p = params as Record<string, unknown>;
				const req = requestOf(await ensureSettings(), p);
				const model = typeof p.model === "string" ? p.model : undefined;
				const { result, bridge } = ctx.hasUI ? await toolWithUI(ctx, req, model, signal, onUpdate) : await toolHeadless(ctx, req, model, signal, onUpdate);
				return {
					content: [{ type: "text", text: result.text }],
					details: result.details,
					isError: result.isError,
					usage: bridge?.usage,
				};
			},
			renderCall(args, theme) {
				const a = args as Record<string, unknown>;
				const title = theme.fg("toolTitle", theme.bold("deep research "));
				if (a.resume) return new Text(title + theme.fg("muted", `resume ${a.resume}`), 0, 0);
				const given = s
					.filter((x) => a[paramName(x.key)] !== undefined)
					.map((x) => `${x.label} ${valueLabel(x, String(a[paramName(x.key)]))}`);
				if (Array.isArray(a.domains) && a.domains.length) given.push(`on ${a.domains.join(", ")}`);
				return new Text(title + theme.fg("accent", String(a.question ?? "")) + (given.length ? theme.fg("muted", ` [${given.join(", ")}]`) : ""), 0, 0);
			},
			renderResult(result, { expanded }, theme, context) {
				const first = result.content[0];
				const d = result.details as ResearchDetails | undefined;
				const card = renderDetails(d, expanded, theme, first?.type === "text" ? first.text : "");
				// A resumed call's row is headed by the checkpoint's path: the
				// result names the question it went on with.
				if (!(context?.args as { resume?: unknown } | undefined)?.resume || !d?.outcome || d.question.startsWith("resume ")) return card;
				const c = new Container();
				c.addChild(new Text(theme.fg("accent", d.question), 0, 0));
				c.addChild(card);
				return c;
			},
		});

		pi.registerTool({
			name: "research_ask",
			label: "Ask a research run",
			description:
				"Answer a follow-up question from the pages an earlier deep_research run fetched, without searching again. The answer is not fact-checked. A question those pages do not answer needs a new deep_research run.",
			promptSnippet: "Follow-up question answered from an earlier research run's pages (not fact-checked)",
			parameters: Type.Object({
				question: Type.String({ description: "The follow-up question." }),
				run: Type.Optional(Type.String({ description: "The run's .json artifact path. Default: the last run in this session." })),
				model: Type.Optional(Type.String({ description: "provider/id of a Pi model to answer with; default as for deep_research." })),
			}),
			async execute(_id, params, signal, _onUpdate, ctx) {
				const runFile = params.run || lastReport?.json;
				if (!runFile) {
					throw new Error("no research run in this session has written a report yet: pass run with a run's .json path, or run deep_research first");
				}
				const { model, label } = resolveModel(ctx, params.model);
				const { value: r, bridge } = await withEndpoint(ctx, model, signal, (env) =>
					runPlain(bin(), ["ask", runFile, "-p", params.question], { env, signal }),
				);
				if (r.aborted) {
					throw new Error("research_ask was cancelled");
				}
				if (r.code !== 0) {
					throw new Error(`drsh ask failed: ${(r.stderr || r.stdout).trim().slice(-2000) || `exit ${r.code}`}`);
				}
				return {
					content: [
						{
							type: "text",
							text: `Answer from the pages of ${runFile} (on ${label}). NOT fact-checked: say so.\n\n${r.stdout.trim()}`,
						},
					],
					details: { run: runFile, model: label },
					usage: bridge?.usage,
				};
			},
		});
	}

	// The tools are registered once drsh has said what its settings are; until
	// then, or when it cannot, a stand-in says what is wrong.
	function registerStandIn(): void {
		pi.registerTool({
			name: "deep_research",
			label: "Deep research",
			description: "Fact-checked, cited web research with the deep-research CLI (drsh). Unavailable until drsh is installed.",
			parameters: Type.Object({ question: Type.Optional(Type.String()) }),
			async execute(_id, _params, signal, _onUpdate, ctx) {
				await ensureDrsh(ctx, signal);
				throw new Error("drsh is available now; call deep_research again");
			},
		});
	}

	// restoreBranch reads the model chosen and the last run and report from
	// the branch now in effect: entries on another branch are not this
	// conversation's.
	function restoreBranch(ctx: ExtensionContext): void {
		choice = { kind: "pi" };
		lastReport = undefined;
		lastRun = undefined;
		for (const e of ctx.sessionManager.getBranch()) {
			if (e.type !== "custom") continue;
			if (e.customType === modelEntry && e.data) choice = e.data as ModelChoice;
			if (e.customType === runEntry && e.data) lastRun = e.data as RunRecord;
			if (e.customType === runEntry && (e.data as RunRecord | undefined)?.json) lastReport = e.data as RunRecord;
		}
	}

	// A /research run's message is drawn as its card: what it found,
	// collapsed to the confidence, the claims the fact-check did not confirm
	// and where the files are. Drawn as its text, it was the model's
	// instructions and the whole report, which the agent's answer then said
	// again. The text still goes to the model as it was.
	pi.registerMessageRenderer<ResearchDetails>("deep-research", (message, { expanded, keyHint }, theme) => {
		const d = message.details;
		if (!d?.outcome) return undefined;
		const lines = [theme.fg("toolTitle", theme.bold("deep research ")) + theme.fg("accent", d.question), ...outcomeLines(d, expanded, theme)];
		lines.push(keyHint("app.tools.expand", expanded ? "to collapse" : "to expand"));
		const box = new Box(1, 1, (t) => theme.bg("customMessageBg", t));
		box.addChild(new Text(lines.join("\n"), 0, 0));
		return box;
	});

	pi.on("session_start", async (_event, ctx) => {
		session++;
		closing = false;
		restoreBranch(ctx);
		try {
			await loadSettings();
		} catch {
			registerStandIn();
		}
	});

	// /tree moves to another branch of the same session file: the branch
	// left behind kept its report, run and model in force, so research_ask
	// and /research-resume went on with a run that branch never had.
	pi.on("session_tree", async (_event, ctx) => {
		restoreBranch(ctx);
	});

	pi.on("session_shutdown", async () => {
		activeRun?.abort();
		// Pi exits after this, and the installer runs in a process group of
		// its own, which Pi's exit does not end: it is stopped, and waited
		// for, the runner killing it if it does not stop.
		closing = true;
		const op = installing;
		op?.stop.abort();
		await op?.done.catch(() => undefined);
	});

	// confirmRun is the start screen for a new run, for /research and a
	// deep_research call alike: the question, then each setting at its
	// value, Start first. suggested is what the agent chose, marked on its
	// rows so the user sees which values are the agent's and not their own
	// defaults. The question can be changed: an agent's rewording of what
	// the user asked, with a guessed author added, is what once sent the
	// planner to the wrong project. undefined when the screen was closed or
	// signal aborted.
	async function confirmRun(
		ctx: ExtensionContext,
		s: Setting[],
		run: NewRun,
		suggested: Record<string, string>,
		signal: AbortSignal,
	): Promise<NewRun | undefined> {
		const chosen = await settingsScreen(ctx, s, { question: run.question, values: run.values, domains: run.domains ?? [], suggested, signal });
		if (!chosen) return undefined;
		// Answers the agent gave to the clarifying questions of the question
		// as it was are not this one's: asked again, they skipped the
		// questions for a subject the user had just changed.
		const answers = chosen.question === run.question ? run.answers : undefined;
		return { ...run, question: chosen.question, values: chosen.values, domains: chosen.domains.length ? chosen.domains : undefined, answers };
	}

	// settingsScreen is the start screen's loop. Row 0 is the question, then
	// the sites the run is kept to when it was given any (the agent's, which
	// may be the wrong project's too), then the settings.
	// ←/→ step a setting through its choices in place; Enter opens its full
	// option list (the question's, an editor), and the cursor comes back to
	// that row. A row the depth holds (instant) is not changed under it, as
	// drsh's own /mode refuses: the depth wins, so a value chosen there
	// would do nothing for this run and come into force unseen if the depth
	// were changed after.
	async function settingsScreen(
		ctx: ExtensionContext,
		s: Setting[],
		o: { question: string; values: Record<string, string>; domains: string[]; suggested: Record<string, string>; signal: AbortSignal },
	): Promise<{ question: string; values: Record<string, string>; domains: string[] } | undefined> {
		let { question, values, domains } = o;
		let selected = 0;
		// touched is the settings the user changed here: one stepped away
		// and back is theirs now, not the agent's.
		const touched = new Set<string>();
		const choose = (x: Setting, v: string) => {
			values = { ...values, [x.key]: v };
			touched.add(x.key);
		};
		const head = o.domains.length ? 2 : 1;
		const settingRow = (x: Setting, eff: Record<string, string>) => {
			const row = `${x.label}: ${valueLabel(x, eff[x.key])}`;
			const asked = o.suggested[x.key];
			if (asked === undefined || touched.has(x.key)) return row;
			// The depth can hold what the agent asked for: the value in force
			// is the row's, the agent's beside it.
			return eff[x.key] === asked ? `${row} · agent` : `${row} · agent asked ${valueLabel(x, asked)}`;
		};
		const rows = () => {
			const eff = effective(s, values);
			// The row on one line; the question goes to drsh as typed.
			const top = [`question: ${question.replace(/\s+/g, " ")}`];
			if (head === 2) top.push(`sites: ${domains.join(", ") || "any (restriction removed)"}`);
			return [...top, ...s.map((x) => settingRow(x, eff))];
		};
		const setting = (row: number) => (row >= head ? s[row - head] : undefined);
		// heldWhy is why x cannot change now, or undefined when it can.
		const heldWhy = (x: Setting) => {
			if (implied(s, values)[x.key] === undefined) return undefined;
			const by = s.find((y) => y.choices.find((c) => c.value === (values[y.key] ?? y.value))?.implies?.[x.key] !== undefined);
			const name = by?.label ?? "depth";
			const depth = by ? `${valueLabel(by, values[by.key] ?? by.value)} ${name}` : "the depth";
			return `${depth} holds every option at its least: pick another ${name} to change ${x.label}`;
		};
		// describe is the row's help and the note on its value ("≤3").
		const describe = (row: number) => {
			const x = setting(row);
			if (row === 0) return "What the run researches: Enter to change it";
			if (!x) return "The only sites the run reads: Enter to change them, one per line, or empty them for any site";
			const v = effective(s, values)[x.key];
			const note = x.choices.find((c) => c.value === v)?.note;
			return note ? `${x.help} (${valueLabel(x, v)}: ${note})` : x.help;
		};
		// The menu checks heldWhy before stepping; this is the select's guard.
		const stepRow = (row: number, dir: 1 | -1) => {
			const x = setting(row);
			if (x && heldWhy(x) === undefined) choose(x, step(x, effective(s, values)[x.key], dir));
		};
		const title = "deep-research settings";
		// Outside the terminal (Pi's RPC mode) custom components are not
		// drawn and custom() answers undefined: the plain select, no arrows.
		const viaSelect = async (): Promise<MenuResult> => {
			const r = rows();
			const pick = await ctx.ui.select(title, [startLabel, ...r], { signal: o.signal });
			if (pick === undefined) return { kind: "cancel" };
			return pick === startLabel ? { kind: "start" } : { kind: "edit", row: r.indexOf(pick) };
		};
		// A run stopped (/research-stop, the tool call's Esc) while the
		// screen is open closes it: the stop must not wait on the user.
		const viaMenu = async () => {
			let onAbort = () => {};
			const r = await ctx.ui.custom<MenuResult | undefined>((_tui, theme, kb, done) => {
				onAbort = () => done({ kind: "cancel" });
				o.signal.addEventListener("abort", onAbort, { once: true });
				const held = (row: number) => {
					const x = setting(row);
					return x && heldWhy(x);
				};
				const menu = new SettingsMenu(theme, kb, { title, rows, step: stepRow, held, describe, selected }, (m) => {
					selected = menu.selectedLine;
					done(m);
				});
				return menu;
			});
			o.signal.removeEventListener("abort", onAbort);
			return r;
		};
		for (;;) {
			if (o.signal.aborted) return undefined;
			const pick = (ctx.mode === "tui" ? await viaMenu() : undefined) ?? (await viaSelect());
			if (pick.kind === "cancel" || o.signal.aborted) return undefined;
			if (pick.kind === "start") return { question, values, domains };
			if (pick.row === 0) {
				question = await editQuestion(ctx, question, o.signal);
				continue;
			}
			if (pick.row === 1 && head === 2) {
				const text = await editText(ctx, "Sites the run is kept to, one per line (empty: any site)", domains.join("\n"), o.signal);
				if (text !== undefined) domains = text.split(/[\s,]+/).filter(Boolean);
				continue;
			}
			// A select answered with something not on it (an RPC client).
			const x = setting(pick.row);
			if (!x) continue;
			// Only the select lets Enter through on a held row: it has no
			// line of its own to say why.
			const why = heldWhy(x);
			if (why !== undefined) {
				ctx.ui.notify(why, "warning");
				continue;
			}
			const opts = x.choices.map((c) => `${c.label}${c.note ? ` — ${c.note}` : ""}`);
			const v = await ctx.ui.select(`${x.label}: ${x.help}`, opts, { signal: o.signal });
			if (v !== undefined) choose(x, x.choices[opts.indexOf(v)].value);
		}
	}

	// editQuestion is the question as the user left it in the editor, its
	// lines and quotes as typed (a constraint on a line of its own is still
	// one); the one it had when the editor was closed or emptied.
	async function editQuestion(ctx: ExtensionContext, question: string, signal: AbortSignal): Promise<string> {
		const text = await editText(ctx, "The research question", question, signal);
		const edited = text?.trim();
		if (text !== undefined && !edited) ctx.ui.notify("A run needs a question: the one it had is kept", "warning");
		return edited || question;
	}

	pi.registerCommand("research", {
		description: "Research a question, with settings and plan review",
		getArgumentCompletions: (prefix) => (settings.length ? completions(settings, prefix) : null),
		handler: (args, ctx) => claimForCommand(ctx, (abort) => researchCommand(args, ctx, abort)),
	});

	pi.registerCommand("research-resume", {
		description: "Resume the last stopped research run, or the checkpoint given",
		handler: (args, ctx) =>
			claimForCommand(ctx, async (abort) => {
				const checkpoint = args.trim() || lastRun?.checkpoint;
				if (checkpoint) return { running: backgroundRun(ctx, abort, { kind: "resume", checkpoint }) };
				// Stopped before its plan: nothing was spent and drsh kept no
				// checkpoint, so it is asked again as it was, settings and
				// answers included, with the plan to review.
				if (lastRun?.request) {
					return { running: backgroundRun(ctx, abort, { kind: "new", run: structuredClone(lastRun.request), review: true }) };
				}
				// Only the last run is resumed: one that ended after a
				// stopped run superseded it.
				const why = lastRun ? `The last research run (${lastRun.status}) left nothing to resume` : "No research run in this session yet";
				ctx.ui.notify(`${why}; /research-resume <checkpoint path> resumes another`, "info");
				return undefined;
			}),
	});

	// claim takes the session's one research slot, activeRun, the run
	// /research-stop ends, for /research and for a deep_research call with
	// the UI: two at once fought over the same dialogs and the same view
	// above the editor. undefined when a run already holds it. free gives
	// it back; it is safe to call twice.
	async function claim(): Promise<Slot | undefined> {
		// A stopped run takes a moment to wind down (drsh's exit, the
		// bridge closing): a run asked for in it was refused as "already
		// going". Wait for it instead.
		if (activeRun?.signal.aborted) await activeEnded;
		if (activeRun) return undefined;
		// Taken before the next await: the settings and the prompts wait on
		// the user, and a second run asked for in that time passed the check
		// above and started a run of its own; the first to end then cleared
		// this while the other went on, past /research-stop.
		const abort = new AbortController();
		activeRun = abort;
		// Each slot settles its own: set only once a run had started, a
		// caller waiting on a run stopped at its prompts waited on the run
		// before it, already settled, and was refused while this one wound
		// down.
		let settle = () => {};
		activeEnded = new Promise<void>((r) => (settle = r));
		return {
			abort,
			free: () => {
				if (activeRun === abort) activeRun = undefined;
				settle();
			},
		};
	}

	// holdUntil keeps slot until ended settles, then frees it.
	function holdUntil(slot: Slot, ended: Promise<unknown>): void {
		void ended.then(
			() => slot.free(),
			() => slot.free(),
		);
	}

	// claimForCommand runs start holding the slot. start awaits its prompts
	// and hands back the run it started, unawaited; undefined when it ended
	// before a run.
	async function claimForCommand(ctx: ExtensionContext, start: (abort: AbortController) => Promise<{ running: Promise<void> } | undefined>): Promise<void> {
		const slot = await claim();
		if (!slot) {
			ctx.ui.notify("A research run is already going; /research-stop ends it", "warning");
			return;
		}
		let running: Promise<void> | undefined;
		try {
			running = (await start(slot.abort))?.running;
		} finally {
			if (!running) slot.free();
		}
		// The run goes on after the handler returns: Pi runs one submitted
		// command at a time, and a handler that awaited the whole run left
		// /research-stop queued behind it until the run had ended on its own.
		// backgroundRun catches its own failures; the catch is for one in
		// its cleanup, which would otherwise be an unhandled rejection.
		if (running) {
			holdUntil(
				slot,
				running.catch((err) => ctx.ui.notify(`research failed: ${(err as Error).message}`, "error")),
			);
		}
	}

	// researchCommand is /research once it holds the slot: the prompts,
	// awaited, then the run, started and handed back unawaited (in an
	// object: await would unwrap a promise returned bare, and wait for the
	// whole run again); undefined when the prompts ended it before a run.
	async function researchCommand(args: string, ctx: ExtensionContext, abort: AbortController): Promise<{ running: Promise<void> } | undefined> {
		let s: Setting[];
		try {
			s = await ensureDrsh(ctx, abort.signal);
		} catch (err) {
			ctx.ui.notify((err as Error).message, "error");
			return;
		}
		let parsed;
		try {
			parsed = parseCommandArgs(s, args);
		} catch (err) {
			ctx.ui.notify((err as Error).message, "error");
			return;
		}
		if (!ctx.hasUI) {
			ctx.ui.notify("/research needs the interactive UI; ask the agent to use deep_research instead", "error");
			return;
		}
		const question = parsed.question || (await ctx.ui.input("Research question", "what should the run find out?", { signal: abort.signal }))?.trim();
		if (!question) return;
		let run: NewRun = { question, values: parsed.values, domains: parsed.domains };
		// Flags typed with the command are the user's own choice: no screen
		// to confirm them.
		if (Object.keys(parsed.values).length === 0 && parsed.domains.length === 0) {
			const confirmed = await confirmRun(ctx, s, run, {}, abort.signal);
			if (!confirmed) return;
			run = confirmed;
		}
		// /research-stop while the prompts were open.
		if (abort.signal.aborted) return;
		return { running: backgroundRun(ctx, abort, { kind: "new", run, review: true }) };
	}

	// liveView is a run's view while it goes: above the editor with the
	// stage in Pi's footer when there is a UI, for /research and a
	// deep_research call alike; each update also goes to also, the tool
	// call's own row where Pi draws no widget. close clears what it drew.
	function liveView(ctx: ExtensionContext, also?: (d: ResearchDetails) => void): { update(d: ResearchDetails): void; close(): void } {
		let latest: ResearchDetails | undefined;
		const tick = ticker(() => {
			if (!latest) return;
			if (ctx.hasUI) {
				showLines(ctx, "deep-research", progressLines(latest, ctx.ui.theme), { cut: true });
				ctx.ui.setStatus("deep-research", `research: ${statusLabel(latest)}`);
			}
			also?.(latest);
		}, tickMs, () => latest?.started !== undefined);
		return {
			update(d) {
				latest = d;
				tick.call();
			},
			close() {
				tick.cancel();
				if (ctx.hasUI) {
					showLines(ctx, "deep-research", undefined);
					ctx.ui.setStatus("deep-research", undefined);
				}
			},
		};
	}

	// runWithUI is a run from its clarifying questions on, its plan reviewed
	// when the request asks, drawn in the live view: what /research and a
	// deep_research call with the UI share once the settings are confirmed.
	async function runWithUI(
		ctx: ExtensionContext,
		req: Request,
		modelName: string | undefined,
		signal: AbortSignal,
		also?: (d: ResearchDetails) => void,
	): Promise<{ result: Result; bridge?: Bridge }> {
		const view = liveView(ctx, also);
		try {
			return await run(ctx, req, modelName, signal, {
				update: (d) => view.update(d),
				ask: (qs) => askQuestions(ctx, qs, signal),
				review: req.kind === "new" && req.review ? (plan) => reviewPlan(ctx, plan, signal) : undefined,
			});
		} finally {
			view.close();
		}
	}

	// backgroundRun is a /research run once its settings are confirmed (or
	// a resumed one); every failure ends in a notice, so the promise never
	// rejects.
	async function backgroundRun(ctx: ExtensionContext, abort: AbortController, req: Request): Promise<void> {
		try {
			const { result, bridge } = await runWithUI(ctx, req, undefined, abort.signal);
			// The usage goes on the run's card: a notice of it passed in a
			// moment, apart from the run it was for.
			if (bridge?.usage.totalTokens) {
				result.details.usage = { tokens: bridge.usage.totalTokens, cost: bridge.usage.cost.total };
			}
			pi.sendMessage(
				{ customType: "deep-research", content: result.text, display: true, details: result.details },
				{ triggerTurn: result.details.outcome !== undefined && result.details.outcome.status !== "cancelled" },
			);
		} catch (err) {
			ctx.ui.notify(`research failed: ${(err as Error).message}`, "error");
		}
	}

	pi.registerCommand("research-stop", {
		description: "Stop the research run, keeping a checkpoint to resume from",
		handler: async (_args, ctx) => {
			if (!activeRun) {
				ctx.ui.notify("No research run is going", "info");
				return;
			}
			activeRun.abort();
		},
	});

	pi.registerCommand("research-model", {
		description: "Choose the model research runs use",
		handler: async (_args, ctx) => {
			const current = "Pi's current model (follows /model)";
			const own = "drsh's own configured model (drsh setup)";
			const models = ctx.modelRegistry.getAvailable().map((m) => `${m.provider}/${m.id}`);
			const pick = await pickFiltered(ctx, "Model for research runs", [current, own, ...models]);
			if (pick === undefined) return;
			if (pick === current) choice = { kind: "pi" };
			else if (pick === own) choice = { kind: "drsh" };
			else {
				const [provider, ...id] = pick.split("/");
				choice = { kind: "model", provider, id: id.join("/") };
			}
			pi.appendEntry(modelEntry, choice);
			ctx.ui.notify(`Research runs use ${pick}`, "info");
		},
	});

	pi.registerCommand("research-doctor", {
		description: "Check the model, search and scraper a run needs",
		handler: async (_args, ctx) => {
			// drsh first, before the model: the doctor is where a user goes to
			// set things up, and with no drsh it offers to install it. Loading
			// its settings brings in the real tools; a drsh that cannot load
			// them is reported by the doctor run below.
			const failed = await ensureDrsh(ctx).then(
				() => undefined,
				(err: Error) => err,
			);
			// Still not installed (declined, or its installer failed): say why,
			// rather than run a doctor that is not there.
			if (failed && missing) {
				ctx.ui.notify(failed.message, "error");
				return;
			}
			let model: Model<Api> | undefined;
			try {
				model = resolveModel(ctx).model;
			} catch (err) {
				ctx.ui.notify((err as Error).message, "error");
				return;
			}
			ctx.ui.setStatus("deep-research", "checking drsh…");
			try {
				const { value: r } = await withEndpoint(ctx, model, undefined, (env) => runPlain(bin(), ["doctor"], { env }));
				const verdict = r.code === 0 ? "drsh doctor: ready" : "drsh doctor: something is broken (✗ lines)";
				pi.sendMessage({ customType: "deep-research-doctor", content: `${verdict}\n\n${(r.stdout + r.stderr).trim()}`, display: true });
			} catch (err) {
				const e = err as NodeJS.ErrnoException;
				ctx.ui.notify(e.code === "ENOENT" ? `drsh was not found.\n${installHelp}` : e.message, "error");
			} finally {
				ctx.ui.setStatus("deep-research", undefined);
			}
		},
	});
}

// plainTheme renders the progress as plain text for the model-facing partial
// content, which carries no colour.
const plainTheme = {
	fg: (_c: string, t: string) => t,
	bold: (t: string) => t,
	italic: (t: string) => t,
} as unknown as Theme;
