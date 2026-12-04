# basic-pitr — canonical happy-path point-in-time recovery.
#
# Flow: with a base backup and WAL archiving in place, pick a target time T, drop the
# customers table, force the covering WAL to archive, then recover to T in a container.
#
# Expected result: the recovered cluster has customers back (100 rows), its newest event
# matches the source's cut-off at T, nothing newer than T survived, and the source database
# was never touched (still missing customers, writer still advancing).
SCENARIO_TITLE="Basic point-in-time recovery (happy path)"
SCENARIO_PHASE="P0"
SCENARIO_SETUP=backup

scenario_main() {
  bid="$BASELINE_BACKUP_ID"
  log_step "Letting WAL accumulate past the base backup, then choosing target time T"
  sleep 5
  T="$(now_utc)"; set_target_time "$T"; log_info "T=$T"
  sleep 3

  log_step "Dropping customers, then forcing the covering WAL to archive"
  src_sql "DROP TABLE customers" >/dev/null
  force_wal_archive || { fail "WAL archive" "covering WAL did not reach S3 in time"; return; }
  record_wal_counts

  lab_restore "$bid" "$T" || { fail "restore run" "restore returned a non-zero status"; return; }
  wait_recovery_ready || { fail "recovery ready" "recovery container never accepted connections"; return; }

  check_recovered_customers 100 "dropped table restored"
  check_seq_cutoff "$T"
  check_no_rows_after "$T"
  check_source_customers_missing
  check_source_writer_advancing
}
