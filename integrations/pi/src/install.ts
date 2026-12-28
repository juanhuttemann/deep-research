// Installing drsh for a user who has none. The extension does not ship
// drsh: where it is missing, it offers to run drsh's own installer, the
// one the README gives, so drsh lands where `drsh update` and the user's
// shell expect it. That installer may put it in a directory that is not on
// Pi's PATH (it says so, and the user may not have acted on it yet), so
// the extension looks there too.

import { accessSync, constants, statSync } from "node:fs";
import { mkdtemp, rm, writeFile } from "node:fs/promises";
import { homedir, tmpdir } from "node:os";
import { posix, win32 } from "node:path";
import { runPlain, type PlainResult } from "./runner.ts";

export const scriptsURL = "https://drsh.app";

type Env = Record<string, string | undefined>;

const pathOf = (platform: NodeJS.Platform) => (platform === "win32" ? win32 : posix);

// installCommand is the line a user would type to install drsh, as the
// README gives it, shown in the offer.
export function installCommand(platform: NodeJS.Platform = process.platform, base = scriptsURL): string {
	return platform === "win32" ? `iex (irm ${base}/install.ps1)` : `curl -fsSL ${base}/install.sh | bash`;
}

// installedBin is where drsh's installer puts drsh, by the installer's own
// rules (scripts/install.sh, install.ps1): $DEEP_RESEARCH_BIN_DIR when set;
// otherwise $PREFIX/bin on Termux (where install.sh fails without $PREFIX),
// /usr/local/bin as root, or ~/.local/bin. On Windows: $DEEP_RESEARCH_BIN_DIR,
// else %LOCALAPPDATA%\deep-research.
export function installedBin(env: Env = process.env, platform: NodeJS.Platform = process.platform, uid = process.getuid?.()): string | undefined {
	const p = pathOf(platform);
	if (platform === "win32") {
		const dir = get(env, "DEEP_RESEARCH_BIN_DIR") || (get(env, "LOCALAPPDATA") && p.join(get(env, "LOCALAPPDATA")!, "deep-research"));
		return dir ? p.resolve(dir, "drsh.exe") : undefined;
	}
	if (env.DEEP_RESEARCH_BIN_DIR) return p.resolve(env.DEEP_RESEARCH_BIN_DIR, "drsh");
	if (env.TERMUX_VERSION) return env.PREFIX ? p.resolve(env.PREFIX, "bin", "drsh") : undefined;
	if (uid === 0) return "/usr/local/bin/drsh";
	return p.resolve(p.join(env.HOME || homedir(), ".local", "bin"), "drsh");
}

// get reads a variable as Windows does, whatever its key's case.
function get(env: Env, name: string): string | undefined {
	const key = Object.keys(env).find((k) => k.toUpperCase() === name);
	return key === undefined ? undefined : env[key];
}

// executable says whether this user can run file: a file, and on unix one
// they have execute access to, not merely one with some execute bit set.
function executable(file: string, platform: NodeJS.Platform): boolean {
	try {
		if (!statSync(file).isFile()) return false;
		if (platform !== "win32") accessSync(file, constants.X_OK);
		return true;
	} catch {
		return false;
	}
}

// which is the file a name runs from PATH, searched as spawn searches it
// with no shell: on Windows libuv tries .com and .exe, not PATHEXT's .cmd
// or .bat. An empty entry (the current directory) is skipped: research
// must not run a drsh from whatever project Pi was started in.
export function which(name: string, env: Env = process.env, platform: NodeJS.Platform = process.platform): string | undefined {
	const p = pathOf(platform);
	const exts = platform === "win32" ? [".com", ".exe"] : [""];
	for (const dir of (get(env, "PATH") ?? "").split(platform === "win32" ? ";" : ":")) {
		if (!dir || !p.isAbsolute(dir)) continue;
		for (const e of exts) {
			const file = p.join(dir, name + e);
			if (executable(file, platform)) return file;
		}
	}
	return undefined;
}

// findDrsh is the drsh a run uses: DRSH_BIN when set, else drsh on PATH,
// else the one drsh's installer put where PATH does not reach; undefined
// when there is none. A drsh found is its full path, so a run starts the
// file found; the bare name would go back through the system's own PATH
// search, which takes the current directory where which() does not.
export function findDrsh(env: Env = process.env, platform: NodeJS.Platform = process.platform, uid = process.getuid?.()): string | undefined {
	if (env.DRSH_BIN) return env.DRSH_BIN;
	const onPath = which("drsh", env, platform);
	if (onPath) return onPath;
	const bin = installedBin(env, platform, uid);
	return bin && executable(bin, platform) ? bin : undefined;
}

// canAddToPath says whether drsh's installer can put its folder on PATH for
// the user, as install.sh does with DEEP_RESEARCH_MODIFY_PATH=1: unix, its
// default folder, a shell it knows the startup files of (install.sh's
// startup_files), and the folder not on PATH already. install.ps1 always
// adds its folder, and is not asked.
export function canAddToPath(env: Env = process.env, platform: NodeJS.Platform = process.platform, uid = process.getuid?.()): boolean {
	if (platform === "win32") return false;
	if (!/\/(bash|zsh|fish)$/.test(env.SHELL ?? "")) return false;
	// Spelt as install.sh spells it, which compares strings, not paths.
	const dir = `${(env.HOME || homedir()).replace(/\/$/, "")}/.local/bin`;
	if (env.DEEP_RESEARCH_BIN_DIR) {
		if (env.DEEP_RESEARCH_BIN_DIR !== dir) return false;
	} else if (env.TERMUX_VERSION || uid === 0) {
		return false;
	}
	return !(env.PATH ?? "").split(":").includes(dir);
}

export type InstallOptions = {
	platform?: NodeJS.Platform;
	base?: string;
	signal?: AbortSignal;
	// addToPath has install.sh add its folder to the shell's startup files;
	// without it, it does not, whatever Pi's own environment says.
	addToPath?: boolean;
};

// runInstaller downloads drsh's installer and runs it. It is fetched first
// and run from a file, not piped from curl into a shell as the README has it:
// a failed download piped into sh exits 0, and the run went on as if drsh
// were installed.
export async function runInstaller(o: InstallOptions = {}): Promise<PlainResult> {
	const platform = o.platform ?? process.platform;
	const name = platform === "win32" ? "install.ps1" : "install.sh";
	const url = `${o.base ?? scriptsURL}/${name}`;
	const res = await fetch(url, { signal: o.signal });
	if (!res.ok) throw new Error(`could not download drsh's installer: GET ${url}: ${res.status} ${res.statusText}`);
	const dir = await mkdtemp(pathOf(platform).join(tmpdir(), "drsh-install-"));
	try {
		const file = pathOf(platform).join(dir, name);
		await writeFile(file, await res.text());
		// -ExecutionPolicy Bypass for this process only: Windows' default
		// policy refuses any script file, where `iex (irm …)` evaluates a
		// string and is not asked.
		return platform === "win32"
			? await runPlain("powershell.exe", ["-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", file], { signal: o.signal })
			: await runPlain("sh", [file], { signal: o.signal, group: true, env: { DEEP_RESEARCH_MODIFY_PATH: o.addToPath ? "1" : "0" } });
	} finally {
		await rm(dir, { recursive: true, force: true });
	}
}

// installerSaid is what a Pi user is told of the installer's output: what it
// installed where, and what it said about PATH (the file it added the
// folder in, or how to add it), which is all its stderr holds when it
// succeeds. Its closing "Get started" (drsh setup, a model and search) is
// for drsh used on its own, not for Pi's runs.
export function installerSaid(stdout: string, stderr: string): string | undefined {
	const lines = stdout
		.split("\n")
		// install.ps1 says "installed …" with no tick.
		.filter((l) => /^\s*(✓ )?(installed|updated|added|~)/.test(l))
		.concat(stderr.split("\n"))
		.map((l) => l.replace(/^\s*[✓!]\s*/, "").trim())
		.filter(Boolean);
	return lines.length ? `drsh: ${lines.join("\n")}` : undefined;
}
