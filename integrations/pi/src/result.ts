// What a finished run tells the model and the view: a digest of the .json
// artifact (skills/deep-research/references/result-json.md) and the rules
// for reporting it, which the skill's section 4 states for an agent driving
// drsh by hand.

export interface Unconfirmed {
	id: string;
	claim: string;
	status: string;
	reason?: string;
	checkerInsufficient?: boolean;
}

export interface Blocked {
	kind: "recommendation" | "conclusion";
	text: string;
	failed: string[];
}

// Figure is a computation the program ran over the claims' values: its
// result when every input passed the fact-check, or why it did not. omitted
// is why a result was left out of the report's Key figures: the approved
// answer was decided against what it rests on, so it is not a fact to state.
export interface Figure {
	id: string;
	label: string;
	value?: string;
	formula?: string;
	reason?: string;
	omitted?: string;
}

export interface Digest {
	question: string;
	// title is the report's headline, absent for a run with none (instant
	// and older runs): the question titles it then.
	title?: string;
	depth: string;
	confidence: string;
	// instant is a run that answers in one call with no fact-check at all.
	instant: boolean;
	// factChecked is false for an instant run, and for any run that ended
	// before its fact-check did (a late phase failed: incomplete).
	factChecked: boolean;
	verdicts: Record<string, number>;
	// Older Pi transcript cards saved only the supported count.
	supported?: string[];
	unconfirmed: Unconfirmed[];
	blocked: Blocked[];
	figures: Figure[];
	gaps: string[];
	sources: number;
	// cited is how many sources the report body links to; undefined when it
	// links to none, which says nothing about what it cites.
	cited?: number;
	error?: string;
	// readers counts the pages read in full by what read them, most first,
	// "" for those with no recorded reader; absent when none has one (older
	// runs). snippets are the sources kept as search snippets.
	readers?: [string, number][];
	snippets?: number;
	// revisits are the pages chosen from earlier runs that the run read
	// again, with how each went (drsh 0.44's revisits).
	revisits: Revisited[];
	// oneCluster are the approved statements whose sources are all one
	// site's or owner's; absent for a run that saved no source_clusters.
	oneCluster?: OneCluster[];
	// pdf is the PDF's length in drsh's words ("8 pages, about 10 asked"),
	// absent for a run that saved no page count.
	pdf?: string;
	// tokens and cost are what drsh counted for the run; cost is absent when
	// it knows no price for the model.
	tokens?: number;
	cost?: number;
	images?: { approved?: { file: string; caption: string; artist: string; license: string }[]; reason?: string; planned?: number };
}

export interface OneCluster {
	id: string;
	kind: "recommendation" | "conclusion";
	text: string;
	cluster: string;
}

// Revisited is one page a run read again: its outcome, and for one read,
// how its text compares with what the earlier run saved.
export interface Revisited {
	url: string;
	read_url?: string;
	outcome: string;
	code?: string;
	text?: string;
	text_reason?: string;
	// reader read the page now, saved_reader the text the earlier run saved;
	// absent when not recorded.
	reader?: string;
	saved_reader?: string;
	// cited_reader is the page's reader from its citation, for a run whose
	// drsh recorded neither here.
	cited_reader?: string;
}

// Citation is one source: status "ok" was read in full, "degraded" kept its
// search snippet; reader is what read it.
interface Citation {
	url?: string;
	cited?: boolean;
	status?: string;
	reader?: string;
}

interface RunJSON {
	revisits?: Revisited[];
	question?: string;
	title?: string;
	depth?: string;
	confidence?: string;
	tokens?: number;
	// cost_usd is the run's estimated cost, absent when drsh knows no price
	// for the model.
	cost_usd?: number;
	error?: string;
	analysis?: {
		claims?: { id: string; claim: string; status?: string; note?: string; computed?: string; qualifier?: string }[];
		computations?: { id: string; label?: string; result?: string; unit?: string; formula?: string; valid?: boolean; reason?: string; omitted?: string }[];
		recommendations?: Rec[];
		conclusions?: Rec[];
		gaps?: string[] | null;
	};
	fact_check?: {
		verdicts?: Verdict[] | null;
	} | null;
	// passages are the verdicts' quotes, each with whether drsh found it in
	// the page it cites; verdict indexes fact_check.verdicts.
	passages?: { verdict: number; located?: boolean }[] | null;
	citations?: Citation[];
	// pdf_pages is the .pdf's page count, report_spec.pages the target it
	// was written to, report_cut_off a report the provider cut off.
	pdf_pages?: number;
	report_spec?: { pages?: number };
	images?: Digest["images"];
	report_cut_off?: boolean;
	source_clusters?: { units?: { id: string; count: number; clusters: string[] }[] | null } | null;
}

interface Verdict {
	id: string;
	claim?: string;
	status: string;
	reason?: string;
	evidence?: unknown[] | null;
}

interface Rec {
	choose?: string;
	when?: string;
	statement?: string;
	blocked?: string;
	failed?: string[];
	revises?: string;
}

// pdfNote is the PDF's length as drsh says it (PDFPagesNote,
// internal/ui/pages.go), with the known reasons a report misses its
// target; undefined for a run with no count.
function pdfNote(j: RunJSON): string | undefined {
	const n = j.pdf_pages;
	if (!n) return undefined;
	const asked = j.report_spec?.pages;
	return `${n} ${n === 1 ? "page" : "pages"}${asked ? `, about ${asked} asked` : ""}${j.report_cut_off ? " · the report was cut off at the model's output limit" : ""}${imagePagesNote(n, asked, j.images)}`;
}

// imagePagesNote is how the run's images moved its PDF off the page target
// (imagePagesNote, internal/ui/pages.go), "" when they did not. planned is
// how many the target kept room for, absent in older runs.
function imagePagesNote(pages: number, asked: number | undefined, images: Digest["images"]): string {
	if (!asked || !images) return "";
	const used = images.approved?.length ?? 0;
	const planned = images.planned ?? 0;
	if (pages > asked && used > 0) return " · images take part of the pages asked";
	if (pages < asked && used < planned) return ` · room was kept for ${planned} ${planned === 1 ? "image" : "images"}, ${used} used`;
	return "";
}

function recText(r: Rec): string {
	if (r.statement) return r.statement;
	return [r.choose, r.when && `when ${r.when}`].filter(Boolean).join(" ");
}

// decidedProse is a verdict on a claim the checker split out of prose, held
// to drsh's quote check (proseEntries, internal/ui/decision.go): no claim of
// the analysis carries the outcome, and the verdict keeps the checker's own
// status, so one drsh had turned down was counted as supported. A run that
// saved no lookup for a quote does not show it was found.
function decidedProse(v: Verdict, lookups: { located?: boolean }[]): Unconfirmed {
	const out = { id: v.id, claim: v.claim ?? "", status: v.status, reason: v.reason, checkerInsufficient: v.status === "insufficient" || undefined };
	if (v.status !== "supported") return out;
	const quotes = v.evidence?.length ?? 0;
	const missing = !quotes || lookups.some((p) => !p.located);
	if (!missing && lookups.length >= quotes) return out;
	const why = missing ? "quote_not_located" : "the run saved no check of its quotes";
	return { ...out, status: "insufficient", reason: v.reason ? `${why}: ${v.reason}` : why };
}

// decided is each claim as the run concluded it: the claim's own status,
// which drsh sets after the fact-check, its governance included (a quote the
// checker gave that is not in the page makes a supported verdict
// insufficient; a computed claim is decided by the program). The verdicts
// are the checker's answers before that: counted, they called claims drsh
// had made insufficient supported, beside the conclusions they had failed. A claim with no status (an older run) takes its verdict's.
// An analysis with no claims is counted by its prose verdicts (decidedProse).
function decided(j: RunJSON): Unconfirmed[] {
	const verdicts = j.fact_check?.verdicts ?? [];
	const byId = new Map(verdicts.map((v) => [v.id, v]));
	const claims = j.analysis?.claims ?? [];
	if (!claims.length) {
		const passages = j.passages ?? [];
		return verdicts.map((v, i) => decidedProse(v, passages.filter((p) => p.verdict === i)));
	}
	const out: Unconfirmed[] = [];
	for (const c of claims) {
		const v = byId.get(c.id);
		const status = c.status || v?.status;
		if (!status) continue;
		const reason = c.note || v?.reason;
		// A computed or overridden claim can be insufficient for a different
		// reason. Attribute it to the checker only when its verdict survived.
		const checkerInsufficient = status === "insufficient" && v?.status === status && (!c.note || c.note === v.reason);
		out.push({ id: c.id, claim: c.claim || v?.claim || "", status, reason, checkerInsufficient: checkerInsufficient || undefined });
	}
	return out;
}

function answerUnits(j: RunJSON) {
	return [
		...(j.analysis?.recommendations ?? []).map((r, i) => ({ id: `r${i + 1}`, kind: "recommendation" as const, r })),
		...(j.analysis?.conclusions ?? []).map((r, i) => ({ id: `k${i + 1}`, kind: "conclusion" as const, r })),
	];
}

// oneCluster picks the approved statements drsh counted one cluster for.
function oneCluster(j: RunJSON): OneCluster[] | undefined {
	const counts = j.source_clusters?.units;
	if (!Array.isArray(counts)) return undefined;
	return answerUnits(j).flatMap(({ id, kind, r }) => {
		const n = counts.find((c) => c?.id === id);
		const cluster = n?.count === 1 ? n.clusters?.[0] : undefined;
		return cluster && !r.blocked ? [{ id, kind, text: recText(r), cluster }] : [];
	});
}

// notEstablished is what the run's answer names as not established, as
// drsh's notEstablishedUnits picks it. The repair pass revises a blocked unit
// and an approved revision replaces it in the answer, but the original stays
// in the .json, blocked: listing every blocked unit showed the card and the
// agent drafts the report had already replaced. So does a revision blocked
// for repeating an approved unit ("duplicate of approved k1"): the report
// says it there. Any other revision that was blocked too is not named; its
// original stands for it. Units are numbered by
// position, r1… then k1…, as drsh numbers them.
function notEstablished(j: RunJSON): Blocked[] {
	const units = answerUnits(j);
	const replaced = new Set(units.filter((u) => u.r.revises && (!u.r.blocked || u.r.blocked.startsWith("duplicate of approved "))).map((u) => u.r.revises));
	return units
		.filter((u) => u.r.blocked && !u.r.revises && !replaced.has(u.id))
		.map((u) => ({ kind: u.kind, text: recText(u.r), failed: u.r.failed ?? [] }));
}

const statusOrder = ["supported", "partial", "disputed", "contradicted", "insufficient", "unsourced"];

// citedCount is how many sources the report body links to, or undefined
// when it links to none. drsh marks a source cited when the body contains
// its URL, so a report written with no links marks every source uncited:
// drsh's own export then lists them all rather than say none was cited
// (citedOnly in internal/ui/export.go), and the card said "0 cited" beside
// a report that cited its one source in its list.
function citedCount(citations: { cited?: boolean }[]): number | undefined {
	const n = citations.filter((c) => c.cited).length;
	return n === 0 ? undefined : n;
}

// readBy counts what read the run's pages. A page kept as a snippet is no
// reader's, and one never fetched is neither.
function readBy(citations: Citation[]): Pick<Digest, "readers" | "snippets"> {
	if (!citations.some((c) => c.reader)) return {};
	const counts = new Map<string, number>();
	let snippets = 0;
	for (const c of citations) {
		if (c.status === "degraded") snippets++;
		else if (c.reader || c.status === "ok") counts.set(c.reader ?? "", (counts.get(c.reader ?? "") ?? 0) + 1);
	}
	// The unrecorded go last, whatever their count.
	const readers = [...counts].sort(([a, n], [b, m]) => Number(!a) - Number(!b) || m - n || a.localeCompare(b));
	return { readers, snippets };
}

// pageKey is a URL as drsh compares two (CanonicalURL, internal/tools): a
// citation can differ from the revisit's URL by a slash, a fragment or http for
// https (a port of its own keeps its scheme).
function pageKey(url: string): string {
	try {
		const u = new URL(url);
		u.hash = "";
		if (u.protocol === "http:" && !u.port) u.protocol = "https:";
		u.pathname = u.pathname.replace(/\/+$/, "");
		return u.href;
	} catch {
		return url;
	}
}

// revisited is the run's revisits, with the page's reader taken from its
// citation when the outcome has none (a drsh from before it recorded them).
function revisited(j: RunJSON): Revisited[] {
	const readers = new Map((j.citations ?? []).filter((c) => c.url && c.reader).map((c) => [pageKey(c.url!), c.reader!]));
	return (j.revisits ?? [])
		.filter((r) => typeof r?.url === "string" && typeof r?.outcome === "string")
		.map((r) => {
			const cited = r.outcome === "read" && !r.reader && !r.saved_reader ? readers.get(pageKey(r.read_url || r.url)) : undefined;
			return cited ? { ...r, cited_reader: cited } : r;
		});
}

export function digest(raw: unknown): Digest {
	const j = (raw ?? {}) as RunJSON;
	const all = decided(j);
	// In one order, supported first, so the count reads the same each run.
	const counts: Record<string, number> = {};
	const rank = (s: string) => (statusOrder.indexOf(s) + statusOrder.length + 1) % (statusOrder.length + 1);
	for (const c of [...all].sort((a, b) => rank(a.status) - rank(b.status))) {
		counts[c.status] = (counts[c.status] ?? 0) + 1;
	}
	const unconfirmed = all.filter((c) => c.status !== "supported");
	const figures = (j.analysis?.computations ?? []).map((m) =>
		m.valid
			? {
					id: m.id,
					label: m.label ?? "",
					value: [m.result, m.unit].filter(Boolean).join(" "),
					formula: m.formula,
					...(m.omitted ? { omitted: m.omitted } : {}),
				}
			: { id: m.id, label: m.label ?? "", reason: m.reason || "not computed" },
	);
	const blocked = notEstablished(j);
	const citations = j.citations ?? [];
	return {
		question: j.question ?? "",
		title: j.title || undefined,
		depth: j.depth ?? "",
		confidence: j.confidence ?? "",
		instant: j.depth === "instant",
		factChecked: j.depth !== "instant" && j.fact_check != null,
		verdicts: counts,
		supported: all.filter(c => c.status === "supported").map(c => c.claim || c.id),
		unconfirmed,
		blocked,
		figures,
		gaps: j.analysis?.gaps ?? [],
		sources: citations.length,
		cited: citedCount(citations),
		...readBy(citations),
		revisits: revisited(j),
		error: j.error || undefined,
		oneCluster: oneCluster(j),
		pdf: pdfNote(j),
		tokens: j.tokens || undefined,
		cost: j.cost_usd || undefined,
		...(j.images ? { images: j.images } : {}),
	};
}

export interface Outcome {
	status: string;
	detail?: string;
	model?: string;
	report?: string;
	reportPath?: string;
	jsonPath?: string;
	artifacts: string[];
	checkpoint?: string;
	digest?: Digest;
	// approved is how many pages the user approved revisiting, for a run
	// that ended before it saved how they went; undefined when not known
	// (a resumed run's are its checkpoint's).
	approved?: number;
	// reshaped is the .json of the finished run whose report was written
	// again: the findings are that run's, and only the report is new.
	reshaped?: string;
}

// maxReport bounds the report sent to the model; the whole of it is on disk.
export const maxReport = 60_000;

const followUps = "I can also answer follow-ups from this run's saved files, though those answers aren't fact-checked.";

// closingOffer is what the agent offers after a report, in the Pi user's
// terms: the command for another run, and follow-ups from the saved files,
// which are not checked. The other run is what this one was not: a checked
// one after an instant lookup, a broader one after a quick or standard run.
// It once offered a deep run as the one that "includes a fact-check step",
// after a standard run that had been fact-checked.
export function closingOffer(d?: Digest): string {
	if (d?.instant) {
		return `For a fact-checked answer, I can run a standard research (\`/research --mode standard\`); ${followUps}`;
	}
	if (d?.depth === "deep") {
		return `${followUps.replace(/^I can also/, "I can")} A new question is a new run (\`/research\`).`;
	}
	return `For a broader look, I can run a deep research (\`/research --mode deep\`), which plans more sub-topics and reads more pages; ${followUps}`;
}

function rules(o: Outcome): string[] {
	return [
		"Answer from this report and keep its citations.",
		"Say the confidence it gives.",
		"Say which claims the fact-check did not confirm, and do not present an unconfirmed claim or a blocked recommendation or conclusion as fact.",
		"A gap the run could not close was not found in the sources it retrieved, which is no proof it does not exist: say it is unknown, do not guess why, and check it directly when you have a source for it.",
		"State a figure only as the report or a COMPUTED line gives it; do no arithmetic of your own.",
		// Said to a Pi user, "a new deep_research" and "via research_ask"
		// name the agent's tools, which the user cannot call: a new run is
		// the /research command, and a follow-up is answered from the run's
		// files, which the agent can read. Told what not to say, the model
		// still offered "a fact-checked version", a check a run can end
		// without; given the sentence, it uses it.
		"Do not add facts the run did not establish.",
		// The paths share a long directory and name: listed in full, the
		// three of them took three wrapped lines of the answer.
		"Give the user the folder the run's files are in, once, then the file names (the .md report first), not each full path.",
		// Not for a reshape: the user asked for a file, not an answer.
		...(o.reshaped ? [] : [`End with this sentence, as written: "${closingOffer(o.digest)}"`]),
	];
}

// pdfLines is the PDF's length, for every run with a count, checked or not.
function pdfLines(d: Digest): string[] {
	return d.pdf ? [`PDF: ${d.pdf}. Short of the pages asked with no reason given, drsh does not know why: say the count, do not guess a cause.`] : [];
}

// readerLines says what read the run's pages: an agent asked whether a
// reader had been used wrote scripts against the .json to find out.
function readerLines(d: Digest): string[] {
	if (!d.readers?.length) return [];
	const by = d.readers.map(([reader, n]) => `${reader ? readerWords(reader) : "reader not recorded"} ${n}`).join(", ");
	return [`Pages read by: ${by}${d.snippets ? `; ${d.snippets} kept as search snippets` : ""}.`];
}

// readerWords is a reader's recorded name as drsh says it (readerWords,
// internal/ui/revisit.go).
function readerWords(reader: string): string {
	return reader.startsWith("direct/") ? `built-in page reader (${reader})` : reader;
}

function digestLines(d: Digest): string[] {
	if (d.instant) {
		return ["NOT FACT-CHECKED: this was an instant run, one search and one answer with no fact-check. Tell the user so.", ...readerLines(d), ...pdfLines(d)];
	}
	const out = [`Confidence: ${d.confidence || "not stated"}.`];
	if (d.factChecked) {
		const counts = Object.entries(d.verdicts).map(([k, n]) => `${n} ${k}`);
		out.push(`Claims, as the run concluded them after the fact-check: ${counts.length ? counts.join(", ") : "none were checked"}.`);
	} else {
		// A standard or deep run whose analysis or fact-check failed: it is
		// not an instant lookup, and what it did find is still worth saying.
		out.push(`NOT FACT-CHECKED: the run (${d.depth || "not instant"}) ended before its fact-check finished, so none of its claims were checked. Tell the user so.`);
	}
	for (const u of d.unconfirmed) {
		out.push(`- ${u.id} ${u.status}: ${u.claim}${u.reason ? ` (${u.reason})` : ""}`);
	}
	for (const b of d.blocked) {
		out.push(`- BLOCKED ${b.kind}, not established${b.failed.length ? ` (failed: ${b.failed.join(", ")})` : ""}: ${b.text}`);
	}
	for (const u of d.oneCluster ?? []) {
		out.push(`- Sources of approved ${u.kind} ${u.id}: all from ${u.cluster}. This is information, not a fault: one authoritative source can be enough. Statement: ${u.text}`);
	}
	for (const f of d.figures) {
		const name = f.label ? `${f.id} (${f.label})` : f.id;
		out.push(
			f.omitted
				? `- LEFT OUT of the report's Key figures, not a fact to state: ${name} = ${f.value}, from ${f.formula}: ${f.omitted}`
				: f.value
					? `- COMPUTED by the program: ${name} = ${f.value}, from ${f.formula}`
					: `- NOT COMPUTED, not established: ${name}: ${f.reason}`,
		);
	}
	if (d.gaps.length) {
		out.push(`Gaps the run could not close: ${d.gaps.join("; ")}`);
	}
	out.push(`Sources: ${d.sources} retrieved${d.cited === undefined ? "" : `, ${d.cited} cited`}.`);
	out.push(...readerLines(d));
	out.push(...pdfLines(d));
	out.push(...imageLines(d));
	if (d.revisits.length) {
		out.push("Revisit outcomes, the pages from earlier runs the run tried to read again (say how each went; a text comparison is of what drsh extracted, never proof the page changed):");
		out.push(...revisitLines(d.revisits));
	}
	return out;
}

function reportText(o: Outcome): string[] {
	if (!o.report) {
		return [];
	}
	if (o.report.length <= maxReport) {
		return ["", "Report:", "", o.report];
	}
	return ["", `Report (first ${maxReport} characters; the whole report is ${o.reportPath}):`, "", o.report.slice(0, maxReport)];
}

function recovery(o: Outcome): string[] {
	// A reshape is one call: it has no checkpoint, and nothing was lost.
	if (o.reshaped) {
		return o.report ? [] : [`No new report was written. The run it was asked of is unchanged: ${o.reshaped}`];
	}
	if (!o.checkpoint) {
		// No checkpoint is either a run stopped before its plan, or one whose
		// checkpoint could not be saved or read back: which, drsh does not say.
		return o.status === "cancelled"
			? ["There is no checkpoint to resume from (the run stopped before its plan was made, or its checkpoint could not be saved): run it again."]
			: [];
	}
	const limited = /rate.?limit|challenge/i.test(o.detail ?? "");
	return [
		`Checkpoint: ${o.checkpoint}. Call deep_research with resume set to it (or the user runs /research-resume) to continue without repeating finished searches.` +
			(limited ? " The searches were rate-limited: offer to resume in about ten minutes, not right away." : ""),
	];
}

// content is the tool result's text: what the model reads.
export function content(o: Outcome): string {
	const head = [`${o.reshaped ? "Report reshape" : "deep-research run"} ${o.status}${o.model ? ` on ${o.model}` : ""}.`];
	if (o.reshaped && o.report) {
		head.push(`The report of ${o.reshaped} was written again in one model call and saved as new files; that run is unchanged. Nothing was searched or fact-checked again: the verdicts, sources and confidence below are that run's.`);
	}
	if (o.detail) {
		head.push(`Detail: ${o.detail}`);
	}
	const lines = [...head];
	if (o.digest) {
		if (o.status === "incomplete") {
			lines.push("The report is incomplete; say so and why.");
		}
		lines.push(...digestLines(o.digest));
	}
	lines.push(...revisitCount(o));
	lines.push(...recovery(o));
	if (o.artifacts.length) {
		lines.push(`Artifacts: ${o.artifacts.join(", ")}`);
	}
	if (o.report) {
		lines.push("", "How to report it:", ...rules(o).map((r) => `- ${r}`));
	}
	lines.push(...reportText(o));
	return lines.join("\n");
}

// revisitCount is how many pages were approved and read, said for none too:
// an agent that left the pages off its call said they had been passed. A
// run that saved no outcomes says only what is known: nothing, for a
// resumed run, whose pages are its checkpoint's.
export function revisitCount(o: Outcome): string[] {
	const all = o.digest?.revisits ?? [];
	const pages = (n: number) => `${n} page${n === 1 ? "" : "s"} approved`;
	if (all.length) return [`Revisit: ${pages(all.length)}, ${all.filter((r) => r.outcome === "read").length} read.`];
	if (o.approved) return [`Revisit: ${pages(o.approved)}; the run saved no record of which were read.`];
	return o.approved === 0 && o.digest ? ["Revisit: 0 pages approved, 0 read."] : [];
}

export function revisitLines(pages: Revisited[]): string[] {
	return pages.map((r) => `- ${r.url}: ${revisitWords(r)}`);
}

// revisitWords is how a revisited page went, for the agent to pass on.
function revisitWords(r: Revisited): string {
	const why = r.code ? ` (${r.code})` : "";
	if (r.outcome !== "read") return `${r.outcome.replaceAll("_", " ")}${why}`;
	const reader = r.reader || r.cited_reader;
	const read = `read${reader ? ` by ${readerWords(reader)}` : ""}${r.read_url ? `, now at ${r.read_url}` : ""}`;
	switch (r.text) {
		case "same":
			return `${read}; the extracted text matches the saved capture`;
		case "differs":
			return `${read}; the extracted text differs from the saved capture`;
		case "not_comparable":
			return `${read}; ${notCompared(r)}`;
	}
	return read;
}

// notCompared is why a read page's text was not compared, in drsh's words
// (notCompared, internal/ui/revisit.go). reader_unknown is also drsh's
// reason for a known reader that is not the built-in one, so "unknown" is
// said only when a reader is not recorded.
function notCompared(r: Revisited): string {
	const which = { reader_unknown: "the built-in page reader", reader_differs: "the same version of the built-in page reader" }[r.text_reason ?? ""];
	if (which && r.reader && r.saved_reader) {
		return `not compared: saved by ${readerWords(r.saved_reader)}, read now by ${readerWords(r.reader)}; only two reads by ${which} are compared`;
	}
	if (r.text_reason === "reader_unknown" && r.cited_reader) {
		return "not compared: the two reads are not both known to be by the built-in page reader";
	}
	return `not compared with the saved capture (${(r.text_reason ?? "").replaceAll("_", " ")})`;
}

export function imageLines(d: Digest): string[] {
 if (!d.images) return [];
 const approved = d.images.approved ?? [];
 return [`Images: ${approved.length} approved${d.images.reason ? "; " + d.images.reason : ""}`, ...approved.map(im => `${im.caption} — ${im.artist} (${im.license}) · ${im.file}`)];
}
