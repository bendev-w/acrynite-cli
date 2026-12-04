# timeline-recovery — recover to two different timestamps from one base backup.
#
# Flow: capture t1 (before an INSERT of customer 9999), capture t2 (after it), drop the
# table to force the covering WAL to archive, then recover to t1 and (in a fresh container)
# to t2 from the SAME base backup and archive.
#
# Expected result: the t1 recovery has 100 customers and no 9999; the t2 recovery has 101
# customers including 9999. Each completed recovery promotes onto its own timeline, and the
# second restore from the same archive still works because segment comparison ignores the
# timeline prefix. (A full archive-across-timelines flow is out of scope — the recovery
# container runs with archive_mode=off; see TESTING.md P1 Timeline recovery.)
SCENARIO_TITLE="Recovery to two timestamps from one base backup (timeline-aware)"
SCENARIO_PHASE="P1"
SCENARIO_SETUP=backup

scenario_main() {
  bid="$BASELINE_BACKUP_ID"
  sleep 4
  t1="$(now_utc)"; set_metric t1 "$t1"; log_info "t1=$t1 (before INSERT)"
  sleep 2
  src_sql "INSERT INTO customers (id,name,email) VALUES (9999,'Intruder','intruder@example.test')" >/dev/null
  sleep 3
  t2="$(now_utc)"; set_metric t2 "$t2"; set_target_time "$t2"; log_info "t2=$t2 (after INSERT)"
  sleep 2
  src_sql "DROP TABLE customers" >/dev/null
  force_wal_archive || { fail "WAL archive" "covering WAL did not reach S3"; return; }
  record_wal_counts

  log_step "First recovery: to t1 (promotes onto a new timeline)"
  if lab_restore "$bid" "$t1" && wait_recovery_ready; then
    check_recovered_customers 100 "t1 recovery"
    a="$(rec_sql 'SELECT count(*) FROM customers WHERE id=9999')"
    if [ "${a:-x}" = 0 ]; then pass "t1: customer 9999 absent"; else fail "t1: 9999 absent" "found $a"; fi
    check_seq_cutoff "$t1"
  else
    fail "t1 restore" "first restore failed or never became ready"
  fi
  docker rm -f "$REC" >/dev/null 2>&1 || true

  log_step "Second recovery: to t2 from the SAME base backup and archive"
  if lab_restore "$bid" "$t2" && wait_recovery_ready; then
    check_recovered_customers 101 "t2 recovery (timeline-aware)"
    b="$(rec_sql 'SELECT count(*) FROM customers WHERE id=9999')"
    if [ "${b:-x}" = 1 ]; then pass "t2: customer 9999 present"; else fail "t2: 9999 present" "found $b"; fi
  else
    fail "t2 restore (timeline)" "second restore from the same backup failed or never became ready"
  fi
}
