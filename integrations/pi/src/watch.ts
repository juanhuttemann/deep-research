// Watching a run in the browser: a drsh serve of the extension's own, started
// when the user first asks to watch (/research-watch) and kept for the
// session, and the page it opens on one run. drsh copies a run's events to
// its live spool when live_runs is on; serve reads them there. What is in the
// spool, and which run is which, is drsh's to know: this names a run by its
// reports folder, which is its own.

import { spawn, type ChildProcess } from "node:child_process";
import { mkdirSync } from "node:fs";
import { request } from "node:http";
import { createInterface } from "node:readline";

export const watchCommand = "/research-watch";

// watchNeeds is the first drsh with a page for one run.
export const watchNeeds = "0.77.0";

const liveRuns = "DEEP_RESEARCH_LIVE_RUNS";

// optedOut is whether the user's environment turns live_runs off, read as
// drsh reads it: set, and to nothing that means true.
export function optedOut(env: NodeJS.ProcessEnv = process.env): boolean {
	const v = env[liveRuns];
	return Boolean(v) && !/^(1|t|T|TRUE|true|True)$/.test(v!);
}

// watchEnv has drsh copy a run's events for the page, or watch for them.
export const watchEnv = { [liveRuns]: "true" };

// parseRunPages is whether this drsh has pages for one run, from `drsh
// settings`: a drsh that does not say has none.
export function parseRunPages(json: string): boolean {
	return (JSON.parse(json) as { run_pages?: unknown }).run_pages === true;
}

export interface Opened {
	url: string;
	// opened is whether a browser was opened on url: not on a machine with
	// no display, where the user opens it.
	opened: boolean;
}

interface Serving {
	child: ChildProcess;
	url: Promise<string>;
	exited: Promise<void>;
}

const startMs = 20_000;
const requestMs = 10_000;
const stopMs = 2_000;

export class RunPages {
	#serving: Serving | undefined;
	#shown: { reports: string; url: string } | undefined;

	get running(): boolean {
		return this.#serving !== undefined;
	}

	// urlOf is the page open on the run of that reports folder, while the
	// server it is on lives.
	urlOf(reports: string): string | undefined {
		return this.#shown?.reports === reports ? this.#shown.url : undefined;
	}

	// open shows the run of that reports folder in the browser, starting the
	// server when there is none; undefined when drsh has no such run to show.
	async open(bin: string, root: string, reports: string): Promise<Opened | undefined> {
		const serving = (this.#serving ??= this.#start(bin, root));
		const r = await post(new URL("/api/open", await serving.url), { reports });
		if (r.status === 404) return undefined;
		if (r.status !== 200) throw new Error(r.body.trim() || `drsh serve answered ${r.status}`);
		const page = JSON.parse(r.body) as Opened;
		// Stopped meanwhile: the page's server is gone.
		if (this.#serving === serving) this.#shown = { reports, url: page.url };
		return page;
	}

	// stop ends the server, and says whether there was one. It is asked to by
	// closing its stdin, as Pi's own end would, and killed if it does not.
	async stop(): Promise<boolean> {
		const s = this.#serving;
		if (!s) return false;
		this.#forget(s);
		s.child.stdin?.end();
		const killer = setTimeout(() => s.child.kill("SIGKILL"), stopMs);
		await s.exited;
		clearTimeout(killer);
		return true;
	}

	#forget(s: Serving): void {
		if (this.#serving !== s) return;
		this.#serving = undefined;
		this.#shown = undefined;
	}

	#start(bin: string, root: string): Serving {
		// The reports folder is drsh serve's to list and launch into: its
		// default, ./reports, would be made in the user's project.
		mkdirSync(root, { recursive: true });
		const child = spawn(bin, ["serve", "--managed", "--no-open", "--addr=127.0.0.1:0", `--reports=${root}`], {
			env: { ...process.env, ...watchEnv, NO_COLOR: "1" },
			stdio: ["pipe", "pipe", "pipe"],
			windowsHide: true,
		});
		// A server that died has a broken pipe for stdin: its exit says it.
		child.stdin.on("error", () => {});
		let stderr = "";
		child.stderr.setEncoding("utf8");
		child.stderr.on("data", (d: string) => {
			stderr = (stderr + d).slice(-2_000);
		});
		let failed = "";
		const exited = new Promise<void>((resolve) => {
			child.once("error", (err) => {
				failed = err.message;
				resolve();
			});
			child.once("close", () => resolve());
		});
		const url = new Promise<string>((resolve, reject) => {
			const late = setTimeout(() => {
				failed = "it did not start in time";
				child.kill("SIGKILL");
			}, startMs);
			createInterface({ input: child.stdout }).on("line", (line) => {
				try {
					const at = (JSON.parse(line) as { url?: unknown }).url;
					if (typeof at !== "string") return;
					clearTimeout(late);
					resolve(at);
				} catch {
					// not the line
				}
			});
			void exited.then(() => {
				clearTimeout(late);
				reject(new Error(`drsh serve stopped: ${failed || stderr.trim() || "it said nothing"}`));
			});
		});
		// Whoever waits on it hears of a failure; with nobody waiting it is
		// not an unhandled rejection.
		url.catch(() => {});
		const s = { child, url, exited };
		void exited.then(() => this.#forget(s));
		return s;
	}
}

// post is node:http's and not fetch: a proxy set for fetch would be sent a
// request meant for this machine.
function post(url: URL, body: unknown): Promise<{ status: number; body: string }> {
	return new Promise((resolve, reject) => {
		const req = request(url, { method: "POST", agent: false, headers: { "Content-Type": "application/json" }, timeout: requestMs }, (res) => {
			let text = "";
			res.setEncoding("utf8");
			res.on("data", (d: string) => {
				text += d;
			});
			res.on("error", reject);
			res.on("end", () => resolve({ status: res.statusCode ?? 0, body: text }));
		});
		req.on("timeout", () => req.destroy(new Error("drsh serve did not answer")));
		req.on("error", reject);
		req.end(JSON.stringify(body));
	});
}
