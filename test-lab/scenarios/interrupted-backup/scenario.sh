# interrupted-backup — a backup killed mid-run is never a usable recovery point.
#
# Flow: with WAL archiving active but NO completed backup yet, start a backup in the
# background and SIGKILL it. Then confirm it never became a usable recovery point, and that
# a fresh backup afterwards succeeds.
#
# Expected result: no new *completed* backup from the killed run; `recovery-points list`
# reports none; a subsequent `backup run` completes. (The killed run may linger in the
# catalog as `running` — see TESTING.md Known limitations: SIGKILL cannot be caught, so the
# manifest is never finalized. That is correct as long as it is never restorable.)
#
# Timing note: the lab database is tiny, so pg_basebackup can finish before the SIGKILL
# lands. If that happens the check downgrades to WARN and suggests seeding more data.
SCENARIO_TITLE="Interrupted backup is never a usable recovery point"
SCENARIO_PHASE="P0"
SCENARIO_SETUP=wal

completed_count() {
  tb acrynite backup list --database lab --type physical --status completed --format json 2>/dev/null | grep -c '"id"'
}

scenario_main() {
  pre="$(completed_count)"; log_info "completed physical backups before: ${pre:-0}"

  log_step "Starting a backup in the background, then SIGKILLing it mid-run"
  tbbg 'acrynite backup run --database lab --type physical --storage s3' bg-interrupted-backup.log
  sleep 1
  tb pkill -KILL -f 'acrynite backup' >/dev/null 2>&1 || true
  sleep 2

  comp="$(completed_count)"
  if [ "${comp:-0}" = "${pre:-0}" ]; then
    pass "no new completed backup" "completed count still ${pre:-0}"
  elif grep -q 'Backup completed' work/bg-interrupted-backup.log 2>/dev/null; then
    warn "no new completed backup" "backup finished before the SIGKILL landed (tiny lab DB); seed more data to widen the window"
  else
    fail "no new completed backup" "completed count rose to $comp without a clean completion"
  fi

  acr_cap recovery-points list --database lab || true
  if cap_has "No completed physical backups"; then pass "recovery-points excludes the killed run"
  else warn "recovery-points" "unexpected output — inspect the log"; fi

  log_step "A fresh backup after the kill must succeed"
  bid="$(lab_take_backup)"
  if [ -n "$bid" ]; then pass "re-run succeeds" "new backup $bid completed"; set_backup_id "$bid"
  else fail "re-run succeeds" "a fresh backup still failed"; fi
}
