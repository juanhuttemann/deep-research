// A finished run's fact-check audit: `drsh audit`, printed from the run's
// saved .json alone, with no model, bridge or search.

import type { PlainResult } from "./runner.ts";

// maxAuditChars bounds the audit handed to the model. Most audits are 20000
// to 36000 characters and list the sources last, so research_kb's 12000
// would cut those off; Pi's own tools stop at 50 KB.
export const maxAuditChars = 40_000;

// The filters' choices are drsh's (ui.AuditClaims, ui.AuditSources).
export const auditClaims = ["all", "unconfirmed", "supported"] as const;
export const auditSources = ["all", "cited", "unread"] as const;

export type AuditFilter = { claims?: (typeof auditClaims)[number]; sources?: (typeof auditSources)[number] };

export const auditUsage = "Usage: /research-audit [--claims all|unconfirmed|supported] [--sources all|cited|unread] [run-folder | run.json]";

function choice<T extends string>(name: string, value: string | undefined, choices: readonly T[]): T {
	const c = choices.find((x) => x === value?.toLowerCase());
	if (!c) throw new Error(`--${name} needs one of ${choices.join(", ")}`);
	return c;
}

// parseAudit reads what is typed after /research-audit: the filters, before
// or after the run's path, which can hold spaces and may be quoted. A quoted
// path is matched whole, so nothing in it is read as a filter.
export function parseAudit(input: string): AuditFilter & { run?: string } {
	const filter: AuditFilter = {};
	const rest = input.replace(/(^|\s)(?:(["']).*?\2(?=\s|$)|--([^\s=]*)(?:=(\S*)|\s+(\S+))?(?=\s|$))/g, (all, _lead, quote?: string, name?: string, joined?: string, next?: string) => {
		if (quote) return all;
		const value = joined ?? next;
		if (name === "claims") filter.claims = choice(name, value, auditClaims);
		else if (name === "sources") filter.sources = choice(name, value, auditSources);
		else throw new Error(`unknown option --${name}. ${auditUsage}`);
		return " ";
	});
	const run = rest.trim().replace(/^(["'])(.*)\1$/, "$2");
	return { ...filter, run: run || undefined };
}

// auditArgs leaves "all" out: it is the default, and a drsh from before the
// filters still prints the whole audit.
export function auditArgs(run: string, f: AuditFilter): string[] {
	const filters = (["claims", "sources"] as const).filter((k) => f[k] && f[k] !== "all").map((k) => `--${k}=${f[k]}`);
	return ["audit", "--no-color", ...filters, "--", run];
}

// auditText is the audit drsh printed of run, cut to the model's share.
export function auditText(r: PlainResult, run: string): string {
	if (r.aborted) throw new Error("the audit was cancelled");
	if (r.code !== 0 && /unknown command "audit"/.test(r.stderr)) {
		throw new Error("this drsh has no audit command: run `drsh update` (drsh 0.58.0 or newer).");
	}
	if (r.code !== 0 && /unknown flag: --(claims|sources)\b/.test(r.stderr)) {
		throw new Error("this drsh cannot filter an audit's claims or sources: run `drsh update` (drsh 0.77.0 or newer), or ask for the audit without the filters.");
	}
	const audit = r.stdout.trim();
	if (r.code !== 0 || !audit) {
		throw new Error(`drsh audit: ${r.stderr.trim().replace(/^Error: /, "") || `no output (exit ${r.code})`}`);
	}
	return `Fact-check audit of ${run}\n\n${cut(audit)}`;
}

function cut(audit: string): string {
	if (audit.length <= maxAuditChars) return audit;
	// The line that crosses the cap goes whole; one ending on it stays.
	const end = audit.lastIndexOf("\n", maxAuditChars);
	const shown = audit.slice(0, end > 0 ? end : maxAuditChars);
	return `${shown}\n\n…[cut: the first ${shown.length} of ${audit.length} characters are shown. What follows them is missing here, not absent from the audit. To shorten it, filter claims (unconfirmed or supported) or sources (cited or unread).]`;
}
