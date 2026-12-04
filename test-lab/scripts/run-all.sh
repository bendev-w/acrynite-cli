#!/bin/sh
# Run the full scenario suite, each in an isolated fresh lab, then generate one report.
#
#   ./scripts/run-all.sh                 Run every scenario (except the slow large-database)
#   RUN_LARGE=1 ./scripts/run-all.sh     Also run large-database
#   ./scripts/run-all.sh a b c           Run only the named scenarios, in order
#
# Each scenario resets and rebuilds the lab, so a full run takes a while. Exit status is
# non-zero if any scenario FAILed (SKIP does not fail the run).
set -u

cd "$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)"
. scripts/lib.sh

# Canonical order: happy path first, then failure injection, then the slow one last.
ALL="basic-pitr dropped-table interrupted-backup missing-wal wal-gap corrupted-wal wal-interruption s3-outage restore-interruption timeline-recovery large-database"

if [ $# -gt 0 ]; then
  SEL="$*"
else
  SEL=""
  for s in $ALL; do
    if [ "$s" = large-database ] && [ "${RUN_LARGE:-0}" != 1 ]; then continue; fi
    SEL="$SEL $s"
  done
fi

RUN_DIR="reports/run-$(date -u +%Y%m%dT%H%M%SZ)"
mkdir -p "$RUN_DIR/logs"
: > "$RUN_DIR/results.ndjson"
: > "$RUN_DIR/rows.tsv"
echo "Run directory: $RUN_DIR"
echo "Scenarios:$SEL"
echo

rc=0
for s in $SEL; do
  if [ ! -f "scenarios/$s/scenario.sh" ]; then
    echo "warning: no such scenario '$s' — skipping" >&2
    continue
  fi
  ./scripts/run-scenario.sh "$s" --run-dir "$RUN_DIR" || rc=1
done

echo
./scripts/generate-report.sh "$RUN_DIR" || true
echo
echo "Report: $RUN_DIR/summary.md"
exit $rc
