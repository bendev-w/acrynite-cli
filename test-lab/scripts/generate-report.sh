#!/bin/sh
# Turn a run directory's results.ndjson into summary.md (human) and summary.json (machine).
#
#   ./scripts/generate-report.sh <run-dir>
#
# No jq needed: summary.json is the NDJSON lines wrapped in an array; summary.md is built
# from the per-scenario rows.tsv the runner appends.
set -u

cd "$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)"

RUN_DIR="${1:-}"
[ -n "$RUN_DIR" ] && [ -d "$RUN_DIR" ] || { echo "usage: ./scripts/generate-report.sh <run-dir>" >&2; exit 2; }
NDJSON="$RUN_DIR/results.ndjson"
[ -s "$NDJSON" ] || { echo "no results in $RUN_DIR" >&2; exit 1; }

# summary.json — NDJSON objects joined into a JSON array.
{ printf '[\n'; sed '$!s/$/,/' "$NDJSON"; printf ']\n'; } > "$RUN_DIR/summary.json"

total="$(grep -c . "$NDJSON" 2>/dev/null || echo 0)"
npass="$(grep -c '"status":"PASS"' "$NDJSON" 2>/dev/null || echo 0)"
nfail="$(grep -c '"status":"FAIL"' "$NDJSON" 2>/dev/null || echo 0)"
nskip="$(grep -c '"status":"SKIP"' "$NDJSON" 2>/dev/null || echo 0)"

icon() {
  case "$1" in PASS) echo "✅";; FAIL) echo "❌";; SKIP) echo "⚪";; *) echo "•";; esac
}

MD="$RUN_DIR/summary.md"
TAB="$(printf '\t')"
{
  echo "# Acrynite test-lab report"
  echo
  echo "- Run directory: \`$RUN_DIR\`"
  echo "- Generated: $(date -u +%Y-%m-%dT%H:%M:%SZ)"
  echo "- Totals: **PASS $npass · FAIL $nfail · SKIP $nskip** (of $total scenarios)"
  echo
  echo "| Result | Phase | Scenario | pass/warn/fail | Time | Note |"
  echo "| --- | --- | --- | --- | --- | --- |"
  if [ -f "$RUN_DIR/rows.tsv" ]; then
    while IFS="$TAB" read -r status phase name counts dur note; do
      [ -n "$status" ] || continue
      echo "| $(icon "$status") $status | $phase | \`$name\` | $counts | $dur | ${note:-} |"
    done < "$RUN_DIR/rows.tsv"
  fi
  echo
  echo "pass/warn/fail counts are individual acceptance checks within each scenario."
  echo
  echo "Per-scenario logs: \`$RUN_DIR/logs/<scenario>.log\` (plus \`.postgres.log\` and \`.recovery.log\`)."
  echo "Machine-readable: \`results.ndjson\` and \`summary.json\`."
} > "$MD"

echo "Wrote $MD"
echo "Wrote $RUN_DIR/summary.json"
