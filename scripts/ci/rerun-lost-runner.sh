#!/usr/bin/env bash
# Re-run a CI run once when the only thing wrong with it is a lost runner.
#
# GitHub's hosted runners sometimes vanish under a job. Two shapes have been
# seen on lint, and they look like a real failure from the outside:
#   - the log ends with "The runner has received a shutdown signal" after a few
#     minutes, with the job marked failed;
#   - the job stops reporting, runs past its 45 minute limit and is marked
#     cancelled (55 minutes in practice), which neither the step nor the job
#     timeout prevents because the runner that would enforce them is gone.
# Either one blocks a merge until someone re-runs the job by hand.
#
# Usage: rerun-lost-runner.sh RUN_ID
# Environment: GH_REPO (owner/name), GH_TOKEN. Re-runs the failed jobs of RUN_ID
# when at least one job lost its runner and no job failed for its own reasons.
# A run with a real failure is left alone, so a genuine lint error is never
# retried into a green check.
set -euo pipefail

run_id=${1:?usage: rerun-lost-runner.sh RUN_ID}
repo=${GH_REPO:?GH_REPO is not set}
token=${GH_TOKEN:?GH_TOKEN is not set}

# A job cancelled this long after it started hit the job timeout. One cancelled
# sooner was cancelled on purpose (a newer push superseded the run).
limit_seconds=2400

lost=0
real=0

# id, name, conclusion, seconds from start to finish, tab separated.
# A job cancelled before it got a runner has no started_at, hence the fallback.
jobs=$(gh api --paginate "repos/$repo/actions/runs/$run_id/jobs?per_page=100" --jq '
  .jobs[]
  | select(.conclusion == "failure" or .conclusion == "cancelled")
  | [.id, .name, .conclusion,
     (((.completed_at // .created_at | fromdateiso8601)
       - (.started_at // .completed_at // .created_at | fromdateiso8601)) | floor)]
  | @tsv')

while IFS=$'\t' read -r id name conclusion seconds; do
  [[ -n ${id:-} ]] || continue
  if [[ $conclusion == cancelled ]]; then
    if (( seconds >= limit_seconds )); then
      echo "lost runner: $name ($id) ran ${seconds}s and was cancelled at the job limit"
      lost=$((lost + 1))
    else
      echo "not retrying: $name ($id) was cancelled after ${seconds}s, a newer run replaced it"
      real=$((real + 1))
    fi
    continue
  fi
  # The header comes from a file descriptor so the token is not in the process list.
  log=$(curl -sSL -H @<(printf 'Authorization: Bearer %s\n' "$token") \
    "https://api.github.com/repos/$repo/actions/jobs/$id/logs" || true)
  # The runner writes this as an error annotation at the start of a log line,
  # after its timestamp. A log that cannot be fetched counts as a real failure.
  if grep -Eq '(^|Z )##\[error\]The runner has received a shutdown signal' <<<"$log"; then
    echo "lost runner: $name ($id) received a shutdown signal"
    lost=$((lost + 1))
  else
    echo "real failure: $name ($id)"
    real=$((real + 1))
  fi
done <<<"$jobs"

if (( lost > 0 && real == 0 )); then
  echo "re-running the failed jobs of run $run_id"
  gh run rerun "$run_id" --repo "$repo" --failed
else
  echo "nothing to re-run (lost=$lost real=$real)"
fi
