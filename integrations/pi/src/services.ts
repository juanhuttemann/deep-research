// The offer to set up local web search. `drsh doctor` says what search
// uses and whether it answers (it spends no model tokens); where search has
// nothing of its own, the user is asked, and accepted, the setup is handed
// to Pi's agent as the user's request, pointed at the guide. The setup is
// the agent's, not a script's: Docker and Podman setups (root, rootless,
// the containers and configs a machine already has) vary too much, and an
// agent reads what is there and adapts.

// guideURL is the guide the agent follows.
export const guideURL = "https://github.com/juanhuttemann/deep-research/blob/main/docs/services.md";

export const notNow = "Not now";
export const neverAgain = "Don't ask again";
export const accept = "Set up local search";

// Search sources, as `drsh settings` names them in search_source: where a
// run's searches go, read from drsh's configuration with no request.
export const configuredSearxng = "configured_searxng";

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

// sourceProblem is why search has nothing of its own, where the source says
// so without a query: search off, or the public instances. Those took a
// full doctor, its query walking public instances for up to 40s, to say
// what the configuration already did. A hosted engine is the user's own
// choice and a query would spend its credit; an invalid setting is not a
// SearXNG to set up (the run says what is wrong with it). A configured
// SearXNG may be stopped: that one is checked (probeSearch).
export function sourceProblem(source: string): string | undefined {
	if (source === "off") return "search is off, so the model names pages from memory";
	if (source === "public_searxng") return "it uses public SearXNG instances, which often refuse a run's searches";
	return undefined;
}

// searchProblem is why search has nothing of its own, read from drsh
// doctor's search line, or undefined where it has: a SearXNG or a hosted
// service (Exa, Tavily, with its key) that answered. No search line (a
// doctor that did not get that far) offers nothing.
export function searchProblem(doctor: string): string | undefined {
	const m = doctor.match(/^([✓✗!]) search[ \t]*(.*)$/m);
	if (!m) return undefined;
	const [, mark, detail] = m;
	if (mark === "✓" && detail.startsWith("off")) return "search is off, so the model names pages from memory";
	if (mark === "✓") return undefined;
	if (mark === "!" && /public instance/.test(detail)) return "it uses public SearXNG instances, which often refuse a run's searches";
	return `search does not work (${detail})`;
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
export function setupPrompt(drsh: string, then?: string): string {
	const lines = [
		`Set up local web search for deep-research on this machine, following ${guideURL}.`,
		"Search needs SearXNG: if one is already installed here, start and use it rather than installing another. If Firecrawl is installed, start it too, to read pages; don't install it.",
		`Point drsh (${drsh}) at it and check it with \`${drsh} doctor\`. Ask me before anything that needs sudo.`,
	];
	if (then) lines.push(then);
	return lines.join("\n");
}
