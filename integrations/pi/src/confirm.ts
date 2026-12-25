// When an agent's deep_research call asks the user first: the user's
// setting, kept across sessions, and what it means for one call. The
// setting is the user's permission to spend without being asked, so only
// an explicit UI choice changes it; no tool parameter reaches it.

import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { dirname } from "node:path";

export type AskFirst = "always" | "big" | "never";

export const askLabels: Record<AskFirst, string> = {
	always: "Always ask me",
	big: "Only ask for big research",
	never: "Don't ask me",
};

// footerLabels say what the agent's next ordinary run does, so the footer
// reads on its own, without the picker's options beside it.
export const footerLabels: Record<AskFirst, string> = {
	always: "always asks first",
	big: "asks if standard/deep",
	never: "starts without asking",
};

// Only a standalone, explicit request for the global preference authorizes
// the chat tool. Unrecognized wording can still use the slash command.
export function requestsConfirmationChange(text: string): boolean {
	const request = text.trim().toLowerCase().replace(/’/g, "'").replace(/\s+/g, " ")
		.replace(/^(?:please |(?:can|could|would) you )/, "").replace(/[.?!]$/, "");
	return /^(?:open|show) (?:me )?(?:the )?research (?:confirmation|approval) picker$/.test(request)
		|| /^(?:change|set|update) (?:my |the )?research (?:confirmation|approval)(?: (?:setting|preference|policy))?(?: to (?:always|always ask me|only ask for big research|don't ask me|never|exceptions only))?$/.test(request)
		|| /^change when research asks (?:me )?first$/.test(request)
		|| /^(?:always|never) ask me before (?:agent )?research$/.test(request)
		|| /^only ask (?:me )?for big research$/.test(request);
}

// askExceptions goes under the picker's title: what startScreen asks about
// at every value, "Don't ask me" too.
export const askExceptions = "Whatever you pick, it asks before reading earlier runs' pages again, using a model you didn't choose, going deeper than your default depth, or raising a spending cap you configured.";

// askHelp is each value's line in the picker, after its label.
export const askHelp: Record<AskFirst, string> = {
	always: "the start screen, then the plan review, before every run",
	big: "instant and quick runs just start; standard and deep ask first",
	never: "runs start without asking, except as above",
};

export const askDefault: AskFirst = "big";

export const askChoices: readonly AskFirst[] = ["always", "big", "never"];

export function stepAskFirst(v: AskFirst, dir: 1 | -1): AskFirst {
	return askChoices[(askChoices.indexOf(v) + dir + askChoices.length) % askChoices.length];
}

// depthOrder is the depths from lightest to heaviest. drsh's settings list
// them in menu order (instant last), which says nothing of weight; a depth
// not here is taken as heavier than any, so a run at it asks.
const depthOrder = ["instant", "quick", "standard", "deep"];

// lightDepths are the depths "Only ask for big research" lets start.
const lightDepths = new Set(["instant", "quick"]);

function isAskFirst(v: unknown): v is AskFirst {
	return v === "always" || v === "big" || v === "never";
}

// readAskFirst is the value saved in file, undefined when there is none
// or it cannot be read as one.
export function readAskFirst(file: string): AskFirst | undefined {
	try {
		const v = (JSON.parse(readFileSync(file, "utf8")) as { ask_first?: unknown }).ask_first;
		return isAskFirst(v) ? v : undefined;
	} catch {
		return undefined;
	}
}

export function writeAskFirst(file: string, v: AskFirst): void {
	mkdirSync(dirname(file), { recursive: true });
	writeFileSync(file, `${JSON.stringify({ ask_first: v })}\n`);
}

// heavier says whether depth is heavier than the user's default. A depth
// not known, on either side, counts as heavier: the screen is the safe
// side.
export function heavier(depth: string, configured: string): boolean {
	const d = depthOrder.indexOf(depth);
	const c = depthOrder.indexOf(configured);
	return d < 0 || c < 0 || d > c;
}

// skips says whether the setting lets a run at depth start without the
// start screen and the plan review.
export function skips(v: AskFirst, depth: string): boolean {
	if (v === "never") return true;
	return v === "big" && lightDepths.has(depth);
}

// Call is what decides one call's screens.
export interface Call {
	setting: AskFirst;
	// depth is the run's depth: the agent's, else the user's default.
	depth: string;
	// configured is the user's default depth.
	configured: string;
	// revisit: pages to read again were passed, or asked for in the user's
	// message: approving them is the start screen's job.
	revisit: boolean;
	// otherModel: the agent named a model other than the user's choice.
	otherModel: boolean;
	// raisesCap: the agent gave a spending cap above the user's configured
	// one, or one drsh could not say.
	raisesCap: boolean;
	// confirm is the call's confirm_settings; false is the user asking to
	// skip the start screen.
	confirm: boolean;
}

// Screens is what one call shows. reasons are why the start screen shows
// though the setting or the call would skip it.
export interface Screens {
	start: boolean;
	reasons: string[];
}

// startScreen decides whether a call shows the start screen. Whatever the
// setting, it shows for what the user has not approved: pages to read
// again, a model they did not choose, a depth above their default, a
// spending cap above their configured one.
export function startScreen(c: Call): Screens {
	const reasons: string[] = [];
	if (c.revisit) reasons.push("pages to read again");
	if (c.otherModel) reasons.push("a model other than the user's");
	if (heavier(c.depth, c.configured)) reasons.push(`a depth above the user's default (${c.configured})`);
	if (c.raisesCap) reasons.push("a spending cap above the user's configured one");
	const wouldSkip = skips(c.setting, c.depth) || !c.confirm;
	return { start: !wouldSkip || reasons.length > 0, reasons: wouldSkip ? reasons : [] };
}
