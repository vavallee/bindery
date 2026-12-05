#!/usr/bin/env bash
# commit-identity-guard.sh: fail when a commit in BASE..HEAD was made under a
# misconfigured machine identity (#4309).
#
# Usage: commit-identity-guard.sh BASE HEAD
#
#   BASE  the commit the branch starts from (in CI, the PR's base SHA)
#   HEAD  the branch tip (in CI, the PR's head SHA)
#
# Both are required and must be non-empty. There is no default: origin/main
# is a fork's own main, often behind upstream, and would put upstream commits
# in the range.
#
# Checks the author and the committer of every commit reachable from HEAD and
# not from BASE, merge commits included. An identity is refused when:
#   * the name is "root" or "mayor"
#   * the email starts with "root@"
#   * the email ends with ".localdomain" or "@localhost"
# Names and emails are compared case-insensitively.
#
# A blocklist on purpose: an allowlist of people would fail every first time
# contributor. History on main holds 45 commits by root@<host>.localdomain and
# 20 by mayor, all from April and May 2026; this keeps that from repeating.
#
# Exits 0 when every commit passes, 1 when one is refused or the range cannot
# be read. An empty range also fails: passing when nothing was checked would
# hide a wrong range (BASE and HEAD equal or swapped), so it fails loudly.
set -euo pipefail

fail() {
  echo "commit-identity-guard: $*" >&2
  exit 1
}

[ "$#" -eq 2 ] || fail "usage: $0 BASE HEAD"
[ -n "$1" ] || fail "BASE is empty"
[ -n "$2" ] || fail "HEAD is empty"
base=$1
head=$2

for rev in "$base" "$head"; do
  git rev-parse --verify --quiet --end-of-options "$rev^{commit}" >/dev/null ||
    fail "cannot resolve '$rev' to a commit (is the history fetched? CI needs fetch-depth: 0)"
done

# bad_identity NAME EMAIL: print why the identity is refused, or nothing.
bad_identity() {
  local name email
  # tr, not ${1,,}: the stock bash on macOS is 3.2.
  name=$(printf '%s' "$1" | tr '[:upper:]' '[:lower:]')
  email=$(printf '%s' "$2" | tr '[:upper:]' '[:lower:]')
  case "$name" in
    root | mayor) echo "name is '$1'" && return ;;
  esac
  case "$email" in
    root@*) echo "email is root@" ;;
    *.localdomain) echo "email ends with .localdomain" ;;
    *@localhost) echo "email ends with @localhost" ;;
  esac
}

# %an/%ae and %cn/%ce are the raw identities, not rewritten by .mailmap.
# Fields are split on the ASCII unit separator, which git does not put in an
# identity on its own.
# Oldest first, the order the commits were made in.
log=$(git log --reverse --topo-order --no-show-signature --format='%H%x1f%an%x1f%ae%x1f%cn%x1f%ce' \
  --end-of-options "$base..$head") || fail "git log $base..$head failed"
[ -n "$log" ] || fail "no commits in $base..$head; refusing to pass without checking"

checked=0
refused=0
while IFS=$'\x1f' read -r sha an ae cn ce; do
  checked=$((checked + 1))
  ok=1
  for role in author committer; do
    if [ "$role" = author ]; then name=$an email=$ae; else name=$cn email=$ce; fi
    reason=$(bad_identity "$name" "$email")
    if [ -n "$reason" ]; then
      echo "FAIL  ${sha:0:8}  $role $name <$email>: $reason"
      ok=0
    fi
  done
  if [ "$ok" -eq 1 ]; then
    echo "ok    ${sha:0:8}  $an <$ae>"
  else
    refused=$((refused + 1))
  fi
done <<<"$log"

if [ "$refused" -ne 0 ]; then
  # Points at what to fix without a copy-paste rewrite: a recipe that rebases
  # from some revision also replays, and can re-author, commits that are not
  # the flagged ones (merged-in upstream work, merges, root commits).
  cat <<'REMEDY'

────────────────────────────────────────────────────────────────
The commits marked FAIL were made under a machine identity (root,
mayor, a .localdomain or @localhost address). Git falls back to the
login and host name when user.name and user.email are not set.

Set your identity for this repository:

  git config user.name  "Your Name"
  git config user.email "you@example.com"

Then amend the FAIL commits, and only those; leave every other
commit as it is. For an older commit, amend it during an
interactive rebase; if the branch has merge commits, use
git rebase -i --rebase-merges (a plain rebase drops merges and
rewrites the commits they brought in). Add --allow-empty if the
commit is empty.

  * FAIL on author, a commit you wrote:
      git commit --amend --no-edit --reset-author -s
  * FAIL on author, someone else's commit: put back their real
    identity (and have them sign off), or ask them to fix it:
      git commit --amend --no-edit --author="Name <email>"
  * FAIL on committer only: the author is right. Amend without
    --reset-author (git commit --amend --no-edit); that keeps the
    original author and makes you the committer.

See --reset-author in https://git-scm.com/docs/git-commit and
INTERACTIVE MODE in https://git-scm.com/docs/git-rebase
────────────────────────────────────────────────────────────────
REMEDY
  echo "$refused of $checked commit(s) refused." >&2
  exit 1
fi

echo
echo "All $checked commit(s) have a real identity."
