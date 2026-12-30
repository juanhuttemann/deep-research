// A run's spending caps: drsh's --max-tokens and --max-cost-usd. They are
// not among `drsh settings`' settings, which are choices and counts a plan
// carries: a cap is an open amount, and drsh keeps it on no plan and no
// checkpoint, so every step of a run is given it again.

import type { Api, Model } from "@earendil-works/pi-ai";

export type CapKey = "max_tokens" | "max_cost_usd";

// Caps are amounts by key. In a run's, 0 or absent is the cap drsh is
// configured with, which no flag lifts; in the configured ones, 0 is no cap
// and absent one that drsh did not say.
export type Caps = Partial<Record<CapKey, number>>;

export interface Cap {
	key: CapKey;
	flag: string;
	label: string;
	help: string;
	// want is what an amount must be, for a refusal.
	want: string;
	// read is a typed amount, undefined for one drsh would refuse.
	read(v: string): number | undefined;
	show(n: number): string;
}

export const capList: readonly Cap[] = [
	{
		key: "max_tokens",
		flag: "max-tokens",
		label: "max tokens",
		help: "Stop the run's model calls once it has used this many tokens, and deliver what it gathered",
		want: "a whole number of tokens, such as 40000",
		read: (v) => (/^\d+$/.test(v) && Number.isSafeInteger(Number(v)) ? Number(v) : undefined),
		show: String,
	},
	{
		key: "max_cost_usd",
		flag: "max-cost-usd",
		label: "max cost",
		help: "Stop the run's model calls once its estimated cost reaches this many US dollars, and deliver what it gathered",
		want: "an amount in US dollars, such as 0.50",
		read: (v) => {
			const n = v.replace(/^\$\s*/, "");
			return /^(\d+\.?\d*|\.\d+)$/.test(n) && Number.isFinite(Number(n)) ? Number(n) : undefined;
		},
		// As drsh prints a cap (ui.FormatCap): cents, or the whole amount
		// where cents would round it.
		show: (n) => `$${Number(n.toFixed(2)) === n ? n.toFixed(2) : n}`,
	},
];

// Why a dollar cap does not stop a run on one of Pi's models: the model has
// no price (hasPrice), or drsh is too old to count the costs Pi reports.
export const unpricedCap = "This model has no known price, or a subscription pays for it: only max tokens can stop a run on it";
export const oldCap = "This drsh cannot count what Pi's models cost: run `drsh update`, or use max tokens";

// planProviders are Pi's providers paid by a monthly plan whatever the
// sign-in, an API key included, which Pi's catalog still gives per-token
// prices: those are not what a call costs.
const planProviders = new Set(["kimi-coding", "opencode-go", "zai", "zai-coding-cn"]);

// SignIns is the part of ctx.modelRegistry that tells a subscription.
export interface SignIns {
	isUsingOAuth?(model: Model<Api>): boolean;
	getProvider?(provider: string): { auth?: { oauth?: { isSubscription?: boolean } } } | undefined;
}

// onSubscription is whether a plan pays for model's calls. Not every OAuth
// sign-in is one; a sign-in whose provider Pi does not give counts as one,
// for a warning too many is better than a cap wrongly trusted.
function onSubscription(model: Model<Api>, signIns: SignIns): boolean {
	if (planProviders.has(model.provider)) return true;
	if (!signIns.isUsingOAuth?.(model)) return false;
	const provider = signIns.getProvider?.(model.provider);
	return !provider || provider.auth?.oauth?.isSubscription === true;
}

// hasPrice is whether what Pi says model's calls cost is money spent, and so
// whether a dollar cap can stop a run on it. A price of 0 is unknown and
// free alike (a local model).
export function hasPrice(model: Model<Api>, signIns: SignIns): boolean {
	const c = model.cost;
	const rates = c ? [c, ...(c.tiers ?? [])] : [];
	return rates.some((r) => r.input > 0 || r.output > 0) && !onSubscription(model, signIns);
}

// parseHarnessCosts is whether this drsh counts the costs Pi reports, from
// `drsh settings`; an older one does not say.
export function parseHarnessCosts(json: string): boolean {
	return (JSON.parse(json) as { harness_costs?: unknown }).harness_costs === true;
}

// readCap is a typed amount of c, with why it is not one.
export function readCap(c: Cap, v: string): number {
	const n = c.read(v.trim());
	if (n === undefined) throw new Error(`${JSON.stringify(v)} is not ${c.want}`);
	return n;
}

// setCaps are the caps that say something: a 0 keeps the configured cap, as
// giving none does.
export function setCaps(caps: Caps | undefined): Caps {
	const out: Caps = {};
	for (const { key } of capList) {
		const n = caps?.[key];
		if (n) out[key] = n;
	}
	return out;
}

// capsFromParams reads the caps out of a tool call's parameters.
export function capsFromParams(params: Record<string, unknown>): Caps {
	const out: Caps = {};
	for (const c of capList) {
		const v = params[c.key];
		if (v === undefined || v === null || v === "") continue;
		const n = typeof v === "number" ? v : c.read(String(v).trim());
		if (n === undefined || !Number.isFinite(n) || n < 0 || (c.key === "max_tokens" && !Number.isSafeInteger(n))) {
			throw new Error(`${c.key}: ${JSON.stringify(v)} is not ${c.want}`);
		}
		out[c.key] = n;
	}
	return setCaps(out);
}

// capArgs are the flags that cap one step of a run.
export function capArgs(caps: Caps | undefined): string[] {
	const set = setCaps(caps);
	return capList.filter((c) => set[c.key] !== undefined).map((c) => `--${c.flag}=${set[c.key]}`);
}

// capWords name the caps a run was given: "max tokens 40000".
export function capWords(caps: Caps | undefined): string[] {
	const set = setCaps(caps);
	return capList.filter((c) => set[c.key] !== undefined).map((c) => `${c.label} ${c.show(set[c.key]!)}`);
}

// parseCaps is the caps drsh is configured with, out of `drsh settings`;
// none from a drsh too old to print them.
export function parseCaps(json: string): Caps {
	const raw = JSON.parse(json) as Record<string, unknown>;
	const out: Caps = {};
	for (const { key } of capList) {
		const n = raw[key];
		if (typeof n === "number") out[key] = n;
	}
	return out;
}

// raisesCap says whether caps lets a run spend past a configured one. One
// drsh did not say may be lower, so it counts: asking is the safe side.
export function raisesCap(caps: Caps | undefined, configured: Caps): boolean {
	const set = setCaps(caps);
	return capList.some(({ key }) => {
		const n = set[key];
		const was = configured[key];
		return n !== undefined && (was === undefined || (was > 0 && n > was));
	});
}

// capValue is the cap a run takes, as the settings screen shows it.
export function capValue(c: Cap, caps: Caps, configured: Caps): string {
	const n = caps[c.key];
	if (n) return c.show(n);
	const was = configured[c.key];
	if (was === undefined) return "as configured";
	return was > 0 ? `${c.show(was)} (configured)` : "no cap";
}
