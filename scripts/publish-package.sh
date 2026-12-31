#!/usr/bin/env bash
# Commits generated package files to a package manager's git repository and
# pushes them (.github/workflows/packages.yml). Pushing the same files again
# does nothing, so a failed publish can be re-run.
#
#   DEPLOY_KEY=<ssh private key> publish-package.sh <git url> <branch> <message> <file>=<path in repo>...
set -euo pipefail

url=$1 branch=$2 message=$3
shift 3

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

# GitHub's published host key: what is pushed here is code people install, so
# an unknown host is refused, not trusted on first use.
cat >"$tmp/known_hosts" <<'KEYS'
github.com ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl
KEYS
(umask 077 && printf '%s\n' "${DEPLOY_KEY:-}" >"$tmp/key")
export GIT_SSH_COMMAND="ssh -F /dev/null -i $tmp/key -o IdentitiesOnly=yes -o StrictHostKeyChecking=yes -o UserKnownHostsFile=$tmp/known_hosts"

git clone --quiet "$url" "$tmp/repo"
for pair in "$@"; do
  mkdir -p "$(dirname "$tmp/repo/${pair#*=}")"
  cp "${pair%%=*}" "$tmp/repo/${pair#*=}"
done

cd "$tmp/repo"
git add -A
if git diff --cached --quiet; then
  echo "already published: $message"
  exit 0
fi
git -c user.name="Juan Huttemann" -c user.email="juanhuttemann@users.noreply.github.com" \
  commit --quiet -m "$message"
git push --quiet origin "HEAD:refs/heads/$branch"
echo "published: $message"
