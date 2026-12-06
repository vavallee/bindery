#!/usr/bin/env bash
# Tests for commit-identity-guard.sh. Run: bash scripts/ci/commit-identity-guard_test.sh
#
# Each case builds a throwaway git repository with real commits made under the
# identity in question, runs the guard on the commits after the base, and
# checks whether it accepts or refuses. The root and mayor identities are the
# ones in main's history. Set GUARD_TEST_VERBOSE=1 to print the guard's output
# for every case.
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
guard="$here/commit-identity-guard.sh"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

# Keep the caller's git config (signing, hooks, identity) out of the repos.
export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1

pass=0
failed=0
n=0
# Numbers every commit message, so two commits made in the same second with the
# same identity still get different hashes.
made=0

CLEAN='Jane Doe <jane@example.com>'
GITHUB='GitHub <noreply@github.com>'

# commit AUTHOR [COMMITTER]: make one empty commit in the current repo.
commit() {
  local author=$1 committer=${2:-$1} ae ce
  ae=${author##*<} ce=${committer##*<}
  GIT_AUTHOR_NAME=${author% <*} GIT_AUTHOR_EMAIL=${ae%>} \
    GIT_COMMITTER_NAME=${committer% <*} GIT_COMMITTER_EMAIL=${ce%>} \
    git commit -q --allow-empty -m "commit $((++made)) by $author"
}

# repo: start a new repository whose first commit is tagged base.
repo() {
  n=$((n + 1))
  mkdir "$tmp/$n"
  cd "$tmp/$n"
  git init -q -b main
  commit "$CLEAN"
  git tag base
}

# expect NAME WANT [GUARD_ARGS...]: run the guard in the current repo.
#   WANT is accept (exit 0), refuse (exit 1 naming a commit) or error (exit 1
#   with the guard's own message). GUARD_ARGS default to "base HEAD";
#   pass the single word NONE to run the guard with no arguments at all.
expect() {
  local name=$1 want=$2
  shift 2
  local args=("$@")
  [ "${#args[@]}" -gt 0 ] || args=(base HEAD)
  [ "${args[*]}" != NONE ] || args=()
  local got rc=0
  bash "$guard" ${args[@]+"${args[@]}"} >"$tmp/out" 2>&1 || rc=$?
  if [ "$rc" -eq 0 ]; then
    got=accept
  elif [ "$rc" -eq 1 ] && grep -q '^FAIL  ' "$tmp/out"; then
    got=refuse
  elif [ "$rc" -eq 1 ] && grep -q '^commit-identity-guard: ' "$tmp/out"; then
    got=error
  else
    got="exit $rc"
  fi
  if [ -n "${GUARD_TEST_VERBOSE:-}" ]; then sed 's/^/     /' "$tmp/out"; fi
  if [ "$got" = "$want" ]; then
    pass=$((pass + 1))
    echo "ok   $name"
  else
    failed=$((failed + 1))
    echo "FAIL $name: want $want, got $got"
    sed 's/^/     /' "$tmp/out"
  fi
}

# one AUTHOR WANT [COMMITTER]: a PR of one commit by AUTHOR.
one() {
  repo
  commit "$1" "${3:-$1}"
  expect "$1${3:+ committed by $3}" "$2"
}

one "$CLEAN" accept
one "$CLEAN" accept "$GITHUB"
one 'dependabot[bot] <49699333+dependabot[bot]@users.noreply.github.com>' accept
one 'Vincent Vallee <75899046+vavallee@users.noreply.github.com>' accept

# The identities in main's history.
one 'root <root@DESKTOP-H8MJMU1.localdomain>' refuse
one 'root <root@DARKWAVE2.localdomain>' refuse
one 'mayor <vavallee@protonmail.com>' refuse

# Each rule on its own.
one 'Jane Doe <root@example.com>' refuse
one 'Jane Doe <ROOT@Example.COM>' refuse
one 'root <jane@example.com>' refuse
one 'Mayor <jane@example.com>' refuse
one 'Jane Doe <jane@buildbox.localdomain>' refuse
one 'Jane Doe <jane@LOCALHOST>' refuse
one "$CLEAN" refuse 'root <root@buildbox.localdomain>'

# Lookalikes that are real addresses or names.
one 'Jane Doe <jane@localhost.example.com>' accept
one 'Jane Doe <jane@localdomain.example.com>' accept
one 'Jane Doe <rooted@example.com>' accept
one 'Jane Doe <jane.root@example.com>' accept
one 'Mayor Jane Doe <jane@example.com>' accept
one 'Groot <groot@example.com>' accept

repo
commit "$CLEAN"
commit 'root <root@DESKTOP-H8MJMU1.localdomain>'
commit "$CLEAN"
expect "one bad commit among clean ones" refuse
if grep -q "^FAIL  $(git rev-parse --short=8 HEAD~1)  author root" "$tmp/out"; then
  pass=$((pass + 1))
  echo "ok   names the refused commit"
else
  failed=$((failed + 1))
  echo "FAIL names the refused commit"
  sed 's/^/     /' "$tmp/out"
fi

# Two bad commits on one branch: both are reported.
repo
commit "$CLEAN"
commit 'mayor <vavallee@protonmail.com>'
commit "$CLEAN"
commit 'root <root@DARKWAVE2.localdomain>'
expect "two bad commits" refuse
if [ "$(grep -c '^FAIL  [0-9a-f]*  author ' "$tmp/out")" -eq 2 ]; then
  pass=$((pass + 1))
  echo "ok   reports both refused commits"
else
  failed=$((failed + 1))
  echo "FAIL reports both refused commits"
  sed 's/^/     /' "$tmp/out"
fi

# Only the committer is bad: the report says committer, not author, since
# the fix differs (amend without --reset-author keeps the author).
repo
commit 'Carol <carol@example.com>' 'root <root@box.localdomain>'
expect "committer only" refuse
if grep -q '^FAIL  [0-9a-f]*  committer root' "$tmp/out" && ! grep -q '^FAIL  [0-9a-f]*  author ' "$tmp/out"; then
  pass=$((pass + 1))
  echo "ok   reports the committer, not the author"
else
  failed=$((failed + 1))
  echo "FAIL reports the committer, not the author"
  sed 's/^/     /' "$tmp/out"
fi

repo
git checkout -q -b topic
commit "$CLEAN"
git checkout -q main
commit "$CLEAN"
GIT_AUTHOR_NAME=root GIT_AUTHOR_EMAIL=root@buildbox.localdomain \
  GIT_COMMITTER_NAME=root GIT_COMMITTER_EMAIL=root@buildbox.localdomain \
  git merge -q --no-ff --no-edit topic
expect "merge commit by root" refuse

# main already holds bad commits; a PR on top of it must not be blamed for them.
repo
commit 'root <root@DESKTOP-H8MJMU1.localdomain>'
commit 'mayor <vavallee@protonmail.com>'
git tag main-tip
commit "$CLEAN"
expect "bad commits only in the base" accept main-tip HEAD

repo
expect "empty range" error HEAD HEAD
expect "unknown revision" error base no-such-ref
expect "option as a revision" error --output=/dev/null HEAD
# An unset payload field reaches the script as an empty argument; it must not
# fall back to some other range.
commit "$CLEAN"
expect "both arguments empty" error "" ""
expect "empty BASE" error "" HEAD
expect "empty HEAD" error base ""
expect "no arguments" error NONE
expect "one argument" error base

echo
echo "$pass passed, $failed failed"
[ "$failed" -eq 0 ]
