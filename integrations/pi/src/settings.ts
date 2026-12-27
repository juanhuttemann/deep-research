// The run settings, as `drsh settings` prints them: ui.Settings in
// internal/ui/settings.go, the list the terminal and the serve page draw
// from. Nothing here knows a key, a tier, a count or what instant implies;
// a setting added there shows up in Pi as a tool parameter, a /research
// flag and a row on the settings screen without a change to this package.

import { capList, readCap, type Caps } from "./caps.ts";

export interface SettingOption {
	value: string;
	label: string;
	note?: string;
	implies?: Record<string, string>;
	arg?: string;
}

export interface Setting {
	key: string;
	label: string;
	help: string;
	value: string;
	default: string;
	choices: SettingOption[];
	start: boolean;
	review: boolean;
	count?: boolean;
	max?: number;
	// min is the least a count takes: absent (0, auto) for most, 1 for one
	// with no auto, such as concurrency.
	min?: number;
	// excludes names the setting a positive value of this one puts at 0
	// (auto): words and pages are one length asked two ways, and drsh
	// refuses both.
	excludes?: string;
	flag: string;
}

// excludedBy is what choosing v for s sets on another setting
// (Setting.excludes): a length in pages puts words at auto, and words pages.
export function excludedBy(s: Setting, v: string): Record<string, string> {
	return s.excludes && /^\d+$/.test(v) && Number(v) > 0 ? { [s.excludes]: "0" } : {};
}

export function parseSettings(json: string): Setting[] {
	const raw = JSON.parse(json) as { settings?: Setting[] };
	if (!Array.isArray(raw.settings) || raw.settings.length === 0) {
		throw new Error("drsh settings printed no settings");
	}
	return raw.settings;
}

// paramName is the tool parameter for a setting: keys like follow-ups become
// follow_ups, the spelling every provider's function schema accepts.
export function paramName(key: string): string {
	return key.replaceAll("-", "_");
}

// accepts reports whether v is a value the setting takes: one of its
// choices, or for a count any whole number from min (0 when absent) to max
// (0 for no bound), as Setting.accepts does in Go.
export function accepts(s: Setting, v: string): boolean {
	if (s.choices.some((o) => o.value === v)) {
		return true;
	}
	if (!s.count || !/^\d+$/.test(v)) {
		return false;
	}
	const n = Number(v);
	return n >= (s.min ?? 0) && (!s.max || n <= s.max);
}

// settingArg is the command-line argument that sets s to v: the option's own
// arg, or for a count not among the choices, --flag=N.
export function settingArg(s: Setting, v: string): string {
	const o = s.choices.find((c) => c.value === v);
	if (o?.arg) {
		return o.arg;
	}
	if (!accepts(s, v)) {
		throw new Error(`${s.label}: ${refusal(s, v, JSON.stringify(v), s.choices.map((c) => c.value))}`);
	}
	return `--${s.flag}=${v}`;
}

// refusal is why s does not take v, after the "<name>: " each caller puts
// first; shown is v as the caller quotes it. A count is refused for its
// range, not its choices, which are only the common values: drsh's own
// wording (ui.Setting.countError), without its concurrency hint, since
// nothing here knows a key.
function refusal(s: Setting, v: string, shown: string, choices: string[]): string {
	if (!s.count) {
		return `${shown} is not one of ${choices.join(", ")}`;
	}
	if (!/^-?\d+$/.test(v)) {
		return `${JSON.stringify(v)} is not a whole number`;
	}
	const least = s.min ?? 0;
	if (!s.max) {
		return `must be at least ${least}`;
	}
	return least === s.max ? `must be ${least}` : `must be between ${least} and ${s.max}`;
}

// valueLabel is a value as the settings screen shows it: auto for a count's
// 0, the option's label otherwise.
export function valueLabel(s: Setting, v: string): string {
	return s.choices.find((o) => o.value === v)?.label ?? v;
}

// step is the choice next to v, forward (1) or back (-1), wrapping round
// from the last to the first. A count at a number not among its choices
// (topics 5 from a flag, with no 5 offered) steps to the nearest choice on
// that side.
export function step(s: Setting, v: string, dir: 1 | -1): string {
	const values = s.choices.map((o) => o.value);
	const i = values.indexOf(v);
	if (i >= 0) {
		return values[(i + dir + values.length) % values.length];
	}
	const n = Number(v);
	const side = dir > 0 ? values.find((c) => Number(c) > n) : values.findLast((c) => Number(c) < n);
	return side ?? (dir > 0 ? values[0] : values[values.length - 1]);
}

// implied is what the chosen values imply for the other settings, by key:
// what instant holds at its least.
export function implied(settings: Setting[], values: Record<string, string>): Record<string, string> {
	const out: Record<string, string> = {};
	for (const s of settings) {
		const o = s.choices.find((c) => c.value === (values[s.key] ?? s.value));
		Object.assign(out, o?.implies ?? {});
	}
	return out;
}

// effective is each setting's value for a run: implied over chosen over the
// configured default.
export function effective(settings: Setting[], values: Record<string, string>): Record<string, string> {
	const out: Record<string, string> = {};
	for (const s of settings) {
		out[s.key] = values[s.key] ?? s.value;
	}
	// A length chosen (pages: 10) puts the other's configured value at auto,
	// as drsh does with the one flag given; both chosen stay as they are,
	// and drsh refuses the pair.
	for (const s of settings) {
		const v = values[s.key];
		if (v === undefined) continue;
		for (const [k, x] of Object.entries(excludedBy(s, v))) {
			if (values[k] === undefined) out[k] = x;
		}
	}
	return { ...out, ...implied(settings, values) };
}

// fromParams reads the settings out of a tool call's parameters, as strings:
// a count arrives as a number.
// toParams is fromParams undone: values as deep_research's parameters,
// counts as numbers, for a call the agent is asked to make.
export function toParams(settings: Setting[], values: Record<string, string>): Record<string, string | number> {
	const out: Record<string, string | number> = {};
	for (const s of settings) {
		const v = values[s.key];
		if (v !== undefined) out[paramName(s.key)] = s.count && /^\d+$/.test(v) ? Number(v) : v;
	}
	return out;
}

export function fromParams(settings: Setting[], params: Record<string, unknown>): Record<string, string> {
	const out: Record<string, string> = {};
	for (const s of settings) {
		const v = params[paramName(s.key)];
		if (v === undefined || v === null || v === "") {
			continue;
		}
		const str = String(v);
		if (!accepts(s, str)) {
			throw new Error(`${paramName(s.key)}: ${refusal(s, str, JSON.stringify(v), s.choices.map((c) => c.value))}`);
		}
		out[s.key] = str;
	}
	checkImages(settings,out);
	return out;
}

// describe is a setting's parameter description: its help, then each choice
// with its note, so instant's "not fact-checked" reaches the model. unset is
// what leaving it out means: the configured default, but for a reshape.
export function describe(s: Setting, unset = `Default here: ${s.value}.`): string {
	const choices = s.choices
		.map((o) => {
			const label = o.label !== o.value ? ` (${o.label})` : "";
			return `${o.value}${label}${o.note ? `: ${o.note}` : ""}`;
		})
		.join("; ");
	const least = s.min ?? 0;
	const range = s.count
		? ` Any whole number from ${least}${s.max ? ` to ${s.max}` : ""}${least === 0 ? "; 0 is auto" : ""}.`
		: "";
	return `${s.help} Choices: ${choices}.${range} ${unset}`;
}

export interface CommandArgs {
	values: Record<string, string>;
	domains: string[];
	revisit: string[];
	caps: Caps;
	question: string;
}

// parseCommandArgs reads `/research --topics 3 --follow-ups off --domains a,b
// --max-tokens 40000 question words`. A flag is a setting key or its CLI
// flag, the sites, pages to revisit or a spending cap; the rest is the question.
export function parseCommandArgs(settings: Setting[], input: string): CommandArgs {
	const words = input.trim().split(/\s+/).filter(Boolean);
	const out: CommandArgs = { values: {}, domains: [], revisit: [], caps: {}, question: "" };
	const rest: string[] = [];
	for (let i = 0; i < words.length; i++) {
		const w = words[i];
		if (!w.startsWith("--") || rest.length > 0) {
			rest.push(w);
			continue;
		}
		// Split at the first "=" only: a value may hold one.
		const eq = w.indexOf("=");
		const name = eq < 0 ? w.slice(2) : w.slice(2, eq);
		let v: string | undefined = eq < 0 ? undefined : w.slice(eq + 1);
		const byFlag = settings.find((x) => x.flag === name && x.key !== name);
		if (byFlag) {
			out.values[byFlag.key] = flagValue(byFlag, v, words[i + 1]);
			continue;
		}
		if (v === undefined) {
			v = words[++i];
			if (v === undefined) {
				throw new Error(`--${name} needs a value`);
			}
		}
		if (name === "revisit") {
			const ids = v.split(",");
			if (ids.some((id) => !id || id.startsWith("--"))) {
				throw new Error("--revisit needs a page ID or a comma-separated list of IDs");
			}
			out.revisit.push(...ids);
			continue;
		}
		if (name === "domains") {
			out.domains.push(...v.split(",").map((d) => d.trim()).filter(Boolean));
			continue;
		}
		const cap = capList.find((c) => c.flag === name);
		if (cap) {
			try {
				out.caps[cap.key] = readCap(cap, v);
			} catch (err) {
				throw new Error(`--${name}: ${(err as Error).message}`);
			}
			continue;
		}
		const s = settings.find((x) => x.key === name || x.flag === name);
		if (!s) {
			throw new Error(`unknown option --${name}; the options are ${settings.map((x) => `--${x.key}`).join(", ")}, --domains, --revisit, ${capList.map((c) => `--${c.flag}`).join(", ")}`);
		}
		const value = s.choices.find((o) => o.label === v && o.value !== v)?.value ?? v;
		if (!accepts(s, value)) {
			throw new Error(`--${name}: ${refusal(s, v, JSON.stringify(v), s.choices.map((c) => c.label))}`);
		}
		out.values[s.key] = value;
	}
	out.question = rest.join(" ");
	checkImages(settings,out.values);
	return out;
}

// flagValue is the value a setting named by its CLI flag (--no-follow-ups,
// where the setting is follow-ups) takes: the flag means what it means to
// drsh, so --no-follow-ups=true is follow-ups off, and alone, like any bool
// flag, it takes no value. The setting's own on and off after it read the
// other way round from what they say, so they are refused, not guessed at.
function flagValue(s: Setting, v: string | undefined, next: string | undefined): string {
	const own = `use --${s.key} ${s.choices.map((c) => c.label).join("|")}`;
	if (v === undefined && next !== undefined && s.choices.some((c) => c.label === next || c.value === next)) {
		throw new Error(`--${s.flag} takes no value; ${own}`);
	}
	const b = v === undefined ? "true" : parseBool(v);
	const o = b === undefined ? undefined : s.choices.find((c) => c.arg === `--${s.flag}=${b}`);
	if (!o) {
		throw new Error(`--${s.flag}: ${JSON.stringify(v)} is not true or false; ${own}`);
	}
	return o.value;
}

// parseBool reads a bool as drsh's flags do (Go's strconv.ParseBool).
export function parseBool(v: string): string | undefined {
	if (["1", "t", "T", "true", "TRUE", "True"].includes(v)) return "true";
	if (["0", "f", "F", "false", "FALSE", "False"].includes(v)) return "false";
	return undefined;
}

export interface Completion {
	value: string;
	label: string;
	description?: string;
}

// completions offers the option names, then a named option's choices. A run's
// sites and caps are offered too, unless forRun is false (a reshape).
export function completions(settings: Setting[], prefix: string, forRun = true): Completion[] {
	const words = prefix.split(/\s+/);
	const last = words[words.length - 1] ?? "";
	const before = words.slice(0, -1).join(" ");
	const head = before ? `${before} ` : "";
	const prev = words[words.length - 2] ?? "";
	if (prev.startsWith("--")) {
		// An ID or amount is typed: no choices, and no flag in its place.
		if (prev === "--revisit" || capList.some((c) => c.flag === prev.slice(2))) return [];
		// Named by its flag, a setting takes no value to complete: its choices
		// there would read inverted (see flagValue).
		const s = settings.find((x) => x.key === prev.slice(2));
		if (s) {
			return s.choices
				.filter((o) => o.label.startsWith(last))
				.map((o) => ({ value: `${head}${o.label} `, label: o.label, description: o.note }));
		}
	}
	if (last.startsWith("-") || last === "") {
		const opts = settings.map((s) => ({ value: `${head}--${s.key} `, label: `--${s.key}`, description: s.label }));
		if (forRun) opts.push({ value: `${head}--domains `, label: "--domains", description: "research only these sites (comma-separated)" });
		if (forRun) opts.push({ value: `${head}--revisit `, label: "--revisit", description: "read saved pages again by session reference or capture ID (repeat or separate with commas)" });
		if (forRun) opts.push(...capList.map((c) => ({ value: `${head}--${c.flag} `, label: `--${c.flag}`, description: `${c.label}: ${c.want}` })));
		return opts.filter((o) => o.label.startsWith(last || "--"));
	}
	return [];
}

function checkImages(settings: Setting[], values: Record<string,string>): void {
 if(values.images === "on" && implied(settings,values).images === "off") throw new Error("instant runs are text-only: turn images off or select a checked depth");
}
