#!/bin/sh
# Prints the current UTC time (to the second) and the newest seq, for choosing a restore
# target time. Saves the time to work/checkpoint so verify-restore.sh can reuse it.
# Run from the host, in test-lab/ (or anywhere — it finds its own root).
#
#   ./scripts/checkpoint.sh            Save T to work/checkpoint
#   ./scripts/checkpoint.sh t1         Also save T to work/checkpoint.t1 (label it)
#
# Use labels for the "recovery to different timestamps" scenario: capture t1 before a change
# and t2 after it, then restore/verify each with its saved value, e.g.
#   acrynite restore run ... --target-time "$(cat work/checkpoint.t1)"
#   ./scripts/verify-restore.sh "$(cat work/checkpoint.t1)"
set -eu

cd "$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)"

label="${1:-}"

psql_src() {
  docker compose exec -T postgres psql -U postgres -d lab_app -Atq -c "$1"
}

NOW="$(psql_src "SELECT to_char(now() AT TIME ZONE 'UTC', 'YYYY-MM-DD\"T\"HH24:MI:SS\"Z\"')")"
SEQ="$(psql_src "SELECT COALESCE(MAX(seq), 0) FROM events")"

printf '%s\n' "$NOW" > work/checkpoint
if [ -n "$label" ]; then
  printf '%s\n' "$NOW" > "work/checkpoint.$label"
fi

echo "T=$NOW (seq $SEQ)"
echo
if [ -n "$label" ]; then
  echo "Saved T to work/checkpoint and work/checkpoint.$label."
else
  echo "Saved T to work/checkpoint."
fi
echo "Wait ~1 more minute, then: ./scripts/break-things.sh drop"
echo "Later, restore with: --target-time $NOW"
