// The drsh command lines a research call runs. The mutual exclusions are the
// CLI's (internal/cli/cli.go): --resume and --plan carry their own question
// and settings, so they take none of the others.

import { capArgs, type Caps } from "./caps.ts";
import { settingArg, type Setting } from "./settings.ts";
import type { Question } from "./events.ts";

export interface Answer {
	question: string;
	answer: string;
}

// maxAnswers and maxAnswerChars are drsh's bounds on --answers
// (ui.Clarified.Checked: agent.MaxQuestions, ui.maxAnswer). Past them the
// next stage fails after the questions were already answered, so they are
// held here first; the bridge tests run them against a real drsh.
export const maxAnswers = 3;
export const maxAnswerChars = 300;

// maxRevisits is drsh's bound on --revisit (ui.MaxRevisits).
export const maxRevisits = 10;

// clip is a typed answer cut to maxAnswerChars, as the terminal cuts one.
export function clip(answer: string): string {
	const chars = [...answer.trim()];
	return chars.length > maxAnswerChars ? chars.slice(0, maxAnswerChars).join("") : chars.join("");
}

// checkAnswers refuses answers drsh would refuse, with drsh's reasons.
export function checkAnswers(answers: Answer[]): void {
	if (answers.length > maxAnswers) {
		throw new Error(`answers: at most ${maxAnswers}, one per clarifying question`);
	}
	for (const a of answers) {
		if ([...a.answer.trim()].length > maxAnswerChars || [...a.question.trim()].length > maxAnswerChars) {
			throw new Error(`answers: an answer is over ${maxAnswerChars} characters`);
		}
	}
}

// Clarified is the --answers JSON: the questions asked and the reader's
// answers, as ui.ParseAnswers reads it.
export interface Clarified {
	questions: Question[];
	answers: Answer[];
	// cost is what asking took, as --clarify-only sent it: drsh adds it to
	// the plan's, so the run counts its clarifier call.
	cost?: unknown;
}

export interface NewRun {
	question: string;
	values: Record<string, string>;
	domains?: string[];
	// caps are the run's spending caps, given to each of its steps.
	caps?: Caps;
	answers?: Clarified;
	trace?: boolean;
	// revisit are the capture IDs (drsh kb search) of pages from earlier
	// runs the user approved reading again, looked up under kb.
	revisit?: string[];
	kb?: string;
	// plan is the plan the user approved, kept when the run ended before
	// drsh's first checkpoint: run again, it is run as approved, edits
	// included, with no questions or review.
	plan?: unknown;
}

export type Stage = "clarify" | "plan" | "run";

function common(reports: string): string[] {
	return ["--jsonl", `--reports=${reports}`];
}

function settingArgs(settings: Setting[], values: Record<string, string>): string[] {
	const out: string[] = [];
	for (const s of settings) {
		const v = values[s.key];
		if (v !== undefined) {
			out.push(settingArg(s, v));
		}
	}
	for (const k of Object.keys(values)) {
		if (!settings.some((s) => s.key === k)) {
			throw new Error(`unknown setting ${JSON.stringify(k)}`);
		}
	}
	return out;
}

// newRunArgs is a question's command line at one stage: the clarifying
// questions only, the plan only, or the whole run.
export function newRunArgs(settings: Setting[], r: NewRun, reports: string, stage: Stage): string[] {
	// --prompt=: a question that starts with "-" is still the value.
	const args = [...common(reports), `--prompt=${r.question}`, ...settingArgs(settings, r.values)];
	if (r.domains?.length) {
		args.push(`--domains=${r.domains.join(",")}`);
	}
	args.push(...capArgs(r.caps));
	if (stage === "clarify") {
		args.push("--clarify-only");
		return args;
	}
	if (r.answers) {
		args.push(`--answers=${JSON.stringify(r.answers)}`);
	}
	// Not with --clarify-only, which drsh refuses them with: the questions
	// come before any plan, and the plan carries the pages from there.
	if (r.revisit?.length) {
		args.push(...r.revisit.map((id) => `--revisit=${id}`));
		if (r.kb) args.push(`--kb=${r.kb}`);
	}
	if (stage === "plan") {
		args.push("--plan-only");
	} else if (r.trace) {
		args.push("--trace");
	}
	return args;
}

// planRunArgs runs a plan written by --plan-only, edited or not. A plan
// carries what it cost, not the caps it was made under.
export function planRunArgs(planFile: string, reports: string, trace?: boolean, caps?: Caps): string[] {
	return [...common(reports), `--plan=${planFile}`, ...capArgs(caps), ...(trace ? ["--trace"] : [])];
}

// refineArgs change a plan as asked, in words, and stop at the new plan.
export function refineArgs(planFile: string, reports: string, text: string, caps?: Caps): string[] {
	return [...common(reports), `--plan=${planFile}`, `--refine=${text}`, ...capArgs(caps)];
}

// resumeArgs continues a run from its checkpoint, which carries no caps.
export function resumeArgs(checkpoint: string, reports: string, caps?: Caps): string[] {
	return [...common(reports), `--resume=${checkpoint}`, ...capArgs(caps)];
}
