#!/usr/bin/env node
// A stand-in for drsh in the tests: it logs its arguments, replays a fixture
// event stream for the stage its flags name, and writes the artifacts the
// done line names. FAKE_HANG makes the run wait for SIGINT and end as a
// cancellation, as drsh does since headless runs take signals. FAKE_HANG=kill
// is a stop on Windows, where the process dies with no done line: a new run
// saves its checkpoint first, as drsh does after each step (a resumed one
// saves to the checkpoint it resumed), then reports its phase, and exits on
// SIGINT without a word. FAKE_HANG=torn leaves a checkpoint cut off
// mid-write, FAKE_HANG=empty one with no plan.
import { appendFileSync, mkdirSync, readdirSync, readFileSync, unlinkSync, writeFileSync } from "node:fs";
import { basename, dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const fixtures = join(dirname(fileURLToPath(import.meta.url)), "fixtures");
const args = process.argv.slice(2);
if (process.env.FAKE_LOG) appendFileSync(process.env.FAKE_LOG, JSON.stringify(args) + "\n");
const flag = (name) => args.find((a) => a.startsWith(`--${name}=`))?.slice(name.length + 3);
const reports = flag("reports") ?? ".";

if (args[0] === "delete") {
	if (process.env.FAKE_LOCKED) {
		process.stderr.write("checkpoint is in use by an active run\n");
		process.exit(1);
	}
	unlinkSync(args[3]);
	process.stdout.write(`deleted ${args[3]}\n`);
	process.exit(0);
}

// FAKE_SEARCH picks where searches go (settings' search_source) and
// doctor's search line: public instances, off, a configured SearXNG that
// fails, has its engines refused or answers, a degoog, an OpenSERP, a hosted engine, an invalid setting; by default the
// fixture's, a hosted engine, which is neither checked nor offered.
// FAKE_SOURCE=none is a drsh too old to print search_source.
// FAKE_FALLBACK is settings' search_fallback, comma-separated.
const sources = { public: "public_searxng", off: "off", broken: "configured_searxng", refused: "configured_searxng", ok: "configured_searxng", degoog: "configured_degoog", openserp: "configured_openserp", hosted: "hosted", invalid: "invalid" };
// FAKE_VERSION is what --version prints after "drsh version ", 0.42.0 by
// default; FAKE_VERSION=fail exits non-zero, as a drsh that cannot say,
// hang waits for SIGINT, and stuck ignores it.
if (args[0] === "--version") {
	if (process.env.FAKE_VERSION === "fail") process.exit(1);
	if (process.env.FAKE_VERSION === "hang" || process.env.FAKE_VERSION === "stuck") {
		process.on("SIGINT", () => process.env.FAKE_VERSION === "hang" && process.exit(130));
		setInterval(() => {}, 1000);
		// Pending: nothing below runs.
		await new Promise(() => {});
	}
	process.stdout.write(`drsh version ${process.env.FAKE_VERSION ?? "0.42.0"}\n`);
	process.exit(0);
}
// kb prints the fixtures drsh's own test writes from its output.
// FAKE_KB=old is a drsh without the command, usage a usage error (no
// stdout), stale an envelope with an error, hang a scan that waits,
// partial and mistyped answers drsh would never give, unfiltered a drsh
// before 0.75.0, whose search has no filters, none a search that finds nothing.
if (args[0] === "kb") {
	const mode = process.env.FAKE_KB;
	if (mode === "old") {
		process.stderr.write('Error: unknown command "kb" for "drsh"\n');
		process.exit(1);
	}
	if (mode === "usage") {
		process.stderr.write('Error: "?!" has no words to search for\n');
		process.exit(1);
	}
	const beforeDash = args.includes("--") ? args.slice(0, args.indexOf("--")) : args;
	if (mode === "oldrun" && flag("run") !== undefined) {
		process.stderr.write("Error: unknown flag: --run\n");
		process.exit(1);
	}
	const filter = beforeDash.find((a) => /^--(domains|cited|full-text)\b/.test(a));
	if (mode === "unfiltered" && filter) {
		process.stderr.write(`Error: unknown flag: ${filter.split("=")[0]}\n`);
		process.exit(1);
	}
	if (mode === "none") {
		const query = args.includes("--") ? args[args.length - 1] : "";
		process.stdout.write(JSON.stringify({ kb: 1, query, root: reports, results: [], skipped: [], unread: 0, error: null }) + "\n");
		process.exit(0);
	}
	if (mode === "hang") {
		setInterval(() => {}, 1000);
		await new Promise(() => {});
	}
	// stubborn hangs past a SIGINT, as a drsh stuck in a read might; it
	// leaves on its own after five seconds, so the test run is not held.
	if (mode === "stubborn") {
		process.on("SIGINT", () => {});
		// Said once the stop is ignored, so a test stops it only then.
		if (process.env.FAKE_LOG) appendFileSync(process.env.FAKE_LOG, JSON.stringify(["kb-stubborn"]) + "\n");
		setTimeout(() => process.exit(1), 5000);
		await new Promise(() => {});
	}
	if (mode === "stale") {
		const error = { code: "stale_capture", message: "run-1/x.json has changed since this capture was found; search again" };
		process.stdout.write(JSON.stringify({ kb: 1, capture: null, error }) + "\n");
		process.exit(1);
	}
	if (mode === "mistyped") {
		const shown = JSON.parse(readFileSync(join(fixtures, "kb-show.json"), "utf8"));
		shown.capture.passages = [null];
		process.stdout.write(JSON.stringify(shown) + "\n");
		process.exit(0);
	}
	if (mode === "partial") {
		process.stdout.write(JSON.stringify({ kb: 1, error: null }) + "\n");
		process.exit(0);
	}
	// list is the runs saved one folder deep, by their files: one with an
	// error failed, a .partial.json is stopped.
	// FAKE_KB=nolist is a drsh before 0.76.0, FAKE_KB_OLDER how many more runs
	// there are than it lists, FAKE_KB_UNREAD how many files it could not read.
	if (args[1] === "list") {
		const listFilter = args.find((a) => /^--(query|model|mode|confidence|blocked)\b/.test(a));
		if (mode === "oldlist" && listFilter) {
			process.stderr.write(`Error: unknown flag: ${listFilter.split("=")[0]}\n`);
			process.exit(1);
		}
		if (mode === "nolist") {
			process.stderr.write(`Error: unknown flag: ${args.find((a) => /^--(state|limit)=/.test(a)).split("=")[0]}\n`);
			process.exit(1);
		}
		const runs = readdirSync(reports, { withFileTypes: true })
			.filter((d) => d.isDirectory())
			.flatMap((d) => readdirSync(join(reports, d.name)).filter((n) => n.endsWith(".json")).map((n) => `${d.name}/${n}`))
			.map((path) => ({ path, run: JSON.parse(readFileSync(join(reports, path), "utf8")) }))
			.map(({ path, run }) => ({ path, run, state: path.endsWith(".partial.json") ? "stopped" : run.error ? "failed" : run.report ? "complete" : undefined }))
			.filter(({ state }) => state && (!flag("state") || state === flag("state")))
			.map(({ path, run, state }) => ({ path, question: run.question, title: run.title ?? null, run_date: run.timestamp ?? null, state, depth: run.depth ?? null, confidence: run.confidence ?? null, blocked: null }))
			.sort((a, b) => String(b.run_date).localeCompare(String(a.run_date)));
		const total = runs.length + Number(process.env.FAKE_KB_OLDER ?? 0);
		process.stdout.write(JSON.stringify({ kb: 1, root: reports, runs: runs.slice(0, Number(flag("limit"))), total, skipped: [], unread: Number(process.env.FAKE_KB_UNREAD ?? 0), error: null }) + "\n");
		process.exit(0);
	}
	if (args[1] === "check") {
		// The fixture's runs are of its own question; any other is new.
		const checked = JSON.parse(readFileSync(join(fixtures, "kb-check.json"), "utf8").replaceAll('"REPORTS"', JSON.stringify(reports)));
		const question = args[args.length - 1];
		if (question !== checked.question) Object.assign(checked, { question, runs: [], total: 0, related: [] });
		process.stdout.write(JSON.stringify(checked) + "\n");
		process.exit(0);
	}
	// Each ID is its own page: the fixture's, else one of its own named by
	// the ID; an ID starting "bad" is not found.
	if (args[1] === "show") {
		const id = args[args.length - 1];
		if (id.startsWith("bad") || process.env.FAKE_KB_GONE) {
			process.stdout.write(JSON.stringify({ kb: 1, capture: null, error: { code: "not_found", message: `no capture ${id}` } }) + "\n");
			process.exit(1);
		}
		const shown = JSON.parse(readFileSync(join(fixtures, "kb-show.json"), "utf8").replaceAll('"REPORTS"', JSON.stringify(reports)));
		if (id !== shown.capture.id) Object.assign(shown.capture, { id, url: `https://ice.example/fjord?v=${id}` });
		process.stdout.write(JSON.stringify(shown) + "\n");
		process.exit(0);
	}
	// FAKE_SLOW_KB is a search that takes that many ms.
	if (process.env.FAKE_SLOW_KB) await new Promise((r) => setTimeout(r, Number(process.env.FAKE_SLOW_KB)));
	const search = JSON.parse(readFileSync(join(fixtures, "kb-search.json"), "utf8").replaceAll('"REPORTS"', JSON.stringify(reports)));
	if (!args.includes("--")) {
		search.query = "";
		for (const g of search.results) g.best.match = { metadata: false, page: false, coverage: 0 };
	}
	process.stdout.write(JSON.stringify(search));
	process.exit(0);
}
// audit prints which run it was given. FAKE_AUDIT=old is a drsh without the
// command, unfiltered one before 0.77.0, whose audit has no filters, and long
// an audit over the extension's cap.
if (args[0] === "audit") {
	const mode = process.env.FAKE_AUDIT;
	const filter = args.find((a) => /^--(claims|sources)=/.test(a));
	if (mode === "old" || (mode === "unfiltered" && filter)) {
		process.stderr.write(mode === "old" ? 'Error: unknown command "audit" for "drsh"\n' : `Error: unknown flag: ${filter.split("=")[0]}\n`);
		process.exit(1);
	}
	const lines = Array.from({ length: mode === "long" ? 1000 : 1 }, (_, i) => `  Claim #${i + 1} ${"x".repeat(50)}`);
	process.stdout.write(`AUDIT\n  ${args.at(-1)}\n${lines.join("\n")}\n`);
	process.exit(0);
}
// serve is serve --managed: its address on stdout, then /api/open, until its
// stdin closes. It logs its start and end with its pid, and each folder asked
// for. FAKE_OPEN is what it answers: gone (no such run), late (none the first
// time), headless (no browser), and by default the page, opened. FAKE_SERVE=
// broken ends before it serves, and old is a drsh before 0.80.0, whose address
// line does not name the report. Given a report and no --no-open, it logs the
// browser it would open, as either does. FAKE_SERVE=lingers takes a while to
// exit once stopped.
if (args[0] === "serve") {
	const log = (...what) => process.env.FAKE_LOG && appendFileSync(process.env.FAKE_LOG, JSON.stringify(what) + "\n");
	if (process.env.FAKE_SERVE === "broken") {
		process.stderr.write("Error: config.yaml does not load\n");
		process.exit(1);
	}
	let asked = 0;
	const { createServer } = await import("node:http");
	const server = createServer(async (req, res) => {
		let body = "";
		for await (const c of req) body += c;
		log("open", req.method, req.url, req.headers["content-type"], JSON.parse(body).reports);
		const mode = process.env.FAKE_OPEN;
		if (mode === "gone" || (mode === "late" && !asked++)) return res.writeHead(404).end("no run of that folder in the live spool\n");
		res.end(JSON.stringify({ url: `http://${req.headers.host}/?watch=${"ab".repeat(16)}`, opened: mode !== "headless" }));
	});
	await new Promise((r) => server.listen(0, "127.0.0.1", r));
	log("serving", process.pid, process.env.DEEP_RESEARCH_LIVE_RUNS);
	process.stderr.write("\n  deep-research · serve\n");
	const ready = { url: `http://localhost:${server.address().port}` };
	if (args.includes("--") && process.env.FAKE_SERVE !== "old") {
		ready.url += "/?run=" + encodeURIComponent(basename(args.at(-1)));
		ready.opened = !args.includes("--no-open") && process.env.FAKE_OPEN !== "headless";
	}
	if (args.includes("--") && !args.includes("--no-open")) log("browser", args.at(-1));
	process.stdout.write(JSON.stringify(ready) + "\n");
	process.stdin.resume();
	await new Promise((r) => process.stdin.on("end", r));
	log("stopped");
	if (process.env.FAKE_SERVE === "lingers") await new Promise((r) => setTimeout(r, 500));
	process.exit(0);
}
if (args[0] === "settings") {
	const settings = JSON.parse(readFileSync(join(fixtures, "settings.json"), "utf8"));
	if (sources[process.env.FAKE_SEARCH]) settings.search_source = sources[process.env.FAKE_SEARCH];
	if (process.env.FAKE_FALLBACK) settings.search_fallback = process.env.FAKE_FALLBACK.split(",");
	if (process.env.FAKE_SOURCE === "none") delete settings.search_source;
	// FAKE_MAX_TOKENS and FAKE_MAX_COST are the configured spending caps;
	// FAKE_CAPS=none is a drsh too old to print them.
	settings.max_tokens = Number(process.env.FAKE_MAX_TOKENS ?? 0);
	settings.max_cost_usd = Number(process.env.FAKE_MAX_COST ?? 0);
	if (process.env.FAKE_CAPS === "none") {
		delete settings.max_tokens;
		delete settings.max_cost_usd;
	}
	// FAKE_RUN_PAGES=none is a drsh with no page for one run to watch.
	if (process.env.FAKE_HARNESS_COSTS === "none") delete settings.harness_costs;
	if (process.env.FAKE_RUN_PAGES === "none") delete settings.run_pages;
	process.stdout.write(JSON.stringify(settings));
	process.exit(0);
}
const searchLines = {
	public: "! search   https://searx.example answered (9 results) — a public instance: every query goes to a third party you did not pick",
	off: "✓ search   off — the model suggests URLs and each is fetched; one that cannot be fetched is unverified",
	broken: "✗ search   unreachable: cannot reach SearXNG at http://localhost:8888",
	refused: "✗ search   rate-limited: http://localhost:8888: no results, and its engines did not answer: engine a (CAPTCHA), engine b (Suspended: too many requests)",
};
// FAKE_DOCTOR_MS holds doctor back that long, as a search that stalls.
// FAKE_PIDFILE gets doctor's pid, for a test that checks it was stopped.
// FAKE_SEARCH_LINE is its search line, whatever FAKE_SEARCH says.
// FAKE_PDF is the text of its pdf line, by default the one drsh prints
// without liteparse_path; empty leaves the line out, as drsh up to 0.71.0 did.
if (args[0] === "doctor") {
	if (process.env.FAKE_PIDFILE) writeFileSync(process.env.FAKE_PIDFILE, String(process.pid));
	Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, Number(process.env.FAKE_DOCTOR_MS ?? 0));
	const search = `${process.env.FAKE_SEARCH_LINE ?? searchLines[process.env.FAKE_SEARCH] ?? "✓ search"}\n`;
	const pdf = process.env.FAKE_PDF ?? "the built-in reader reads text PDFs; for better tables, LiteParse (optional): https://github.com/juanhuttemann/deep-research/blob/main/docs/services.md#reading-pdfs-with-liteparse-optional";
	process.stdout.write(args.includes("--only") ? search : `✓ model\n${search}✓ scraper  the built-in reader\n${pdf ? `✓ pdf      ${pdf}\n` : ""}`);
	// As drsh: a broken check exits non-zero, its lines printed.
	process.exit(search.startsWith("✗") ? 1 : 0);
}
if (args[0] === "ask") {
	process.stdout.write(`answer to ${args[3]} from ${args[1]}\n`);
	process.exit(0);
}

// reshape writes <run>-2 beside the run and says so, as drsh does.
// FAKE_RESHAPE=refused is a run drsh will not reshape, old a drsh without the
// command, incomplete the report of a run that ended early, and hang a call
// that waits for SIGINT and ends as a cancellation.
if (args[0] === "reshape") {
	const mode = process.env.FAKE_RESHAPE;
	const done = (e) => process.stdout.write(JSON.stringify({ type: "done", ...e }) + "\n");
	if (mode === "old") {
		process.stderr.write('Error: unknown command "reshape" for "drsh"\n');
		process.exit(1);
	}
	if (mode === "refused") {
		done({ status: "failed", detail: "an instant run has no checked findings to write a report from; run the question at another depth" });
		process.exit(1);
	}
	process.stdout.write(JSON.stringify({ type: "phase", phase: "Summarize", detail: "Writing report" }) + "\n");
	if (mode === "hang") {
		process.on("SIGINT", () => {
			done({ status: "cancelled" });
			process.exit(0);
		});
		setInterval(() => {}, 1000);
		await new Promise(() => {});
	}
	const run = args[args.length - 1];
	const stem = `${basename(run, ".json")}-2`;
	const folder = join(dirname(dirname(run)), stem);
	mkdirSync(folder, { recursive: true });
	writeFileSync(join(folder, `${stem}.md`), "# Report\n\nReshaped [1].\n");
	writeFileSync(join(folder, `${stem}.json`), readFileSync(run));
	const artifacts = [".md", ".pdf", ".json"].map((x) => join(folder, stem + x));
	done(mode === "incomplete" ? { status: "incomplete", detail: "research incomplete", artifacts } : { status: "complete", artifacts });
	process.exit(mode === "incomplete" ? 1 : 0);
}

// FAKE_UNPRICED is a model drsh knows no price for: no cost_usd anywhere.
const priced = (text) => (process.env.FAKE_UNPRICED ? text.replace(/,\s*"cost_usd":\s*[\d.]+/g, "") : text);

function replay(name, stem = "run") {
	// A run's files are in its folder, named after it; a checkpoint is not.
	const text = priced(readFileSync(join(fixtures, name), "utf8"))
		.replaceAll("REPORTS/run/run.", `REPORTS/${stem}/${stem}.`)
		.replaceAll("REPORTS/run.", `REPORTS/${stem}.`)
		.replaceAll("REPORTS", reports);
	process.stdout.write(text);
}

// Given a dollar cap, it says first what drsh says when nothing prices the
// run's calls.
if (flag("max-cost-usd") && process.env.DEEP_RESEARCH_HARNESS_COSTS !== "true") {
	const detail = "max_cost_usd is set, but this model's price is unknown: only max_tokens can stop the run";
	process.stdout.write(JSON.stringify({ type: "info", phase: "Plan", code: "unpriced-cap", detail }) + "\n");
}

if (args.includes("--clarify-only")) {
	replay(process.env.FAKE_QUESTIONS === "none" ? "clarify-none.jsonl" : "clarify.jsonl");
	process.exit(0);
}
// --refine changes the plan given: a sub-topic named for the change, which
// joins the reading. FAKE_REFINE=fail is a planner that gave none, old a drsh
// without the flag.
if (flag("refine") !== undefined) {
	if (process.env.FAKE_REFINE === "old") {
		process.stderr.write("Error: unknown flag: --refine\n");
		process.exit(1);
	}
	if (process.env.FAKE_REFINE === "fail") {
		// The failed change's call was billed: drsh sends what it took.
		process.stdout.write(JSON.stringify({ type: "cost", cost: { name: "Plan", wall_ms: 2600, model_calls: 3, attempts: 3, input_tokens: 1500, output_tokens: 160 } }) + "\n");
		process.stdout.write(JSON.stringify({ type: "done", status: "failed", detail: "the planner gave no changed plan" }) + "\n");
		process.exit(1);
	}
	const plan = JSON.parse(readFileSync(flag("plan"), "utf8"));
	plan.sub_topics = [...plan.sub_topics, { id: "9", name: flag("refine") }];
	plan.clarifications = [...(plan.clarifications ?? []), { question: "", answer: flag("refine") }];
	process.stdout.write(JSON.stringify({ type: "plan", plan }) + "\n");
	process.stdout.write(JSON.stringify({ type: "done", status: "complete" }) + "\n");
	process.exit(0);
}
// FAKE_LIVE_LOG gets whether a run, past the steps before its research, is
// copied for watching.
if (process.env.FAKE_LIVE_LOG && !args.includes("--plan-only")) appendFileSync(process.env.FAKE_LIVE_LOG, JSON.stringify(["live_runs", process.env.DEEP_RESEARCH_LIVE_RUNS ?? ""]) + "\n");
// FAKE_HANG_PLAN makes planning wait for SIGINT and end as a cancellation
// with no checkpoint, as drsh does before a plan exists.
if (args.includes("--plan-only") && process.env.FAKE_HANG_PLAN) {
	process.stdout.write(JSON.stringify({ type: "phase", phase: "Plan" }) + "\n");
	process.on("SIGINT", () => {
		process.stdout.write(JSON.stringify({ type: "done", status: "cancelled" }) + "\n");
		process.exit(0);
	});
	setInterval(() => {}, 1000);
} else if (args.includes("--plan-only") && process.env.FAKE_PLAN) {
	// FAKE_PLAN is a recorded --plan-only run to replay in place of the plan
	// made below: plan-pages.jsonl was asked for with --pages=10.
	replay(process.env.FAKE_PLAN);
	process.exit(0);
} else if (args.includes("--plan-only")) {
	// FAKE_INSTANT plans as drsh does at the instant depth: the plan says so.
	// The pages to revisit go on the plan, as drsh puts them there.
	const revisit = args.filter((a) => a.startsWith("--revisit=")).map((a) => ({ id: a.slice("--revisit=".length), url: "https://ice.example/fjord" }));
	// FAKE_TOPICS plans that many sub-topics; FAKE_MAX_SOURCES is the plan's
	// page total, which drsh shares among them.
	const topics = Array.from({ length: Number(process.env.FAKE_TOPICS ?? 1) }, (_, i) => ({ id: String(i + 1), name: i ? `Topic ${i + 1}` : "Benchmarks" }));
	const plan = {
		question: process.env.FAKE_PLAN_QUESTION ?? "q",
		sub_topics: topics,
		...(process.env.FAKE_MAX_SOURCES ? { max_sources: Number(process.env.FAKE_MAX_SOURCES) } : {}),
		...(process.env.FAKE_INSTANT ? { instant: true } : {}),
		...(revisit.length ? { revisit } : {}),
	};
	// What the planner's call sends while it streams; an instant plan has none.
	if (!process.env.FAKE_INSTANT) process.stdout.write(readFileSync(join(fixtures, "plan-progress.jsonl"), "utf8"));
	process.stdout.write(JSON.stringify({ type: "plan", plan }) + "\n");
	process.stdout.write(JSON.stringify({ type: "done", status: "complete" }) + "\n");
	process.exit(0);
} else if (["kill", "torn", "empty"].includes(process.env.FAKE_HANG)) {
	const saved = { kill: '{"question": "q", "plan": [{"name": "Benchmarks"}]}', torn: '{"question": "q", "plan": [', empty: '{"question": "q", "plan": []}' };
	if (!flag("resume")) writeFileSync(join(reports, "run.def.partial.json"), saved[process.env.FAKE_HANG]);
	process.stdout.write(JSON.stringify({ type: "phase", phase: "Research", detail: "Running sub-agents" }) + "\n");
	process.on("SIGINT", () => process.exit(1));
	setInterval(() => {}, 1000);
} else if (process.env.FAKE_HANG) {
	process.stdout.write(JSON.stringify({ type: "phase", phase: "Research", detail: "Running sub-agents" }) + "\n");
	process.on("SIGINT", () => {
		const cp = join(reports, "run.abc.partial.json");
		writeFileSync(cp, "{}");
		process.stdout.write(JSON.stringify({ type: "done", status: "cancelled", checkpoint: cp }) + "\n");
		process.exit(0);
	});
	setInterval(() => {}, 1000);
} else {
	const fixture = process.env.FAKE_RUN ?? "complete.jsonl";
	if (fixture === "killed") {
		process.stdout.write(JSON.stringify({ type: "phase", phase: "Research" }) + "\n");
		process.stderr.write("panic: something broke\n");
		process.exit(2);
	}
	const stem = process.env.FAKE_RUN_STEM ?? "run";
	// drsh saves a run in a folder of its own, named after it.
	const folder = join(reports, stem);
	mkdirSync(folder, { recursive: true });
	// FAKE_NO_REPORT finishes the run with its report not written.
	if (!process.env.FAKE_NO_REPORT) writeFileSync(join(folder, `${stem}.md`), "# Report\n\nRust is faster [1].\n");
	let result = priced(readFileSync(join(fixtures, process.env.FAKE_JSON ?? "run.json"), "utf8"));
	if (flag("plan")) {
		const plan = JSON.parse(readFileSync(flag("plan"), "utf8"));
		if (plan.revisit?.length) {
			const revisits = plan.revisit.map(({ url }) => ({ url, outcome: "read" }));
			result = JSON.stringify({ ...JSON.parse(result), revisits });
		}
	}
	writeFileSync(join(folder, `${stem}.json`), result);
	replay(fixture, stem);
}
