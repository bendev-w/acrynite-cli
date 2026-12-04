# large-database — backup and recover a larger dataset, measuring time and size.
#
# Slow and resource-hungry: run-all.sh skips it unless RUN_LARGE=1. Set LARGE_ROWS to change
# the dataset size (default 200000 rows ~ tens of MB).
#
# Flow: seed a bulk table, take a physical backup (timed), drop customers, archive the
# covering WAL, then recover (timed) and verify both the dropped table and the bulk rows.
#
# Expected result: backup and recovery complete; the recovered cluster has customers back
# (100) and the full bulk row count. Backup/restore durations and the database size are
# recorded as metrics in the report.
SCENARIO_TITLE="Large database backup and recovery (timing + size)"
SCENARIO_PHASE="P3"
SCENARIO_SETUP=wal

scenario_main() {
  rows="${LARGE_ROWS:-200000}"
  log_step "Seeding ~$rows rows into a bulk table"
  src_su -v ON_ERROR_STOP=1 \
    -c "CREATE TABLE IF NOT EXISTS bulk (id bigserial PRIMARY KEY, payload text)" \
    -c "INSERT INTO bulk (payload) SELECT md5(g::text) FROM generate_series(1,$rows) AS g" \
    >>"$SCEN_LOG" 2>&1 || { fail "seed" "could not seed bulk data"; return; }
  size="$(src_sql "SELECT pg_size_pretty(pg_database_size('lab_app'))")"
  set_metric db_size "$size"; log_info "database size: $size"

  t0="$(date -u +%s)"
  bid="$(lab_take_backup)"
  t1="$(date -u +%s)"
  [ -n "$bid" ] || { fail "backup" "the large backup failed"; return; }
  set_backup_id "$bid"; set_metric backup_seconds "$((t1 - t0))"
  log_info "backup took $((t1 - t0))s (id $bid)"

  sleep 3; T="$(now_utc)"; set_target_time "$T"; sleep 2
  src_sql "DROP TABLE customers" >/dev/null
  force_wal_archive || { fail "WAL archive" "covering WAL did not reach S3"; return; }
  record_wal_counts

  r0="$(date -u +%s)"
  if lab_restore "$bid" "$T" && wait_recovery_ready; then
    r1="$(date -u +%s)"; set_metric restore_seconds "$((r1 - r0))"; log_info "restore took $((r1 - r0))s"
    check_recovered_customers 100 "large-db dropped table restored"
    rb="$(rec_sql 'SELECT count(*) FROM bulk')"
    if [ "${rb:-x}" = "$rows" ]; then pass "bulk rows recovered" "bulk=$rb"
    else warn "bulk rows recovered" "bulk=${rb:-<none>} (expected $rows)"; fi
  else
    fail "large-db restore" "restore failed or never became ready"
  fi
}
