#!/bin/sh
# Run one test-lab scenario in isolation: reset + start a fresh lab, apply the scenario's
# baseline setup, execute it, capture diagnostics, and record a structured result.
#
#   ./scripts/run-scenario.sh <name> [--run-dir DIR] [--keep]
#
# <name> is a directory under scenarios/. --run-dir shares an existing run directory
# (run-all.sh uses this). --keep leaves the recovery container up for inspection.
# Exit status: 0 for PASS or SKIP, 1 for FAIL.
set -u

cd "$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)"
. scripts/lib.sh

usage() { echo "usage: ./scripts/run-scenario.sh <name> [--run-dir DIR] [--keep]" >&2; exit 2; }

NAME=""; RUN_DIR_IN=""; KEEP=""
while [ $# -gt 0 ]; do
  case "$1" in
    --run-dir) RUN_DIR_IN="${2:-}"; shift 2 ;;
    --keep)    KEEP=1; shift ;;
    -h|--help) usage ;;
    -*)        usage ;;
    *)         NAME="$1"; shift ;;
  esac
done
[ -n "$NAME" ] || usage
SCEN_FILE="scenarios/$NAME/scenario.sh"
[ -f "$SCEN_FILE" ] || { echo "no such scenario: $NAME (looked for $SCEN_FILE)" >&2; exit 2; }

OWN_RUN=""
if [ -n "$RUN_DIR_IN" ]; then RUN_DIR="$RUN_DIR_IN"; else RUN_DIR="reports/run-$(date -u +%Y%m%dT%H%M%SZ)"; OWN_RUN=1; fi
mkdir -p "$RUN_DIR/logs"
[ -f "$RUN_DIR/results.ndjson" ] || : > "$RUN_DIR/results.ndjson"
[ -f "$RUN_DIR/rows.tsv" ] || : > "$RUN_DIR/rows.tsv"
export RUN_DIR

SCEN_LOG="$RUN_DIR/logs/$NAME.log"; : > "$SCEN_LOG"
CAP="$RUN_DIR/.cap-$NAME"

# Defaults a scenario file may override at source time.
SCENARIO_TITLE="$NAME"
SCENARIO_PHASE="?"
SCENARIO_SETUP=backup
scenario_main() { fail "scenario_main" "scenario did not define scenario_main"; }
. "$SCEN_FILE"

reset_checks
SCEN_BACKUP_ID=""; SCEN_TARGET=""; SCEN_WAL_ARCHIVED=0; SCEN_WAL_REMOVED=0; SCEN_METRICS=""
BASELINE_BACKUP_ID=""
start="$(date -u +%s)"

echo "=============================================================="
log_info "Scenario: $NAME ($SCENARIO_PHASE) — $SCENARIO_TITLE"

if lab_baseline "$SCENARIO_SETUP"; then
  scenario_main || true   # a scenario records its own checks; a stray non-zero must not abort
fi

# Diagnostics for the report.
$COMPOSE logs --tail 80 postgres >"$RUN_DIR/logs/$NAME.postgres.log" 2>&1 || true
docker logs --tail 80 "$REC" >"$RUN_DIR/logs/$NAME.recovery.log" 2>&1 || true

emit_result "$NAME" "$SCENARIO_TITLE" "$SCENARIO_PHASE" "$start"
status="$(scenario_status)"
log_info "RESULT: $status  (pass=${CHECK_PASS} warn=${CHECK_WARN} fail=${CHECK_FAIL})"

if [ -z "$KEEP" ]; then docker rm -f "$REC" >/dev/null 2>&1 || true; fi
rm -f "$CAP"

# When run standalone, produce the report immediately.
[ -n "$OWN_RUN" ] && ./scripts/generate-report.sh "$RUN_DIR" >/dev/null 2>&1

[ "$status" = FAIL ] && exit 1
exit 0
