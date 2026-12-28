#!/bin/sh
# deep-research installer — Linux, macOS, WSL2, Termux.
# Downloads the latest release binary from GitHub into ~/.local/bin
# (/usr/local/bin as root, $PREFIX/bin on Termux). DEEP_RESEARCH_MODIFY_PATH=1
# also adds ~/.local/bin to PATH in the shell's startup files.
set -eu

repo=juanhuttemann/deep-research

# Colour only on a terminal: piped into a log, escapes are noise. NO_COLOR
# (https://no-color.org) turns it off. curl | sh leaves stdout the terminal.
if [ -t 1 ] && [ -z "${NO_COLOR:-}" ] && [ "${TERM:-}" != dumb ]; then
  bold=$(printf '\033[1m') dim=$(printf '\033[2m') red=$(printf '\033[31m')
  green=$(printf '\033[32m') yellow=$(printf '\033[33m') cyan=$(printf '\033[36m')
  reset=$(printf '\033[0m')
else
  bold='' dim='' red='' green='' yellow='' cyan='' reset=''
fi

step() { printf '  %s✓%s %s\n' "$green" "$reset" "$*"; }
note() { printf '  %s!%s %s\n' "$yellow" "$reset" "$*" >&2; }
fail() {
  printf '  %s✗ %s%s\n' "$red" "$*" "$reset" >&2
  exit 1
}
# tilde shows a path under $HOME as ~/…, the way it is typed.
tilde() { case "$1" in "$HOME"/*) printf '~/%s' "${1#"$HOME"/}" ;; *) printf '%s' "$1" ;; esac; }

printf '\n  %sdeep-research%s installer\n\n' "$bold" "$reset"

os=$(uname -s)
case "$os" in
  Linux*) os=linux ;;
  Darwin*) os=darwin ;;
  *) fail "unsupported OS: $os (on Windows use install.ps1)" ;;
esac

arch=$(uname -m)
case "$arch" in
  x86_64 | amd64) arch=amd64 ;;
  aarch64 | arm64) arch=arm64 ;;
  *) fail "unsupported architecture: $arch" ;;
esac

# A trailing slash in $HOME would spell the default folder as $HOME//.local/bin,
# and a PATH holding it as $HOME/.local/bin would not match.
home=${HOME%/}
if [ -n "${DEEP_RESEARCH_BIN_DIR:-}" ]; then
  bin_dir=$DEEP_RESEARCH_BIN_DIR
elif [ -n "${TERMUX_VERSION:-}" ]; then
  bin_dir=${PREFIX:?}/bin
elif [ "$(id -u)" = 0 ]; then
  bin_dir=/usr/local/bin
else
  bin_dir=$home/.local/bin
fi

asset="deep-research_${os}_${arch}.tar.gz"
url="https://github.com/$repo/releases/latest/download/$asset"
sum_url="https://github.com/$repo/releases/latest/download/deep-research_checksums.txt"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

# Keep the release filename: sha256sum -c resolves it relative to $tmp.
curl -fsSL "$url" -o "$tmp/$asset" || fail "could not download $url"
step "downloaded $asset"

# A release without a matching checksum is not safe to install.
curl -fsSL "$sum_url" -o "$tmp/checksums.txt" || fail "could not download the checksums"
line=$(awk -v asset="$asset" '$2 == asset { print }' "$tmp/checksums.txt")
[ "$(printf '%s\n' "$line" | awk 'NF { count++ } END { print count + 0 }')" = 1 ] ||
  fail "expected exactly one checksum for $asset — aborting"
# The tools' own "OK" line is dropped for ours; a mismatch still fails.
if command -v sha256sum >/dev/null 2>&1; then
  (cd "$tmp" && printf '%s\n' "$line" | sha256sum -c - >/dev/null) || fail "checksum mismatch for $asset — aborting"
elif command -v shasum >/dev/null 2>&1; then
  (cd "$tmp" && printf '%s\n' "$line" | shasum -a 256 -c - >/dev/null) || fail "checksum mismatch for $asset — aborting"
else
  fail "sha256sum or shasum is required — aborting"
fi
step "checksum verified"

tar -xzf "$tmp/$asset" -C "$tmp"

# The version it replaces, so an upgrade says so.
old=''
if [ -x "$bin_dir/drsh" ]; then
  old=$("$bin_dir/drsh" --version 2>/dev/null | awk '{ print $NF }') || old=''
fi

mkdir -p "$bin_dir"
mv "$tmp/drsh" "$bin_dir/drsh"
chmod +x "$bin_dir/drsh"
# The command was deep-research before it was renamed drsh. Left in place,
# that binary would stay on the old release, and its update cannot install
# the new one.
if [ -f "$bin_dir/deep-research" ]; then
  rm -f "$bin_dir/deep-research"
  step "removed $(tilde "$bin_dir")/deep-research ${dim}(the command is drsh now)${reset}"
fi

new=$("$bin_dir/drsh" --version 2>/dev/null | awk '{ print $NF }') || new=''
if [ -n "$old" ] && [ -n "$new" ] && [ "$old" != "$new" ]; then
  step "updated drsh ${dim}$old →${reset} ${bold}$new${reset} in $(tilde "$bin_dir")"
else
  step "installed drsh ${bold}${new}${reset} to $(tilde "$bin_dir")"
fi

# path_hint says how to put bin_dir on PATH by hand.
path_hint() {
  case "${SHELL:-}" in
    */zsh) rc='~/.zshrc' ;;
    */fish) rc='' ;;
    *) rc='~/.bashrc' ;;
  esac
  echo >&2
  note "$(tilde "$bin_dir") is not on your PATH. Add it with:"
  if [ -z "$rc" ]; then
    printf '      %sfish_add_path %s%s\n' "$cyan" "$bin_dir" "$reset" >&2
  else
    # $HOME left unexpanded: the line is copied into a shell's rc file.
    dir=$bin_dir
    case "$dir" in "$HOME"/*) dir="\$HOME/${dir#"$HOME"/}" ;; esac
    printf '      %secho '"'"'export PATH="%s:$PATH"'"'"' >> %s%s\n' "$cyan" "$dir" "$rc" "$reset" >&2
  fi
}

# The block added to a startup file, found again by its marker so a
# reinstall does not add it twice. The line does nothing where the folder is
# on PATH already: Ubuntu's ~/.profile sources ~/.bashrc, and both may have it.
marker='# Added by the drsh installer: ~/.local/bin on PATH.'
sh_line='case ":$PATH:" in *":${HOME%/}/.local/bin:"*) ;; *) export PATH="${HOME%/}/.local/bin:$PATH" ;; esac'
fish_line='contains -- "$HOME/.local/bin" $PATH; or set -gx PATH "$HOME/.local/bin" $PATH'

# startup_files lists, one per line, the files the user's shell reads when a
# terminal opens: bash reads ~/.bashrc in a terminal (Linux) and its first
# login file in a login shell (macOS Terminal, ssh); a login file created
# where ~/.profile exists would hide ~/.profile. Nothing for other shells:
# sh, dash and ksh read ~/.profile only as login shells, and a terminal's
# usually is not, so a line there would not reach the next terminal.
startup_files() {
  case "${SHELL:-}" in
    */bash)
      login=$HOME/.profile
      for f in "$HOME/.bash_profile" "$HOME/.bash_login" "$HOME/.profile"; do
        if [ -f "$f" ]; then login=$f && break; fi
      done
      printf '%s\n%s\n' "$HOME/.bashrc" "$login"
      ;;
    */zsh) printf '%s\n' "${ZDOTDIR:-$HOME}/.zshrc" ;;
    */fish) printf '%s\n' "${XDG_CONFIG_HOME:-$HOME/.config}/fish/conf.d/drsh.fish" ;;
  esac
}

# add_block appends the PATH block to a file unless it is there already,
# and records which it was in added.
add_block() {
  if [ -f "$1" ] && grep -qF "$marker" "$1"; then return 0; fi
  line=$sh_line
  case "$1" in *.fish) line=$fish_line ;; esac
  mkdir -p "$(dirname "$1")" && printf '\n%s\n%s\n' "$marker" "$line" >>"$1" && added=1
}

# add_to_path puts ~/.local/bin on PATH in the shell's startup files, for
# DEEP_RESEARCH_MODIFY_PATH=1 (the Pi extension's "add it to PATH"); where
# it cannot, it fails, and path_hint says how.
add_to_path() {
  files=$(startup_files)
  if [ -z "$files" ]; then
    note "not sure which file ${SHELL:-your shell} reads at startup"
    return 1
  fi
  # Every file is tried, but one not written fails the whole: bash in a
  # terminal reads ~/.bashrc only, so the others would not reach it.
  done_in='' added='' failed=''
  while IFS= read -r f; do
    if add_block "$f" 2>/dev/null; then
      done_in="${done_in:+$done_in, }$(tilde "$f")"
    else
      note "could not write $(tilde "$f")"
      failed=1
    fi
  done <<FILES
$files
FILES
  [ -n "$done_in" ] || return 1
  if [ -n "$added" ]; then
    step "added ~/.local/bin to your PATH in $done_in"
  else
    step "~/.local/bin is already added to your PATH in $done_in"
  fi
  [ -z "$failed" ] || return 1
  note "open a new terminal to run drsh there"
}

case ":$PATH:" in
  *":$bin_dir:"*) ;;
  *)
    # The default folder only: a block for any other would have to quote an
    # arbitrary path into each shell's syntax.
    if [ "${DEEP_RESEARCH_MODIFY_PATH:-}" = 1 ] && [ "$bin_dir" = "$home/.local/bin" ]; then
      add_to_path || path_hint
    else
      path_hint
    fi
    ;;
esac

if [ -n "$old" ]; then
  printf '\n  %sAll set.%s Your settings are kept.\n\n' "$bold" "$reset"
else
  printf '\n  %sGet started%s\n' "$bold" "$reset"
  printf '    %sdrsh setup%s                pick a model and a web search\n' "$cyan" "$reset"
  printf '    %sdrsh -p "your question"%s   research it\n' "$cyan" "$reset"
  printf '    %sdrsh doctor%s               check the setup if something is off\n\n' "$cyan" "$reset"
fi
