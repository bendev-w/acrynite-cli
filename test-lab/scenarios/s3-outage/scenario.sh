# s3-outage — S3 unavailable during a backup fails cleanly; the next backup succeeds.
#
# Flow: start a backup, stop S3 (LocalStack) mid-upload, wait for the backup to exit, then
# restart S3 and take a backup again.
#
# Expected result: the interrupted backup does not register as completed (its objects are
# not a selectable backup), and once S3 returns a fresh `backup run` completes.
#
# Timing note: the lab database is tiny, so the first backup may finish before S3 is
# stopped. If that happens the first check downgrades to WARN and suggests seeding data.
SCENARIO_TITLE="S3 outage during backup fails cleanly; next backup succeeds"
SCENARIO_PHASE="P3"
SCENARIO_SETUP=wal

completed_count() {
  tb acrynite backup list --database lab --type physical --status completed --format json 2>/dev/null | grep -c '"id"'
}

scenario_main() {
  pre="$(completed_count)"; log_info "completed physical backups before: ${pre:-0}"

  log_step "Starting a backup, then stopping S3 mid-upload"
  tbbg 'acrynite backup run --database lab --type physical --storage s3' bg-s3-outage-backup.log
  sleep 1
  ./scripts/fault.sh s3-stop >>"$SCEN_LOG" 2>&1 || true

  log_step "Waiting for the interrupted backup to exit"
  i=0; while [ "$i" -lt 60 ]; do tb pgrep -f 'acrynite backup' >/dev/null 2>&1 || break; sleep 1; i=$((i+1)); done

  comp="$(completed_count)"
  if [ "${comp:-0}" = "${pre:-0}" ]; then
    pass "interrupted backup not registered as completed" "completed count still ${pre:-0}"
  elif grep -q 'Backup completed' work/bg-s3-outage-backup.log 2>/dev/null; then
    warn "s3-outage timing" "backup finished before S3 was stopped (tiny lab DB); seed more data to widen the window"
  else
    fail "interrupted backup not registered" "completed count rose to $comp"
  fi

  log_step "Restarting S3 and taking a backup again"
  ./scripts/fault.sh s3-start >>"$SCEN_LOG" 2>&1 || true
  wait_bucket_ready || { fail "S3 recovery" "bucket did not come back after s3-start"; return; }
  bid="$(lab_take_backup)"
  if [ -n "$bid" ]; then pass "backup succeeds after S3 returns" "new backup $bid"; set_backup_id "$bid"
  else fail "backup after S3 returns" "backup still failed after S3 came back"; fi
}
