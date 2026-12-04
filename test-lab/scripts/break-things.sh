#!/bin/sh
# Simulates data loss / data change, then forces a WAL segment switch and waits for it to
# reach S3, so the WAL covering the chosen target time T is archived before any restore.
# (restore plan cannot yet check WAL coverage itself, so this guarantees it.)
#
#   ./scripts/break-things.sh drop       DROP TABLE customers                 (default)
#   ./scripts/break-things.sh truncate   TRUNCATE customers (table kept, rows gone)
#   ./scripts/break-things.sh delete     DELETE even-seq rows from events
#   ./scripts/break-things.sh update     UPDATE every customer's email
#   ./scripts/break-things.sh insert     INSERT an out-of-range customer (id 9999)
#   ./scripts/break-things.sh changes    INSERT + UPDATE + DELETE + DROP, in order
#
# Pick the target time T (./scripts/checkpoint.sh) BEFORE running this so a restore to T
# recovers the pre-change state. 'drop', 'truncate' and 'changes' all leave customers
# recoverable to 100 rows, so verify-restore.sh check #1 applies.
set -eu

cd "$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)"

mode="${1:-drop}"

psql_su() { docker compose exec -T postgres psql -U postgres -d lab_app -Atq "$@"; }

run_sql() { psql_su -v ON_ERROR_STOP=1 -c "$1" >/dev/null; }

apply() {
  case "$1" in
    drop)     run_sql "DROP TABLE customers;" ;;
    truncate) run_sql "TRUNCATE customers;" ;;
    delete)   run_sql "DELETE FROM events WHERE seq % 2 = 0;" ;;
    update)   run_sql "UPDATE customers SET email = 'changed-' || id || '@example.test';" ;;
    insert)   run_sql "INSERT INTO customers (id, name, email) VALUES (9999, 'Intruder', 'intruder@example.test');" ;;
    *) echo "usage: break-things.sh drop|truncate|delete|update|insert|changes" >&2; exit 2 ;;
  esac
}

case "$mode" in
  drop)     desc="DROP TABLE customers" ;;
  truncate) desc="TRUNCATE customers" ;;
  delete)   desc="DELETE even-seq events rows" ;;
  update)   desc="UPDATE every customer email" ;;
  insert)   desc="INSERT out-of-range customer 9999" ;;
  changes)  desc="INSERT + UPDATE + DELETE + DROP customers (multiple changes)" ;;
  *) echo "usage: break-things.sh drop|truncate|delete|update|insert|changes" >&2; exit 2 ;;
esac

echo "Breaking things: $desc"
if [ "$mode" = "changes" ]; then
  # Exercise every change type PITR must replay, ending with the table gone. A restore to a
  # T captured before this still recovers customers to 100 rows (verify-restore.sh #1).
  apply insert
  apply update
  run_sql "DELETE FROM customers WHERE id = 50;"
  apply drop
else
  apply "$mode"
fi
echo "Done: $desc"

# Force a WAL switch and wait for it to archive, so the WAL covering T is in S3 before restore.
before="$(psql_su -c "SELECT COALESCE(last_archived_wal, '') FROM pg_stat_archiver")"
psql_su -c "SELECT pg_switch_wal()" >/dev/null

printf 'Forcing WAL switch and waiting for archive'
i=0
while [ "$i" -lt 60 ]; do
  after="$(psql_su -c "SELECT COALESCE(last_archived_wal, '') FROM pg_stat_archiver")"
  if [ -n "$after" ] && [ "$after" != "$before" ]; then
    echo " done."
    echo "Last archived WAL: $after"
    echo
    echo "Next (in the toolbox): acrynite restore plan / restore run  (see README step 6)."
    exit 0
  fi
  printf '.'; sleep 1; i=$((i + 1))
done

echo
echo "WARNING: last_archived_wal did not advance. Is WAL archiving enabled and LocalStack up?"
echo "Check: ./lab.sh status"
exit 1
