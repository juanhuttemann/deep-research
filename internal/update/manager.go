package update

import (
	"context"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// Manager is the package manager that installed this drsh, and the shell
// command that upgrades it there. The zero Manager is none: the install
// scripts' binary, or one put in place by hand.
type Manager struct {
	Name    string
	Upgrade string
}

// queryTimeout bounds each question to a package manager. They answer from
// local files; one that hangs must not hang drsh with it.
const queryTimeout = 5 * time.Second

// host is what detection asks of the machine, so tests can name an answer.
type host struct {
	os, arch string
	// query runs a command and returns its output; ok is false when the
	// command is missing, fails or times out.
	query func(name string, args ...string) (out string, ok bool)
	has   func(name string) bool
}

// ManagedBy says which package manager owns the running binary. Overwriting
// such a file leaves the manager's records naming a version that is no longer
// there, and its next upgrade undoes the change.
func ManagedBy() Manager {
	exe, err := resolvedExecutable()
	if err != nil {
		return Manager{}
	}
	return managerOf(exe, host{os: runtime.GOOS, arch: runtime.GOARCH, query: runQuery, has: hasCommand})
}

// managerOf asks the package managers rather than reading the path: a
// /usr/bin/drsh copied there by hand belongs to none of them. Homebrew is the
// exception: it keeps what it installs in folders of its own.
func managerOf(exe string, h host) Manager {
	if strings.Contains(exe, "/Caskroom/drsh/") || strings.Contains(exe, "/Cellar/drsh/") {
		return Manager{Name: "Homebrew", Upgrade: "brew upgrade drsh"}
	}
	if h.os != "linux" {
		return Manager{}
	}
	latest := defaultBaseURL + "/releases/latest/download/"
	if _, ok := h.query("dpkg-query", "-S", exe); ok {
		file := packageFile(h.arch, "deb")
		return Manager{Name: "dpkg", Upgrade: "curl -fLO " + latest + file + " && sudo dpkg -i " + file}
	}
	if _, ok := h.query("rpm", "-qf", exe); ok {
		return Manager{Name: "rpm", Upgrade: rpmUpgrade(latest+packageFile(h.arch, "rpm"), h.has)}
	}
	if pkg, ok := h.query("pacman", "-Qqo", exe); ok && pkg != "" {
		return Manager{Name: "pacman", Upgrade: aurUpgrade(pkg, h.has)}
	}
	return Manager{}
}

// packageFile is the release's Linux package, as .goreleaser.yml names it.
func packageFile(arch, format string) string {
	return binaryName + "_linux_" + arch + "." + format
}

// rpmUpgrade goes through the distribution's own tool where there is one:
// rpm 6 (Fedora) refuses the release's package on its own, as it is unsigned.
func rpmUpgrade(url string, has func(string) bool) string {
	switch {
	case has("dnf"):
		return "sudo dnf install " + url
	case has("zypper"):
		return "sudo zypper install --allow-unsigned-rpm " + url
	default:
		return "sudo rpm -U " + url
	}
}

// aurUpgrade uses the AUR helper that is installed, and otherwise the way
// that needs none: pacman alone cannot upgrade a package from the AUR. That
// way clones into a new folder each time, as git refuses to clone over the
// checkout an earlier install left behind.
func aurUpgrade(pkg string, has func(string) bool) string {
	for _, helper := range []string{"paru", "yay"} {
		if has(helper) {
			return helper + " -S " + pkg
		}
	}
	return `cd "$(mktemp -d)" && git clone https://aur.archlinux.org/` + pkg + ".git . && makepkg -si"
}

func runQuery(name string, args ...string) (string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), queryTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).Output()
	return strings.TrimSpace(string(out)), err == nil
}

func hasCommand(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}
