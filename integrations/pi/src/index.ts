// deep-research in Pi: the deep_research, research_confirm, research_ask,
// research_reshape, research_kb, research_audit and research_doctor tools, and
// the /research, /research-reshape, /research-delete, /research-kb,
// /research-audit, /research-model, /research-confirm, /research-watch,
// /research-doctor and /research-stop commands.
// drsh does the research; Pi's model answers its model calls through a local
// bridge (bridge.ts), so a run needs no model setup in drsh and its usage is
// counted in the session.

import { mkdir, mkdtemp } from "node:fs/promises";
import { existsSync, mkdirSync, realpathSync, writeFileSync } from "node:fs";
import { homedir } from "node:os";
import { dirname, isAbsolute, join, relative, resolve, sep } from "node:path";
import type { Api, Model } from "@earendil-works/pi-ai";
import { StringEnum } from "@earendil-works/pi-ai";
import { type AgentToolResult, type ExtensionAPI, type ExtensionContext, ExtensionEditorComponent, type Theme } from "@earendil-works/pi-coding-agent";
import { Box, CancellableLoader, Container, Text, TruncatedText } from "@earendil-works/pi-tui";
import { Type, type TSchema } from "typebox";
import { auditArgs, auditClaims, auditSources, auditText, auditUsage, parseAudit, type AuditFilter } from "./audit.ts";
import { Refs, kbArgs, listLimit, listText, parseList, parseSearch, readKB, rereadPositions, rereadTargets, shownPages, searchText, unreadNote, showText, runModes, runConfidences, runStates, type KBList, type KBRequest, type ListResult, type RunState, type SearchResult, type ShowResult, checkText, earlierLines, type CheckResult } from "./kb.ts";
import { askChoices, askDefault, askExceptions, askHelp, askLabels, footerLabels, readAskFirst, requestsConfirmationChange, skips, startScreen, stepAskFirst, writeAskFirst, type AskFirst } from "./confirm.ts";
import { checkAnswers, clip, maxAnswerChars, maxAnswers, maxRevisits, type Answer, type NewRun } from "./args.ts";
import { capList, capsFromParams, capValue, capWords, hasPrice, oldCap, parseCaps, parseHarnessCosts, raisesCap, readCap, setCaps, unpricedCap, type Caps } from "./caps.ts";
import { startBridge, type Bridge } from "./bridge.ts";
import { optedOut, parseRunPages, RunPages, watchCommand, watchEnv, watchNeeds } from "./watch.ts";
import { canAddToPath, findDrsh, installCommand, installedBin, installerSaid, runInstaller } from "./install.ts";
import type { Question } from "./events.ts";
import { perTopic, planLines, planRows, planView, subTopicNames, tooMany, withSubTopics, type Plan } from "./plan.ts";
import { outcomeLines, progressLines, type ResearchDetails, statusLabel, tickMs } from "./render.ts";
import { declined, ownUsage, readJSON, research, runInFolder, settingUpSearch, stoppedRows, stoppedRuns, type Hooks, type Refined, type Request, type Result, type RunRecord } from "./research.ts";
import { checkShape, parseReshapeArgs, reshape, reshapeSettings, reshapeUsage, runShape, savedReports, shapeChanges, withShape, type ReportPurpose } from "./reshape.ts";
import { runPlain } from "./runner.ts";
import { accept, changeEngine, configuredSearxng, doctorText, hasHosted, hasSearchOnly, neverAgain, offerText, parseSearchFallback, parseSearchSource, parseVersion, publicSearxng, refusedEngines, refusedNotice, refusedQuestion, runAnyway, searchProblem, setupPrompt, sourceProblem, withoutURLSecrets } from "./services.ts";
import {
	completions,
	describe,
	effective,
	excludedBy,
	fromParams,
	implied,
	paramName,
	toParams,
	parseCommandArgs,
	parseSettings,
	step,
	valueLabel,
	type Setting,
} from "./settings.ts";
import { type MenuResult, pick as pickWithNotice, pickFiltered, SettingsMenu, startLabel } from "./menu.ts";

const watchUsage = `Usage: ${watchCommand} [run-folder | run.json | stop]`;
const modelEntry = "deep-research-model";
// searchCheckMs bounds the search check a configured SearXNG gets before
// the offer (drsh doctor --only search): one instance, usually on this
// machine, answers or refuses within seconds, and a run waits on it with
// the user watching. A check cut short offers nothing and the run goes on.
// drsh doctor takes no SIGINT of its own, so the stop ends it at once.
const searchCheckMs = 15_000;
// versionCheckMs bounds the `drsh --version` a local-search handoff reads,
// which answers at once; past it, the handoff names the full doctor.
const versionCheckMs = 5_000;
// checkWait bounds the review's check for earlier runs: it reads the head
// of each saved run (a quarter of a second for three hundred), and the
// review shows nothing until it answers.
const checkWait = 3_000;
const runEntry = "deep-research-run";
const deletedEntry = "deep-research-deleted";
// refsEntry is the short names a search gave capture IDs (see Refs).
const refsEntry = "deep-research-refs";

// Resumed is the model a resume goes on (undefined: the default), and the
// note saying why it is not the one the run was picked for, when it is not.
type Resumed = { model?: string; note?: string };

// ModelChoice is what /research-model picked: Pi's current model, one model
// from Pi's registry, or drsh's own configured model (no bridge).
type ModelChoice = { kind: "pi" } | { kind: "drsh" } | { kind: "model"; provider: string; id: string };

const installHelp = [
	"Install drsh, the deep-research CLI:",
	"  Linux, macOS, WSL2: curl -fsSL https://drsh.app/install.sh | bash",
	"  Windows: iex (irm https://drsh.app/install.ps1)",
	"or set DRSH_BIN to its path.",
].join("\n");

// SearchFound is what drsh said of search: why it has nothing of its own, or
// the engines refusing the user's running SearXNG; neither where it works.
type SearchFound = { problem?: string; refused?: string };
// searchFound reads it from the doctor's output. source is where searches go:
// only the user's own SearXNG is "running, but refused". A public instance
// whose engines refuse, or a drsh that does not say, keeps the setup offer.
function searchFound(doctor: string, source: string | undefined): SearchFound {
	const refused = source === configuredSearxng ? refusedEngines(doctor) : undefined;
	return refused ? { refused } : { problem: searchProblem(doctor) };
}

// SearchHold is why a run does not start: search is being set up first, or
// the user called it off.
type SearchHold = "setup" | { cancelled: string };

// noSearchOfferFile marks "Don't ask again" for the local-search offer,
// which leaves out the check before a run and all it would ask,
// beside the runs: the extension's own, as drsh's config is the user's.
function noSearchOfferFile(): string {
	return join(dirname(reportsRoot()), "no-search-offer");
}

// askFirstFile keeps the user's /research-confirm choice in the system's
// config folder, apart from the runs: beside them, moving the runs folder
// (DEEP_RESEARCH_PI_RUNS) or clearing the cache put "Always ask me" back to
// the default unseen, a permission the user had withheld. A session entry
// (as /research-model's) would start each new session at the default.
function askFirstFile(): string {
	const config =
		process.env.XDG_CONFIG_HOME ||
		(process.platform === "win32" ? process.env.APPDATA : undefined) ||
		join(homedir(), process.platform === "darwin" ? "Library/Application Support" : ".config");
	return join(config, "deep-research-pi", "ask-first.json");
}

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

// Unattended is a run that started without asking: by the user's setting,
// or because the call's confirm_settings asked to skip the start screen.
// plan is the plan it showed as it started, what it ran on.
type Unattended = { bySetting: boolean; setting: AskFirst; plan?: Plan };

// depthOf is a run's depth: the one chosen, else the user's default.
function depthOf(s: Setting[], values: Record<string, string>): string {
	return effective(s, values).mode ?? "";
}

// ToolUpdate is the partial-result callback Pi gives a tool call.
type ToolUpdate = (u: { content: { type: "text"; text: string }[]; details: ResearchDetails }) => void;

// toRow draws a run's progress in its tool call's row: the details for Pi,
// the same lines as plain text for the model's partial content.
function toRow(onUpdate: ToolUpdate | undefined): ((d: ResearchDetails) => void) | undefined {
	return onUpdate && ((d) => onUpdate({ content: [{ type: "text", text: progressLines(d, plainTheme).join("\n") }], details: d }));
}

// o.installerBase stands in for where drsh's installer is downloaded from,
// and o.searchCheckMs and o.versionCheckMs for searchCheckMs and
// versionCheckMs, in tests.
export default function deepResearch(pi: ExtensionAPI, o: { installerBase?: string; searchCheckMs?: number; versionCheckMs?: number } = {}) {
	const searchCheckLimit = o.searchCheckMs ?? searchCheckMs;
	const versionCheckLimit = o.versionCheckMs ?? versionCheckMs;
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
	// configuredCaps are the spending caps drsh is configured with, read with
	// its settings; empty from a drsh too old to say them.
	let configuredCaps: Caps = {};
	// runPages is whether this drsh has a page for one run to watch.
	let runPages = false;
	// harnessCosts is whether this drsh counts the costs Pi reports.
	let harnessCosts = false;
	// pages is the drsh serve behind /research-watch, and watched the run
	// going with the UI: searching is whether it got past its questions and
	// plan, before which drsh shows nothing of it.
	const pages = new RunPages();
	let watchRequests = new AbortController();
	// sessionEnd stops an audit, or its picker, left open as the session ends.
	let sessionEnd = new AbortController();
	let watched: { reports: string; searching: boolean } | undefined;
	const canWatch = () => runPages && !optedOut();
	let loadError = "";
	// missing is set while drsh could not be found at all, the case its
	// installer is offered for; a drsh that fails is not reinstalled.
	let missing = false;
	let choice: ModelChoice = { kind: "pi" };
	// lastReport is the last run that wrote a .json, what research_ask reads
	// by default: a run stopped or failed after it leaves none, and must not
	// hide the one before.
	// refs are the short names research_kb search gives capture IDs, for
	// research_kb show and deep_research's revisit (see Refs).
	// They are the conversation's: saved as they are given, and read back
	// with its branch, since a reload starts this extension over.
	let refs = new Refs();
	// offer is the last kb search of this extension's runs, whose pages the
	// start screen of a deep_research call lets the user add: an agent asked
	// to revisit what it just found left them off about half its calls, and
	// the screen had no way to put them back. It stands for the user message
	// the search was made under and the next one (userTurn counts them), and
	// until a run starts, another search, or another branch.
	let offer: { query: string; pages: ReturnType<typeof shownPages>; turn: number } | undefined;
	let lastListTurn = -Infinity;
	let previousListTurn = -Infinity;
	let ordinalChoice: { turn: number; pages: ReturnType<typeof shownPages> } | undefined;
	let userTurn = 0;
	let userText = "";
	let confirmationRequested = false;
	// offerGen moves whenever the offer ends, so a search that began before
	// does not put back one that a newer search, a started run or a branch
	// switch ended while it ran.
	let offerGen = 0;
	const nestedCalls = new Set<string>();
	const endOffer = () => {
		offer = undefined;
		return ++offerGen;
	};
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
	// A clarifier whose questions went to the agent is continued by its next
	// answered call. A new question or branch must not inherit that bill.
	let pendingClarification: { question: string; cost: unknown } | undefined;
	let clarificationGen = 0;
	function endClarification(): number {
		pendingClarification = undefined;
		return ++clarificationGen;
	}
	// unsavedAsk is a choice the file could not take: it
	// holds for this session, over what the file says.
	let unsavedAsk: AskFirst | undefined;

	// askFirst is the user's setting for when an agent's run asks first,
	// read at each call: a choice made in another open session holds here
	// too.
	function savedAskFirst(): AskFirst | undefined {
		return unsavedAsk ?? readAskFirst(askFirstFile());
	}

	function askFirst(): AskFirst {
		return savedAskFirst() ?? askDefault;
	}

	function showAskFirst(ctx: ExtensionContext, v: AskFirst): void {
		if (ctx.hasUI) ctx.ui.setStatus("deep-research-confirm", `Research: ${footerLabels[v]} · change: /research-confirm`);
	}

	// Only UI selections and keystrokes call this. A failed write retains
	// the user's choice for this session, with an explicit warning.
	function saveAskFirst(ctx: ExtensionContext, v: AskFirst): string {
		let message = `The agent's research: ${askLabels[v]}`;
		try {
			writeAskFirst(askFirstFile(), v);
			unsavedAsk = undefined;
			ctx.ui.notify(message, "info");
		} catch (err) {
			unsavedAsk = v;
			message += `, for this session only: it could not be saved (${(err as Error).message})`;
			ctx.ui.notify(message, "warning");
		}
		showAskFirst(ctx, v);
		return message;
	}

	async function pickAskFirst(ctx: ExtensionContext, first = false, signal?: AbortSignal): Promise<string | undefined> {
		if (!ctx.hasUI || signal?.aborted) return undefined;
		const current = askFirst();
		const values = first ? [askDefault, ...askChoices.filter((v) => v !== askDefault)] : askChoices;
		const options = values.map((v) => `${askLabels[v]}: ${askHelp[v]}${first ? (v === askDefault ? " (recommended)" : "") : (v === current ? " (current)" : "")}`);
		const title = first ? "When Pi's agent researches something, when should it ask you first?" : "When the agent's research asks you first";
		const pick = await ctx.ui.select(`${title}\n${askExceptions}`, options, { signal });
		const v = pick === undefined ? undefined : values[options.indexOf(pick)];
		if (!v || signal?.aborted) return undefined;
		return saveAskFirst(ctx, v);
	}

	async function loadSettings(): Promise<Setting[]> {
		try {
			const r = await runPlain(bin(), ["settings"]);
			if (r.code !== 0) {
				const old = /unknown command|unknown flag/i.test(r.stderr);
				throw new Error(old ? `drsh is too old for this extension: run \`drsh update\`. (${r.stderr.trim()})` : r.stderr.trim() || `drsh settings exited ${r.code}`);
			}
			settings = parseSettings(r.stdout);
			configuredCaps = parseCaps(r.stdout);
			runPages = parseRunPages(r.stdout);
			harnessCosts = parseHarnessCosts(r.stdout);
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
			configuredCaps = {};
			runPages = false;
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
	// searchOffered: the local-search offer was looked at this session. It
	// is made once a session: asked before every run, "Not now" was a
	// question each time. A run cancelled because the SearXNG's engines
	// refused it clears it (askRefused).
	let searchOffered = false;

	// offerLocalSearch offers, where drsh doctor says search has nothing of
	// its own, to have the agent set up a local SearXNG before the run that
	// needs it. Accepted, the setup is handed to the agent (handOff) and
	// "setup" returned: the run waits for it. Where the user's SearXNG runs
	// and its engines refuse it, there is nothing to set up: the user is
	// asked whether to run at all (askRefused), and a run called off returns
	// why. undefined is a run that goes on. Asked of the user only: with no
	// UI nothing is offered. always is the doctor's: the place to set things
	// up offers each time, from the doctor output it already has. then is
	// the request's last line, what the agent does once search answers.
	// named is the model the agent's call named, which the run is on rather
	// than the session's choice.
	async function offerLocalSearch(
		ctx: ExtensionContext,
		signal: AbortSignal | undefined,
		then: string | undefined,
		o: { always?: boolean; doctor?: string; named?: string } = {},
	): Promise<SearchHold | undefined> {
		const { always = false, doctor } = o;
		if ((searchOffered && !always) || !ctx.hasUI || signal?.aborted) return undefined;
		const offeredBefore = searchOffered;
		searchOffered = true;
		if (!always && existsSync(noSearchOfferFile())) return undefined;
		const { problem, refused } = doctor === undefined ? await searchCheck(ctx, signal) : searchFound(doctor, refusedEngines(doctor) && (await searchSource(signal)).source);
		if (signal?.aborted) return undefined;
		if (refused) {
			if (!always) return askRefused(ctx, signal, refused);
			ctx.ui.notify(refusedNotice(refused), "warning");
			// Nothing was asked: the next run still checks, unless one before
			// was told to run anyway.
			searchOffered = offeredBefore;
			return undefined;
		}
		if (!problem) return undefined;
		const q = offerText(problem);
		const pick = await ctx.ui.select(q.title, q.options, { signal });
		if (signal?.aborted) return undefined;
		if (pick === neverAgain) {
			try {
				mkdirSync(dirname(noSearchOfferFile()), { recursive: true });
				writeFileSync(noSearchOfferFile(), "");
				ctx.ui.notify("Not offered again before a run; /research-doctor still offers it", "info");
			} catch (err) {
				ctx.ui.notify(`could not save it: ${(err as Error).message}`, "warning");
			}
		}
		if (pick !== accept) return undefined;
		// The version picks the guide and the check its drsh has. A drsh that
		// does not say, or says no release (a build of any checkout), gets
		// main's guide and the full doctor, which every drsh has.
		const version = await drshVersion(signal);
		// Stopped while it ran: nothing is handed over, and the run that
		// waited ends as stopped.
		if (signal?.aborted) return undefined;
		const piModel = onPiModel(o.named);
		handOff(ctx, setupPrompt(bin(), { version, searchOnly: hasSearchOnly(version), piModel }, then));
		return "setup";
	}

	// askRefused asks whether to run while the engines behind the user's
	// SearXNG refuse it, and returns why the run is off, or undefined for one
	// that goes on. Esc calls it off, as Enter alone does. The refusal passes,
	// so a run called off leaves the next one to check again; "Run anyway" is
	// not asked twice in a session.
	async function askRefused(ctx: ExtensionContext, signal: AbortSignal | undefined, engines: string): Promise<SearchHold | undefined> {
		const q = refusedQuestion(engines);
		const pick = await ctx.ui.select(q.title, q.options, { signal });
		if (pick === runAnyway && !signal?.aborted) return undefined;
		searchOffered = false;
		// Stopped at the question: the caller ends the run as stopped.
		if (signal?.aborted) return undefined;
		if (pick !== changeEngine) return { cancelled: "the user cancelled it because their SearXNG's search engines are refusing it right now" };
		ctx.ui.notify("The run was not started. To choose another search engine, run this in a terminal: drsh setup search", "info");
		return { cancelled: "the user is changing the search engine first, with `drsh setup search` in a terminal" };
	}

	// drshVersion is the release drsh says it is, or undefined where it says
	// none. Bounded: /research-doctor has no stop of its own to end it.
	// Waited for no longer than that: a drsh that ignores the stop is
	// killed by the runner after its grace, which is not waited out.
	async function drshVersion(signal: AbortSignal | undefined): Promise<string | undefined> {
		const probeStop = AbortSignal.any([AbortSignal.timeout(versionCheckLimit), ...(signal ? [signal] : [])]);
		const v = await new Promise<Awaited<ReturnType<typeof runPlain>> | undefined>((resolve) => {
			runPlain(bin(), ["--version"], { signal: probeStop }).then(resolve, () => resolve(undefined));
			probeStop.addEventListener("abort", () => resolve(undefined), { once: true });
		});
		return v?.code === 0 && !v.aborted ? parseVersion(v.stdout) : undefined;
	}

	// searchSource is where drsh's searches go, undefined where it does not
	// say. Read again, not from the session's cached settings: search set up
	// (or changed) since the session started is what a run will use.
	async function searchSource(signal: AbortSignal | undefined): Promise<{ source?: string; fallback: string[] }> {
		const out = await runPlain(bin(), ["settings"], { signal }).catch(() => undefined);
		return out?.code === 0 ? { source: parseSearchSource(out.stdout), fallback: parseSearchFallback(out.stdout) } : { fallback: [] };
	}

	// searchCheck is what keeps search from working, from drsh's
	// configuration where that says (off, public instances), and from one
	// search for a configured SearXNG, which may be stopped, or for public
	// instances with a search_fallback behind them: that one may answer, and
	// then there is nothing to set up. A drsh too old
	// to say where its searches go is not checked: the full doctor it took
	// before held the run up to a minute in silence. /research-doctor still
	// offers from its own output.
	async function searchCheck(ctx: ExtensionContext, signal: AbortSignal | undefined): Promise<SearchFound> {
		const { source, fallback } = await searchSource(signal);
		if (source === undefined) return {};
		const covered = source === publicSearxng && fallback.length > 0;
		if (source !== configuredSearxng && !covered) return { problem: sourceProblem(source) };
		return hasHosted(fallback) ? {} : probeSearch(ctx, signal, source);
	}

	// probeSearch runs drsh doctor --only search, the wait shown where the
	// user looks: the footer status alone read as a run hung. In the
	// terminal it is Pi's loader, which Esc skips; nothing else could stop
	// it from /research, whose command Pi waits on before it reads the next.
	// Skipped, timed out or failed, it offers nothing and the run goes on.
	async function probeSearch(ctx: ExtensionContext, signal: AbortSignal | undefined, source: string): Promise<SearchFound> {
		const timeout = AbortSignal.timeout(searchCheckLimit);
		const check = (skip?: AbortSignal) =>
			runPlain(bin(), ["doctor", "--only", "search"], { signal: AbortSignal.any([timeout, ...(signal ? [signal] : []), ...(skip ? [skip] : [])]) }).catch(() => undefined);
		const message = `Checking that ${source === configuredSearxng ? "your SearXNG" : "web search"} answers (drsh doctor --only search, up to ${Math.round(searchCheckLimit / 1000)}s)`;
		const r = ctx.mode === "tui" ? await withLoader(ctx, message, check) : await withClock(ctx, message, check);
		if (r?.aborted && timeout.aborted && !signal?.aborted) {
			ctx.ui.notify(`The search check took over ${Math.round(searchCheckLimit / 1000)}s; the run goes on without it.`, "warning");
		}
		return r && !r.aborted ? searchFound(r.stdout, source) : {};
	}

	// withLoader runs f under a spinner in place of the editor; Esc aborts
	// f's signal and closes it. Pi's BorderedLoader is the same, but draws
	// its hint from Pi's global theme rather than the one it is given.
	function withLoader<T>(ctx: ExtensionContext, message: string, f: (skip: AbortSignal) => Promise<T | undefined>): Promise<T | undefined> {
		return ctx.ui.custom<T | undefined>((tui, theme, _kb, done) => {
			const loader = new CancellableLoader(tui, (s) => theme.fg("accent", s), (s) => theme.fg("muted", s), `${message}…`);
			loader.onAbort = () => done(undefined);
			void f(loader.signal).then(done);
			const box = new Container();
			box.addChild(loader);
			box.addChild(new Text(theme.fg("dim", "esc skips the check"), 1, 0));
			return Object.assign(box, { handleInput: (d: string) => loader.handleInput(d), dispose: () => loader.dispose() });
		});
	}

	// withClock runs f with a line above the editor counting its seconds:
	// outside the terminal there is no loader to draw.
	async function withClock<T>(ctx: ExtensionContext, message: string, f: () => Promise<T>): Promise<T> {
		const started = performance.now();
		let ticks = 0;
		// One short line: as lines, which Pi cuts only past ten.
		// setInterval runs on Node's monotonic clock and can wake 1ms before a
		// whole second elapses; Math.floor would repeat 0s instead of ticking.
		const draw = (secs: number) => ctx.ui.setWidget("deep-research", [`${message}… ${secs}s`]);
		draw(0);
		const timer = setInterval(() => {
			ticks += 1;
			draw(Math.max(ticks, Math.round((performance.now() - started) / 1000)));
		}, 1000);
		try {
			return await f();
		} finally {
			clearInterval(timer);
			ctx.ui.setWidget("deep-research", undefined);
		}
	}

	// handOff sends text to the agent as the user's message. Mid-turn (the
	// agent's deep_research call) it steers: it is read right after the
	// call's result, before the agent does anything else; queued after the
	// turn, the agent went on without search, or called again.
	function handOff(ctx: ExtensionContext, text: string): void {
		if (ctx.isIdle()) pi.sendUserMessage(text);
		else pi.sendUserMessage(text, { deliverAs: "steer" });
	}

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
	// from the network. Where that folder is off PATH, so a terminal would
	// not find drsh there, it offers to add it, as the Windows installer
	// does unasked: install.sh edits the shell's startup files only when
	// told to.
	async function offerInstall(ctx: ExtensionContext, notFound: Error, signal?: AbortSignal): Promise<Setting[]> {
		const where = installedBin();
		const install = "Install drsh";
		const withPath = "Install drsh and add it to PATH";
		const offerPath = canAddToPath();
		const pick = await ctx.ui.select(
			[
				"deep-research runs drsh, its command-line tool, which is not installed.",
				`Install it with its installer${where ? ` into ${dirname(where)}` : ""}${process.platform === "win32" ? ", which adds that folder to your user PATH" : ""}?`,
				...(offerPath ? ["That folder is not on your PATH: adding it puts a line in your shell's startup file, so drsh also runs from a terminal."] : []),
				`  ${installCommand()}`,
			].join("\n"),
			offerPath ? ["Not now", withPath, install] : ["Not now", install],
			{ signal },
		);
		if ((pick !== install && pick !== withPath) || signal?.aborted) throw notFound;
		ctx.ui.setStatus("deep-research", "installing drsh…");
		let r;
		try {
			r = await runInstaller({ signal, base: o.installerBase, addToPath: pick === withPath });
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
		ctx.ui.notify(installerSaid(r.stdout, r.stderr) ?? `drsh installed: ${bin()}`, "info");
		return s;
	}

	// resolveModel is the model a run is answered by, or none when drsh's own
	// configured model was chosen. A model Pi knows but has no sign-in for
	// is refused here: Pi's registry lists every provider's models, and one
	// the agent named on its own (a provider the user never set up) passed,
	// and failed in drsh's first call as the bridge's 502.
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
		const label = `${model.provider}/${model.id}`;
		if (!ctx.modelRegistry.hasConfiguredAuth(model)) {
			throw new Error(
				named
					? `Pi has no sign-in for ${model.provider}, so ${label} cannot answer a run: leave model unset and the user's choice applies`
					: `Pi has no sign-in for ${model.provider}, so ${label} cannot answer a run; pick another with /research-model`,
			);
		}
		return { model, label };
	}

	// onPiModel says whether a run, on named or else the user's choice, is
	// answered by one of Pi's models.
	function onPiModel(named: string | undefined): boolean {
		return named !== undefined || choice.kind !== "drsh";
	}

	// uncapped is why a dollar cap cannot stop a run, on named or else the
	// user's choice; undefined when it can, or when drsh itself says (its own
	// model). A model Pi cannot use answers no run: resolveModel says why.
	function uncapped(ctx: ExtensionContext, named: string | undefined): string | undefined {
		let model: Model<Api> | undefined;
		try {
			model = resolveModel(ctx, named).model;
		} catch {
			return undefined;
		}
		if (!model) return undefined;
		if (!hasPrice(model, ctx.modelRegistry)) return unpricedCap;
		return harnessCosts ? undefined : oldCap;
	}

	// defaultModelLabel is the model a run gets with none named: the
	// /research-model choice, else Pi's current model.
	function defaultModelLabel(ctx: ExtensionContext): string {
		if (choice.kind === "drsh") return "drsh's configured model";
		if (choice.kind === "model") return `${choice.provider}/${choice.id}`;
		return ctx.model ? `${ctx.model.provider}/${ctx.model.id}` : "none selected in Pi";
	}

	// withEndpoint runs f with drsh pointed at Pi's model, and returns what
	// it returned with the usage the bridge counted.
	async function withEndpoint<T>(
		ctx: ExtensionContext,
		model: Model<Api> | undefined,
		signal: AbortSignal | undefined,
		f: (env: Record<string, string>) => Promise<T>,
		onForced?: (note: string) => void,
	): Promise<{ value: T; bridge?: Bridge }> {
		if (!model) {
			return { value: await f({}) };
		}
		const bridge = await startBridge({
			model,
			priced: hasPrice(model, ctx.modelRegistry),
			session: pi.getThinkingLevel(),
			signal,
			onForced,
			stream: (m, c, o) => ctx.modelRegistry.streamSimple(m, c, o),
		});
		try {
			return { value: await f(bridge.env), bridge };
		} finally {
			await bridge.close();
		}
	}

	// effortNoted puts the bridge's word that effort "none" did not turn
	// thinking off on the view as it comes, and at the head of the result.
	function effortNoted(update: (d: ResearchDetails) => void) {
		let note: string | undefined;
		let last: ResearchDetails | undefined;
		const send = (d: ResearchDetails) => {
			last = d;
			if (note) d.effortNote = note;
			update(d);
		};
		return {
			update: send,
			onForced: (n: string) => {
				note = n;
				if (last) send(last);
			},
			tell: (text: string) => (note ? `Tell the user about the model's thinking: ${note}.\n\n${text}` : text),
		};
	}

	// resumeModel is the model picked for the run that saved checkpoint, the
	// latest of this branch's runs to save it; undefined (the default) for a
	// run on the default or one this branch never ran. The paths are
	// compared as drsh opens them, from Pi's working directory: a checkpoint
	// typed as a relative path is still that run's. A run on the default
	// resumes on the default as it is now, as it always has: switching
	// /model and resuming is how a run gets off a model that failed it. A
	// picked model Pi can no longer use is not kept: every resume failed on
	// it, and no /research-model choice could replace it; the run resumes on
	// the default, and note says so.
	function resumeModel(ctx: ExtensionContext, checkpoint: string): Resumed {
		return usableModel(ctx, savedRun(ctx, checkpoint)?.model);
	}

	// savedRun is the latest of this branch's runs to save checkpoint.
	function savedRun(ctx: ExtensionContext, checkpoint: string): RunRecord | undefined {
		const want = canonical(checkpoint);
		return ctx.sessionManager
			.getBranch()
			.filter((e) => e.type === "custom" && e.customType === runEntry)
			.map((e) => (e as { data?: RunRecord }).data)
			.findLast((r) => r?.checkpoint !== undefined && (r.checkpointFile ?? canonical(r.checkpoint)) === want);
	}

	// canonical is the file a path names, as drsh opens it from Pi's working
	// directory: the path as given goes to the OS's realpath, which follows
	// a symlink before a ".." after it, as drsh's open does (resolving it
	// first, as Node's own realpathSync does, dropped both); the path
	// resolved when it is gone.
	function canonical(path: string): string {
		try {
			return realpathSync.native(path);
		} catch {
			return resolve(path);
		}
	}

	// usableModel is model when Pi can still answer with it, else undefined
	// (the default), with a note saying so: with a UI the user confirms the
	// default first (fallbackConfirmed), headless the tool's result says it.
	function usableModel(ctx: ExtensionContext, model: string | undefined): Resumed {
		if (!model) return {};
		try {
			resolveModel(ctx, model);
			return { model };
		} catch (err) {
			return { note: `The run was on ${model}, which it cannot resume on (${(err as Error).message}); this resume used ${defaultModelLabel(ctx)} in its place.` };
		}
	}

	// fallbackConfirmed asks, with a UI, before a run picked for one model
	// resumes on the default: another provider or price tier, which a notice
	// beside the run starting gave no chance to decline. True headless, and
	// when there is nothing to fall back from.
	async function fallbackConfirmed(ctx: ExtensionContext, r: Resumed, signal?: AbortSignal): Promise<boolean> {
		if (!r.note || !ctx.hasUI) return true;
		const go = `Resume on ${defaultModelLabel(ctx)}`;
		const title = r.note.replace(/; this resume used .*$/, "");
		return (await ctx.ui.select(title, [go, "Don't resume"], { signal })) === go && !signal?.aborted;
	}

	// resumeOn is the model /research-resume goes on: with a model picked
	// for the run, the user chooses between it and their default, as a
	// resume has no start screen. A picked model can pass the sign-in check
	// and still fail every call (a key the provider rejects): the default is
	// the way past it without repeating finished searches. false when the
	// choice was closed.
	async function resumeOn(ctx: ExtensionContext, r: Resumed, signal: AbortSignal): Promise<string | undefined | false> {
		if (!(await fallbackConfirmed(ctx, r, signal))) return false;
		if (!r.model) return undefined;
		const picked = `${r.model} (picked for this run)`;
		const fallback = `default: ${defaultModelLabel(ctx)}`;
		const pick = await ctx.ui.select("Model to resume on", [picked, fallback], { signal });
		if (pick === undefined || signal.aborted) return false;
		return pick === picked ? r.model : undefined;
	}

	function remember(rec: RunRecord | undefined): void {
		if (!rec) return;
		if (rec.json) lastReport = rec;
		if (!rec.reshaped) lastRun = rec;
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
	// say in words what to change in it (refine), edit the sub-topics as plain
	// text (one per line), or stop. Esc stops.
	async function reviewPlan(ctx: ExtensionContext, raw: unknown, refine: (plan: unknown, text: string) => Promise<Refined>, signal?: AbortSignal): Promise<unknown | "stop"> {
		const run = "▶ Run this plan";
		const change = "Refine… (say what to change)";
		const edit = "Edit sub-topics";
		const stop = "Cancel";
		let plan = (raw ?? {}) as Plan;
		let planned = subTopicNames(plan).length;
		// Asked once, for the question as planned: whether it was
		// researched before, said while the user can still decide.
		const earlier = await earlierRuns(plan.question, signal);
		const max = settings.find((x) => x.key === "topics")?.max;
		// notice is why the last edit was not taken, shown under the options.
		let notice: string | undefined;
		try {
			for (;;) {
				showPlan(ctx, plan, planned, earlier);
				const pick = await pickWithNotice(ctx, "Review the plan", [run, change, edit, stop], { notice, signal, primary: 0 });
				notice = undefined;
				if (pick === undefined || pick === stop) return "stop";
				if (pick === run) return plan;
				if (pick === change) {
					const asked = clip((await ctx.ui.input("What to change in the plan", "for example: cover quantized models too", { signal })) ?? "");
					if (signal?.aborted) return "stop";
					if (!asked) continue;
					const r = await refine(plan, asked);
					if (signal?.aborted) return "stop";
					if ("failed" in r) {
						notice = `The plan is as it was: ${r.failed}`;
						// It carries what the failed change took, for the run to count.
						if (r.kept) plan = r.kept as Plan;
						continue;
					}
					plan = (r.plan ?? {}) as Plan;
					planned = subTopicNames(plan).length;
					continue;
				}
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

	// showPlan puts the plan above the review's menu: in the terminal as
	// planView draws it, elsewhere as plain lines.
	function showPlan(ctx: ExtensionContext, plan: Plan, planned: number, earlier: string[]): void {
		if (ctx.mode !== "tui") {
			showLines(ctx, "deep-research-plan", [...planLines(plan, planned), ...earlier]);
			return;
		}
		const rows = planRows(plan, planned);
		ctx.ui.setWidget("deep-research-plan", (_tui, theme) => planView(rows, earlier, theme));
	}

	// earlierRuns is the review's lines on the earlier runs of question
	// under this extension's runs: none for a new question, and a line
	// saying so when the check could not be made, which is not "none". It
	// waits at most checkWait: it is advice, and the review waits on it.
	//
	// The wait ends at checkWait or the caller's stop whether or not drsh has
	// exited: the runner's stop waits for the child, up to its own grace,
	// and the review is not held for that.
	async function earlierRuns(question: string | undefined, signal?: AbortSignal): Promise<string[]> {
		if (!question?.trim() || signal?.aborted) return [];
		const stop = new AbortController();
		const couldNot = (why: string) => ["", `Could not check for earlier runs of this question: ${why}`];
		let timer: ReturnType<typeof setTimeout> | undefined;
		let onAbort: (() => void) | undefined;
		const cut = new Promise<string[]>((resolve) => {
			timer = setTimeout(() => resolve(couldNot("it took too long")), checkWait);
			onAbort = () => resolve([]);
			signal?.addEventListener("abort", onAbort, { once: true });
		});
		const check = (async () => {
			try {
				const res = await runPlain(bin(), kbArgs({ action: "check", question }, reportsRoot()), { signal: stop.signal });
				return earlierLines(readKB<CheckResult>(res, "check"));
			} catch (err) {
				return couldNot((err as Error).message.replace(/^drsh kb: /, ""));
			}
		})();
		try {
			return await Promise.race([check, cut]);
		} finally {
			clearTimeout(timer);
			if (onAbort) signal?.removeEventListener("abort", onAbort);
			// A check still running is stopped; it ends on its own time.
			stop.abort();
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
		if (req.kind === "new" && effective(s, req.run.values).images === "on" && model && !model.input.includes("image")) {
			throw new Error("The selected research model does not accept image input. Choose a vision model or turn images off.");
		}
		const reports = await newReportsDir(req.kind === "new" ? req.run.question : "resume");
		// A checkpoint carries no caps: a resumed run keeps those of the run
		// that saved it, where this session has it.
		const caps = setCaps(req.kind === "new" ? req.run.caps : savedRun(ctx, req.checkpoint)?.caps);
		const capped: Request = req.kind === "resume" ? { ...req, caps } : req;
		const watch = { reports, searching: false };
		if (ctx.hasUI) watched = watch;
		const effort = effortNoted((d) => {
			if (d.stage === "run") watch.searching = true;
			hooks.update(d);
		});
		const { value, bridge } = await withEndpoint(ctx, model, signal, (env) =>
			research({ bin: bin(), settings: s, env: canWatch() ? { ...watchEnv, ...env } : env, signal, reports, model: label, req: capped, hooks: { ...hooks, update: effort.update } }),
			effort.onForced,
		).finally(() => {
			if (watched === watch) watched = undefined;
		});
		if (value.record && watch.searching) value.record.reports = reports;
		if (value.record && Object.keys(caps).length) value.record.caps = caps;
		value.text = effort.tell(value.text);
		// The run did not have the limit the user may think it had.
		const note = value.details.state?.capNote;
		if (note) value.text = `Tell the user about their spending cap: ${note}.\n\n${value.text}`;
		if (!bridge) value.details.usage = ownUsage(value.details);
		if (value.record && modelName) value.record.model = modelName;
		// A resume drsh reported nothing of (stopped before it launched, or
		// while it read the checkpoint) ran on no model: its record tied
		// the checkpoint to the one it named, which the next resume then
		// went on. It keeps the model the checkpoint had.
		if (req.kind === "resume" && value.record && !value.details.state?.phase) {
			value.record.model = savedRun(ctx, req.checkpoint)?.model;
		}
		// The file the checkpoint is now: a symlink on its path retargeted
		// later would tie another checkpoint to this run's model.
		if (value.record?.checkpoint) value.record.checkpointFile = canonical(value.record.checkpoint);
		if (started === session) remember(value.record);
		return { result: value, bridge };
	}

	function schema(s: Setting[]): TSchema {
		const props: Record<string, TSchema> = {
			question: Type.Optional(
				Type.String({ description: "The question, the way the user means it, with its constraints (dates, region, versions, budget). The planner works from it alone." }),
			),
			resume: Type.Optional(
				Type.String({ description: "A checkpoint path a cancelled, failed or incomplete run reported: continues that run without repeating finished searches, on the model it ran on. Takes no other parameter; headless (no UI), model may be given with it to resume on another." }),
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
						"With Pi's UI the user reviews and can edit the plan (sub-topics and queries) before searching, as /research does, unless their setting lets this run start without asking. Set false only when the user asks to skip that review. No effect without a UI.",
				}),
			),
			confirm_settings: Type.Optional(
				Type.Boolean({
					description:
						"With Pi's UI the user confirms the question and settings on a start screen, unless their setting lets this run start without asking. Set false only when the user asks to skip that screen. Pages to revisit, a model other than the user's, a depth above their default, or a spending cap above their configured one still show it. No effect without a UI.",
				}),
			),
			trace: Type.Optional(Type.Boolean({ description: "Also write a trace of every search result and model phase, for comparing models later." })),
			revisit: Type.Optional(
				Type.Array(Type.String(), {
					maxItems: maxRevisits,
					description:
						"The ids research_kb search gave (r1, r2, …) of pages from earlier runs the user asked to read again, live, before the search: e.g. [\"r1\", \"r3\"]. The user approves them on the start screen. Not with resume or mode instant.",
				}),
			),
			model: Type.Optional(
				Type.String({ description: "provider/id of a Pi model to research with. Leave unset: the user's /research-model choice, else the current model." }),
			),
		};
		const capped = "Set it only when the user asks for a cap. 0 or unset keeps the user's configured cap.";
		props.max_tokens = Type.Optional(Type.Integer({ minimum: 0, description: `Stop the run's model calls once it has used this many tokens, and deliver what it gathered. ${capped}` }));
		props.max_cost_usd = Type.Optional(
			Type.Number({
				minimum: 0,
				description: `Stop the run's model calls once its estimated cost reaches this many US dollars, and deliver what it gathered. It cannot stop a run on a model with no known price (a local one) or one a subscription pays for: offer max_tokens there. ${capped}`,
			}),
		);
		return Type.Object({ ...props, ...settingParams(s, describe) });
	}

	// settingParams is a tool parameter for each setting, described by say.
	function settingParams(s: Setting[], say: (x: Setting) => string): Record<string, TSchema> {
		const props: Record<string, TSchema> = {};
		for (const x of s) {
			const description = say(x);
			props[paramName(x.key)] = Type.Optional(
				x.count
					? Type.Integer({ minimum: x.min ?? 0, ...(x.max ? { maximum: x.max } : {}), description })
					: StringEnum(x.choices.map((o) => o.value), { description }),
			);
		}
		return props;
	}

	function requestOf(s: Setting[], p: Record<string, unknown>): Request {
		// The path as given: drsh writes the checkpoint back and removes it
		// at the path it is handed, and given the file a symlink names it
		// changed the file and not the link. The model is looked up by the
		// file (canonical).
		if (typeof p.resume === "string" && p.resume) {
			// Not dropped in silence: the caller would take the run for capped.
			if (Object.keys(capsFromParams(p)).length) {
				throw new Error("resume takes no other parameter: leave max_tokens and max_cost_usd unset, and the run keeps the caps it was started with in this session, else the configured ones");
			}
			return { kind: "resume", checkpoint: p.resume };
		}
		const question = typeof p.question === "string" ? p.question.trim() : "";
		if (!question) {
			throw new Error("deep_research needs a question (or resume with a checkpoint path)");
		}
		const answers = Array.isArray(p.answers) ? (p.answers as Answer[]) : undefined;
		if (answers) checkAnswers(answers);
		// The short names research_kb search gave stand for their capture IDs.
		const caps = capsFromParams(p);
		const revisit = Array.isArray(p.revisit)
			? (p.revisit as unknown[]).filter((x): x is string => typeof x === "string" && x.trim() !== "").map((x) => refs.resolve(x))
			: [];
		if (revisit.length > maxRevisits) throw new Error(`revisit: at most ${maxRevisits} pages`);
		return {
			kind: "new",
			run: {
				question,
				values: fromParams(s, p),
				domains: Array.isArray(p.domains) ? (p.domains as string[]) : undefined,
				answers: answers ? { questions: [], answers } : undefined,
				trace: p.trace === true,
				...(Object.keys(caps).length ? { caps } : {}),
				...(revisit.length ? { revisit, kb: reportsRoot() } : {}),
			},
			// Reviewed unless the user asked to skip it, as /research always
			// reviews; only a call with the UI has anyone to review it.
			review: p.review_plan !== false,
		};
	}

	function renderDetails(d: ResearchDetails | undefined, expanded: boolean, theme: Theme, fallback: string) {
		if (!d) return new Text(fallback, 0, 0);
		// No spinner on the row's first line: Pi's working loader is the
		// one beside it while the call runs.
		if (d.outcome) return new Text(outcomeLines(d, expanded, theme).join("\n"), 0, 0);
		// Progress one line per row, cut to the width, as showLines draws
		// it above the editor: wrapped, a sub-agent's long search took
		// lines of its own and pushed the rest down.
		const c = new Container();
		for (const l of progressLines(d, theme, Date.now(), { spin: false })) c.addChild(new TruncatedText(l, 0, 0));
		return c;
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
		const resumed = resumeFor(ctx, req, model);
		const view = liveView(ctx, toRow(onUpdate));
		try {
			return withNote(await run(ctx, req, model ?? resumed.model, signal, { update: (d) => view.update(d) }), resumed.note);
		} finally {
			view.close();
		}
	}

	// toolWithUI is a deep_research call as /research runs: it holds the
	// session's one research slot, so /research-stop ends it as it ends
	// /research (Esc still does), the user confirms the question and
	// settings on the same start screen, the agent's choices marked, and
	// reviews the plan. The agent asking for research was the user asking,
	// and the run spends as much as one they typed: they got no say in what
	// it searched. Unless the user's setting (/research-confirm) lets it
	// start without asking: then it shows no dialog, its plan is shown as it
	// starts, and its clarifying questions go back to the agent (see gate). In the terminal the run is drawn in the call's own row,
	// and Pi's working loader names its stage (liveView's inRow); elsewhere
	// (RPC) above the editor and in the row both. A call another tool made
	// (nested, a Code Mode script's) has no row of its own: Pi draws it in
	// its caller's, which shows none of its progress, so it keeps the view
	// above the editor.
	async function toolWithUI(
		ctx: ExtensionContext,
		req: Request,
		model: string | undefined,
		signal: AbortSignal | undefined,
		onUpdate: ToolUpdate | undefined,
		o: { reread: { requested: string[]; asked: boolean }; nested: boolean; confirm: boolean },
	): Promise<{ result: Result; bridge?: Bridge }> {
		const { reread } = o;
		const slot = await claim();
		if (!slot) return { result: busy(req) };
		// Looked up holding the slot: a stopped run winding down, waited
		// for in claim, records its checkpoint and model as it ends.
		const resumed = resumeFor(ctx, req, model);
		const { abort } = slot;
		const stop = () => abort.abort();
		if (signal?.aborted) stop();
		signal?.addEventListener("abort", stop, { once: true });
		const going = (async () => {
			let r = req;
			let ran = model ?? resumed.model;
			let added: Page[] = [];
			// unattended is set for a run that shows no dialog at all.
			let unattended: Unattended | undefined;
			const s = await ensureSettings();
			if (savedAskFirst() === undefined && await pickAskFirst(ctx, true, abort.signal) === undefined) {
				const question = r.kind === "new" ? r.run.question : `resume ${r.checkpoint}`;
				return { result: declined(question, "the confirmation preference picker was closed before starting") };
			}
			const g = r.kind === "new" ? gate(ctx, s, r.run, model, o) : undefined;
			// No start screen: nor the local-search offer, a dialog too; the run
			// searches as configured, as "Not now" does, and the next run that
			// asks still offers it.
			if (r.kind === "new" && g?.start === false) {
				// Instant has no plan review (see planned): with no start screen
				// either, it shows no dialog at all, so it is shown and said as a
				// run that started without asking, though the user only skipped
				// the screen.
				const depth = depthOf(s, r.run.values);
				r = { ...r, review: r.review && !g.skipsAt(depth) && depth !== "instant" };
				if (!r.review) unattended = { bySetting: g.bySetting, setting: g.setting };
			} else if (r.kind === "new" && g) {
				const asked = r.run.question;
				const held = await offerLocalSearch(ctx, abort.signal, "Then call deep_research again with the same arguments.", { named: model });
				if (held) return { result: held === "setup" ? settingUpSearch(asked) : declined(asked, held.cancelled) };
				const { requested } = reread;
				const chosen = await revisitPages(requested.length ? [] : r.run.revisit ?? [], abort.signal);
				if (!chosen) return { result: declined(asked, "the run was stopped while its pages to revisit were looked up") };
				const confirmed = await confirmRun(ctx, s, r.run, r.run.values, model, abort.signal, chosen, offered(), requested, reread.asked, true);
				if (!confirmed) return { result: declined(asked, abort.signal.aborted ? "the run was stopped at the settings screen" : "the user closed the settings screen") };
				// The review follows the setting at the depth the user confirmed.
				r = { ...r, run: confirmed.run, review: r.review && !g.skipsAt(depthOf(s, confirmed.run.values)) };
				ran = confirmed.model;
				added = confirmed.added;
			}
			// Asked holding the slot: a run going refuses this one before any
			// dialog, and /research-stop closes it.
			if (r.kind === "resume" && !(await fallbackConfirmed(ctx, resumed, abort.signal))) {
				return { result: declined(`resume ${r.checkpoint}`, `the user did not resume on ${defaultModelLabel(ctx)} in place of the model the run was picked for`) };
			}
			const hint = unattended && (unattended.bySetting ? `Started without asking (${askLabels[unattended.setting]}): Esc or /research-stop stops it` : "Started without asking, as you asked: Esc or /research-stop stops it");
			const u = unattended;
			const shown = hint && u ? { hint, shown: (plan: Plan) => (u.plan = plan) } : undefined;
			const out = await runWithUI(ctx, r, ran, abort.signal, toRow(onUpdate), ctx.mode === "tui" && !o.nested, shown);
			if (r.kind === "new" && req.kind === "new") {
				const said = unattended ? startedText(s, r.run, unattended, out.result) : changes(req.run, r.run, model, ran, added);
				out.result.text = said + out.result.text;
			}
			return withNote(out, resumed.note);
		})();
		holdUntil(slot, going);
		try {
			return await going;
		} finally {
			signal?.removeEventListener("abort", stop);
		}
	}

	// gate is what the user's setting and the call make of a new run's start
	// screen. skipsAt is whether the setting lets a run at a depth go
	// without its plan review; bySetting, whether the setting (not the
	// call's confirm_settings) skipped the start screen.
	function gate(ctx: ExtensionContext, s: Setting[], run: NewRun, model: string | undefined, o: { reread: { requested: string[]; asked: boolean }; confirm: boolean }) {
		const setting = askFirst();
		showAskFirst(ctx, setting);
		const depth = depthOf(s, run.values);
		const screens = startScreen({
			setting,
			depth,
			configured: s.find((x) => x.key === "mode")?.value ?? "",
			revisit: (run.revisit?.length ?? 0) > 0 || o.reread.requested.length > 0 || o.reread.asked,
			otherModel: model !== undefined && model !== defaultModelLabel(ctx),
			raisesCap: raisesCap(run.caps, configuredCaps),
			confirm: o.confirm,
		});
		return { start: screens.start, setting, bySetting: skips(setting, depth), skipsAt: (d: string) => skips(setting, d) };
	}

	// startedText tells the agent a run started without asking the user, and
	// on what, for it to tell them: no screen showed them any of it. Not for
	// questions handed back, which started nothing.
	function startedText(s: Setting[], run: NewRun, u: Unattended, result: Result): string {
		if (!result.details.outcome) return "";
		const mode = s.find((x) => x.key === "mode");
		const depth = depthOf(s, run.values);
		const on = [`${mode ? valueLabel(mode, depth) : depth} depth`, `on ${result.details.model ?? "the user's default model"}`];
		const used = [...planBudget(u.plan), ...givenSettings(s, run, u.plan !== undefined), ...capWords(run.caps)];
		if (run.domains?.length) used.push(`only ${run.domains.join(", ")}`);
		const why = u.bySetting ? `the user's setting "${askLabels[u.setting]}"` : "the user asked to skip the start screen";
		return `This run started without asking the user first (${why}): ${on.join(", ")}${used.length ? `, with ${used.join(", ")}` : ""}. Tell the user it ran without asking and that they can change when research asks first with /research-confirm or by asking you to open the confirmation picker.\n\n`;
	}

	// planBudget is the plan's sub-topics and pages per topic, as the plan
	// view shows them: what the run went at. drsh fits what the agent asked
	// into the depth's total (four sub-topics of twenty pages read twelve
	// each at quick), so the asked values would misstate it.
	function planBudget(plan: Plan | undefined): string[] {
		if (!plan) return [];
		const n = subTopicNames(plan).length;
		const per = perTopic(plan);
		return [`${n} sub-topic${n === 1 ? "" : "s"}`, ...(per === undefined ? [] : [`${per} page${per === 1 ? "" : "s"} per topic`])];
	}

	// givenSettings is each setting the agent gave, at the value the run
	// went at: the depth can hold one (instant reads two pages, whatever it
	// asked). With a plan, the sub-topics and pages are the plan's, which
	// planBudget gives.
	function givenSettings(s: Setting[], run: NewRun, planned: boolean): string[] {
		const eff = effective(s, run.values);
		const fromPlan = new Set(planned ? ["topics", "sources"] : []);
		return s
			.filter((x) => x.key !== "mode" && !fromPlan.has(x.key) && run.values[x.key] !== undefined)
			.map((x) => {
				const used = `${x.label} ${valueLabel(x, eff[x.key])}`;
				return eff[x.key] === run.values[x.key] ? used : `${used} (asked ${valueLabel(x, run.values[x.key])}, held by the depth)`;
			});
	}

	// resumeFor is the model a resume call goes on when it names none: the
	// one picked for the run that saved its checkpoint, or the default.
	function resumeFor(ctx: ExtensionContext, req: Request, named: string | undefined): Resumed {
		return req.kind === "resume" && !named ? resumeModel(ctx, req.checkpoint) : {};
	}

	// withNote puts the note on why a resume is not on its run's model before
	// the result of the run that went: only a resume that went says which
	// model it used, whether drsh then finished it or not.
	function withNote<T extends { result: Result }>(out: T, note: string | undefined): T {
		if (note) out.result.text = `${note}\n\n${out.result.text}`;
		return out;
	}

	// changes is what the user changed on the start screen that the agent
	// must know to answer from the run: it asked one question and the report
	// is on another.
	function changes(asked: NewRun, ran: NewRun, askedModel: string | undefined, ranModel: string | undefined, added: Page[]): string {
		const out: string[] = [];
		if (ranModel !== askedModel) out.push(`The user changed the model to: ${ranModel ?? "their default"}`);
		if (ran.question !== asked.question) out.push(`The user changed the question to: ${ran.question}`);
		const sites = (r: NewRun) => (r.domains ?? []).join(", ");
		if (sites(ran) !== sites(asked)) out.push(ran.domains?.length ? `The user changed the sites to: ${sites(ran)}` : "The user removed the site restriction.");
		const dropped = (asked.revisit ?? []).filter((id) => !(ran.revisit ?? []).includes(id));
		// By the names the agent passed them by, which a search gave it.
		if (dropped.length) out.push(`The user chose not to revisit: ${dropped.map((id) => refs.label(id)).join(", ")}`);
		if (added.length) out.push(`The user added pages to revisit: ${added.map((x) => `${refs.label(x.id)} (${x.url})`).join(", ")}`);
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

	// researchGuidelines are deep_research's rules for the agent, the
	// stand-in's too: the first call of a session with no drsh went through
	// a stand-in without them, and the agent widened the user's question
	// into four it had not asked. The artifacts rule is there because the
	// files were named only in the result: asked for a PDF report, the agent
	// said the tool wrote only Markdown and stopped to ask for a converter.
	// The setup rule is there because an agent asked whether LiteParse was
	// set up had nothing to consult: it ran strings on the drsh binary and
	// printed drsh's auth.json, its API key included, into the conversation.
	const researchGuidelines = [

			"Use deep_research when the user asks to research, investigate or survey a topic, compare options with sources, wants a sourced answer that needs many web pages, or asks you to look up a single fact on the web (mode instant).",
			"Size the run with mode: a single fact, figure, date, version, definition or what/where is → instant; a short sourced answer on one point from a few pages → quick; a comparison of options, or any question that needs several angles weighed → leave mode unset, the user's default; deep only when the user asks for thoroughness. A depth lighter than the default is yours to pick; a heavier one only when the user asks. The user's own choice of depth or setting always wins; leave the other settings unset unless the user asks for them.",
			"An instant run is not fact-checked: when you answer from one, say so.",
			"Pass the question as the user asked it, with their constraints; do not add names, authors or projects they did not give. With Pi's UI the user confirms the question and settings and reviews the plan before the search, as /research does, unless their own setting (which they choose in the confirmation picker) lets the run start without asking: the result then says so, and you tell them. Set confirm_settings or review_plan false only when the user asks to skip that screen. Call research_confirm only for an explicit request in the latest user message to change the global research approval preference. Clarifying questions concern the scope of research and must be handled in chat and continued with deep_research answers.",
			"A run the user cancelled, or one refused because another research run is going, is not a failure to work around: tell the user, and do not call deep_research again unless they ask.",
			"A finished run writes its report as .md, .pdf and .json and lists their paths under Artifacts:. When the user wants the report as a PDF, run deep_research and give them the .pdf it lists: do not tell them it writes only Markdown, ask which converter to use, or convert the .md yourself.",
			"When a run reports a checkpoint, offer to resume it rather than starting over.",
			"For a follow-up question the run's pages may answer, use research_ask instead of a new run.",
			"When the user asks for pages research_kb found in this extension's runs (no reports folder given) to be read again, pass those pages' ids as the search gave them (r1, r2, …) as revisit: the user approves them on the start screen, and the run tries to read each again, live, within its page budget, before searching. Pass them whenever the user asks: the tool itself refuses them where they cannot be approved, and says so. Report each page's outcome as the result states it.",
			"For a question about how drsh is set up or whether something is (search, page reading, PDFs with LiteParse, the model), call research_doctor and answer from it and the guide it links. Do not inspect the drsh binary, its source or this extension's to find out, and never read, print or copy credentials (auth.json, .env, API keys in the environment or in config files).",
	];

	// searchFirst is the real tool's rule, not the stand-in's, which has no
	// drsh to search with: there the agent reported the failed search as "no
	// earlier run" and never reached the offer to install. With no rule, it
	// started a run on a question already researched. With only narrower
	// runs overlapping, it stopped to ask whether to reuse their pages.
	const searchFirst = "Before a new deep_research run, call research_kb with action search and the question's key words, whether or not the user mentions earlier runs: it is offline and spends nothing, and it can find a run worded differently. If it finds none that covers the question, call action check with the question as the user asked it: that finds a run of the same question that search does not, one that stopped or failed included. An earlier run covers the question only when it researched this question, however worded; a narrower run whose saved pages overlap does not. When an earlier run covers the question, tell the user its question and date and ask whether to use it or research afresh, before calling deep_research. Nothing found, only loosely related pages or narrower runs, or a lookup that fails: go on to deep_research without asking. Skip both when the user already asked for a fresh run, or the call carries resume, answers or revisit.";

	// runResearch is a deep_research call, the real tool's and the
	// stand-in's once it has drsh.
	async function runResearch(p: Record<string, unknown>, signal: AbortSignal | undefined, onUpdate: ToolUpdate | undefined, ctx: ExtensionContext, id = "") {
		const pending = pendingClarification;
		const generation = endClarification();
		const nested = nestedCalls.has(id);
		// Before anything runs: pages from earlier runs are read again only
		// with the user's say-so on the start screen, which a session with
		// no UI lacks, and a resume reads what its checkpoint chose.
		const revisiting = Array.isArray(p.revisit) && p.revisit.length > 0;
		const resuming = typeof p.resume === "string" && p.resume !== "";
		if (revisiting && resuming) {
			throw new Error("resume takes no other parameter: the checkpoint has the pages its run chose to revisit");
		}
		const targets = resuming ? [] : rereadTargets(userText, Boolean(offered()));
		if (!resuming && !ctx.hasUI && (revisiting || targets.length)) {
			throw new Error("revisit needs the user to approve the pages on Pi's start screen, and this session has no UI. Ask the user to run the research in Pi's terminal.");
		}
		const requested = [...new Set(targets.flatMap(requestedPages))];
		const args = requested.length ? { ...p, revisit: requested.slice(0, maxRevisits) } : p;
		const req = requestOf(await ensureSettings(), args);
		if (req.kind === "new" && req.run.answers && pending?.question === req.run.question) {
			req.run.answers.cost = pending.cost;
		}
		const named = typeof p.model === "string" && p.model ? p.model : undefined;
		// A resume has no start screen: with a UI, a model named with
		// it would move the run to another provider or price tier
		// unseen, and the user picks one with /research-resume.
		// Headless there is nobody to ask, and the caller's model is
		// the way off a saved one that fails.
		if (req.kind === "resume" && named && ctx.hasUI) {
			throw new Error("resume takes no other parameter: leave model unset, and the run resumes on the model it ran on; the user can pick another with /research-resume");
		}
		// Before the start screen: a model that cannot answer goes back
		// to the agent at once, not to the user as a run failing in its
		// first call.
		if (named) resolveModel(ctx, named);
		const { result, bridge } = ctx.hasUI
			? await toolWithUI(ctx, req, named, signal, onUpdate, { reread: { requested, asked: targets.length > 0 }, nested, confirm: p.confirm_settings !== false })
			: await toolHeadless(ctx, req, named, signal, onUpdate);
		// A late result must not leave a bill in a different branch or after
		// a newer call, even when headless calls run concurrently.
		if (generation === clarificationGen && !signal?.aborted && result.clarifierCost !== undefined) {
			pendingClarification = { question: result.details.question, cost: result.clarifierCost };
		}
		return {
			content: [{ type: "text" as const, text: result.text }],
			details: result.details,
			isError: result.isError,
			usage: bridge?.usage,
		};
	}

	// givenLabels is each setting a call gave, as s names it.
	function givenLabels(s: Setting[], a: Record<string, unknown>): string[] {
		return s.filter((x) => a[paramName(x.key)] !== undefined).map((x) => `${x.label} ${valueLabel(x, String(a[paramName(x.key)]))}`);
	}

	// renderResearchCall is a deep_research call's row: the question and the
	// settings the agent gave, labelled as s names them.
	function renderResearchCall(s: Setting[], args: unknown, theme: Theme) {
		const a = args as Record<string, unknown>;
		const title = theme.fg("toolTitle", theme.bold("deep research "));
		if (a.resume) return new Text(title + theme.fg("muted", `resume ${a.resume}`), 0, 0);
		const given = givenLabels(s, a);
		if (Array.isArray(a.domains) && a.domains.length) given.push(`on ${a.domains.join(", ")}`);
		// Drawn from the arguments as they stream in, before any check.
		for (const c of capList) {
			const n = a[c.key];
			if (typeof n === "number" && n > 0) given.push(`${c.label} ${c.show(n)}`);
		}
		return new Text(title + theme.fg("accent", String(a.question ?? "")) + (given.length ? theme.fg("muted", ` [${given.join(", ")}]`) : ""), 0, 0);
	}

	// renderResearchResult is its card; a resumed call's is headed by the
	// question the checkpoint went on with.
	function renderResearchResult(result: AgentToolResult<unknown>, expanded: boolean, theme: Theme, args: unknown) {
		const first = result.content[0];
		const d = result.details as ResearchDetails | undefined;
		const card = renderDetails(d, expanded, theme, first?.type === "text" ? first.text : "");
		// A resumed call's row is headed by the checkpoint's path: the
		// result names the question it went on with.
		if (!(args as { resume?: unknown } | undefined)?.resume || !d?.outcome || d.question.startsWith("resume ")) return card;
		const c = new Container();
		c.addChild(new Text(theme.fg("accent", d.question), 0, 0));
		c.addChild(card);
		return c;
	}

	function registerTools(s: Setting[]): void {
		pi.registerTool({
			name: "deep_research",
			label: "Deep research",
			description:
				"Research a question across the web and return a fact-checked, cited report: plans sub-topics, searches them in parallel, analyzes the evidence, checks every claim against the fetched page text. It spends model requests: run it once per question. For a quick lookup use mode instant; a full run takes minutes. A finished run writes the report as .md, .pdf and .json and returns their paths in Artifacts:. Before a new run, search the saved runs with research_kb, unless the user asked for a fresh one.",
			promptSnippet: "Fact-checked, cited web research on a question (minutes per run; mode instant for a quick lookup)",
			promptGuidelines: [searchFirst, ...researchGuidelines],
			parameters: schema(s),
			execute: (id, params, signal, onUpdate, ctx) => runResearch(params as Record<string, unknown>, signal, onUpdate, ctx, id),
			renderCall: (args, theme) => renderResearchCall(s, args, theme),
			renderResult: (result, { expanded }, theme, context) => renderResearchResult(result, expanded, theme, context?.args),
		});

		pi.registerTool({
			name: "research_ask",
			label: "Ask a research run",
			description:
				"Answer a follow-up question from the pages an earlier deep_research run fetched, without searching again. The answer is not fact-checked. A question those pages do not answer needs a new deep_research run.",
			promptSnippet: "Follow-up question answered from an earlier research run's pages (not fact-checked)",
			parameters: Type.Object({
				question: Type.String({ description: "The follow-up question." }),
				run: Type.Optional(Type.String({ description: "The finished run folder or its .json artifact path. Default: the last run in this session." })),
				model: Type.Optional(Type.String({ description: "provider/id of a Pi model to answer with; default as for deep_research." })),
			}),
			async execute(_id, params, signal, _onUpdate, ctx) {
				const path = params.run || lastReport?.json;
				if (!path) {
					throw new Error("no research run in this session has written a report yet: pass run with a folder or .json path, or run deep_research first");
				}
				const runFile = (await runInFolder(path)) ?? path;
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

		registerReshape(s);
	}

	// registerReshape is research_reshape, with the settings of s that shape
	// a report. It takes no confirmation: one call, on a run that is done.
	function registerReshape(s: Setting[]): void {
		const shape = reshapeSettings(s);
		pi.registerTool({
			name: "research_reshape",
			label: "Reshape a research report",
			description:
				"Write a finished deep_research run's report again in another format, length or table amount, in one model call, from its checked findings: nothing is searched or fact-checked again. Saves a new .md, .pdf and .json beside the run, which is not changed, and returns their paths. Not for an instant run.",
			promptSnippet: "A finished research report written again in another format, length or table amount (one model call)",
			promptGuidelines: [
				"When the user wants a finished report shorter, longer, as tables or in a number of PDF pages, use research_reshape: do not start a new deep_research run for it or rewrite the report's files yourself. Pass only the settings the user asked to change.",
			],
			parameters: Type.Object({
				run: Type.Optional(Type.String({ description: "The finished run folder or its .json artifact path. Default: the last report in this session." })),
				...settingParams(shape, (x) => describe(x, x.key === "effort" ? "Unset: auto." : "Unset: the run's own.")),
				model: Type.Optional(
					Type.String({ description: "provider/id of a Pi model to write it with. Leave unset: the user's /research-model choice, else the current model. Another one asks the user first." }),
				),
			}),
			async execute(id, params, signal, onUpdate, ctx) {
				const p = params as Record<string, unknown>;
				const values = checkShape(fromParams(shape, p));
				const path = (typeof p.run === "string" && p.run) || lastReport?.json;
				if (!path) {
					throw new Error("no research run in this session has written a report yet: pass run with a folder or .json path, or run deep_research first");
				}
				const run = (await runInFolder(path)) ?? path;
				const named = typeof p.model === "string" && p.model ? p.model : undefined;
				if (named) resolveModel(ctx, named);
				const { result, bridge } = await reshapeTool(ctx, { shape, run, values, named, nested: nestedCalls.has(id) }, signal, toRow(onUpdate));
				return { content: [{ type: "text" as const, text: result.text }], details: result.details, isError: result.isError, usage: bridge?.usage };
			},
			renderCall: (args, theme) => {
				const a = args as Record<string, unknown>;
				const given = givenLabels(shape, a);
				return new Text(theme.fg("toolTitle", theme.bold("reshape report ")) + theme.fg("accent", String(a.run ?? "")) + (given.length ? theme.fg("muted", ` [${given.join(", ")}]`) : ""), 0, 0);
			},
			renderResult: (result, { expanded }, theme) => {
				const first = result.content[0];
				return renderDetails(result.details as ResearchDetails | undefined, expanded, theme, first?.type === "text" ? first.text : "");
			},
		});
	}

	// Reshaping is one report to write again: the run's .json, the shape
	// asked for, and the model named for it, if any.
	type Reshaping = { shape: Setting[]; run: string; values: Record<string, string>; named?: string };

	// reshapeRun writes the report again and makes it the session's last. It
	// is not the last run: one stopped before it can still be resumed.
	async function reshapeRun(ctx: ExtensionContext, r: Reshaping, signal: AbortSignal | undefined, update: (d: ResearchDetails) => void): Promise<{ result: Result; bridge?: Bridge }> {
		const started = session;
		const { model, label } = resolveModel(ctx, r.named);
		const effort = effortNoted(update);
		const { value, bridge } = await withEndpoint(ctx, model, signal, (env) =>
			reshape({ bin: bin(), settings: r.shape, env, signal, run: r.run, values: r.values, model: label, update: effort.update }),
			effort.onForced,
		);
		value.text = effort.tell(value.text);
		if (!bridge) value.details.usage = ownUsage(value.details);
		if (started === session) remember(value.record);
		return { result: value, bridge };
	}

	// reshapeTool is a research_reshape call: with a UI it holds the
	// session's slot, as a deep_research call does (see toolWithUI), and a
	// model that is not the user's choice is theirs to accept first.
	async function reshapeTool(
		ctx: ExtensionContext,
		r: Reshaping & { nested: boolean },
		signal: AbortSignal | undefined,
		also: ((d: ResearchDetails) => void) | undefined,
	): Promise<{ result: Result; bridge?: Bridge }> {
		const go = async (s: AbortSignal | undefined) => {
			const view = liveView(ctx, also, ctx.mode === "tui" && !r.nested);
			try {
				return await reshapeRun(ctx, r, s, (d) => view.update(d));
			} finally {
				view.close();
			}
		};
		if (!ctx.hasUI) return go(signal);
		const slot = await claim();
		const what = `reshape ${r.run}`;
		if (!slot) return { result: notReshaped(what, "a research run is already going in this session; tell the user, who can wait for it or end it with /research-stop") };
		const stop = () => slot.abort.abort();
		if (signal?.aborted) stop();
		signal?.addEventListener("abort", stop, { once: true });
		const going = (async () => {
			if (r.named && r.named !== defaultModelLabel(ctx)) {
				const yes = `Write it on ${r.named}`;
				const pick = await ctx.ui.select(`The agent asks to write the report again on ${r.named}, not your research model (${defaultModelLabel(ctx)})`, [yes, "Don't write it"], { signal: slot.abort.signal });
				if (pick !== yes || slot.abort.signal.aborted) return { result: notReshaped(what, `the user did not accept ${r.named} for it`) };
			}
			return go(slot.abort.signal);
		})();
		holdUntil(slot, going);
		try {
			return await going;
		} finally {
			signal?.removeEventListener("abort", stop);
		}
	}

	// notReshaped is a reshape that made no call.
	function notReshaped(question: string, why: string): Result {
		return {
			text: `The report was not written again: ${why}. Nothing was spent. Do not call research_reshape again unless the user asks.`,
			details: { question, stage: "done", outcome: { status: "cancelled", detail: `${why}; nothing was spent`, artifacts: [] } },
			isError: false,
		};
	}

	pi.registerCommand("research-reshape", {
		description: "Write a finished report again in another format, length or table amount, in one model call",
		getArgumentCompletions: (prefix) => (settings.length ? completions(reshapeSettings(settings), prefix, false) : null),
		handler: (args, ctx) => claimForCommand(ctx, (abort) => reshapeCommand(args, ctx, abort)),
	});

	// reshapeCommand is /research-reshape once it holds the slot: the shape
	// typed or picked, then the call, handed back unawaited as a run's is.
	async function reshapeCommand(args: string, ctx: ExtensionContext, abort: AbortController): Promise<{ running: Promise<void> } | undefined> {
		if (!ctx.hasUI) {
			ctx.ui.notify("/research-reshape needs the interactive UI; ask the agent to use research_reshape instead", "error");
			return;
		}
		let shape: Setting[];
		let parsed;
		try {
			shape = reshapeSettings(await ensureDrsh(ctx, abort.signal));
			parsed = parseReshapeArgs(shape, args);
		} catch (err) {
			ctx.ui.notify((err as Error).message, "error");
			return;
		}
		const path = parsed.run || lastReport?.json || (await pickReport(ctx, abort.signal));
		if (!path) return;
		let run: string;
		try {
			run = (await runInFolder(path)) ?? path;
		} catch (err) {
			ctx.ui.notify((err as Error).message, "error");
			return;
		}
		let values: Record<string, string> | undefined = parsed.values;
		if (!Object.keys(values).length) values = await pickShape(ctx, shape, run, abort.signal);
		if (!values || abort.signal.aborted) return;
		return { running: backgroundReshape(ctx, abort, { shape, run, values }) };
	}

	// pickReport is the finished run the user picks among those in the runs
	// folder, whichever session ran them; undefined when they closed the list,
	// or there is none to pick, which a notice says.
	async function pickReport(ctx: ExtensionContext, signal: AbortSignal, purpose: ReportPurpose = "reshape"): Promise<string | undefined> {
		const none = purpose === "watch" ? "No research run in this session yet" : "No research run in this session has written a report yet";
		const usage = { reshape: reshapeUsage, watch: watchUsage, audit: auditUsage }[purpose];
		let saved;
		try {
			saved = await savedReports(bin(), reportsRoot(), signal, purpose);
		} catch (err) {
			if (!signal.aborted) ctx.ui.notify(`${none}, and the saved ones could not be listed: ${(err as Error).message} ${usage}`, "warning");
			return undefined;
		}
		if (signal.aborted) return undefined;
		if (!saved.rows.length) {
			ctx.ui.notify(`${none}; ${saved.note}. ${usage}`, "info");
			return undefined;
		}
		const pick = await pickFiltered(ctx, `Finished research reports${saved.note ? ` (${saved.note})` : ""}`, saved.rows, signal);
		return pick === undefined || signal.aborted ? undefined : saved.paths[saved.rows.indexOf(pick)];
	}

	// pickShape asks for each part of the shape, opening on the run's own, as
	// drsh's /reshape does; undefined when it was closed. A run drsh refuses
	// is not asked about: it goes to drsh as it is, which says why.
	async function pickShape(ctx: ExtensionContext, shape: Setting[], run: string, signal: AbortSignal): Promise<Record<string, string> | undefined> {
		const own = await runShape(shape, run);
		if (!own) return {};
		let now = own;
		for (const x of shape) {
			if (now[x.key] === undefined) continue;
			const choices = x.choices.some((c) => c.value === now[x.key]) ? x.choices : [...x.choices, { value: now[x.key], label: now[x.key] }];
			const rows = choices.map((c) => `${c.label}${c.note ? ` — ${c.note}` : ""}${c.value === now[x.key] ? " · now" : ""}`);
			const at = choices.findIndex((c) => c.value === now[x.key]);
			const pick = await pickWithNotice(ctx, `Reshape the report · ${x.label}: ${x.help}`, rows, { signal, selected: at });
			const chosen = pick === undefined ? undefined : choices[rows.indexOf(pick)];
			if (!chosen || signal.aborted) return undefined;
			now = withShape(now, x, chosen.value);
		}
		return shapeChanges(own, now);
	}

	// backgroundReshape ends on the card a /research run does, with no agent
	// turn: the user asked for a file, not an answer. It never rejects.
	async function backgroundReshape(ctx: ExtensionContext, abort: AbortController, r: Reshaping): Promise<void> {
		const view = liveView(ctx);
		try {
			const { result, bridge } = await reshapeRun(ctx, r, abort.signal, (d) => view.update(d));
			cardUsage(result, bridge);
			view.close();
			pi.sendMessage({ customType: "deep-research", content: result.text, display: true, details: result.details }, { triggerTurn: false });
		} catch (err) {
			ctx.ui.notify(`reshape failed: ${(err as Error).message}`, "error");
		} finally {
			view.close();
		}
	}

	// The tools are registered once drsh has said what its settings are; until
	// then, or when it cannot, a stand-in says what is wrong. Once it has
	// drsh (installed from its offer), it runs the call it was given: it
	// threw "call again", which cost a turn, and the agent took the first
	// call for a ping. Settings it has none of are the start screen's.
	function registerStandIn(): void {
		pi.registerTool({
			name: "deep_research",
			label: "Deep research",
			description: "Fact-checked, cited web research with the deep-research CLI (drsh). A finished run writes the report as .md, .pdf and .json and returns their paths in Artifacts:. Offers to install drsh where it is missing.",
			promptSnippet: "Fact-checked, cited web research on a question (minutes per run)",
			promptGuidelines: researchGuidelines,
			parameters: Type.Object({ question: Type.String({ description: "The research question, as the user asked it." }) }),
			async execute(id, params, signal, onUpdate, ctx) {
				await ensureDrsh(ctx, signal);
				if (!params.question) throw new Error("drsh is available now; call deep_research again with the question");
				return runResearch({ question: params.question }, signal, onUpdate, ctx, id);
			},
			renderCall: (args, theme) => renderResearchCall(settings, args, theme),
			renderResult: (result, { expanded }, theme, context) => renderResearchResult(result, expanded, theme, context?.args),
		});
	}

	// Replay the deletion in order so a later run can reuse the same path.
	function forgetDeleted(file: string): void {
		const matches = (path?: string) => path !== undefined && canonical(path) === file;
		if (matches(lastReport?.json)) lastReport = undefined;
		if (matches(lastRun?.json) || matches(lastRun?.checkpoint) || lastRun?.checkpointFile === file) lastRun = undefined;
	}

	// restoreBranch reads the model chosen and the last run and report from
	// the branch now in effect: entries on another branch are not this
	// conversation's.
	function restoreBranch(ctx: ExtensionContext): void {
		endClarification();
		choice = { kind: "pi" };
		lastReport = undefined;
		lastRun = undefined;
		refs = new Refs();
		userText = "";
		confirmationRequested = false;
		lastListTurn = previousListTurn = -Infinity;
		ordinalChoice = undefined;
		endOffer();
		for (const e of ctx.sessionManager.getBranch()) {
			if (e.type !== "custom") continue;
			if (e.customType === refsEntry) refs.restore(e.data);
			if (e.customType === deletedEntry && typeof e.data === "string") forgetDeleted(e.data);
			if (e.customType === modelEntry && e.data) choice = e.data as ModelChoice;
			if (e.customType === runEntry && e.data && !(e.data as RunRecord).reshaped) lastRun = e.data as RunRecord;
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

	// An audit is drawn as it is: Pi's default reads a message as Markdown,
	// which drops characters such as backticks from the quotes it shows.
	pi.registerMessageRenderer("deep-research-audit", (message, { outputPad }, theme) => {
		if (typeof message.content !== "string") return undefined;
		const box = new Box(outputPad, 1, (t) => theme.bg("customMessageBg", t));
		box.addChild(new Text(theme.fg("customMessageText", message.content), 0, 0));
		return box;
	});

	// nestedCalls are the deep_research and research_reshape calls another tool made, by id, from
	// the tool_call event Pi sends before running one: Pi draws no row for
	// them (see toolWithUI).
	pi.on("tool_call", (event) => {
		if (event.parentToolCallId && (event.toolName === "deep_research" || event.toolName === "research_reshape")) nestedCalls.add(event.toolCallId);
	});
	// Every call ends here, one that never ran (blocked, or failed before
	// runResearch) too: its id goes with it.
	pi.on("tool_execution_end", (event) => {
		nestedCalls.delete(event.toolCallId);
	});

	pi.on("session_start", async (_event, ctx) => {
		session++;
		watchRequests = new AbortController();
		searchOffered = false;
		sessionEnd = new AbortController();
		closing = false;
		restoreBranch(ctx);
		showAskFirst(ctx, askFirst());
		try {
			await loadSettings();
		} catch {
			registerStandIn();
		}
	});

	pi.on("message_start", async (event) => {
		if (event.message.role !== "user") return;
		userTurn++;
		const content = event.message.content;
		userText = typeof content === "string" ? content : content?.flatMap((part) => part.type === "text" ? [part.text] : []).join("\n") ?? "";
		confirmationRequested = requestsConfirmationChange(userText);
	});

	pi.on("agent_end", () => {
		confirmationRequested = false;
	});

	// /tree moves to another branch of the same session file: the branch
	// left behind kept its report, run and model in force, so research_ask
	// and /research-resume went on with a run that branch never had.
	pi.on("session_tree", async (_event, ctx) => {
		restoreBranch(ctx);
	});

	pi.on("session_shutdown", async () => {
		confirmationRequested = false;
		endClarification();
		activeRun?.abort();
		// Pi exits after this, and the installer runs in a process group of
		// its own, which Pi's exit does not end: it is stopped, and waited
		// for, the runner killing it if it does not stop.
		sessionEnd.abort();
		closing = true;
		watchRequests.abort();
		const op = installing;
		op?.stop.abort();
		await Promise.all([op?.done.catch(() => undefined), pages.stop()]);
	});

	// lookUp is the page a capture ID stands for, as drsh resolves it now,
	// undefined when signal stopped it: at once, the child left to the
	// runner's own stop, which waits for it to exit. One that does not
	// resolve (gone, changed since the search, a drsh without kb) throws.
	async function lookUp(id: string, signal: AbortSignal): Promise<Page | undefined> {
		let onAbort = () => {};
		const stopped = new Promise<undefined>((resolve) => {
			onAbort = () => resolve(undefined);
			if (signal.aborted) onAbort();
			signal.addEventListener("abort", onAbort, { once: true });
		});
		try {
			const res = await Promise.race([runPlain(bin(), kbArgs({ action: "show", id }, reportsRoot()), { signal }), stopped]);
			if (!res || signal.aborted) return undefined;
			return { id, url: readKB<ShowResult>(res, "show").capture!.url };
		} finally {
			signal.removeEventListener("abort", onAbort);
		}
	}

	// revisitPages looks up the pages the agent chose to revisit, so the
	// start screen names each page, not its capture ID, and one that does
	// not resolve fails the call before anything is spent. undefined when
	// signal stopped it.
	async function revisitPages(ids: string[], signal: AbortSignal): Promise<Page[] | undefined> {
		const out: Page[] = [];
		for (const id of ids) {
			const page = await lookUp(id, signal);
			if (!page) return undefined;
			out.push(page);
		}
		return out;
	}

	// offered are the pages the start screen lets the user add (see offer).
	function offered(): typeof offer {
		return offer && userTurn - offer.turn <= 1 ? offer : undefined;
	}

	function requestedPages(target: string): string[] {
		const named = refs.requested(target);
		if (named.length) return named;
		const positions = rereadPositions(target);
		if (!positions) return [];
		if (!positions.length || positions.includes(0)) {
			throw new Error('I cannot resolve those saved result positions. Ask the user to write "revisit r1 and r3" with the exact IDs.');
		}
		const recent = offered();
		if (ordinalChoice?.turn !== userTurn) {
			if (!recent || userTurn - previousListTurn <= 1) {
				throw new Error('I cannot tell which saved search list you mean. Ask the user to write "revisit r1 and r3" using IDs from the list they want.');
			}
			ordinalChoice = { turn: userTurn, pages: recent.pages };
		}
		const { pages } = ordinalChoice;
		return positions.map((position) => {
			const page = pages.find((p) => p.position === position);
			if (!page) throw new Error(`Saved result ${position} cannot be reread. Ask the user to write "revisit" followed by a saved page ID.`);
			return page.id;
		});
	}

	// confirmRun is the start screen for a new run, for /research and a
	// deep_research call alike: the question, then each setting at its
	// value, Start first. suggested is what the agent chose, marked on its
	// rows so the user sees which values are the agent's and not their own
	// defaults. The question can be changed: an agent's rewording of what
	// the user asked, with a guessed author added, is what once sent the
	// planner to the wrong project. undefined when the screen was closed or
	// signal aborted. model is the model the agent named, undefined for the
	// user's default; the one chosen comes back with the run.
	async function confirmRun(
		ctx: ExtensionContext,
		s: Setting[],
		run: NewRun,
		suggested: Record<string, string>,
		model: string | undefined,
		signal: AbortSignal,
		pages: Page[] = [],
		found?: { query: string; pages: (Page & { coverage?: number })[] },
		requested: string[] = [],
		wantsReread = false,
		agentRun = false,
	): Promise<{ run: NewRun; model: string | undefined; added: Page[] } | undefined> {
		// drsh's search can list a partial match, for the
		// agent to judge: offered here as "found by" the search, such a page
		// (two words of four, in a capture of another subject's JSON) read
		// as earlier research on a question never asked before, after the
		// agent had judged the search unrelated. The screen offers a page
		// holding every word; the rest only when the user asked to read
		// pages again, or by the agent naming one.
		const searched = found?.pages ?? [];
		const offeredPages = searched.filter((p) => wantsReread || (p.coverage ?? 1) >= 1);
		const selected = requested.length ? [] : pages;
		for (const id of requested) {
			const page = searched.find((p) => p.id === id) ?? await lookUp(id, signal).catch(() => undefined);
			if (signal.aborted) return undefined;
			if (!page) continue;
			if (selected.length < maxRevisits) selected.push(page);
			else if (!offeredPages.some((p) => p.id === id)) offeredPages.push(page);
		}
		const chosen = await settingsScreen(ctx, s, {
			question: run.question, values: run.values, domains: run.domains ?? [], caps: run.caps ?? {}, suggested, model, signal,
			revisit: selected, offeredPages, query: found?.query, requested, wantsReread, agentRun,
		});
		if (!chosen) return undefined;
		// What the user left ticked is what they approved: the rest is not
		// read. A run the agent gave no pages has no kb of its own, and
		// without one drsh looks them up in the new run's folder.
		const revisit = chosen.revisit.length ? { revisit: chosen.revisit.map((p) => p.id), kb: run.kb ?? reportsRoot() } : { revisit: undefined, kb: undefined };
		// Answers the agent gave to the clarifying questions of the question
		// as it was are not this one's: asked again, they skipped the
		// questions for a subject the user had just changed.
		const answers = chosen.question === run.question ? run.answers : undefined;
		return {
			run: { ...run, question: chosen.question, values: chosen.values, domains: chosen.domains.length ? chosen.domains : undefined, caps: Object.keys(chosen.caps).length ? chosen.caps : undefined, answers, ...revisit },
			model: chosen.model,
			added: chosen.revisit.filter((p) => !run.revisit?.includes(p.id)),
		};
	}

	// settingsScreen is the start screen's loop. Row 0 is the question, then
	// the sites the run is kept to when it was given any (the agent's, which
	// may be the wrong project's too), then the settings, then the model
	// that answers the run: the agent can name one, and a run on a model the
	// user never saw failed, or spent on it, with nothing on the screen to
	// say which. After the settings, so they keep their rows, with the
	// spending caps between.
	// ←/→ step a setting through its choices in place; Enter opens its full
	// option list (the question's, an editor), and the cursor comes back to
	// that row. A row the depth holds (instant) is not changed under it, as
	// drsh's own /mode refuses: the depth wins, so a value chosen there
	// would do nothing for this run and come into force unseen if the depth
	// were changed after.
	async function settingsScreen(
		ctx: ExtensionContext,
		s: Setting[],
		o: {
			question: string;
			values: Record<string, string>;
			domains: string[];
			caps: Caps;
			suggested: Record<string, string>;
			model: string | undefined;
			signal: AbortSignal;
			revisit: Page[];
			offeredPages: Page[];
			query?: string;
			requested: string[];
			wantsReread: boolean;
			agentRun: boolean;
		},
	): Promise<{ question: string; values: Record<string, string>; domains: string[]; caps: Caps; model: string | undefined; revisit: Page[] } | undefined> {
		let { question, values, domains, caps, model, revisit } = o;
		const capsTouched = new Set<string>();
		let revisitTouched = false;
		// The pages the user can tick: the agent's, then the last search's.
		const candidates = [...o.revisit, ...o.offeredPages.filter((p) => !o.revisit.some((q) => q.id === p.id))];
		let modelTouched = false;
		let selected = 0;
		// touched is the settings the user changed here: one stepped away
		// and back is theirs now, not the agent's.
		const touched = new Set<string>();
		const choose = (x: Setting, v: string) => {
			const excluded = excludedBy(x, v);
			values = { ...values, ...excluded, [x.key]: v };
			for (const k of [x.key, ...Object.keys(excluded)]) touched.add(k);
		};
		// The rows above the settings: the question, the sites when given, and
		// the pages to read again when the agent chose any.
		const sitesRow = o.domains.length ? 1 : -1;
		const revisitRow = candidates.length ? (sitesRow > 0 ? 2 : 1) : -1;
		const head = 1 + (sitesRow > 0 ? 1 : 0) + (revisitRow > 0 ? 1 : 0);
		const capsRow = head + s.length;
		const modelRow = capsRow + capList.length;
		const askRow = o.agentRun ? modelRow + 1 : -1;
		const revisitText = () => {
			const n = revisit.length;
			// Nothing the agent asked for: the pages are only offered.
			if (!n && !o.revisit.length) return `revisit: 0 selected of ${candidates.length}${o.query ? ` found by "${o.query.replace(/\s+/g, " ")}"` : ""}`;
			const row = n ? `revisit: ${n} page${n === 1 ? "" : "s"}: ${revisit.map((p) => p.url).join(", ")}` : "revisit: none";
			return revisitTouched || !o.revisit.length || o.requested.length ? row : `${row} · agent`;
		};
		const modelText = () => {
			const row = `model: ${model ?? defaultModelLabel(ctx)}`;
			return o.model !== undefined && !modelTouched ? `${row} · agent` : row;
		};
		const settingRow = (x: Setting, eff: Record<string, string>) => {
			const row = `${x.label}: ${valueLabel(x, eff[x.key])}`;
			const asked = o.suggested[x.key];
			if (asked === undefined || touched.has(x.key)) return row;
			// The depth can hold what the agent asked for: the value in force
			// is the row's, the agent's beside it.
			return eff[x.key] === asked ? `${row} · agent` : `${row} · agent asked ${valueLabel(x, asked)}`;
		};
		// unenforced is why a dollar cap in force cannot stop the run: that it
		// cannot is said on its row, which is on the screen wherever the
		// cursor is, and why in the row's help.
		const unenforced = () => (((caps.max_cost_usd || configuredCaps.max_cost_usd) ?? 0) > 0 ? uncapped(ctx, model) : undefined);
		const capRow = (c: (typeof capList)[number]) => {
			const agent = o.agentRun && o.caps[c.key] && !capsTouched.has(c.key) ? " · agent" : "";
			return `${c.label}: ${capValue(c, caps, configuredCaps)}${agent}${c.key === "max_cost_usd" && unenforced() ? " · cannot stop a run on this model" : ""}`;
		};
		const rows = () => {
			const eff = effective(s, values);
			// The row on one line; the question goes to drsh as typed.
			const top = [`question: ${question.replace(/\s+/g, " ")}`];
			if (sitesRow > 0) top.push(`sites: ${domains.join(", ") || "any (restriction removed)"}`);
			if (revisitRow > 0) top.push(revisitText());
			return [...top, ...s.map((x) => settingRow(x, eff)), ...capList.map(capRow), modelText(), ...(o.agentRun ? [`ask before running: ${askLabels[askFirst()]}`] : [])];
		};
		const setting = (row: number) => (row >= head && row < capsRow ? s[row - head] : undefined);
		const cap = (row: number) => (row >= capsRow && row < modelRow ? capList[row - capsRow] : undefined);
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
			if (row === askRow) return "Applies to future agent research in every session: changes save immediately";
			if (row === modelRow) return "The model that answers the run's calls, through Pi: Enter to pick another for this run";
			if (row === revisitRow) return "Pages from earlier runs the run reads again, live, before searching: Enter to choose which. Start approves the ones ticked";
			const c = cap(row);
			if (c) {
				const why = c.key === "max_cost_usd" ? unenforced() : undefined;
				return `${c.help}: Enter to change it${why ? `. ${why}` : ""}`;
			}
			if (!x) return "The only sites the run reads: Enter to change them, one per line, or empty them for any site";
			const v = effective(s, values)[x.key];
			const note = x.choices.find((c) => c.value === v)?.note;
			return note ? `${x.help} (${valueLabel(x, v)}: ${note})` : x.help;
		};
		// The menu checks heldWhy before stepping; this is the select's guard.
		const stepRow = (row: number, dir: 1 | -1) => {
			if (row === askRow && !o.signal.aborted) {
				saveAskFirst(ctx, stepAskFirst(askFirst(), dir));
				return;
			}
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
				const menu = new SettingsMenu(theme, kb, { title, rows, step: stepRow, held, describe, selected, lead: true }, (m) => {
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
			if (pick.kind === "start") {
				const missing = o.requested.filter((id) => !revisit.some((p) => p.id === id));
				// Only for pages the user asked to read again: the agent may search
				// the saved runs on its own first, so an offer alone says
				// nothing of what they want, and a fresh run must just start.
				if (missing.length || (o.wantsReread && !revisit.length)) {
					const proceed = revisit.length ? "Start with selected pages only" : "Start without rereading";
					const title = missing.length ? `Requested pages not selected: ${missing.map((id) => refs.label(id)).join(", ")}` : "No saved pages selected";
					const choice = await pickWithNotice(ctx, title, ["Back to settings", proceed], { signal: o.signal });
					if (o.signal.aborted) return undefined;
					if (choice !== proceed) continue;
				}
				// drsh refuses an instant run that revisits pages (it is not
				// fact-checked): said here, where either can still change.
				if (revisit.length && effective(s, values).mode === "instant") {
					ctx.ui.notify("An instant run reads no page again: pick another depth, or drop the pages to revisit", "warning");
					continue;
				}
				// A capture can disappear while the settings screen is open,
				// including one looked up before the screen opened.
				const bad = await unresolved(revisit, o.signal);
				if (o.signal.aborted) return undefined;
				if (bad) {
					ctx.ui.notify(bad, "warning");
					continue;
				}
				return { question, values, domains, caps: setCaps(caps), model, revisit };
			}
			if (pick.row === askRow && o.agentRun) {
				await pickAskFirst(ctx, false, o.signal);
				continue;
			}
			if (pick.row === modelRow) {
				const picked = await pickRunModel(ctx, o.signal);
				if (picked !== false) {
					model = picked;
					modelTouched = true;
				}
				continue;
			}
			if (pick.row === 0) {
				question = await editQuestion(ctx, question, o.signal);
				continue;
			}
			if (pick.row === revisitRow) {
				const picked = await pickPages(ctx, candidates, revisit, () => effective(s, values).mode === "instant", o.query, o.signal, o.requested);
				if (picked.some((p) => !revisit.includes(p)) || picked.length !== revisit.length) revisitTouched = true;
				revisit = picked;
				continue;
			}
			if (pick.row === sitesRow) {
				const text = await editText(ctx, "Sites the run is kept to, one per line (empty: any site)", domains.join("\n"), o.signal);
				if (text !== undefined) domains = text.split(/[\s,]+/).filter(Boolean);
				continue;
			}
			const c = cap(pick.row);
			if (c) {
				const n = await editCap(ctx, c, caps[c.key], o.signal);
				if (n !== undefined) {
					caps = { ...caps, [c.key]: n };
					capsTouched.add(c.key);
				}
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

	// editCap is the cap the user typed, 0 for the configured one; undefined
	// when the editor was closed or the amount is none drsh takes.
	async function editCap(ctx: ExtensionContext, c: (typeof capList)[number], now: number | undefined, signal: AbortSignal): Promise<number | undefined> {
		const was = configuredCaps[c.key];
		const back = was === undefined ? "the configured cap" : was > 0 ? `the configured ${c.show(was)}` : "no cap";
		const text = await editText(ctx, `${c.label}: ${c.want} (empty or 0: ${back})`, now ? String(now) : "", signal);
		if (text === undefined) return undefined;
		try {
			return text.trim() ? readCap(c, text) : 0;
		} catch (err) {
			ctx.ui.notify(`${c.label}: ${(err as Error).message}; nothing was changed`, "warning");
			return undefined;
		}
	}

	// unresolved says which of pages cannot be revisited now, and why.
	async function unresolved(pages: Page[], signal: AbortSignal): Promise<string | undefined> {
		const out: string[] = [];
		for (const page of pages) {
			try {
				if (!(await lookUp(page.id, signal))) return undefined;
			} catch (err) {
				out.push(`${page.url}: ${(err as Error).message}`);
			}
		}
		return out.length ? `Not available to read again, untick to start: ${out.join("; ")}` : undefined;
	}

	// pickPages is the list of pages the user ticks to read again, by URL,
	// numbered (one page can have two captures). Leaving it keeps the ticks.
	async function pickPages(ctx: ExtensionContext, all: Page[], ticked: Page[], instant: () => boolean, query: string | undefined, signal: AbortSignal, requested: string[]): Promise<Page[]> {
		let on = new Set(ticked.map((p) => p.id));
		const done = "Done";
		const title = `Pages to read again${query ? ` (with those found by "${query.replace(/\s+/g, " ")}")` : ""}`;
		for (;;) {
			const rows = all.map((p, i) => `${i + 1}. ${on.has(p.id) ? "[x]" : "[ ]"} ${requested.includes(p.id) ? `${refs.label(p.id)} — ` : ""}${p.url}`);
			const pick = await ctx.ui.select(title, [...rows, done], { signal });
			const i = pick === undefined ? -1 : rows.indexOf(pick);
			if (i < 0) return all.filter((p) => on.has(p.id));
			const id = all[i].id;
			if (on.has(id)) {
				on = new Set([...on].filter((x) => x !== id));
			} else if (instant()) {
				ctx.ui.notify("An instant run reads no page again: pick another depth first", "warning");
			} else if (on.size >= maxRevisits) {
				ctx.ui.notify(`At most ${maxRevisits} pages are read again`, "warning");
			} else {
				on.add(id);
			}
		}
	}

	// pickRunModel is the model the user picks for one run: undefined for
	// their default, false when they closed the list. Only models Pi has a
	// sign-in for are offered, as /research-model offers.
	async function pickRunModel(ctx: ExtensionContext, signal: AbortSignal): Promise<string | undefined | false> {
		const fallback = `default: ${defaultModelLabel(ctx)} (/research-model)`;
		const models = ctx.modelRegistry.getAvailable().map((m) => `${m.provider}/${m.id}`);
		const pick = await pickFiltered(ctx, "Model for this run", [fallback, ...models], signal);
		if (pick === undefined) return false;
		return pick === fallback ? undefined : pick;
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

	// pickStopped is the checkpoint the user picks among the stopped runs in
	// the runs folder, whichever session ran them; undefined when they closed
	// the list, or there is none, which a notice says after why.
	async function pickStopped(ctx: ExtensionContext, why: string, signal: AbortSignal): Promise<string | undefined> {
		const runs = await stoppedRuns(reportsRoot(), signal);
		if (signal.aborted) return undefined;
		if (!runs.length) {
			ctx.ui.notify(`${why}, and no stopped runs were found in ${reportsRoot()}; /research-resume <checkpoint path> resumes another`, "info");
			return undefined;
		}
		const rows = stoppedRows(runs);
		const pick = await pickFiltered(ctx, "Stopped research runs", rows, signal);
		return pick === undefined || signal.aborted ? undefined : runs[rows.indexOf(pick)]?.path;
	}

	async function pickForDelete(ctx: ExtensionContext, signal: AbortSignal): Promise<string | undefined> {
		const root = reportsRoot();
		// As for watch, instant reports and reports without an analysis count too.
		const [saved, stopped] = await Promise.all([savedReports(bin(), root, signal, "watch"), stoppedRuns(root, signal)]);
		if (signal.aborted) return;
		const rows = [...saved.rows.map((row) => `Report · ${row}`), ...stoppedRows(stopped).map((row) => `Checkpoint · ${row}`)];
		if (!rows.length) {
			ctx.ui.notify(`No stopped checkpoints in ${root}. ${saved.note}`, "info");
			return;
		}
		const title = "Delete a research run" + (saved.note ? ` (${saved.note})` : "");
		const pick = await pickFiltered(ctx, title, rows, signal);
		if (pick === undefined || signal.aborted) return;
		return [...saved.paths, ...stopped.map((run) => run.path)][rows.indexOf(pick)];
	}

	async function deleteCommand(args: string, ctx: ExtensionContext, signal: AbortSignal): Promise<undefined> {
		if (!ctx.hasUI) {
			ctx.ui.notify("/research-delete needs the interactive UI", "error");
			return;
		}
		try {
			const arg = args.trim();
			const path = arg ? arg.replace(/^(["'])(.*)\1$/, "$2") : await pickForDelete(ctx, signal);
			if (path === undefined || signal.aborted) return;
			const report = await runInFolder(path);
			const file = report ?? path;
			const checkpoint = file.endsWith(".partial.json");
			if (!file.endsWith(".json") || (report && checkpoint)) {
				throw new Error("Usage: /research-delete [run-folder | run.json | checkpoint.partial.json]");
			}
			const target = canonical(file);
			const title = checkpoint ? "Discard this checkpoint? You can no longer resume it." : "Delete this report and its run files?";
			if (signal.aborted) return;
			const confirmed = await ctx.ui.confirm(title, JSON.stringify(file), { signal });
			if (!confirmed || signal.aborted) return;
			// Once confirmed, wait for drsh's exit to know whether to clear the session.
			const result = await runPlain(bin(), ["delete", "--yes", "--", file]);
			if (result.code !== 0) throw new Error(result.stderr.trim() || result.stdout.trim() || "drsh delete failed");
			forgetDeleted(target);
			pi.appendEntry(deletedEntry, target);
			ctx.ui.notify(result.stdout.trim(), "info");
		} catch (err) {
			if (!signal.aborted) ctx.ui.notify((err as Error).message, "error");
		}
	}

	pi.registerCommand("research-delete", {
		description: "Delete a finished run or discard a stopped checkpoint [run-folder | run.json | checkpoint.partial.json]",
		handler: (args, ctx) => claimForCommand(ctx, (abort) => deleteCommand(args, ctx, abort.signal)),
	});

	pi.registerCommand("research-resume", {
		description: "Resume the last stopped research run, one picked from earlier sessions, or the checkpoint given",
		handler: (args, ctx) =>
			claimForCommand(ctx, async (abort) => {
				const resume = async (checkpoint: string) => {
					const model = await resumeOn(ctx, resumeModel(ctx, checkpoint), abort.signal);
					if (model === false) return undefined;
					return { running: backgroundRun(ctx, abort, { kind: "resume", checkpoint }, model) };
				};
				const checkpoint = args.trim() || lastRun?.checkpoint;
				if (checkpoint) return resume(checkpoint);
				// Stopped before its plan: nothing was spent and drsh kept no
				// checkpoint, so it is asked again as it was, settings and
				// answers included, with the plan to review.
				if (lastRun?.request) {
					const model = await resumeOn(ctx, usableModel(ctx, lastRun.model), abort.signal);
					if (model === false) return undefined;
					return { running: backgroundRun(ctx, abort, { kind: "new", run: structuredClone(lastRun.request), review: true }, model) };
				}
				// Only the last run is resumed unasked: one that ended after a
				// stopped run superseded it. The rest are the user's to pick.
				const why = lastRun ? `The last research run (${lastRun.status}) left nothing to resume` : "No research run in this session yet";
				const picked = await pickStopped(ctx, why, abort.signal);
				return picked ? resume(picked) : undefined;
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
		endClarification();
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
		let revisit: string[];
		try {
			parsed = parseCommandArgs(s, args);
			if (parsed.revisit.length > maxRevisits) throw new Error(`--revisit: at most ${maxRevisits} pages`);
			if (parsed.revisit.length && effective(s, parsed.values).mode === "instant") {
				throw new Error("--revisit requires a depth other than instant");
			}
			revisit = parsed.revisit.map((id) => refs.resolve(id));
		} catch (err) {
			ctx.ui.notify((err as Error).message, "error");
			return;
		}
		if (!ctx.hasUI) {
			ctx.ui.notify("/research needs the interactive UI; ask the agent to use deep_research instead", "error");
			return;
		}
		const question = parsed.question || (await ctx.ui.input("Research question", "what should the run find out?", { signal: abort.signal }))?.trim();
		if (!question || abort.signal.aborted) return;
		if (revisit.length) {
			try {
				if (!await revisitPages(revisit, abort.signal)) return;
			} catch (err) {
				if (!abort.signal.aborted) ctx.ui.notify(`--revisit: ${(err as Error).message}`, "error");
				return;
			}
		}
		// Accepted, the research is the agent's to run once search answers:
		// started now, it would search with what was just found wanting.
		// The options typed with it go too: the run made then is the one asked.
		// Called off while the search engines refuse, it ends here.
		const options = {
			...(parsed.domains.length ? { domains: parsed.domains } : {}),
			...(revisit.length ? { revisit } : {}),
		};
		const params = { question, ...toParams(s, parsed.values), ...options, ...setCaps(parsed.caps) };
		if (await offerLocalSearch(ctx, abort.signal, `Then call deep_research with these arguments: ${JSON.stringify(params)}`)) return;
		if (abort.signal.aborted) return;
		let run: NewRun = { question, values: parsed.values, ...options, caps: parsed.caps, ...(revisit.length ? { kb: reportsRoot() } : {}) };
		let model: string | undefined;
		// Flags typed with the command are the user's own choice: no screen
		// to confirm them.
		if (Object.keys(parsed.values).length === 0 && parsed.domains.length === 0 && !revisit.length && Object.keys(parsed.caps).length === 0) {
			const confirmed = await confirmRun(ctx, s, run, {}, undefined, abort.signal);
			if (!confirmed) return;
			({ run, model } = confirmed);
		}
		// /research-stop while the prompts were open.
		if (abort.signal.aborted) return;
		return { running: backgroundRun(ctx, abort, { kind: "new", run, review: true }, model) };
	}

	// liveView is a run's view while it goes: above the editor with the
	// stage in Pi's footer when there is a UI; each update also goes to
	// also, the tool call's own row. inRow is a deep_research call in the
	// terminal, drawn in its row alone, as Pi's subagent packages draw a
	// call the agent waits on: above the editor it sat on Pi's working
	// loader, two spinners one over the other, one saying the stage and the
	// other only "Working", and the footer said the stage a third time.
	// There Pi's loader, the one sign the agent is busy, names the stage
	// instead. A /research run goes in the background, with no loader: it
	// keeps the widget and the footer. close clears what it drew.
	function liveView(ctx: ExtensionContext, also?: (d: ResearchDetails) => void, inRow = false): { update(d: ResearchDetails): void; close(): void } {
		let latest: ResearchDetails | undefined;
		let working: string | undefined;
		// Added to what is drawn, not to the run's details: they are saved
		// with its result, and the page's address dies with the session.
		const withWatch = (d: ResearchDetails): ResearchDetails =>
			watched?.searching && canWatch() ? { ...d, watch: pages.urlOf(watched.reports) ?? watchCommand } : d;
		const tick = ticker(() => {
			if (!latest) return;
			const shown = withWatch(latest);
			if (inRow) {
				const message = `Researching · ${statusLabel(latest)}`;
				// Only on a change: the loader redraws itself.
				if (message !== working) ctx.ui.setWorkingMessage?.(message);
				working = message;
			} else if (ctx.hasUI) {
				showLines(ctx, "deep-research", progressLines(shown, ctx.ui.theme), { cut: true });
				ctx.ui.setStatus("deep-research", `research: ${statusLabel(latest)}`);
			}
			also?.(shown);
		}, tickMs, () => latest?.started !== undefined);
		return {
			update(d) {
				latest = d;
				tick.call();
			},
			close() {
				tick.cancel();
				if (inRow) {
					if (working !== undefined) ctx.ui.setWorkingMessage?.();
				} else if (ctx.hasUI) {
					showLines(ctx, "deep-research", undefined);
					ctx.ui.setStatus("deep-research", undefined);
				}
			},
		};
	}

	// runWithUI is a run from its clarifying questions on, its plan reviewed
	// when the request asks, drawn in the live view: what /research and a
	// deep_research call with the UI share once the settings are confirmed.
	// unattended is a run that started without asking: its plan is shown,
	// not reviewed, under the hint and handed to shown, and its clarifying
	// questions go back to the agent, as headless.
	async function runWithUI(
		ctx: ExtensionContext,
		req: Request,
		modelName: string | undefined,
		signal: AbortSignal,
		also?: (d: ResearchDetails) => void,
		inRow = false,
		unattended?: { hint: string; shown(plan: Plan): void },
	): Promise<{ result: Result; bridge?: Bridge }> {
		const view = liveView(ctx, also, inRow);
		const generation = offerGen;
		const startTurn = userTurn;
		const retryOffer = req.kind === "new" ? offered() : undefined;
		try {
			return await run(ctx, req, modelName, signal, {
				update: (d) => {
					if (req.kind === "new" && d.stage === "run" && generation === offerGen && !signal.aborted) endOffer();
					view.update(d);
				},
				ask: unattended ? undefined : (qs) => askQuestions(ctx, qs, signal),
				review: req.kind === "new" && req.review ? (plan, refine) => reviewPlan(ctx, plan, refine, signal) : undefined,
				show: unattended
					? (raw) => {
							const plan = (raw ?? {}) as Plan;
							unattended.shown(plan);
							showPlan(ctx, plan, subTopicNames(plan).length, ["", unattended.hint, "Change when research asks first: /research-confirm"]);
						}
					: undefined,
			});
		} finally {
			if (unattended) showLines(ctx, "deep-research-plan", undefined);
			// A new message asking to retry should still see the offer.
			if (retryOffer && offer === retryOffer) offer.turn = startTurn;
			view.close();
		}
	}

	// cardUsage puts what the bridge counted on the run's card: a notice of
	// it passed in a moment, apart from the run it was for.
	function cardUsage(result: Result, bridge: Bridge | undefined): void {
		if (!bridge?.usage.totalTokens) return;
		result.details.usage = { tokens: bridge.usage.totalTokens, cost: bridge.usage.cost.total };
	}

	// backgroundRun is a /research run once its settings are confirmed (or
	// a resumed one); every failure ends in a notice, so the promise never
	// rejects.
	async function backgroundRun(ctx: ExtensionContext, abort: AbortController, req: Request, model?: string): Promise<void> {
		try {
			const { result, bridge } = await runWithUI(ctx, req, model, abort.signal);
			cardUsage(result, bridge);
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
			endClarification();
			if (!activeRun) {
				ctx.ui.notify("No research run is going", "info");
				return;
			}
			activeRun.abort();
		},
	});

	pi.registerCommand("research-watch", {
		description: "Watch a run or open a saved report [run-folder | run.json] in the browser; stop closes the servers",
		getArgumentCompletions: (prefix) => ("stop".startsWith(prefix) ? [{ value: "stop", label: "stop", description: "Stop the server behind the page" }] : null),
		handler: async (args, ctx) => {
			const arg = args.trim();
			if (arg === "stop") {
				watchRequests.abort();
				watchRequests = new AbortController();
				ctx.ui.notify((await pages.stop()) ? "Stopped the browser page's server" : "No browser page is being served", "info");
				return;
			}
			const path = arg.replace(/^(["'])(.*)\1$/, "$2");
			const { signal } = watchRequests;
			try {
				const run = (await runInFolder(path)) ?? path;
				if (arg && run === path && !path.endsWith(".json")) {
					ctx.ui.notify(watchUsage, "error");
					return;
				}
				await watchRun(ctx, run, signal);
			} catch (err) {
				if (!signal.aborted) ctx.ui.notify(`Could not open the run in the browser: ${(err as Error).message}`, "error");
			}
		},
	});

	async function watchRun(ctx: ExtensionContext, run: string, signal: AbortSignal): Promise<void> {
		if (optedOut()) {
			ctx.ui.notify("Watching runs is off: DEEP_RESEARCH_LIVE_RUNS turns it off in the environment Pi was started in", "info");
			return;
		}
		await ensureSettings();
		// Read again: drsh may have been updated since.
		if (!runPages) await loadSettings();
		if (signal.aborted || closing) return;
		if (!runPages) {
			ctx.ui.notify(`Watching a run in the browser needs drsh ${watchNeeds} or newer: run \`drsh update\``, "warning");
			return;
		}
		const page = run ? await pages.openSaved(bin(), run, signal) : await watchLatest(ctx, signal);
		if (!page || signal.aborted) return;
		ctx.ui.notify(page.opened ? `Opened in the browser: ${page.url}` : `No browser could be opened here. Open ${page.url}`, "info");
	}

	async function watchLatest(ctx: ExtensionContext, signal: AbortSignal) {
		const going = watched;
		if (going && !going.searching) {
			ctx.ui.notify(`The run can be watched once its search starts: run ${watchCommand} again then`, "info");
			return;
		}
		const reports = going?.reports ?? lastRun?.reports;
		const page = reports ? await openPage(reports, going, signal) : undefined;
		if (page || signal.aborted) return page;
		if (watched) {
			ctx.ui.notify("drsh has nothing to show of this run yet; try again in a moment", "info");
			return;
		}
		const last = lastReport?.json;
		const saved = last && existsSync(last) ? last : await pickReport(ctx, signal, "watch");
		if (saved && !signal.aborted) return pages.openSaved(bin(), saved, signal);
	}

	// openPage is the run's page. drsh registers a run a moment after its
	// process starts, so one just started is asked for again until it has.
	async function openPage(reports: string, going: typeof watched, signal: AbortSignal) {
		const until = Date.now() + 5_000;
		for (;;) {
			const page = await pages.open(bin(), reportsRoot(), reports);
			if (page || signal.aborted || !going || going !== watched || Date.now() > until) return page;
			await new Promise((r) => setTimeout(r, 200));
			// Stopped meanwhile, by the user or the session's end: asked
			// again, it would start another.
			if (signal.aborted || !pages.running) return undefined;
		}
	}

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

	// Both entry points open the same picker. The tool takes no preference
	// parameter, and shares the research slot so dialogs cannot overlap.
	pi.registerCommand("research-confirm", {
		description: "Choose when the agent's research asks you first",
		handler: async (_args, ctx) => {
			await pickAskFirst(ctx);
		},
	});

	pi.registerTool({
		name: "research_confirm",
		label: "Research confirmation",
		description: "Open the user's picker for when agent research asks first, without starting research. Call only when the user explicitly asks to change their confirmation preference. Only the user's selection changes it. If the request is ambiguous, direct the user to /research-confirm.",
		promptSnippet: "Open the research confirmation picker on explicit user request",
		parameters: Type.Object({}),
		async execute(_id, _params, signal, _onUpdate, ctx) {
			if (!ctx.hasUI) throw new Error("Changing research confirmation requires the user's selection in Pi's UI. Open Pi interactively and use /research-confirm.");
			const refused = "The latest user message did not authorize opening the research approval picker. Do not retry research_confirm. Use /research-confirm if the user wants to change the preference. Continue any pending research clarification through the conversation and deep_research with answers.";
			if (!confirmationRequested) throw new Error(refused);
			const turn = userTurn;
			const slot = await claim();
			if (!slot) throw new Error("Research is already going. Wait for it to finish or use /research-stop before changing confirmation.");
			const stop = () => slot.abort.abort();
			if (signal?.aborted) stop();
			signal?.addEventListener("abort", stop, { once: true });
			try {
				if (!confirmationRequested || turn !== userTurn) throw new Error(refused);
				confirmationRequested = false;
				const message = await pickAskFirst(ctx, false, slot.abort.signal);
				return { content: [{ type: "text", text: message ?? "The user closed the picker. Research confirmation is unchanged." }], details: {} };
			} finally {
				signal?.removeEventListener("abort", stop);
				slot.free();
			}
		},
	});

	// runOffline runs a drsh command that only reads saved runs, and says how
	// to install drsh where it is missing.
	async function runOffline(args: string[], signal?: AbortSignal) {
		try {
			// bin() itself throws ENOENT where drsh is not found, before any spawn.
			return await runPlain(bin(), args, { signal });
		} catch (err) {
			const e = err as NodeJS.ErrnoException;
			throw e.code === "ENOENT" ? new Error(`drsh was not found${binOverride ? ` (${binOverride})` : ""}.\n${installHelp}`) : e;
		}
	}

	// sessionRuns are this branch's complete runs, newest first. A reshaped
	// report is left out: kb search refuses it, as a copy of its run.
	function sessionRuns(ctx: ExtensionContext): string[] {
		return ctx.sessionManager
			.getBranch()
			.flatMap((e) => (e.type === "custom" && e.customType === runEntry ? [(e as { data?: RunRecord }).data] : []))
			.flatMap((r) => (r?.json && r.status === "complete" && !r.reshaped ? [r.json] : []))
			.reverse();
	}

	// underRoot is path as kb search takes it with --reports=root: spelled
	// under root, whatever symlink either was reached by. undefined for a file
	// outside root, or deeper than drsh looks for runs.
	function underRoot(root: string, path: string): string | undefined {
		const rel = relative(canonical(root), canonical(path));
		const parts = rel.split(sep);
		// Between Windows drives, relative gives an absolute path.
		const found = !isAbsolute(rel) && parts[0] !== ".." && (parts.length <= 2 || (parts.length === 3 && parts[2] === `${parts[1]}.json`));
		return found ? join(root, rel) : undefined;
	}

	// ownRun says that path is a whole run, not a report reshaped from one. The
	// file is read to its end: kb list reads only its head, and a truncated run
	// would stop the search. kb list leaves out a reshaped report, except one
	// written for a run whose own report failed.
	async function ownRun(path: string): Promise<boolean> {
		const run = (await readJSON(path)) as { reshaped_from?: unknown } | null | undefined;
		return Boolean(run) && !run?.reshaped_from;
	}

	// latestRun is the run --latest searches: the session's own (session,
	// newest first) before the newest saved under root.
	async function latestRun(root: string, session: string[], signal?: AbortSignal): Promise<string> {
		for (const path of session) {
			const run = underRoot(root, path);
			if (run && (await ownRun(run))) return run;
		}
		const res = readKB<ListResult>(await runOffline(kbArgs({ action: "list", state: "complete", limit: listLimit }, root), signal), "list");
		for (const r of res.runs) {
			const run = join(root, r.path);
			if (await ownRun(run)) return run;
		}
		const note = unreadNote(res);
		throw new Error(`there is no finished run to search in ${root}${note ? `; ${note}` : ""}`);
	}

	// kb runs drsh kb on the runs under root (Pi's own by
	// default). It needs neither settings nor a model: it is registered at
	// load, and works while the rest waits on a drsh that cannot start runs.
	async function kb(ctx: ExtensionContext, r: KBRequest, root: string | undefined, signal?: AbortSignal): Promise<string> {
		if (signal?.aborted) throw new Error("research_kb was cancelled");
		const names = refs;
		// A search ends the last one's offer as it begins, failed or not.
		const gen = r.action === "search" ? endOffer() : 0;
		const turn = userTurn;
		if (r.action === "search" && r.latest) r = { ...r, run: await latestRun(root || reportsRoot(), sessionRuns(ctx), signal) };
		const res = await runOffline(kbArgs(r, root || reportsRoot()), signal);
		// readKB checks the shape the formatters walk; a field of the
		// wrong type below that is still drsh's answer gone wrong, not a crash.
		try {
			if (r.action === "show") return showText(readKB<ShowResult>(res, "show"));
			if (r.action === "list") return listText(readKB<ListResult>(res, "list"), r);
			if (r.action === "check") return checkText(readKB<CheckResult>(res, "check"));
			const found = readKB<SearchResult>(res, "search");
			// /tree moved to another branch meanwhile: named and saved here,
			// its captures would be that branch's.
			if (refs !== names) throw new Error("the conversation moved to another branch during the search: search again");
			// Cleaned before links are followed, as drsh reads the path.
			// Only this extension's runs: a capture elsewhere is not one a run
			// can look up. A search with nothing to offer ends the last one's.
			const shown = shownPages(found, r.action === "search" ? r : undefined);
			const pages = !root || canonical(resolve(root)) === canonical(resolve(reportsRoot())) ? shown : [];
			if (shown.length) {
				previousListTurn = lastListTurn;
				lastListTurn = userTurn;
			}
			if (gen === offerGen && pages.length && r.action === "search") offer = { query: r.query ?? "", pages, turn };
			const text = searchText(found, (id) => names.ref(id), r);
			const given = names.take();
			if (given.length) pi.appendEntry(refsEntry, given);
			return text;
		} catch (err) {
			if (!(err instanceof TypeError)) throw err;
			throw new Error(`drsh kb gave an incomplete answer: ${res.stdout.trim().slice(0, 200)}`);
		}
	}

	pi.registerTool({
		name: "research_kb",
		label: "Search saved research",
		description:
			"Search the sources earlier deep_research runs saved, offline (no new search, no model): which pages they read, what text they kept, and the fact-check's quotes and verdicts. action search finds pages by query, or lists and searches one saved run when run or latest is given; action show gives one capture by the id a search printed; action check says whether this same question was researched before, and lists those runs; when it was not, it lists past runs worded differently whose questions look related, for you to judge; action list lists the saved runs themselves, newest first, each with the .json path that research_ask, research_reshape, and action search (as run) take, or, for a stopped one, deep_research as resume. Saved text is what the page said at the run date: for current evidence, start a new deep_research run, with the ids of the pages the user picks as revisit to read them again.",
		promptSnippet: "Look up what earlier research runs found (offline, saved sources and verdicts)",
		parameters: Type.Object({
			action: StringEnum(["search", "show", "check", "list"] as const, {
				description: "search: find saved sources; show: one capture by id; check: earlier runs of this same question, or related runs worded differently when there are none; list: the saved runs, newest first, whatever they are about.",
			}),
			query: Type.Optional(Type.String({ description: "For search: the words to look for (optional when run or latest is given). For check: the question, as it would be asked. For list: words that must all appear in the title or question." })),
			run: Type.Optional(Type.String({ description: "For search: a finished run folder or its .json path under reports to list all its captures in citation order, or search only inside it." })),
			latest: Type.Optional(Type.Boolean({ description: "For search: true for the latest finished run in place of run: this session's last one, or else the newest saved." })),
			id: Type.Optional(Type.String({ description: "For show: a capture's id as a search gave it (r1, r2, …)." })),
			limit: Type.Optional(Type.Integer({ minimum: 1, maximum: listLimit, description: "For search: most pages to list (default 10, or 100 when run or latest is given without a query). For list: most runs (default 20)." })),
			state: Type.Optional(StringEnum(runStates, { description: "For list: only runs in this state. failed: saved with an error, its report incomplete; stopped: interrupted before its report." })),
			model: Type.Optional(Type.String({ description: "For list: only runs whose saved model name contains this text, ignoring case." })),
			mode: Type.Optional(StringEnum(runModes, { description: "For list: only runs of this depth." })),
			confidence: Type.Optional(StringEnum(runConfidences, { description: "For list: only runs with this confidence. unchecked means instant, unknown means no confidence was recorded." })),
			blocked: Type.Optional(Type.Boolean({ description: "For list: true for runs with a conclusion or recommendation the fact-check did not approve." })),
			domains: Type.Optional(
				Type.Array(Type.String(), { description: "For search: only sources on these sites or their subdomains, e.g. [\"go.dev\"] (up to 20)." }),
			),
			cited: Type.Optional(Type.Boolean({ description: "For search: true for only sources their run's report cites. Runs too old to have recorded that are left out." })),
			full_text: Type.Optional(Type.Boolean({ description: "For search: true for only sources saved with the page's text, not just a search snippet." })),
			reports: Type.Optional(Type.String({ description: "Folder the runs were saved under. Default: this extension's runs (DEEP_RESEARCH_PI_RUNS)." })),
		}),
		async execute(_id, params, signal, _onUpdate, ctx) {
			let r: KBRequest;
			if (params.action === "show") {
				if (!params.id) throw new Error("show needs the id of a capture from a search");
				r = { action: "show", id: refs.resolve(params.id) };
			} else if (params.action === "check") {
				if (!params.query?.trim()) throw new Error("check needs the question as query");
				r = { action: "check", question: params.query };
			} else if (params.action === "list") {
				r = {
					action: "list", state: params.state as RunState | undefined, limit: params.limit,
					query: params.query, model: params.model, blocked: params.blocked,
					mode: params.mode as KBList["mode"], confidence: params.confidence as KBList["confidence"],
				};
			} else {
				const run = params.run?.trim();
				if (params.run !== undefined && !run) throw new Error("search run needs a run folder or .json path");
				if (run && params.latest) throw new Error("search takes either latest or run, not both");
				if (!params.query?.trim() && !run && !params.latest) throw new Error("search needs a query or run, or latest");
				r = { action: "search", query: params.query ?? "", run, latest: params.latest, limit: params.limit, domains: params.domains, cited: params.cited, full_text: params.full_text };
			}
			const text = await kb(ctx, r, params.reports, signal);
			return { content: [{ type: "text", text }], details: { action: r.action, reports: params.reports || reportsRoot() } };
		},
	});

	const kbUsage = "/research-kb [--run PATH | --latest] [--domains LIST] [--cited] [--full-text] [query], /research-kb show <id>, /research-kb check <question>, or /research-kb list [--state complete|failed|stopped] [--limit N] [--query TEXT or -q TEXT] [--model NAME] [--mode TIER] [--confidence LEVEL] [--blocked]";
	pi.registerCommand("research-kb", {
		description: kbUsage,
		handler: async (args, ctx) => {
			const text = args.trim();
			if (!text) {
				ctx.ui.notify(`Usage: ${kbUsage}`, "info");
				return;
			}
			const show = /^show\s+(\S+)$/.exec(text);
			const check = /^check\s+([\s\S]+)$/.exec(text);
			let r: KBRequest;
			try {
				r = show ? { action: "show", id: refs.resolve(show[1]) } : check ? { action: "check", question: check[1] } : (parseList(text) ?? parseSearch(text));
			} catch (err) {
				ctx.ui.notify((err as Error).message, "error");
				return;
			}
			try {
				pi.sendMessage({ customType: "deep-research-kb", content: await kb(ctx, r, undefined), display: true });
			} catch (err) {
				ctx.ui.notify((err as Error).message, "error");
			}
		},
	});

	// audit is the audit of the finished run at path, a folder or its .json.
	// Like kb it needs neither settings nor a model.
	async function audit(path: string, f: AuditFilter, signal?: AbortSignal): Promise<{ run: string; text: string }> {
		const run = (await runInFolder(path)) ?? path;
		return { run, text: auditText(await runOffline(auditArgs(run, f), signal), run) };
	}

	pi.registerTool({
		name: "research_audit",
		label: "Audit a research run",
		description:
			"Read a finished deep_research run's fact-check audit, offline (no new search, no model): which conclusions and recommendations passed, which were blocked and why; each claim's verdict, the checker's reason and its quotes, marked found or not in the saved text; whether each source was read in full, only seen as a search snippet or never fetched, and whether the report cites it; and the further searches the analysis suggested. A long audit is cut, and says so: narrow it with claims and sources.",
		promptSnippet: "Why a research run's claims were confirmed or blocked, with quotes and source status (offline)",
		parameters: Type.Object({
			run: Type.Optional(Type.String({ description: "The finished run folder or its .json artifact path, as research_kb list gives it. Default: the last report in this session." })),
			claims: Type.Optional(StringEnum(auditClaims, { description: "Claims to list (default all). unconfirmed: every claim not supported." })),
			sources: Type.Optional(StringEnum(auditSources, { description: "Sources to list (default all). cited: those the report cites; unread: those not read in full." })),
		}),
		async execute(_id, params, signal) {
			const path = params.run || lastReport?.json;
			if (!path) {
				throw new Error("no research run in this session has written a report yet: pass run with a folder or .json path, which research_kb with action list gives");
			}
			const { run, text } = await audit(path, { claims: params.claims as AuditFilter["claims"], sources: params.sources as AuditFilter["sources"] }, signal);
			return { content: [{ type: "text", text }], details: { run } };
		},
	});

	pi.registerCommand("research-audit", {
		description: "Show a finished run's fact-check: verdicts, quotes, sources, and what was blocked and why",
		handler: async (args, ctx) => {
			const { signal } = sessionEnd;
			try {
				const { run, ...filter } = parseAudit(args);
				const last = lastReport?.json;
				const path = run || (last && existsSync(last) ? last : await pickReport(ctx, signal, "audit"));
				if (!path) return;
				const { text } = await audit(path, filter, signal);
				if (!signal.aborted) pi.sendMessage({ customType: "deep-research-audit", content: text, display: true });
			} catch (err) {
				if (!signal.aborted) ctx.ui.notify((err as Error).message, "error");
			}
		},
	});

	// runDoctor is drsh's own check of what a run needs, on the model runs
	// use: in a shell, drsh doctor checks drsh's own model instead, and its
	// failure there sent an agent looking for keys (see setupPrompt).
	async function runDoctor(ctx: ExtensionContext, model: Model<Api> | undefined, signal?: AbortSignal) {
		const { value: r, bridge } = await withEndpoint(ctx, model, signal, (env) => runPlain(bin(), ["doctor"], { env, signal }));
		const verdict = r.code === 0 ? "drsh doctor: ready" : "drsh doctor: something is broken (✗ lines)";
		return { r, bridge, text: `${verdict}\n\n${(r.stdout + r.stderr).trim()}` };
	}

	// research_doctor is /research-doctor for the agent. It only reports: the
	// offers to install drsh and to set up search are the command's and a
	// run's. Registered at load, as research_kb is: with no drsh, or one that
	// does not load, it says so. What stops the check is an answer too, not
	// an error, so the agent still gets the guide rather than go digging.
	pi.registerTool({
		name: "research_doctor",
		label: "Check research setup",
		description:
			"Check how drsh, the CLI behind deep_research, is set up, and get the address of the guide for its installed version: the model runs use, search, the page reader, and PDF reading with LiteParse. Use it to answer whether something is set up or why research does not work. It only reports and changes nothing. It can take up to a minute, and spends no model tokens unless report images are on, whose check is one small request.",
		promptSnippet: "Check how deep research is set up (model, search, page and PDF reading), with a link to its guide",
		parameters: Type.Object({}),
		async execute(_id, _params, signal, _onUpdate, ctx) {
			const cancelled = () => new Error("research_doctor was cancelled");
			// Loading drsh's settings brings in the real tools where drsh was
			// installed since the session started.
			const failed = await ensureSettings().then(
				() => undefined,
				(err: Error) => err,
			);
			if (signal?.aborted) throw cancelled();
			if (failed && missing) return { content: [{ type: "text", text: doctorText(failed.message) }], details: {} };
			let version: string | undefined;
			let report: string;
			let bridge: Bridge | undefined;
			try {
				version = await drshVersion(signal);
				const d = await runDoctor(ctx, resolveModel(ctx).model, signal);
				if (d.r.aborted) throw cancelled();
				report = d.text;
				bridge = d.bridge;
			} catch (err) {
				if (signal?.aborted) throw cancelled();
				const e = err as NodeJS.ErrnoException;
				report = `The check could not run: ${e.code === "ENOENT" ? `drsh was not found.\n${installHelp}` : e.message}`;
			}
			if (failed) report = `deep_research cannot start: ${failed.message}\n\n${report}`;
			return { content: [{ type: "text", text: doctorText(report, version) }], details: {}, usage: bridge?.usage };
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
				const { r, text } = await runDoctor(ctx, model);
				pi.sendMessage({ customType: "deep-research-doctor", content: withoutURLSecrets(text), display: true });
				// What it found wanting in search, the agent can set up; engines
				// refusing the user's SearXNG are explained.
				await offerLocalSearch(ctx, undefined, undefined, { always: true, doctor: r.stdout });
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

// Page is a page chosen to read again: its capture ID and its URL.
interface Page {
	id: string;
	url: string;
}
