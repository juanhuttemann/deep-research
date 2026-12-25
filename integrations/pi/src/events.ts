// The --jsonl event stream drsh writes, and the run state the progress view
// is drawn from. The field names mirror ui.Event in internal/ui/events.go; a
// Go test decodes test/fixtures/*.jsonl into that struct with unknown fields
// refused, so a renamed field fails there before it silently reads as empty
// here.

export interface Question {
	id: string;
	text: string;
	options?: string[];
}

export interface DomainCheck {
	domain: string;
	status: string;
	pages?: number;
	detail?: string;
}

// CallState is how one of a phase's parallel calls is doing
// (agent.CallState). Seconds is how long the state's clock had run when the
// event was sent.
export interface CallState {
	state: string;
	attempt?: number;
	attempts?: number;
	judged?: number;
	asked?: number;
	seconds?: number;
}

// Call is one of the fact-check's calls in the view: its state, and when the
// state's clock started.
export interface Call extends CallState {
	part: string;
	since: number;
}

// Throttle is a change of the run's limit on model calls or searches at once
// (agent.Throttle): lowered by a 429, recovered, or started below its
// ceiling from a limit an earlier run learned.
export interface Throttle {
	resource: string;
	// engine is the search engine whose limit it is, with search_fallback.
	engine?: string;
	from: number;
	to: number;
	reason: string;
	retry_after_ms?: number;
	since_s?: number;
}

export interface DrshEvent {
	type: string;
	time?: string;
	phase?: string;
	detail?: string;
	query?: string;
	terms?: string[];
	url?: string;
	domain?: string;
	source_title?: string;
	source_url?: string;
	status?: string;
	code?: string;
	tokens?: number;
	sources?: number;
	// cost_usd is the run's estimated cost (token and report events), absent
	// when drsh knows no price for the model.
	cost_usd?: number;
	sub_id?: string;
	sub_name?: string;
	sub_state?: string;
	progress?: number;
	line?: string;
	part?: string;
	call?: CallState;
	transient?: boolean;
	artifacts?: string[];
	checkpoint?: string;
	// answers is the file a run whose plan step failed saved the answers to
	// (done only), the input --answers reads back; read nowhere here yet.
	answers?: string;
	plan?: unknown;
	questions?: Question[];
	// cost is what a clarify step took (drsh's StageStats), handed back in
	// --answers, or what a refine that made no plan took (the cost event),
	// kept on the plan: both for the run's Plan stage; read nowhere here.
	cost?: unknown;
	check?: DomainCheck;
	throttle?: Throttle;
}

export interface SubAgent {
	id: string;
	name: string;
	state: string;
	progress: number;
	line: string;
	// errors counts the errors drsh sent for this sub-agent: a failed search
	// is an error event naming it, and the sub-agent still ends "done".
	errors?: number;
}

// RunState is what the live view shows. It is a tool result's details, so it
// holds plain JSON only.
export interface RunState {
	phase: string;
	phaseDetail: string;
	subagents: SubAgent[];
	searches: number;
	reads: number;
	sources: number;
	tokens: number;
	// cost is the run's estimated cost so far; unset while drsh has given
	// none (a model with no known price), and in a view saved before it was
	// kept.
	cost?: number;
	// status is the latest transient line: which model is asked, a retry.
	// A phase change clears it: the line belongs to the call that sent it,
	// and the fact-check showed the analysis's last line under its own
	// header for minutes.
	status: string;
	// calls are the phase's parallel calls, in the order drsh names them. A
	// drsh before 0.45 sends none, and the status line is all there is.
	calls: Call[];
	// checked is what the fact-check has said of its own progress, in
	// drsh's words: how it split the check, the tally once its verdicts are
	// applied ("11 of 12 claims supported…"), the revisions it approved.
	checked: string[];
	errors: string[];
	domains: DomainCheck[];
	// throttles are the latest limit line of each resource, in drsh's words,
	// by resource: what the run sends at once now. A lowered limit slows the
	// run, and unsaid it read as one that had stalled.
	throttles?: Record<string, string>;
	// capNote is drsh's word that the run's dollar cap may not stop it (the
	// "unpriced-cap" event, sent before any model call).
	capNote?: string;
}

export function initialState(): RunState {
	return {
		phase: "",
		phaseDetail: "",
		subagents: [],
		searches: 0,
		reads: 0,
		sources: 0,
		tokens: 0,
		status: "",
		calls: [],
		checked: [],
		errors: [],
		domains: [],
	};
}

// maxErrors bounds the non-fatal errors kept for the view; the full list is
// in the run's timeline.
const maxErrors = 5;

// agentLog is a line of the agent's own log, which drsh sends as an info
// stamped with the phase it is in: the call it makes, in a column
// ("fact-check  provider/model · effort"), or indented. Kept as the
// fact-check's notes, the model's name pushed out the tally.
const agentLog = /^(\s|\S+ {2,})/;

// maxChecked bounds the fact-check's notes.
const maxChecked = 3;

// tally is the fact-check's count of what it supported: of its notes the one
// to keep. A retry's notes (no verdicts, asking again) pushed it out.
const tally = /^\d+ of \d+ claims supported/;

// note adds a fact-check note, dropping the oldest past maxChecked, the
// tally last.
function note(notes: string[], n: string): string[] {
	const out = [...notes, n];
	while (out.length > maxChecked) {
		const i = out.findIndex((x) => !tally.test(x));
		out.splice(i < 0 ? 0 : i, 1);
	}
	return out;
}

// spent takes an event's running totals. Some of drsh's token events count
// tokens and carry no cost: the last one known stands.
function spent(s: RunState, e: DrshEvent): void {
	if (e.tokens) s.tokens = e.tokens;
	if (e.cost_usd) s.cost = e.cost_usd;
}

export function parseLine(line: string): DrshEvent | undefined {
	const s = line.trim();
	if (!s.startsWith("{")) {
		return undefined;
	}
	try {
		const e = JSON.parse(s) as DrshEvent;
		return typeof e.type === "string" ? e : undefined;
	} catch {
		return undefined;
	}
}

function subagent(s: RunState, e: DrshEvent): void {
	if (!e.sub_id) {
		return;
	}
	let a = s.subagents.find((x) => x.id === e.sub_id);
	if (!a) {
		a = { id: e.sub_id, name: e.sub_name ?? e.sub_id, state: "queued", progress: 0, line: "" };
		s.subagents.push(a);
	}
	if (e.sub_name) a.name = e.sub_name;
	if (e.sub_state) a.state = e.sub_state;
	if (e.progress) a.progress = e.progress;
	if (e.line) a.line = e.line;
}

function call(s: RunState, e: DrshEvent): void {
	if (!e.call || !e.part) {
		return;
	}
	const at = Date.parse(e.time ?? "");
	const c: Call = { ...e.call, part: e.part, since: (Number.isNaN(at) ? Date.now() : at) - (e.call.seconds ?? 0) * 1000 };
	const i = s.calls.findIndex((x) => x.part === e.part);
	if (i < 0) s.calls.push(c);
	else s.calls[i] = c;
}

// reduce folds one event into the state, in place, and returns it.
export function reduce(s: RunState, e: DrshEvent): RunState {
	switch (e.type) {
		case "phase":
			s.phase = e.phase ?? s.phase;
			s.phaseDetail = e.detail ?? "";
			s.status = "";
			s.calls = [];
			break;
		case "call":
			call(s, e);
			break;
		case "subagent":
			subagent(s, e);
			break;
		case "search":
			s.searches++;
			subagent(s, e);
			break;
		case "read":
			s.reads++;
			break;
		case "report":
			s.phase = e.phase || "Report";
			s.phaseDetail = e.detail ?? "";
			s.status = "";
			s.calls = [];
			if (e.sources) s.sources = e.sources;
			spent(s, e);
			break;
		case "citation":
		case "token":
			if (e.sources) s.sources = e.sources;
			spent(s, e);
			break;
		case "info":
			if (e.code === "unpriced-cap") s.capNote = e.detail;
			else if (e.transient && e.detail) s.status = e.detail.split("\n")[0];
			else if (e.phase === "Fact-Check" && e.detail && !agentLog.test(e.detail)) s.checked = note(s.checked, e.detail.split("\n")[0]);
			break;
		case "error": {
			if (e.detail) s.errors = [...s.errors, e.detail].slice(-maxErrors);
			const a = e.sub_id ? s.subagents.find((x) => x.id === e.sub_id) : undefined;
			if (a) a.errors = (a.errors ?? 0) + 1;
			break;
		}
		case "source":
			if (e.check) s.domains.push(e.check);
			break;
		case "throttle":
			if (e.throttle && e.detail) s.throttles = { ...s.throttles, [e.throttle.resource]: e.detail };
			break;
	}
	return s;
}
