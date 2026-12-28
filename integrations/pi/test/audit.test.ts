import assert from "node:assert/strict";
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { test } from "node:test";
import { stripVTControlCharacters } from "node:util";
import { CustomMessageComponent, initTheme } from "@earendil-works/pi-coding-agent";
import { auditArgs, auditText, maxAuditChars, parseAudit } from "../src/audit.ts";
import { fakeDrsh, tempDir } from "./helpers.ts";

const printed = (stdout: string, over: object = {}) => ({ stdout, stderr: "", code: 0, aborted: false, ...over });

test("the command line holds only the filters that narrow, and the run after --", () => {
	assert.deepEqual(auditArgs("-r.json", {}), ["audit", "--no-color", "--", "-r.json"]);
	assert.deepEqual(auditArgs("/r.json", { claims: "all", sources: "all" }), ["audit", "--no-color", "--", "/r.json"]);
	assert.deepEqual(auditArgs("/r.json", { claims: "supported", sources: "unread" }), ["audit", "--no-color", "--claims=supported", "--sources=unread", "--", "/r.json"]);
});

test("/research-audit reads its filters around a path that may hold spaces or be quoted", () => {
	assert.deepEqual(parseAudit(""), { run: undefined });
	assert.deepEqual(parseAudit("--claims unconfirmed"), { claims: "unconfirmed", run: undefined });
	assert.deepEqual(parseAudit("--sources=Unread /my runs/a.json --claims supported"), { sources: "unread", claims: "supported", run: "/my runs/a.json" });
	assert.deepEqual(parseAudit('--claims all "/my --claims runs/a.json" --sources cited'), { claims: "all", sources: "cited", run: "/my --claims runs/a.json" });
	assert.deepEqual(parseAudit("bob's runs/a.json --sources cited"), { sources: "cited", run: "bob's runs/a.json" });
	assert.throws(() => parseAudit("--claims"), /--claims needs one of all, unconfirmed, supported/);
	assert.throws(() => parseAudit("--claims --sources cited"), /--claims needs one of/);
	assert.throws(() => parseAudit("--sources read"), /--sources needs one of all, cited, unread/);
	assert.throws(() => parseAudit("--latest"), /unknown option --latest\. Usage: \/research-audit/);
});

test("an audit over the cap is cut at a line end and says how much is shown", () => {
	const fits = "x".repeat(maxAuditChars);
	assert.equal(auditText(printed(fits), "r"), `Fact-check audit of r\n\n${fits}`);
	const line = "y".repeat(99);
	const long = Array(1000).fill(line).join("\n");
	const text = auditText(printed(long), "r");
	const [, body, note] = text.split("\n\n");
	assert.ok(body.length <= maxAuditChars && body.length > maxAuditChars - 100, String(body.length));
	assert.ok(body.split("\n").every((l) => l === line), "whole lines only");
	assert.ok(note.includes(`the first ${body.length} of ${long.length} characters`), note);
	assert.match(note, /filter claims \(unconfirmed or supported\) or sources \(cited or unread\)/);
});

test("a stop, an old drsh, one without the filters and a refusal are told apart", () => {
	assert.throws(() => auditText(printed("", { aborted: true, code: null }), "r"), /cancelled/);
	assert.throws(() => auditText(printed("", { code: 1, stderr: 'Error: unknown command "audit" for "drsh"' }), "r"), /drsh update.*0\.58\.0/);
	assert.throws(() => auditText(printed("", { code: 1, stderr: "Error: unknown flag: --claims" }), "r"), /drsh update.*0\.77\.0/);
	assert.throws(() => auditText(printed("", { code: 1, stderr: "Error: open r: no such file" }), "r"), /^Error: drsh audit: open r: no such file$/);
	assert.throws(() => auditText(printed(""), "r"), /no output/);
});

// session is the extension on the fake drsh, with its runs in a folder of
// its own and env set until end.
async function session(env: Record<string, string> = {}) {
	const dir = tempDir("pi-dr-audit-");
	const log = join(dir, "log");
	writeFileSync(log, "");
	const runs = join(dir, "runs");
	const vars: Record<string, string> = { FAKE_LOG: log, DEEP_RESEARCH_PI_RUNS: runs, DRSH_BIN: fakeDrsh, ...env };
	const was = Object.fromEntries(Object.keys(vars).map((k) => [k, process.env[k]]));
	Object.assign(process.env, vars);
	const commands = new Map<string, any>();
	const handlers = new Map<string, any>();
	const tools = new Map<string, any>();
	const entries: any[] = [];
	const notes: string[] = [];
	const sent: any[] = [];
	const renderers = new Map<string, any>();
	const { default: extension } = await import(`../src/index.ts?audit=${encodeURIComponent(dir)}`);
	extension({
		registerTool: (t: any) => tools.set(t.name, t),
		registerCommand: (n: string, c: any) => commands.set(n, c),
		on: (n: string, h: any) => handlers.set(n, h),
		appendEntry: () => {},
		sendMessage: (m: any) => sent.push(m),
		sendUserMessage: () => {},
		registerMessageRenderer: (t: string, r: any) => renderers.set(t, r),
	});
	const ctx: any = {
		hasUI: true,
		mode: "rpc",
		isIdle: () => true,
		modelRegistry: {},
		sessionManager: { getBranch: () => entries },
		ui: { notify: (t: string) => notes.push(t), select: async () => assert.fail("no picker was due"), setWidget: () => {}, setStatus: () => {} },
	};
	await handlers.get("session_start")({}, ctx);
	return {
		ctx, notes, sent, renderers, runs,
		save(name: string, run: object) {
			mkdirSync(join(runs, name), { recursive: true });
			const file = join(runs, name, `${name}.json`);
			writeFileSync(file, JSON.stringify(run));
			return file;
		},
		// last makes the run at json the session's last report.
		async last(json: string) {
			entries.push({ type: "custom", customType: "deep-research-run", data: { json } });
			await handlers.get("session_tree")({}, ctx);
		},
		tool: (params: object = {}, signal?: AbortSignal) => tools.get("research_audit").execute("1", params, signal, undefined, ctx),
		run: (args = "") => commands.get("research-audit").handler(args, ctx),
		audits: () => readFileSync(log, "utf8").split("\n").filter(Boolean).map((l) => JSON.parse(l)).filter((a) => a[0] === "audit"),
		async end() {
			await handlers.get("session_shutdown")?.({}, ctx);
			for (const [k, v] of Object.entries(was)) {
				if (v === undefined) delete process.env[k];
				else process.env[k] = v;
			}
		},
	};
}

test("research_audit reads the session's last report, or the run it is given", async () => {
	const s = await session();
	try {
		await assert.rejects(s.tool(), /no research run in this session has written a report yet/);
		const ice = s.save("ice", { question: "Why is ice blue?", report: "x" });
		const firn = s.save("firn", { question: "What is firn?", report: "x" });
		await s.last(ice);
		const r = await s.tool();
		assert.match(r.content[0].text, /Claim #1/);
		assert.equal(r.details.run, ice);
		await s.tool({ run: join(s.runs, "firn"), claims: "unconfirmed", sources: "cited" });
		assert.deepEqual(s.audits(), [
			["audit", "--no-color", "--", ice],
			["audit", "--no-color", "--claims=unconfirmed", "--sources=cited", "--", firn],
		]);
		await assert.rejects(s.tool({}, AbortSignal.abort()), /cancelled/);
		process.env.FAKE_AUDIT = "unfiltered";
		await assert.rejects(s.tool({ claims: "supported" }), /drsh update.*0\.77\.0/);
		assert.match((await s.tool({ claims: "all" })).content[0].text, /Claim #1/, "the whole audit needs no filter");
	} finally {
		delete process.env.FAKE_AUDIT;
		await s.end();
	}
});

test("/research-audit shows the same audit as the tool, cut the same way", async () => {
	const s = await session({ FAKE_AUDIT: "long" });
	try {
		const ice = s.save("ice", { question: "Why is ice blue?", report: "x" });
		await s.last(ice);
		await s.run("--claims unconfirmed");
		assert.equal(s.sent[0].customType, "deep-research-audit");
		assert.equal(s.sent[0].display, true);
		assert.equal(s.sent[0].content, (await s.tool({ claims: "unconfirmed" })).content[0].text);
		assert.match(s.sent[0].content, /\[cut: the first \d+ of \d+ characters/);
		await s.run("--claims none");
		assert.match(s.notes.at(-1) ?? "", /--claims needs one of/);
		process.env.FAKE_AUDIT = "old";
		await s.run(`"${ice}"`);
		assert.match(s.notes.at(-1) ?? "", /drsh update.*0\.58\.0/);
		assert.equal(s.sent.length, 1, "a failure is a notice, not a message");
	} finally {
		await s.end();
	}
});

test("/research-audit with no last report picks among the saved ones, instant runs too", async () => {
	const s = await session();
	try {
		const tides = s.save("tides", { question: "How do tides work?", report: "Gravity.", instant: true });
		s.ctx.ui.select = async (title: string, rows: string[]) => {
			assert.match(title, /Finished research reports/);
			assert.equal(rows.length, 1);
			return rows[0];
		};
		await s.run("--sources unread");
		assert.deepEqual(s.audits(), [["audit", "--no-color", "--sources=unread", "--", tides]]);
		assert.equal(s.sent.length, 1);
		// A last report whose file is gone is not one to show.
		await s.last(join(s.runs, "gone", "gone.json"));
		await s.run();
		assert.deepEqual(s.audits().at(-1), ["audit", "--no-color", "--", tides]);
		s.ctx.ui.select = async () => undefined;
		await s.run();
		assert.equal(s.audits().length, 2, "closing the list audits nothing");
	} finally {
		await s.end();
	}
});

test("/research-audit with nothing saved says so, and how to name a run", async () => {
	const s = await session();
	try {
		mkdirSync(s.runs, { recursive: true });
		await s.run();
		assert.match(s.notes.at(-1) ?? "", /no saved report was found[\s\S]*Usage: \/research-audit/);
		assert.equal(s.audits().length, 0);
	} finally {
		await s.end();
	}
});

// Pi draws a message as Markdown unless told otherwise, and a quote lost its
// backticks on screen while the message still held them.
test("/research-audit's message is drawn literally, Markdown characters and all", async () => {
	initTheme("dark");
	const s = await session();
	try {
		const quote = 'quote "the types `Seq` and **Seq2**, a_b_c, [1](x) and # one"';
		const content = `Fact-check audit of r\n\nCLAIMS (1)\n  Claim #1 · Supported\n    ${quote}\n      - indented`;
		const message: any = { role: "custom", customType: "deep-research-audit", content, display: true, timestamp: 0 };
		const drawn = (renderer?: any) => new CustomMessageComponent(message, renderer).render(120).map((l) => stripVTControlCharacters(l).trimEnd());
		assert.ok(!drawn().some((l) => l.includes(quote)), "the default would not do");
		const lines = drawn(s.renderers.get("deep-research-audit"));
		assert.deepEqual(lines.filter(Boolean).map((l) => l.slice(1)), content.split("\n").filter(Boolean));
	} finally {
		await s.end();
	}
});
