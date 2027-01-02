#!/usr/bin/env bash
# Tests for rerun-lost-runner.sh. Run: bash scripts/ci/rerun-lost-runner_test.sh
#
# gh and curl are replaced by scripts that answer from files, so each case says
# which jobs the run had and what their logs ended with, and checks whether the
# script asked for a re-run. The fake gh runs the script's own jq filter over a
# jobs.json in the shape of the GitHub API, so the filter is tested too.
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
script="$here/rerun-lost-runner.sh"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
mkdir "$tmp/bin"

cat >"$tmp/bin/gh" <<'FAKE'
#!/usr/bin/env bash
if [[ $1 == api ]]; then
  filter=
  for ((i = 1; i <= $#; i++)); do
    if [[ ${!i} == --jq ]]; then j=$((i + 1)); filter=${!j}; fi
  done
  jq -r "$filter" "$CASE_DIR/jobs.json" || exit $?
  exit 0
fi
if [[ $1 == run && $2 == rerun ]]; then echo "$*" >>"$CASE_DIR/rerun.log"; exit 0; fi
echo "unexpected gh call: $*" >&2; exit 1
FAKE
cat >"$tmp/bin/curl" <<'FAKE'
#!/usr/bin/env bash
for arg in "$@"; do url=$arg; done
id=${url%/logs}; id=${id##*/}
[[ -e $CASE_DIR/log-$id.fail ]] && exit 22
cat "$CASE_DIR/log-$id.txt" 2>/dev/null || true
FAKE
chmod +x "$tmp/bin/gh" "$tmp/bin/curl"

pass=0
failed=0
base=1798761600 # 2027-01-01T00:00:00Z

# run_case NAME EXPECT(rerun|none): the case directory was filled by the caller.
run_case() {
  local name=$1 expect=$2 got=none rc=0
  rm -f "$CASE_DIR/rerun.log"
  PATH="$tmp/bin:$PATH" CASE_DIR=$CASE_DIR GH_REPO=o/r GH_TOKEN=t \
    bash "$script" 42 >"$CASE_DIR/out.txt" 2>&1 || rc=$?
  [[ -f $CASE_DIR/rerun.log ]] && got=rerun
  # Whatever it decides, the script must finish cleanly: a non-zero exit turns
  # the workflow red and hides a decision that was never made.
  if [[ $got == "$expect" && $rc -eq 0 ]]; then
    pass=$((pass + 1)); echo "ok   $name"
  else
    failed=$((failed + 1)); echo "FAIL $name: wanted $expect, got $got, exit $rc"; sed 's/^/     /' "$CASE_DIR/out.txt"
  fi
}

new_case() { CASE_DIR=$tmp/$1; rm -rf "$CASE_DIR"; mkdir -p "$CASE_DIR"; echo '{"jobs":[]}' >"$CASE_DIR/jobs.json"; }

# job ID NAME CONCLUSION SECONDS: a job that started at base and ran SECONDS.
job() {
  local done_at started_at
  done_at=$(date -u -d "@$((base + $4))" +%Y-%m-%dT%H:%M:%SZ)
  started_at=$(date -u -d "@$base" +%Y-%m-%dT%H:%M:%SZ)
  jq --argjson id "$1" --arg name "$2" --arg c "$3" --arg s "$started_at" --arg e "$done_at" \
    '.jobs += [{id:$id,name:$name,conclusion:$c,created_at:$s,started_at:$s,completed_at:$e}]' \
    "$CASE_DIR/jobs.json" >"$CASE_DIR/jobs.tmp" && mv "$CASE_DIR/jobs.tmp" "$CASE_DIR/jobs.json"
}

# never_started ID NAME: cancelled before it got a runner, so started_at is null.
never_started() {
  local at
  at=$(date -u -d "@$base" +%Y-%m-%dT%H:%M:%SZ)
  jq --argjson id "$1" --arg name "$2" --arg t "$at" \
    '.jobs += [{id:$id,name:$name,conclusion:"cancelled",created_at:$t,started_at:null,completed_at:$t}]' \
    "$CASE_DIR/jobs.json" >"$CASE_DIR/jobs.tmp" && mv "$CASE_DIR/jobs.tmp" "$CASE_DIR/jobs.json"
}

SHUTDOWN='2027-01-01T00:03:37.1234567Z ##[error]The runner has received a shutdown signal. This can happen when the runner service is stopped.'

new_case shutdown
job 1 lint failure 217
printf 'Running golangci-lint\n%s\n' "$SHUTDOWN" >"$CASE_DIR/log-1.txt"
run_case "a job that got a shutdown signal is re-run" rerun

new_case real
job 1 lint failure 300
printf '##[error]internal/x.go:9:5: SA4000 (staticcheck)\n1 issues:\n##[error]issues found\n' >"$CASE_DIR/log-1.txt"
run_case "a real lint failure is left alone" none

new_case timeout
job 1 lint cancelled 3300
run_case "a job cancelled at the job limit is re-run" rerun

new_case superseded
job 1 lint cancelled 90
run_case "a job cancelled early by a newer push is left alone" none

new_case mixed
job 1 lint failure 217
job 2 'validate (Go)' failure 600
printf '%s\n' "$SHUTDOWN" >"$CASE_DIR/log-1.txt"
printf 'FAIL TestX\n' >"$CASE_DIR/log-2.txt"
run_case "a lost runner next to a real failure is left alone" none

new_case twolost
job 1 lint failure 217
job 2 smoke cancelled 2700
printf '%s\n' "$SHUTDOWN" >"$CASE_DIR/log-1.txt"
run_case "two lost runners are re-run once" rerun

new_case nojobs
run_case "a run with nothing failed is left alone" none

new_case nullstart
never_started 1 'validate (frontend)'
job 2 lint failure 217
printf '%s\n' "$SHUTDOWN" >"$CASE_DIR/log-2.txt"
run_case "a job cancelled before it started keeps a run with a lost runner from being re-run" none

new_case nullstart_only
never_started 1 smoke
run_case "a job cancelled before it started is not a lost runner" none

new_case nolog
job 1 lint failure 217
touch "$CASE_DIR/log-1.fail"
run_case "a log that cannot be fetched counts as a real failure" none

new_case quoted
job 1 test failure 400
printf 'the test printed: The runner has received a shutdown signal\n' >"$CASE_DIR/log-1.txt"
run_case "the phrase in ordinary output is not a lost runner" none

echo "$pass passed, $failed failed"
[[ $failed -eq 0 ]]
