import assert from "node:assert/strict";
import { chmodSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "node:test";
import { serve } from "./helpers.ts";
import { findDrsh, installCommand, installedBin, runInstaller, which } from "../src/install.ts";

const unix = process.platform !== "win32";

test("the offer shows drsh's install command for each platform", () => {
	assert.equal(installCommand("linux"), "curl -fsSL https://raw.githubusercontent.com/juanhuttemann/deep-research/main/scripts/install.sh | bash");
	assert.equal(installCommand("win32"), "iex (irm https://raw.githubusercontent.com/juanhuttemann/deep-research/main/scripts/install.ps1)");
});

// The installer's own rules for where drsh goes (scripts/install.sh and
// install.ps1); a drift between them and this leaves a drsh just installed
// unfound.
test("installedBin follows the installer's directory rules", () => {
	assert.equal(installedBin({ HOME: "/h" }, "linux", 1000), "/h/.local/bin/drsh");
	assert.equal(installedBin({ HOME: "/h", DEEP_RESEARCH_BIN_DIR: "/opt/b" }, "darwin", 1000), "/opt/b/drsh");
	assert.equal(installedBin({ HOME: "/h", DEEP_RESEARCH_BIN_DIR: "/opt/b" }, "linux", 0), "/usr/local/bin/drsh", "root overrides the dir");
	assert.equal(installedBin({ TERMUX_VERSION: "1", PREFIX: "/data/usr" }, "linux", 0), "/data/usr/bin/drsh", "Termux overrides root");
	assert.equal(installedBin({ TERMUX_VERSION: "1" }, "linux", 1000), undefined, "install.sh fails there");
	assert.ok(installedBin({ HOME: "/h", DEEP_RESEARCH_BIN_DIR: "rel" }, "linux", 1000)?.startsWith("/"), "always absolute");
	assert.equal(installedBin({ LOCALAPPDATA: "C:\\Users\\u\\AppData\\Local" }, "win32"), "C:\\Users\\u\\AppData\\Local\\deep-research\\drsh.exe");
	assert.equal(installedBin({ localappdata: "C:\\L" }, "win32"), "C:\\L\\deep-research\\drsh.exe", "any case");
	assert.equal(installedBin({ DEEP_RESEARCH_BIN_DIR: "D:\\b", LOCALAPPDATA: "C:\\L" }, "win32"), "D:\\b\\drsh.exe");
});

function exe(file: string, mode = 0o755): void {
	writeFileSync(file, "");
	chmodSync(file, mode);
}

test("which finds a file this user can run on PATH only", { skip: !unix || process.getuid?.() === 0 }, () => {
	const a = mkdtempSync(join(tmpdir(), "pi-dr-a-"));
	const b = mkdtempSync(join(tmpdir(), "pi-dr-b-"));
	try {
		mkdirSync(join(a, "drsh"));
		exe(join(b, "drsh"), 0o644);
		assert.equal(which("drsh", { PATH: `:${a}:${b}` }, "linux"), undefined, "a directory, a file that does not run, the current directory");
		chmodSync(join(b, "drsh"), 0o001);
		assert.equal(which("drsh", { PATH: b }, "linux"), undefined, "executable by others, not by this user");
		chmodSync(join(b, "drsh"), 0o755);
		assert.equal(which("drsh", { PATH: `${a}:${b}` }, "linux"), join(b, "drsh"));
	} finally {
		rmSync(a, { recursive: true, force: true });
		rmSync(b, { recursive: true, force: true });
	}
});

// Spawn with no shell runs drsh.exe, never a drsh.cmd earlier on PATH; a
// lookup that took PATHEXT's .cmd named a file the run would not start.
test("which on Windows searches as spawn does", { skip: unix }, () => {
	const a = mkdtempSync(join(tmpdir(), "pi-dr-a-"));
	const b = mkdtempSync(join(tmpdir(), "pi-dr-b-"));
	try {
		writeFileSync(join(a, "drsh.cmd"), "");
		writeFileSync(join(b, "drsh.exe"), "");
		assert.equal(which("drsh", { Path: `${a};${b}`, PATHEXT: ".CMD;.EXE" }, "win32"), join(b, "drsh.exe"));
	} finally {
		rmSync(a, { recursive: true, force: true });
		rmSync(b, { recursive: true, force: true });
	}
});

test("findDrsh: DRSH_BIN, then PATH, then where the installer put it", { skip: !unix }, () => {
	const home = mkdtempSync(join(tmpdir(), "pi-dr-home-"));
	const path = mkdtempSync(join(tmpdir(), "pi-dr-path-"));
	try {
		const env = { HOME: home, PATH: path };
		assert.equal(findDrsh({ ...env, DRSH_BIN: "/opt/drsh" }, "linux", 1000), "/opt/drsh");
		assert.equal(findDrsh(env, "linux", 1000), undefined, "none");
		const installed = join(home, ".local", "bin", "drsh");
		mkdirSync(join(home, ".local", "bin"), { recursive: true });
		exe(installed);
		assert.equal(findDrsh(env, "linux", 1000), installed, "installed off PATH");
		exe(join(path, "drsh"));
		assert.equal(findDrsh(env, "linux", 1000), join(path, "drsh"), "PATH first, as its full path");
	} finally {
		rmSync(home, { recursive: true, force: true });
		rmSync(path, { recursive: true, force: true });
	}
});

// curl -fsSL … | sh exits 0 when curl fails, sh having read nothing: the
// offer said drsh was installed when nothing was.
test("runInstaller fails when the installer cannot be downloaded, and reports its exit", { skip: !unix }, async () => {
	const missing = await serve(undefined);
	try {
		await assert.rejects(runInstaller({ base: missing.base }), /could not download drsh's installer: GET \S+\/install\.sh: 404/);
	} finally {
		missing.server.close();
	}
	const failing = await serve("echo nope >&2; exit 3\n");
	try {
		const r = await runInstaller({ base: failing.base });
		assert.equal(r.code, 3);
		assert.match(r.stderr, /nope/);
	} finally {
		failing.server.close();
	}
});

// A miss fell back to the bare name, which the system's own PATH search
// then resolved, empty entries and all: a drsh in the project Pi was
// started in ran.
test("findDrsh finds nothing where only the current directory has a drsh", { skip: !unix }, () => {
	const cwd = mkdtempSync(join(tmpdir(), "pi-dr-cwd-"));
	const was = process.cwd();
	try {
		exe(join(cwd, "drsh"));
		process.chdir(cwd);
		assert.equal(findDrsh({ HOME: cwd, PATH: ":/nonexistent:." }, "linux", 1000), undefined);
	} finally {
		process.chdir(was);
		rmSync(cwd, { recursive: true, force: true });
	}
});

// Stopped, the installer's shell went but the download it had started
// (curl, its child) did not, holding the run's output open until it ended.
test("a stopped installer stops with its children", { skip: !unix }, async () => {
	const { base, server } = await serve("sleep 30\necho never\n");
	try {
		const abort = new AbortController();
		setTimeout(() => abort.abort(), 300);
		const started = Date.now();
		const r = await runInstaller({ base, signal: abort.signal });
		assert.ok(r.aborted);
		assert.ok(Date.now() - started < 5_000, `took ${Date.now() - started}ms`);
	} finally {
		server.close();
	}
});
