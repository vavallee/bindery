#!/usr/bin/env bash
# Tests for rerun-lost-runner.sh. Run: bash scripts/ci/rerun-lost-runner_test.sh
#
# gh and curl are replaced by scripts that answer from files, so each case says
# which jobs the run had and what their logs ended with, and checks whether the
# script asked for a re-run.
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
script="$here/rerun-lost-runner.sh"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
mkdir "$tmp/bin"

cat >"$tmp/bin/gh" <<'FAKE'
#!/usr/bin/env bash
if [[ $1 == api ]]; then cat "$CASE_DIR/jobs.tsv"; exit 0; fi
if [[ $1 == run && $2 == rerun ]]; then echo "$*" >>"$CASE_DIR/rerun.log"; exit 0; fi
echo "unexpected gh call: $*" >&2; exit 1
FAKE
cat >"$tmp/bin/curl" <<'FAKE'
#!/usr/bin/env bash
for arg in "$@"; do url=$arg; done
id=${url%/logs}; id=${id##*/}
cat "$CASE_DIR/log-$id.txt" 2>/dev/null || true
FAKE
chmod +x "$tmp/bin/gh" "$tmp/bin/curl"

pass=0
failed=0

# run_case NAME EXPECT(rerun|none): the case directory was filled by the caller.
run_case() {
  local name=$1 expect=$2 got=none
  rm -f "$CASE_DIR/rerun.log"
  PATH="$tmp/bin:$PATH" CASE_DIR=$CASE_DIR GH_REPO=o/r GH_TOKEN=t \
    bash "$script" 42 >"$CASE_DIR/out.txt" 2>&1
  [[ -f $CASE_DIR/rerun.log ]] && got=rerun
  if [[ $got == "$expect" ]]; then
    pass=$((pass + 1)); echo "ok   $name"
  else
    failed=$((failed + 1)); echo "FAIL $name: wanted $expect, got $got"; sed 's/^/     /' "$CASE_DIR/out.txt"
  fi
}

new_case() { CASE_DIR=$tmp/$1; rm -rf "$CASE_DIR"; mkdir -p "$CASE_DIR"; : >"$CASE_DIR/jobs.tsv"; }
job() { printf '%s\t%s\t%s\t%s\n' "$1" "$2" "$3" "$4" >>"$CASE_DIR/jobs.tsv"; }

new_case shutdown
job 1 lint failure 217
printf 'Running golangci-lint\n##[error]The runner has received a shutdown signal.\n' >"$CASE_DIR/log-1.txt"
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
printf '##[error]The runner has received a shutdown signal.\n' >"$CASE_DIR/log-1.txt"
printf 'FAIL TestX\n' >"$CASE_DIR/log-2.txt"
run_case "a lost runner next to a real failure is left alone" none

new_case twolost
job 1 lint failure 217
job 2 smoke cancelled 2700
printf '##[error]The runner has received a shutdown signal.\n' >"$CASE_DIR/log-1.txt"
run_case "two lost runners are re-run once" rerun

new_case nojobs
run_case "a run with nothing failed is left alone" none

echo "$pass passed, $failed failed"
[[ $failed -eq 0 ]]
