#!/usr/bin/env bash
# Mutation test one slice of one package under internal/ (#4305).
#
#   scripts/ci/mutation.sh <package> <shards> <shard> <outdir>
#
# A whole package does not fit in one CI job, so its source files are split into
# <shards> groups of similar size and only group <shard> (0 based) is mutated.
# The nightly workflow moves to the next group each night.
#
# It fails when no mutant was judged (killed or lived), or in a dry run when none
# was found. gremlins is stopped after MUTATION_TIMEOUT (default 300m, under the
# job's limit) so that the report is still written.
#
# gremlins only sees the exit code of go test, and exit 1 counts as killed. A
# mutant that does not compile, or a run broken by the runner (disk full, a
# flaky test), is therefore counted as killed. Survivors are not affected by
# that; the killed count and efficacy can be too high.
#
# MUTATION_LIST=1 prints the files of the slice and stops. MUTATION_DRY_RUN=1
# finds the mutants and runs the unmutated tests but tests no mutant. GREMLINS
# names the binary (default: gremlins on PATH).
set -euo pipefail

if [ $# -ne 4 ]; then
  echo "usage: $0 <package> <shards> <shard> <outdir>" >&2
  exit 2
fi
pkg=$1 shards=$2 shard=$3 out=$4
if [ "$shards" -lt 1 ] || [ "$shard" -lt 0 ] || [ "$shard" -ge "$shards" ]; then
  echo "shard $shard is outside 0..$((shards - 1))" >&2
  exit 2
fi

# Largest first, each into the group that is smallest so far. Prints
# "<group> <path relative to the package>" for every source file.
assign() {
  (cd "internal/$pkg" && find . -name '*.go' ! -name '*_test.go' ! -path '*/testdata/*' -exec wc -c {} +) |
    awk '$2 != "total" { sub(/^\.\//, "", $2); print $1, $2 }' |
    LC_ALL=C sort -k1,1nr -k2,2 |
    awk -v n="$shards" '{
      best = 0
      for (i = 1; i < n; i++) if (load[i] < load[best]) best = i
      load[best] += $1
      print best, $2
    }'
}

excludes=()
mine=()
while read -r group file; do
  if [ "$group" = "$shard" ]; then
    mine+=("$file")
  else
    # gremlins takes regular expressions, matched against this relative path.
    excludes+=(-E "^${file//./\\.}\$")
  fi
done < <(assign)

if [ ${#mine[@]} -eq 0 ]; then
  echo "no files in internal/$pkg for shard $shard of $shards" >&2
  exit 1
fi
if [ -n "${MUTATION_LIST:-}" ]; then
  printf '%s\n' "${mine[@]}"
  exit 0
fi

mkdir -p "$out"
out=$(cd "$out" && pwd)
printf '%s\n' "${mine[@]}" >"$out/files.txt"

extra=()
if [ -n "${MUTATION_DRY_RUN:-}" ]; then
  extra=(--dry-run)
fi

status=0
# --timeout-min: the per mutant limit is derived from how long the unmutated
# tests took, which for a fast package is too short once workers share the CPUs.
limit=${MUTATION_TIMEOUT:-300m}
# INT lets gremlins stop its test processes; KILL follows if it does not.
timeout --signal=INT --kill-after=5m "$limit" "${GREMLINS:-gremlins}" unleash --timeout-min 2m --test-cpu 1 "${extra[@]}" "${excludes[@]}" \
  -o "$out/report.json" "./internal/$pkg" 2>&1 | tee "$out/gremlins.log" || status=$?

# From the log rather than the JSON, so a run cut short still reports.
count() {
  grep -cE "^ *$1 " "$out/gremlins.log" || true
}
grep -E '^ *LIVED ' "$out/gremlins.log" | sed 's/^ *//' >"$out/survivors.txt" || true

problem=
if [ "$status" -eq 124 ] || [ "$status" -eq 137 ]; then
  problem="Stopped at the $limit time limit; the results below are partial."
fi
if [ -n "${MUTATION_DRY_RUN:-}" ]; then
  judged=$(count RUNNABLE)
  nothing="No runnable mutant was found, so nothing would have been tested."
else
  judged=$(($(count KILLED) + $(count LIVED)))
  nothing="No mutant was killed or lived, so nothing was tested."
fi
if [ "$judged" -eq 0 ]; then
  problem="${problem:+$problem }$nothing"
  if [ "$status" -eq 0 ]; then status=1; fi
fi

{
  echo "### internal/$pkg, slice $((shard + 1)) of $shards"
  echo
  if [ -n "$problem" ]; then
    echo "**$problem**"
    echo
  fi
  if [ -n "${MUTATION_DRY_RUN:-}" ]; then
    echo "Dry run: runnable mutants found: $judged. None was tested."
  else
    echo "Killed: $(count KILLED), lived: $(count LIVED), timed out: $(count 'TIMED OUT'), not viable: $(count 'NOT VIABLE'), not covered: $(count 'NOT COVERED')"
    echo
    echo "A mutant that does not compile, or a test run broken by the runner, is counted as killed: gremlins cannot tell them from a failing test."
  fi
  echo
  echo "Surviving mutants: $(wc -l <"$out/survivors.txt")"
  echo
  echo '```'
  head -n 200 "$out/survivors.txt"
  echo '```'
} >"$out/summary.md"

if [ -n "$problem" ]; then
  echo "::error::$problem"
fi
exit "$status"
