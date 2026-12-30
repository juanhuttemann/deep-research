package update

import (
	"os"
	"strings"
	"testing"
)

func TestManagerOfNamesTheOwnersUpgradeCommand(t *testing.T) {
	const latest = "https://github.com/juanhuttemann/deep-research/releases/latest/download/"
	for _, c := range []struct {
		name, exe, os, arch string
		owner, answer       string // the query that answers, and its output
		helper              string
		want                Manager
	}{
		{name: "cask on macOS", exe: "/opt/homebrew/Caskroom/drsh/1.0.0/drsh", os: "darwin", arch: "arm64",
			want: Manager{"Homebrew", "brew upgrade drsh"}},
		{name: "cask on Linux", exe: "/home/linuxbrew/.linuxbrew/Caskroom/drsh/1.0.0/drsh", os: "linux", arch: "amd64",
			want: Manager{"Homebrew", "brew upgrade drsh"}},
		{name: "deb", exe: "/usr/bin/drsh", os: "linux", arch: "arm64", owner: "dpkg-query", answer: "drsh: /usr/bin/drsh",
			want: Manager{"dpkg", "curl -fLO " + latest + "drsh_linux_arm64.deb && sudo dpkg -i drsh_linux_arm64.deb"}},
		{name: "Fedora", exe: "/usr/bin/drsh", os: "linux", arch: "amd64", owner: "rpm", answer: "drsh-1.0.0-1.x86_64", helper: "dnf",
			want: Manager{"rpm", "sudo dnf install " + latest + "drsh_linux_amd64.rpm"}},
		{name: "openSUSE", exe: "/usr/bin/drsh", os: "linux", arch: "arm64", owner: "rpm", answer: "drsh-1.0.0-1.aarch64", helper: "zypper",
			want: Manager{"rpm", "sudo zypper install --allow-unsigned-rpm " + latest + "drsh_linux_arm64.rpm"}},
		{name: "rpm alone", exe: "/usr/bin/drsh", os: "linux", arch: "amd64", owner: "rpm", answer: "drsh-1.0.0-1.x86_64",
			want: Manager{"rpm", "sudo rpm -U " + latest + "drsh_linux_amd64.rpm"}},
		{name: "AUR with a helper", exe: "/usr/bin/drsh", os: "linux", arch: "amd64", owner: "pacman", answer: "drsh-bin", helper: "yay",
			want: Manager{"pacman", "yay -S drsh-bin"}},
		{name: "AUR without one", exe: "/usr/bin/drsh", os: "linux", arch: "amd64", owner: "pacman", answer: "drsh-bin",
			want: Manager{"pacman", `cd "$(mktemp -d)" && git clone https://aur.archlinux.org/drsh-bin.git . && makepkg -si`}},
		{name: "copied to /usr/bin by hand", exe: "/usr/bin/drsh", os: "linux", arch: "amd64"},
		{name: "install script", exe: "/home/u/.local/bin/drsh", os: "linux", arch: "amd64"},
		{name: "macOS asks no Linux manager", exe: "/usr/local/bin/drsh", os: "darwin", arch: "arm64", owner: "rpm", answer: "x"},
	} {
		got := managerOf(c.exe, host{os: c.os, arch: c.arch,
			query: func(name string, args ...string) (string, bool) {
				if args[len(args)-1] != c.exe {
					t.Errorf("%s: %s asked about %q", c.name, name, args)
				}
				return c.answer, name == c.owner
			},
			has: func(name string) bool { return name == c.helper }})
		if got != c.want {
			t.Errorf("%s: got %+v, want %+v", c.name, got, c.want)
		}
	}
}

func TestQueryOfAMissingCommandIsNoAnswer(t *testing.T) {
	if out, ok := runQuery("drsh-no-such-command"); ok {
		t.Errorf("a missing command answered %q", out)
	}
}

// The upgrade commands download these files by name: a renamed package would
// leave every packaged drsh naming a file the release does not have.
func TestPackageFilesAreNamedAsTheReleaseNamesThem(t *testing.T) {
	config, err := os.ReadFile("../../.goreleaser.yml")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"package_name: drsh\n", `file_name_template: "{{ .PackageName }}_{{ .Os }}_{{ .Arch }}"`, "formats: [deb, rpm]",
	} {
		if !strings.Contains(string(config), want) {
			t.Errorf(".goreleaser.yml lacks %q, which packageFile's names follow", want)
		}
	}
	if got := packageFile("amd64", "deb"); got != "drsh_linux_amd64.deb" {
		t.Errorf("packageFile = %q", got)
	}
}
