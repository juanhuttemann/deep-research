import assert from "node:assert/strict";
import { chmodSync, existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { spawnSync } from "node:child_process";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { test } from "node:test";
import { here, serve } from "./helpers.ts";
import { canAddToPath, findDrsh, installCommand, installedBin, installerSaid, runInstaller, which } from "../src/install.ts";

const unix = process.platform !== "win32";

test("the offer shows drsh's install command for each platform", () => {
	assert.equal(installCommand("linux"), "curl -fsSL https://drsh.app/install.sh | bash");
	assert.equal(installCommand("win32"), "iex (irm https://drsh.app/install.ps1)");
});

// The installer's own rules for where drsh goes (scripts/install.sh and
// install.ps1); a drift between them and this leaves a drsh just installed
// unfound.
test("installedBin follows the installer's directory rules", () => {
	assert.equal(installedBin({ HOME: "/h" }, "linux", 1000), "/h/.local/bin/drsh");
	assert.equal(installedBin({ HOME: "/h", DEEP_RESEARCH_BIN_DIR: "/opt/b" }, "darwin", 1000), "/opt/b/drsh");
	assert.equal(installedBin({ HOME: "/h" }, "linux", 0), "/usr/local/bin/drsh", "root defaults to /usr/local/bin");
	assert.equal(installedBin({ HOME: "/h", DEEP_RESEARCH_BIN_DIR: "/opt/b" }, "linux", 0), "/opt/b/drsh", "DEEP_RESEARCH_BIN_DIR wins as root");
	assert.equal(installedBin({ TERMUX_VERSION: "1", PREFIX: "/data/usr" }, "linux", 0), "/data/usr/bin/drsh", "Termux overrides root");
	assert.equal(installedBin({ TERMUX_VERSION: "1", DEEP_RESEARCH_BIN_DIR: "/opt/b" }, "linux", 0), "/opt/b/drsh", "DEEP_RESEARCH_BIN_DIR wins on Termux");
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

// The offer to add drsh to PATH is made only where install.sh would act on
// it (DEEP_RESEARCH_MODIFY_PATH): an offer it ignored would promise a PATH
// it never set.
test("canAddToPath: unix, the installer's default folder off PATH, a shell it knows", () => {
	const env = { HOME: "/h", PATH: "/usr/bin:/bin", SHELL: "/bin/bash" };
	assert.equal(canAddToPath(env, "linux", 1000), true);
	assert.equal(canAddToPath({ ...env, SHELL: "/usr/bin/zsh" }, "darwin", 501), true);
	assert.equal(canAddToPath({ ...env, PATH: "/h/.local/bin:/bin" }, "linux", 1000), false, "on PATH already");
	assert.equal(canAddToPath({ ...env, SHELL: "/bin/tcsh" }, "linux", 1000), false, "startup files not known");
	assert.equal(canAddToPath({ ...env, SHELL: "/bin/dash" }, "linux", 1000), false, "~/.profile is read by login shells only");
	assert.equal(canAddToPath({ ...env, HOME: "/h/", PATH: "/h/.local/bin" }, "linux", 1000), false, "spelt as install.sh spells it");
	assert.equal(canAddToPath({ ...env, DEEP_RESEARCH_BIN_DIR: "/h/.local/bin" }, "linux", 1000), true, "the default folder, named");
	assert.equal(canAddToPath({ ...env, SHELL: undefined }, "linux", 1000), false);
	assert.equal(canAddToPath({ ...env, DEEP_RESEARCH_BIN_DIR: "/opt/b" }, "linux", 1000), false, "only the default folder");
	assert.equal(canAddToPath(env, "linux", 0), false, "root defaults to /usr/local/bin");
	assert.equal(canAddToPath({ ...env, DEEP_RESEARCH_BIN_DIR: "/h/.local/bin" }, "linux", 0), true, "explicit default dir as root");
	assert.equal(canAddToPath({ ...env, TERMUX_VERSION: "1", PREFIX: "/p" }, "linux", 1000), false);
	assert.equal(canAddToPath(env, "win32"), false, "install.ps1 adds it unasked");
});

// On success the PATH note went to stderr and the extension showed stdout's
// "installed" line only: drsh ran from Pi and nowhere else, and nothing
// said why.
test("installerSaid keeps what was installed and what it said about PATH", () => {
	const stdout = "\n  deep-research installer\n\n  ✓ downloaded x.tar.gz\n  ✓ checksum verified\n  ✓ installed drsh 9.9.9 to ~/.local/bin\n\n  Get started\n    drsh setup   pick a model\n";
	assert.equal(installerSaid(stdout, ""), "drsh: installed drsh 9.9.9 to ~/.local/bin");
	const hint = "\n  ! ~/.local/bin is not on your PATH. Add it with:\n      echo 'export PATH=\"$HOME/.local/bin:$PATH\"' >> ~/.bashrc\n";
	assert.equal(
		installerSaid(stdout, hint),
		"drsh: installed drsh 9.9.9 to ~/.local/bin\n~/.local/bin is not on your PATH. Add it with:\necho 'export PATH=\"$HOME/.local/bin:$PATH\"' >> ~/.bashrc",
	);
	assert.equal(
		installerSaid(`${stdout}  ✓ added ~/.local/bin to your PATH in ~/.bashrc, ~/.profile\n`, "  ! open a new terminal to run drsh there\n"),
		"drsh: installed drsh 9.9.9 to ~/.local/bin\nadded ~/.local/bin to your PATH in ~/.bashrc, ~/.profile\nopen a new terminal to run drsh there",
	);
	assert.equal(installerSaid("installed C:\\L\\deep-research\\drsh.exe\r\nnext: drsh setup\r\n", ""), "drsh: installed C:\\L\\deep-research\\drsh.exe", "install.ps1's");
	assert.equal(installerSaid("", ""), undefined);
});

// installSh runs the repository's install.sh in home, offline: a curl on
// PATH hands it a release made here, a drsh that prints its version.
function installSh(home: string, env: Record<string, string>, opts: { fakeRoot?: boolean } = {}) {
	const rel = mkdtempSync(join(tmpdir(), "pi-dr-rel-"));
	try {
		const os = process.platform === "darwin" ? "darwin" : "linux";
		const arch = process.arch === "arm64" ? "arm64" : "amd64";
		const asset = `deep-research_${os}_${arch}.tar.gz`;
		writeFileSync(join(rel, "drsh"), '#!/bin/sh\necho "drsh version 9.9.9"\n');
		chmodSync(join(rel, "drsh"), 0o755);
		const tar = spawnSync("tar", ["-czf", asset, "drsh"], { cwd: rel });
		assert.equal(tar.status, 0, String(tar.stderr));
		const sum = spawnSync("sh", ["-c", `sha256sum ${asset} 2>/dev/null || shasum -a 256 ${asset}`], { cwd: rel, encoding: "utf8" });
		writeFileSync(join(rel, "deep-research_checksums.txt"), sum.stdout);
		mkdirSync(join(rel, "bin"));
		writeFileSync(
			join(rel, "bin", "curl"),
			`#!/bin/sh\nwhile [ $# -gt 0 ]; do case "$1" in -o) out=$2; shift ;; http*) url=$1 ;; esac; shift; done\ncp "${rel}/\${url##*/}" "$out"\n`,
		);
		chmodSync(join(rel, "bin", "curl"), 0o755);
		if (opts.fakeRoot) {
			writeFileSync(join(rel, "bin", "id"), '#!/bin/sh\necho 0\n');
			chmodSync(join(rel, "bin", "id"), 0o755);
		}
		const r = spawnSync("sh", [join(here, "..", "..", "..", "scripts", "install.sh")], {
			env: { HOME: home, PATH: `${join(rel, "bin")}:/usr/bin:/bin`, ...env },
			encoding: "utf8",
		});
		assert.equal(r.status, 0, r.stderr);
		return r;
	} finally {
		rmSync(rel, { recursive: true, force: true });
	}
}

test("install.sh respects DEEP_RESEARCH_BIN_DIR as root and on Termux", { skip: !unix }, () => {
	const home = mkdtempSync(join(tmpdir(), "pi-dr-home-"));
	try {
		const rootDir = join(home, "custom-root-bin");
		installSh(home, { DEEP_RESEARCH_BIN_DIR: rootDir }, { fakeRoot: true });
		assert.equal(existsSync(join(rootDir, "drsh")), true);

		const termuxDir = join(home, "custom-termux-bin");
		installSh(home, { DEEP_RESEARCH_BIN_DIR: termuxDir, TERMUX_VERSION: "1" }, { fakeRoot: true });
		assert.equal(existsSync(join(termuxDir, "drsh")), true);
	} finally {
		rmSync(home, { recursive: true, force: true });
	}
});

// A fresh Ubuntu terminal did not find drsh in ~/.local/bin: ~/.profile
// adds it only when it existed at login, and the installer only said how.
// Asked to, it adds it in the startup files once, however often it runs.
test("install.sh adds ~/.local/bin to PATH in bash's startup files when asked, once", { skip: !unix || process.getuid?.() === 0 }, () => {
	const home = mkdtempSync(join(tmpdir(), "pi-dr-home-"));
	try {
		const first = installSh(home, { SHELL: "/bin/bash", DEEP_RESEARCH_MODIFY_PATH: "1" });
		assert.match(installerSaid(first.stdout, first.stderr) ?? "", /added ~\/\.local\/bin to your PATH in ~\/\.bashrc, ~\/\.profile\nopen a new terminal/);
		const again = installSh(home, { SHELL: "/bin/bash", DEEP_RESEARCH_MODIFY_PATH: "1" });
		assert.match(again.stdout, /already added to your PATH in ~\/\.bashrc, ~\/\.profile/);
		for (const f of [".bashrc", ".profile"]) {
			assert.equal(readFileSync(join(home, f), "utf8").split("# Added by the drsh installer").length, 2, `${f}: one block`);
		}
		// Both files read, as a login bash on Ubuntu does: drsh found, and
		// on PATH once.
		const sh = spawnSync("sh", ["-c", '. "$HOME/.profile"; . "$HOME/.bashrc"; command -v drsh; echo "$PATH"'], {
			env: { HOME: home, PATH: "/usr/bin:/bin" },
			encoding: "utf8",
		});
		const [found, path] = sh.stdout.trim().split("\n");
		assert.equal(found, join(home, ".local", "bin", "drsh"));
		assert.equal(path, `${join(home, ".local", "bin")}:/usr/bin:/bin`);
	} finally {
		rmSync(home, { recursive: true, force: true });
	}
});

// An existing ~/.bash_profile is what a login bash reads, not ~/.profile;
// a new ~/.bash_profile would have hidden ~/.profile.
test("install.sh adds to the login file bash reads", { skip: !unix || process.getuid?.() === 0 }, () => {
	const home = mkdtempSync(join(tmpdir(), "pi-dr-home-"));
	try {
		writeFileSync(join(home, ".bash_profile"), "");
		writeFileSync(join(home, ".profile"), "");
		installSh(home, { SHELL: "/usr/bin/bash", DEEP_RESEARCH_MODIFY_PATH: "1" });
		assert.match(readFileSync(join(home, ".bash_profile"), "utf8"), /export PATH="\$\{HOME%\/\}\/\.local\/bin:\$PATH"/);
		assert.equal(readFileSync(join(home, ".profile"), "utf8"), "");
	} finally {
		rmSync(home, { recursive: true, force: true });
	}
});

// Not asked, or unable to, the installer changes no startup file and says
// how to add the folder by hand.
test("install.sh only says how to add PATH when not asked or unable", { skip: !unix || process.getuid?.() === 0 }, () => {
	const home = mkdtempSync(join(tmpdir(), "pi-dr-home-"));
	try {
		const plain = installSh(home, { SHELL: "/bin/bash" });
		assert.match(plain.stderr, /not on your PATH\. Add it with:/);
		assert.equal(existsSync(join(home, ".bashrc")), false);
		assert.equal(existsSync(join(home, ".profile")), false);
		for (const shell of ["/bin/tcsh", "/bin/dash"]) {
			const unknown = installSh(home, { SHELL: shell, DEEP_RESEARCH_MODIFY_PATH: "1" });
			assert.match(unknown.stderr, new RegExp(`not sure which file ${shell} reads[\\s\\S]*Add it with:`));
		}
		assert.equal(existsSync(join(home, ".profile")), false);
		mkdirSync(join(home, "z", ".zshrc"), { recursive: true });
		const failed = installSh(home, { SHELL: "/bin/zsh", ZDOTDIR: join(home, "z"), DEEP_RESEARCH_MODIFY_PATH: "1" });
		assert.match(failed.stderr, /could not write ~\/z\/\.zshrc[\s\S]*Add it with:/);
		// One file not written does not stop the others, but a terminal's
		// bash reads ~/.bashrc only: it still says how.
		mkdirSync(join(home, ".bashrc"));
		const partly = installSh(home, { SHELL: "/bin/bash", DEEP_RESEARCH_MODIFY_PATH: "1" });
		assert.match(partly.stdout, /added ~\/\.local\/bin to your PATH in ~\/\.profile/);
		// .profile has it now: a .bashrc still unwritable adds nothing.
		const again = installSh(home, { SHELL: "/bin/bash", DEEP_RESEARCH_MODIFY_PATH: "1" });
		assert.match(again.stdout, /already added to your PATH in ~\/\.profile/);
		assert.match(partly.stderr, /could not write ~\/\.bashrc[\s\S]*Add it with:/);
		assert.doesNotMatch(partly.stderr, /open a new terminal/);
	} finally {
		rmSync(home, { recursive: true, force: true });
	}
});
