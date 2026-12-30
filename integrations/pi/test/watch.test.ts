import assert from "node:assert/strict";
import { spawn, spawnSync } from "node:child_process";
import { chmodSync, existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { get } from "node:http";
import { join, resolve } from "node:path";
import { test } from "node:test";
import { optedOut, RunPages, watchEnv } from "../src/watch.ts";
import { fakeDrsh, here, tempDir } from "./helpers.ts";

// /research-watch: the hint in the live view, the server behind the page and
// its life, on the fake drsh; then the page itself on a real one.

const page = /^http:\/\/localhost:\d+\/\?watch=(ab){16}$/;
const until = async (what: string, f: () => unknown) => {
	const end = Date.now() + 8_000;
	while (!f()) {
		if (Date.now() > end) assert.fail(`never: ${what}`);
		await new Promise((r) => setTimeout(r, 20));
	}
};
const alive = (pid: number) => {
	try {
		process.kill(pid, 0);
		return true;
	} catch {
		return false;
	}
};

// session is the extension on the fake drsh with a UI, env set until end.
async function session(env: Record<string, string> = {}) {
	const dir = tempDir("pi-dr-watch-");
	const log = join(dir, "log");
	writeFileSync(log, "");
	const vars: Record<string, string> = { FAKE_LOG: log, FAKE_LIVE_LOG: log, FAKE_QUESTIONS: "none", DEEP_RESEARCH_PI_RUNS: join(dir, "runs"), DRSH_BIN: fakeDrsh, DEEP_RESEARCH_LIVE_RUNS: "", ...env };
	const was = Object.fromEntries(Object.keys(vars).map((k) => [k, process.env[k]]));
	Object.assign(process.env, vars);
	const commands = new Map<string, any>();
	const handlers = new Map<string, any>();
	const tools = new Map<string, any>();
	const entries: any[] = [{ type: "custom", customType: "deep-research-model", data: { kind: "drsh" } }];
	const notes: { text: string; level: string }[] = [];
	const sent: string[] = [];
	const view = { lines: [] as string[] };
	const { default: extension } = await import(`../src/index.ts?watch=${encodeURIComponent(dir)}`);
	extension({
		registerTool: (t: any) => tools.set(t.name, t),
		registerCommand: (n: string, c: any) => commands.set(n, c),
		on: (n: string, h: any) => handlers.set(n, h),
		appendEntry: (customType: string, data: unknown) => entries.push({ type: "custom", customType, data }),
		sendMessage: (m: any) => sent.push(m.content),
		sendUserMessage: () => {},
		registerMessageRenderer: () => {},
	});
	const ctx = {
		hasUI: true,
		mode: "rpc",
		isIdle: () => true,
		modelRegistry: {},
		sessionManager: { getBranch: () => entries },
		ui: {
			theme: { fg: (_c: string, t: string) => t, bold: (t: string) => t, inverse: (t: string) => t },
			notify: (text: string, level: string) => notes.push({ text, level }),
			setStatus: () => {},
			setWidget: (k: string, lines?: string[]) => {
				if (k === "deep-research" && lines) view.lines = lines;
			},
			select: async (title: string, options: string[]): Promise<string | undefined> => (title === "Review the plan" ? options[0] : "▶ Start"),
		},
	};
	await handlers.get("session_start")({}, ctx);
	const run = (name: string, args = "") => commands.get(name).handler(args, ctx);
	return {
		run, notes, sent, view, ctx, tools, entries, handlers,
		last: () => notes.at(-1) ?? { text: "", level: "" },
		hint: () => view.lines.find((l) => l.startsWith("Watch in browser")),
		logged: (what: string) => readFileSync(log, "utf8").split("\n").filter(Boolean).map((l) => JSON.parse(l)).filter((l) => l[0] === what),
		async end() {
			await run("research-stop");
			await handlers.get("session_shutdown")({}, ctx);
			for (const [k, v] of Object.entries(was)) {
				if (v === undefined) delete process.env[k];
				else process.env[k] = v;
			}
		},
	};
}

test("a run going is opened on one server, which outlives it and ends with the session", async () => {
	const s = await session({ FAKE_HANG: "1" });
	try {
		await s.run("research", "--mode quick Is Go faster?");
		await until("the hint", () => s.hint());
		assert.equal(s.hint(), "Watch in browser: /research-watch");
		await until("the run's process", () => s.logged("live_runs").length);
		assert.equal(s.logged("live_runs")[0][1], "true", "the run is copied for watching");
		assert.equal(s.logged("serving").length, 0, "no server before it is asked for");

		await s.run("research-watch");
		const url = s.last().text.replace("Opened in the browser: ", "");
		assert.match(url, page);
		await until("the page's address in the view", () => s.hint() === `Watch in browser: ${url}`);
		const [, method, path, type, reports] = s.logged("open")[0];
		assert.deepEqual([method, path, type], ["POST", "/api/open", "application/json"]);
		assert.ok(reports.startsWith(process.env.DEEP_RESEARCH_PI_RUNS!), reports);
		const [, pid, live] = s.logged("serving")[0];
		assert.equal(live, "true");

		await s.run("research-watch", '"older report.json"');
		assert.match(s.last().text, /Opened in the browser: .*\?run=older%20report.json$/);
		assert.equal(s.hint(), `Watch in browser: ${url}`);
		await s.run("research-stop");
		await until("the run's end", () => s.sent.length);
		await s.run("research-watch");
		assert.match(s.last().text, /^Opened in the browser/);
		assert.equal(s.logged("open")[1][4], reports, "the stopped run, the last one");
		assert.equal(s.logged("serving").length, 3, "the live server, the check and the saved report");
		assert.ok(alive(pid));
		assert.ok(!JSON.stringify(s.entries).includes("?watch="), "the address is not saved with the run");

		await s.handlers.get("session_shutdown")({}, s.ctx);
		assert.equal(s.logged("stopped").length, 3);
		assert.equal(alive(s.logged("serving")[2][1]), false);
		assert.equal(alive(pid), false);
	} finally {
		await s.end();
	}
});

test("/research-watch stop ends the server, and the next one starts another", async () => {
	const s = await session({ FAKE_HANG: "1" });
	try {
		await s.run("research-watch", "stop");
		assert.match(s.last().text, /No browser page is being served/);
		await s.run("research", "--mode quick Is Go faster?");
		await until("the hint", () => s.hint());
		await Promise.all([s.run("research-watch"), s.run("research-watch")]);
		assert.equal(s.logged("serving").length, 1, "two at once share one server");
		await s.run("research-watch", "stop");
		assert.match(s.last().text, /^Stopped/);
		await until("the command again in the view", () => s.hint() === "Watch in browser: /research-watch");
		await s.run("research-watch");
		assert.equal(s.logged("serving").length, 2);
		await s.run("research-watch", "now");
		assert.match(s.last().text, /^Usage: \/research-watch/);
		assert.equal(s.last().level, "error");
	} finally {
		await s.end();
	}
});

test("a run drsh has not registered yet is asked for again, and a machine with no browser gets the address", async () => {
	const s = await session({ FAKE_HANG: "1", FAKE_OPEN: "late" });
	try {
		await s.run("research", "--mode quick Is Go faster?");
		await until("the hint", () => s.hint());
		await s.run("research-watch");
		assert.equal(s.logged("open").length, 2);
		await s.run("research-watch", "stop");
		process.env.FAKE_OPEN = "headless";
		await s.run("research-watch");
		assert.equal(s.last().level, "info");
		assert.match(s.last().text, /^No browser could be opened here\. Open http:/);
		await until("the address in the view", () => /\?watch=/.test(s.hint() ?? ""));
	} finally {
		await s.end();
	}
});

test("while the plan is made there is nothing to watch, not even the run before", async () => {
	const s = await session();
	try {
		await s.run("research-watch");
		assert.match(s.last().text, /No research run in this session yet/);
		await s.run("research", "--mode quick Is Go faster?");
		await until("the first run's end", () => s.sent.length);
		process.env.FAKE_HANG_PLAN = "1";
		s.view.lines = [];
		await s.run("research", "--mode quick Is Rust faster?");
		await until("the planning", () => s.view.lines.length);
		await s.run("research-watch");
		assert.match(s.last().text, /once its search starts/);
		assert.equal(s.hint(), undefined);
		assert.equal(s.logged("serving").length, 0);
	} finally {
		delete process.env.FAKE_HANG_PLAN;
		await s.end();
	}
});

test("an expired live entry opens the session's saved report, and stop ends both servers", async () => {
	const s = await session({ FAKE_OPEN: "gone" });
	try {
		await s.run("research", "--mode quick Is Go faster?");
		await until("the run's end", () => s.sent.length);
		await s.run("research-watch");
		assert.equal(s.last().level, "info");
		assert.match(s.last().text, /^Opened in the browser: .*\?run=run.json$/);
		assert.equal(s.logged("open").length, 1);
		const saved = s.entries.find((e) => e.customType === "deep-research-run").data.json;
		assert.deepEqual(s.logged("browser"), [["browser", saved]], "opened once");
		await s.run("research-watch", "stop");
		assert.equal(s.logged("stopped").length, 3);
		for (const [, pid] of s.logged("serving")) assert.equal(alive(pid), false);
		process.env.FAKE_SERVE = "broken";
		await s.run("research-watch");
		assert.equal(s.last().level, "error");
		assert.match(s.last().text, /config\.yaml does not load/);
	} finally {
		delete process.env.FAKE_SERVE;
		await s.end();
	}
});

test("the picker includes finished reports that cannot be reshaped, and closing it starts no server", async () => {
	const s = await session({ FAKE_OPEN: "headless" });
	try {
		const dir = join(process.env.DEEP_RESEARCH_PI_RUNS!, "earlier");
		mkdirSync(dir, { recursive: true });
		const file = join(dir, "earlier.json");
		writeFileSync(file, JSON.stringify({ question: "How do tides work?", report: "Gravity.", instant: true }));
		writeFileSync(join(dir, "stopped.partial.json"), JSON.stringify({ question: "Stopped" }));
		s.ctx.ui.select = async (title, rows) => {
			assert.match(title, /Finished research reports/);
			assert.equal(rows.length, 1);
			assert.match(rows[0], /How do tides work/);
			return rows[0];
		};
		await s.run("research-watch");
		assert.match(s.last().text, /^No browser could be opened here\. Open .*\?run=earlier.json$/);
		assert.deepEqual(s.logged("browser"), [["browser", file]]);
		await s.run("research-watch", "stop");
		s.ctx.ui.select = async () => undefined;
		await s.run("research-watch");
		assert.equal(s.logged("serving").length, 2);
		s.entries.push({ type: "custom", customType: "deep-research-run", data: { json: join(dir, "deleted.json") } });
		await s.handlers.get("session_tree")({}, s.ctx);
		s.ctx.ui.select = async (_, rows) => rows[0];
		await s.run("research-watch");
		assert.deepEqual(s.logged("browser")[1], ["browser", file]);
	} finally {
		await s.end();
	}
});

// Pi closes the server of a drsh that does not name the report it opens: a
// browser that drsh had opened was left on a dead page.
test("an older drsh opens no browser on a saved report, and still watches a live run", async () => {
	const s = await session({ FAKE_SERVE: "old" });
	const refused = (servers: number) => {
		assert.equal(s.last().level, "error");
		assert.match(s.last().text, /needs drsh 0\.80\.0 or newer: run `drsh update`/);
		assert.deepEqual(s.logged("browser"), []);
		assert.equal(s.logged("serving").length, servers);
	};
	try {
		await s.run("research-watch", "earlier.json");
		refused(1);
		assert.equal(alive(s.logged("serving")[0][1]), false);
		await s.run("research", "--mode quick Is Go faster?");
		await until("the run's end", () => s.sent.length);
		await s.run("research-watch");
		assert.match(s.last().text.replace("Opened in the browser: ", ""), page);
		process.env.FAKE_OPEN = "gone";
		await s.run("research-watch", "stop");
		await s.run("research-watch");
		refused(4);
		assert.equal(alive(s.logged("serving")[3][1]), false, "the expired entry's report");
	} finally {
		delete process.env.FAKE_OPEN;
		await s.end();
	}
});

test("a saved report opens the browser once, and only the first is checked for", async () => {
	const s = await session();
	try {
		await s.run("research-watch", "one.json");
		assert.deepEqual(s.logged("browser"), [["browser", "one.json"]]);
		assert.equal(s.logged("serving").length, 2);
		await s.run("research-watch", "two.json");
		assert.deepEqual(s.logged("browser").map((l) => l[1]), ["one.json", "two.json"]);
		assert.equal(s.logged("serving").length, 3);
	} finally {
		await s.end();
	}
});

test("a stop while drsh is checked for saved reports starts no server after it", async () => {
	const s = await session({ FAKE_SERVE: "lingers" });
	try {
		const opening = s.run("research-watch", "one.json");
		await until("the check's end", () => s.logged("stopped").length);
		await s.run("research-watch", "stop");
		await opening;
		assert.equal(s.logged("serving").length, 1);
		assert.deepEqual(s.logged("browser"), []);
	} finally {
		await s.end();
	}
});

for (const [name, env, said] of [
	["the user opted out", { DEEP_RESEARCH_LIVE_RUNS: "false" }, /DEEP_RESEARCH_LIVE_RUNS turns it off/],
	["drsh is too old", { FAKE_RUN_PAGES: "none" }, /needs drsh 0\.77\.0 or newer: run `drsh update`/],
] as const) {
	test(`with no hint and no copy of the run when ${name}`, async () => {
		const s = await session({ FAKE_HANG: "1", ...env });
		try {
			await s.run("research", "--mode quick Is Go faster?");
			await until("the search", () => s.view.lines.some((l) => l.includes("Research")));
			assert.equal(s.hint(), undefined);
			assert.notEqual(s.logged("live_runs")[0][1], "true");
			await s.run("research-watch");
			assert.match(s.last().text, said);
			await s.run("research-watch", "earlier.json");
			assert.match(s.last().text, said);
			assert.equal(s.logged("serving").length, 0);
		} finally {
			await s.end();
		}
	});
}

test("a deep_research call's row has the hint while it goes, and a session with no UI none", async () => {
	const s = await session({ FAKE_HANG: "1" });
	try {
		for (const hasUI of [true, false]) {
			const rows: any[] = [];
			const abort = new AbortController();
			const call = s.tools.get("deep_research").execute("1", { question: "q", answers: [], confirm_settings: false }, abort.signal, (u: any) => rows.push(u.details), { ...s.ctx, hasUI });
			await until("the search", () => rows.at(-1)?.state?.phase === "Research");
			// Drawn since: a row before the search is the run's own details,
			// which move on under it.
			const drawn = rows.length;
			await until("another draw", () => rows.length > drawn);
			assert.equal(rows.at(-1).watch, hasUI ? "/research-watch" : undefined);
			abort.abort();
			assert.equal((await call).details.watch, undefined);
		}
	} finally {
		await s.end();
	}
});

test("DEEP_RESEARCH_LIVE_RUNS opts out as drsh reads it", () => {
	for (const v of ["false", "0", "FALSE", "no"]) assert.equal(optedOut({ DEEP_RESEARCH_LIVE_RUNS: v }), true, v);
	for (const v of ["", "1", "true", "TRUE"]) assert.equal(optedOut({ DEEP_RESEARCH_LIVE_RUNS: v }), false, v);
	assert.equal(optedOut({}), false);
});

const drsh = process.env.DRSH_BIN || resolve(here, "../../../drsh");
const real = existsSync(drsh) && process.platform !== "win32" && spawnSync(drsh, ["settings"], { encoding: "utf8" }).stdout?.includes('"run_pages"');

test("Pi opens a saved report outside its runs folder on a real drsh, without a live entry", { skip: !real }, async () => {
	const home = tempDir("pi-dr-saved-");
	const browser = join(home, "browser.sh");
	const opened = join(home, "opened");
	writeFileSync(browser, `#!/bin/sh\necho "$1" > ${JSON.stringify(opened)}\n`);
	chmodSync(browser, 0o755);
	const s = await session({
		DRSH_BIN: drsh, HOME: home, XDG_CACHE_HOME: join(home, "cache"), DEEP_RESEARCH_CONFIG_DIR: join(home, "cfg"),
		DEEP_RESEARCH_UPDATE_CHECK: "false", BROWSER: browser,
	});
	try {
		const folder = join(home, "ice & water");
		mkdirSync(folder);
		const run = join(folder, "ice & water.json");
		writeFileSync(run, JSON.stringify({ question: "Why does ice float?", report: "Ice is less dense than water." }));
		for (const path of [folder, folder + "/", run]) {
			await s.run("research-watch", `"${path}"`);
			const url = s.last().text.replace("Opened in the browser: ", "");
			assert.match(url, /\/\?run=ice\+%26\+water%2Fice\+%26\+water\.json$/);
			await until("the browser", () => existsSync(opened) && readFileSync(opened, "utf8").trim() === url);
			const name = new URL(url).searchParams.get("run")!;
			const report = new URL("/reports/" + encodeURIComponent(name), url);
			const saved = await (await fetch(report)).json();
			assert.deepEqual(saved, { question: "Why does ice float?", report: "Ice is less dense than water." });
			await s.run("research-watch", "stop");
			await assert.rejects(fetch(report));
		}
		await s.run("research-watch", home);
		assert.match(s.last().text, /regular run file .*json/);
		await s.run("research-watch", join(home, "missing.json"));
		assert.match(s.last().text, /there is no run at/);
	} finally {
		await s.end();
	}
});

// stream reads a run's page's events to its done line.
function stream(url: string): Promise<any[]> {
	return new Promise((resolve, reject) => {
		const req = get(url.replace("/?", "/api/events?"), (res) => {
			let text = "";
			res.setEncoding("utf8").on("data", (d) => {
				text += d;
				const all = text.split("\n").filter((l) => l.startsWith("data: ") && l.endsWith("}")).map((l) => { try { return JSON.parse(l.slice(6)); } catch { return {}; } });
				if (all.at(-1)?.type === "done") {
					req.destroy();
					resolve(all);
				}
			});
		}).on("error", reject);
	});
}

// Everything on a real drsh, offline: the run's copy, the server, the browser
// opened, the page's stream, and a program killed outright.
test("a real drsh opens the run of a folder, and its server ends with a killed parent", { skip: !real }, async () => {
	const home = tempDir("pi-dr-home-");
	const opened = join(home, "opened");
	const browser = join(home, "browser.sh");
	writeFileSync(browser, `#!/bin/sh\necho "$1" >> ${JSON.stringify(opened)}\n`);
	chmodSync(browser, 0o755);
	const vars: Record<string, string> = {
		HOME: home, XDG_CACHE_HOME: join(home, "cache"), DEEP_RESEARCH_CONFIG_DIR: join(home, "cfg"), DEEP_RESEARCH_DATA_FILE: join(home, "h.jsonl"),
		DEEP_RESEARCH_SEARCH_ENGINE: "off", SEARXNG_URL: "off", DEEP_RESEARCH_UPDATE_CHECK: "false", BROWSER: browser,
		DEEP_RESEARCH_PROVIDER: "openai", OPENAI_API_KEY: "none", OPENAI_MODEL: "none", OPENAI_BASE_URL: "http://127.0.0.1:1/v1", DEEP_RESEARCH_MODEL_CALL_RETRIES: "0",
	};
	const was = Object.fromEntries(Object.keys(vars).map((k) => [k, process.env[k]]));
	Object.assign(process.env, vars);
	const pages = new RunPages();
	try {
		const root = join(home, "runs");
		const folders = ["one", "two"].map((n) => join(root, n));
		for (const dir of folders) {
			mkdirSync(dir, { recursive: true });
			// It has no model to ask, so it fails: a failed run is kept too.
			spawnSync(drsh, ["--jsonl", "--mode=quick", `--reports=${dir}`, `--prompt=about ${dir.slice(-3)}`], { env: { ...process.env, ...watchEnv }, timeout: 30_000 });
		}
		const one = await pages.open(drsh, root, folders[0]);
		assert.ok(one?.opened, JSON.stringify(one));
		await until("the browser", () => existsSync(opened) && readFileSync(opened, "utf8").trim() === one.url);
		const events = await stream(one.url);
		assert.equal(events[0].type, "start");
		assert.equal(events[0].question, "about one");
		assert.equal(events.at(-1).status, "failed");
		assert.notEqual((await pages.open(drsh, root, folders[1]))?.url, one.url);
		assert.equal(await pages.open(drsh, root, join(root, "none")), undefined);
		assert.equal(await pages.stop(), true);
		await assert.rejects(stream(one.url), "the server is gone");

		const parent = spawn(process.execPath, ["-e", `
			const c = require("child_process").spawn(${JSON.stringify(drsh)}, ["serve", "--managed", "--no-open", "--addr=127.0.0.1:0", "--reports=${root}"], { stdio: ["pipe", "inherit", "ignore"] });
			console.log(JSON.stringify({ pid: c.pid }));
		`], { stdio: ["ignore", "pipe", "inherit"] });
		let out = "";
		parent.stdout.on("data", (d) => (out += d));
		await until("the server", () => out.includes('"url"'));
		const pid = JSON.parse(out.split("\n").find((l) => l.includes('"pid"'))!).pid;
		assert.ok(alive(pid));
		parent.kill("SIGKILL");
		await until("the server's end", () => !alive(pid));
	} finally {
		await pages.stop();
		for (const [k, v] of Object.entries(was)) {
			if (v === undefined) delete process.env[k];
			else process.env[k] = v;
		}
	}
});
