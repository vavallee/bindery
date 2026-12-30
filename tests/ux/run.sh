#!/bin/sh
# Runs the suite inside the container. `make ux-test` calls it, and CI runs it
# the same way, so a failure on one reproduces on the other.
set -eu
npm ci --no-audit --no-fund
npx tsc --noEmit
exec npx playwright test "$@"
