#!/usr/bin/env bash
# Fails when a go test -v log contains a skipped test. CI's gated steps call it, because a gate
# whose variable is set but whose test skipped did not run, and go test still exits 0.
#
# usage: bash tools/ci/no-skips.sh <log> [<log>...]
#
# It matches real result lines only: optional whitespace, then "--- SKIP:" at the start of the
# line (subtests are indented). Text that merely contains "--- SKIP", such as this script echoed
# into a log, does not start a line with it. A log that cannot be read is a failure, not a pass.
set -u

if [ "$#" -eq 0 ]; then
  echo "usage: no-skips.sh <log> [<log>...]" >&2
  exit 2
fi

rc=0
for log in "$@"; do
  grep -E '^[[:space:]]*--- SKIP:' "$log"
  case $? in
    0) echo "a gated test skipped (lines above, from $log)"; rc=1 ;;
    1) ;;
    *) echo "could not read $log" >&2; rc=1 ;;
  esac
done
exit "$rc"
