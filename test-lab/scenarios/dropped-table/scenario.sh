# dropped-table — accidental data deletion (DELETE a subset, recover to before it).
#
# Flow: pick target time T, DELETE customers with id > 60 (removes 40 rows), force the
# covering WAL to archive, then recover to T.
#
# Expected result: the recovered cluster has all 100 customers (the 40 deleted rows back),
# the event cut-off matches T, and the source still shows the deletion (customers=60) with
# the writer advancing — proving recovery restored a point before the delete without
# touching the source.
SCENARIO_TITLE="Accidental data deletion recovered to before the delete"
SCENARIO_PHASE="P3"
SCENARIO_SETUP=backup

scenario_main() {
  bid="$BASELINE_BACKUP_ID"
  sleep 4
  T="$(now_utc)"; set_target_time "$T"; log_info "T=$T"
  sleep 2

  log_step "Deleting customers id>60 (40 rows), then forcing WAL to archive"
  src_sql "DELETE FROM customers WHERE id > 60" >/dev/null
  log_info "source customers after delete: $(src_sql 'SELECT count(*) FROM customers')"
  force_wal_archive || { fail "WAL archive" "covering WAL did not reach S3 in time"; return; }
  record_wal_counts

  lab_restore "$bid" "$T" || { fail "restore run" "restore returned a non-zero status"; return; }
  wait_recovery_ready || { fail "recovery ready" "recovery container never accepted connections"; return; }

  check_recovered_customers 100 "all 100 customers recovered"
  gone="$(rec_sql 'SELECT count(*) FROM customers WHERE id > 60')"
  if [ "${gone:-x}" = 40 ]; then pass "deleted rows restored" "ids 61..100 present (40 rows)"
  else fail "deleted rows restored" "expected 40, got ${gone:-<none>}"; fi
  check_seq_cutoff "$T"

  sc="$(src_sql 'SELECT count(*) FROM customers')"
  if [ "${sc:-x}" = 60 ]; then pass "source untouched" "source still shows the deletion (customers=60)"
  else fail "source untouched" "source customers=${sc:-<none>} (expected 60)"; fi
  check_source_writer_advancing
}
