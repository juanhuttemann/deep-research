// The offer to set up local web search. `drsh doctor` says what search
// uses and whether it answers (it spends no model tokens); where search has
// nothing of its own, the user is asked, and accepted, the setup is handed
// to Pi's agent as the user's request, pointed at the guide. The setup is
// the agent's, not a script's: Docker and Podman setups (root, rootless,
// the containers and configs a machine already has) vary too much, and an
// agent reads what is there and adapts.

// guideURL is the guide the agent follows: the one for the drsh installed,
// whose commands and flags it describes, where that is a release; main for
// a build of the tree, or a drsh that did not say.
export function guideURL(version?: string): string {
	const ref = version && /^\d+\.\d+\.\d+$/.test(version) ? `v${version}` : "main";
	return `https://github.com/juanhuttemann/deep-research/blob/${ref}/docs/services.md`;
}

// parseVersion is the release out of `drsh --version` ("drsh version
// 0.42.0"), or undefined for a build of the tree ("dev", a git describe)
// or output that is not drsh's.
export function parseVersion(out: string): string | undefined {
	return out.match(/^drsh version v?(\d+\.\d+\.\d+)\s*$/m)?.[1];
}

// hasSearchOnly is whether that release has `doctor --only search`
// (0.42.0). No release is not taken to: a build of an older checkout
// prints no release either.
export function hasSearchOnly(version?: string): boolean {
	if (!version) return false;
	const [a, b] = version.split(".").map(Number);
	return a > 0 || b >= 42;
}

export const notNow = "Not now";
export const neverAgain = "Don't ask again";
export const accept = "Set up local search";
export const cancelRun = "Cancel the run";
export const runAnyway = "Run anyway";
export const changeEngine = "Change the search engine";

// Search sources, as `drsh settings` names them in search_source: where a
// run's searches go, read from drsh's configuration with no request.
export const configuredSearxng = "configured_searxng";
export const publicSearxng = "public_searxng";

// parseSearchSource is search_source out of `drsh settings`, or undefined
// from a drsh too old to print it (or output that is not its JSON).
export function parseSearchSource(json: string): string | undefined {
	try {
		const s = (JSON.parse(json) as { search_source?: unknown }).search_source;
		return typeof s === "string" ? s : undefined;
	} catch {
		return undefined;
	}
}

// parseSearchFallback is search_fallback out of `drsh settings`: the engines
// drsh asks when the first fails, none from a drsh too old to have it.
export function parseSearchFallback(json: string): string[] {
	try {
		const f = (JSON.parse(json) as { search_fallback?: unknown }).search_fallback;
		return Array.isArray(f) ? f.filter((n): n is string => typeof n === "string") : [];
	} catch {
		return [];
	}
}

// hasHosted is whether one of the engines is a hosted one. It answers with the
// user's own key, so there is nothing to set up, and a check would spend its
// credit before every run.
export function hasHosted(engines: string[]): boolean {
	return engines.some((e) => ["exa", "tavily", "brave"].includes(e));
}

// sourceProblem is why search has nothing of its own, where the source says
// so without a query: search off, or the public instances. Those took a
// full doctor, its query walking public instances for up to 40s, to say
// what the configuration already did. A hosted engine is the user's own
// choice and a query would spend its credit; an invalid setting is not a
// SearXNG to set up (the run says what is wrong with it). A configured
// SearXNG may be stopped: that one is checked (probeSearch). A degoog
// (configured_degoog) or an OpenSERP (configured_openserp) may be too, but the offer sets up a SearXNG, which would
// replace the engine the user chose: the run says what is wrong with it.
export function sourceProblem(source: string): string | undefined {
	if (source === "off") return "search is off, so the model names pages from memory";
	if (source === publicSearxng) return "it uses public SearXNG instances, which often refuse a run's searches";
	return undefined;
}

// refusedEngines are the upstream engines refusing a SearXNG, with their
// reasons, read from drsh doctor's search line, or undefined where that is
// not what failed. The line does not say whose SearXNG it is: a lone public
// instance's reads the same, so ask only where the source is
// configuredSearxng. That one is running, and setting one up is no answer. The status before it does not tell: a CAPTCHA alone is
// "unavailable", as other failures are. drsh has worded one SearXNG's line
// this way since before `doctor --only search`; for several ("their engines")
// an older drsh gives only counts, which stay a search that does not work.
export function refusedEngines(doctor: string): string | undefined {
	return doctor.match(/^✗ search[ \t].*\b(?:its|their) engines did not answer: (.+?)[ \t\r]*$/m)?.[1];
}

const refusedText = (engines: string) => `Your SearXNG is running, but its search engines are refusing it right now: ${engines}.`;

// refusedQuestion is asked before a run while they refuse. Cancelling goes
// first: Enter alone starts nothing.
export function refusedQuestion(engines: string): { title: string; options: string[] } {
	const lines = [refusedText(engines), "A run now would have little or no web search. Waiting a few minutes may help."];
	return { title: lines.join("\n"), options: [cancelRun, runAnyway, changeEngine] };
}

// refusedNotice is /research-doctor's word on it, where there is no run to
// ask about. The next step is said here too: a drsh up to 0.72.0 prints none.
export function refusedNotice(engines: string): string {
	return `${refusedText(engines)}\nWait a few minutes and try again, enable more engines in SearXNG's settings.yml, or choose another engine: drsh setup search`;
}

// ownEngineLine is a search line about a degoog or an OpenSERP, by where drsh's messages name
// the service: after the status, or as the setting that is wrong. The word
// anywhere in the line is not enough: a SearXNG's address can hold it
// (http://degoog:4444).
const ownEngineLine = /^(?:[a-z -]+: )?(?:cannot reach (?:degoog|OpenSERP) at |(?:degoog|OpenSERP) (?:at|request) |(?:create|decode) (?:degoog|OpenSERP) |search_engine (?:degoog|openserp):|(?:degoog|openserp)_url:)/;

// searchProblem is why search has nothing of its own, read from drsh
// doctor's search line, or undefined where it has: a SearXNG or a hosted
// service (Exa, Tavily, Brave, with its key) that answered. No search line (a
// doctor that did not get that far) offers nothing, nor does a degoog
// or an OpenSERP that failed (see sourceProblem): the line names it, with its own fix.
export function searchProblem(doctor: string): string | undefined {
	const m = doctor.match(/^([✓✗!]) search[ \t]*(.*)$/m);
	if (!m) return undefined;
	const [, mark, detail] = m;
	// search_fallback has another engine to ask while this one fails.
	if (mark === "!" && /; a run searches with [a-z]+ instead$/.test(detail.trimEnd())) return undefined;
	if (mark === "✓" && detail.startsWith("off")) return "search is off, so the model names pages from memory";
	if (mark === "✓") return undefined;
	// Public instances that answered now, with an engine of the user's own for
	// when they refuse. Only below the search line: a model_fallback entry has
	// a fallback line too, above it.
	if (mark === "!" && /^✓ fallback\b/m.test(doctor.slice(m.index))) return undefined;
	if (mark === "!" && /public instance/.test(detail)) return "it uses public SearXNG instances, which often refuse a run's searches";
	if (ownEngineLine.test(detail)) return undefined;
	// The whole line: its mark tells whose addresses are on it.
	return `search does not work (${withoutURLSecrets(m[0]).replace(/^. search[ \t]*/, "")})`;
}

// offerText is the question. "Not now" goes first, as the install's does:
// Enter alone sets nothing going.
export function offerText(problem: string): { title: string; options: string[] } {
	const lines = [
		`Web search has nothing of its own here: ${problem}.`,
		"The agent can set up a local SearXNG in Docker or Podman (or start the one you have), following deep-research's guide.",
	];
	return { title: lines.join("\n"), options: [notNow, accept, neverAgain] };
}

// setupPrompt is the request handed to the agent once the user accepted.
// drsh is the binary Pi runs, which need not be the drsh on PATH. then is
// what comes after (the research the offer held up), if anything.
//
// The check is search's alone. A full `drsh doctor` failed on drsh's own
// model key, which a run from Pi does not use (the extension hands drsh
// Pi's model for each run), and an agent went looking for one: it printed
// Pi's auth.json into the conversation and copied the key into drsh's
// .env. piModel is whether runs here are on Pi's model; with drsh's own
// (/research-model) its key is the user's to set, not the agent's.
//
// The setup command and the Docker line are here, not only in the guide: a
// pinned guide from an older release puts the command after Firecrawl and
// lacks the line, and an agent took a socket refused for a group added
// after login for Docker needing sudo.
export function setupPrompt(drsh: string, o: { version?: string; searchOnly: boolean; piModel: boolean }, then?: string): string {
	const check = o.searchOnly
		? `check it with \`${drsh} doctor --only search\``
		: `check it with \`${drsh} doctor\`, whose search line is the one this setup is for`;
	const lines = [
		`Set up local web search for deep-research on this machine, following ${guideURL(o.version)}.`,
		"Search needs SearXNG: if one is already installed here, start and use it rather than installing another. If Firecrawl is installed, start it too, to read pages; don't install it.",
		`Point drsh (${drsh}) at it with \`${drsh} setup search --engine searxng --url <its address>\`, then ${check}: it must print \`✓ search\` with that SearXNG's address.`,
		...(o.piModel ? ["Runs here use Pi's model, which the extension hands drsh for each run: drsh needs no API key or model of its own, so leave its model settings alone."] : []),
		"Do not read, print or copy credentials (Pi's auth.json, API keys in the environment or in config files).",
		"If Docker refuses its socket (permission denied) and the socket's group is docker, compare `getent group docker` with `id -nG` before asking for sudo: membership added since this session started works through `sg docker -c '…'` without sudo.",
		"Ask me before anything that needs sudo. This shell cannot type a sudo password, so for such a step give me the one command to run.",
	];
	if (then) lines.push(then);
	return lines.join("\n");
}

// withoutURLSecrets is text with what a URL in it can carry of a credential
// taken out: the userinfo, the query, and a path segment that reads as a
// key, the parts drsh's own SafeEndpoint redacts. Host, port and the rest of
// the message stay, as they are what the answer needs. A drsh up to 0.92.0
// prints a SearXNG's or Firecrawl's address as configured, its password
// included, and the drsh installed may be any release, so it is done here.
export function withoutURLSecrets(text: string): string {
	return (
		withoutServicePaths(
			// An address Go could not parse: what is wrong with it can quote a
			// piece of the password (invalid port ":pa…"), so all of it goes.
			text.replace(/parse "(?:[^"\\\n]|\\.)*".*/g, "the address is not a valid URL"),
		)
			// A password with a raw /, ?, # or space in it. A port is not one.
			.replace(/(:\/\/)[^\s"/@:]*:(?!\s|\d+(?:[\s/?#),"]|$))[^"\n@]*@/gm, "$1")
			.replace(/(:\/\/)[^\s"/?#]*@/g, "$1")
			// user:password@host, configured with no scheme.
			.replace(/(^|[\s"(])[^\s"/@:]+:[^\s"@]+@(?=[\w[])/gm, "$1")
			.replace(/([a-z][a-z\d+.-]*:\/\/[^\s"?#]*)[?#][^\s"]*/gi, "$1?redacted")
			.replace(/([a-z][a-z\d+.-]*:\/\/[^\s"/?]*)(\/[^\s"?]*)/gi, (_m, origin: string, path: string) => origin + path.replace(/[^/),:;]+/g, (s) => (keyLike(s) ? "redacted" : s)))
	);
}

// badAddress is drsh's own word for an address whose credentials cannot be
// told apart.
const badAddress = "[invalid endpoint URL]";

// withoutServicePaths leaves only the host and port of the addresses on the
// doctor's search, fallback and scraper lines, down to the next check or the
// arrow of their own fix: a gateway's key in the path can look like anything.
// The other lines, the model's and the guides' links, keep theirs, as do the
// fallback lines between the model's and search's: those are model_fallback's.
function withoutServicePaths(text: string): string {
	let service = false;
	let model = false;
	let paths: string[] = [];
	return text
		.split("\n")
		.map((line) => {
			if (/^[✓✗!] /.test(line)) {
				if (/^. model\b/.test(line)) model = true;
				else if (/^. search\b/.test(line)) model = false;
				service = /^. (search|scraper)\b/.test(line) || (!model && /^. fallback\b/.test(line));
				paths = [];
			} else if (/^\s*→/.test(line)) service = false;
			return service ? withoutPaths(line, paths) : line;
		})
		.join("\n");
}

// withoutPaths reads an address by its place on the line, not by its looks:
// firecrawl/key and localhost?key=… are configured too, and drsh prints them
// as they are. paths gets the path of each, which a server's answer repeats,
// on this line or a later one of the same check.
function withoutPaths(line: string, paths: string[]): string {
	const named = (_m: string, before: string, address: string) => {
		const path = address.replace(/^[a-z][a-z\d+.-]*:\/\//i, "").match(/^[^/?#]*(\/[^?#]*[^/?#])/)?.[1];
		if (path) paths.push(path);
		return before + hostOf(address);
	};
	line = line
		// What Go says of an address it cannot use quotes pieces of it.
		.replace(/(unsupported protocol scheme) "[^"]*"/g, "$1")
		.replace(/\blookup \S+?(?= on |: )/g, "lookup")
		.replace(/^(. scraper\s+)(.+?)(?=: | scraped a page)/, named)
		.replace(/^(. (?:search|fallback)\s+(?:[a-z]+ (?=[a-z-]+: ))?(?:(?:unreachable|unavailable|challenge|blocked|rate-limited|unauthorized|quota): )?)(?!cannot reach |(?:SearXNG|degoog|OpenSERP) at )(.+?)(?=: | answered \()/, named)
		.replace(/(\b(?:SearXNG|degoog|OpenSERP) at )(.+?)(?=: | \(| answered \()/g, named)
		.replace(/\b((?:Get|Post) ")((?:[^"\\]|\\.)*)/g, (_m, before: string, address: string) => before + hostOf(address));
	for (const path of paths) line = line.replaceAll(path, "/redacted");
	return (
		line
			// An address in a server's own answer.
			.replace(/([a-z][a-z\d+.-]*:\/\/[^\s"/?#,]*)\/[^\s"?#]*?(?=[:,;)]*(?:[\s"?#]|$)|,[a-z][a-z\d+.-]*:\/\/)/gi, "$1")
			// Its 404, which repeats the path asked for.
			.replace(/\b(GET|POST) \/[^\s"'<]*/g, "$1 /redacted")
			.replace(/(^|[\s"'(>])\/[^\s"'<>]+?\/(search|v2\/scrape)\b[^\s"'<]*/g, "$1/redacted/$2")
	);
}

// hostOf is an address, or a list of them, down to its scheme, host and port.
// Text with nothing after a host is left as it is.
function hostOf(address: string): string {
	return address
		.split(/,(?=[a-z][a-z\d+.-]*:\/\/)/i)
		.map((one) => {
			const scheme = one.match(/^[a-z][a-z\d+.-]*:\/\//i)?.[0] ?? "";
			const rest = one.slice(scheme.length);
			const end = rest.search(/[/?#]/);
			const head = end < 0 ? rest : rest.slice(0, end);
			if (end >= 0 && rest.slice(end).includes("@")) {
				// A password with a raw /, ? or # in it (user:pa/ss@host), unless
				// what comes before that can be a host and port of its own.
				if (!/^[^@:]*:(?!\d*$)[^@]*$/.test(head)) return badAddress;
				return scheme + rest.slice(rest.lastIndexOf("@") + 1).replace(/[/?#].*$/, "");
			}
			return scheme + head.slice(head.lastIndexOf("@") + 1);
		})
		.join(",");
}

// keyLike is drsh's own reading of a path segment as a key: a known prefix,
// or a long run of letters and digits mixed.
function keyLike(s: string): boolean {
	return /^(sk|key)-/.test(s) || (s.length >= 20 && /\p{L}/u.test(s) && /\d/.test(s));
}

// doctorText is research_doctor's answer: what the check found, then where
// the agent goes on from there, so it need not dig for the rest.
//
// The pdf line opens with "liteparse" only where liteparse_path is set; up to
// drsh 0.71.0 there was no pdf line without it. Asked whether LiteParse was
// set up, the agent got no answer from either, so that is said, once the
// doctor got as far as the readers (its scraper line). Whether PDFs are read
// without it is the doctor's to say: with a broken scraper they are not.
//
// The answer goes to the model, so no address in it keeps its credentials.
export function doctorText(report: string, version?: string): string {
	const parts = [withoutURLSecrets(report)];
	if (/^[✓✗!] scraper\b/m.test(report) && !/^[✓✗!] pdf[ \t]+liteparse\b/m.test(report)) {
		parts.push("LiteParse is not set up (liteparse_path is unset). That is optional, not a fault.");
	}
	parts.push(
		`Guide for this drsh, to set up search, page reading or PDFs with LiteParse: ${guideURL(version)}`,
		"Answer from the above and the guide. Do not inspect the drsh binary or source, or read or print credentials (auth.json, .env, keys in config files).",
	);
	return parts.join("\n\n");
}
