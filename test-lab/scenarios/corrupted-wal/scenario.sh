# corrupted-wal — a corrupted archived WAL segment must fail recovery, not produce bad data.
#
# Flow: accumulate WAL, pick a target time T past a middle segment, corrupt that segment in
# place in S3 (zero bytes at an offset), then try to recover to T.
#
# Expected result: PostgreSQL reads the segment, hits a bad CRC, and the recovery container
# exits during startup ("invalid record length" / "incorrect resource manager data
# checksum"). Recovery must FAIL rather than promote a half-replayed cluster, and the source
# database is untouched (writer still advancing).
SCENARIO_TITLE="Corrupted WAL segment fails recovery safely"
SCENARIO_PHASE="P1"
SCENARIO_SETUP=backup

scenario_main() {
  bid="$BASELINE_BACKUP_ID"
  log_step "Accumulating WAL past the base backup"
  i=0; while [ "$i" -lt 3 ]; do force_wal_archive || true; sleep 1; i=$((i+1)); done
  T="$(now_utc)"; set_target_time "$T"
  force_wal_archive || true

  [ "$(wal_count)" -ge 2 ] 2>/dev/null || { skip_scenario "need >=2 archived WAL segments"; return; }
  log_step "Corrupting a middle archived WAL segment in place"
  ./scripts/fault.sh wal-corrupt >>"$SCEN_LOG" 2>&1 || { skip_scenario "could not corrupt a segment"; return; }
  record_wal_counts

  if lab_restore "$bid" "$T"; then
    fail "corruption must fail recovery" "restore reported success over a corrupt segment"
  else
    pass "recovery fails on a corrupt segment" "no half-replayed cluster was promoted"
  fi

  if recovery_running; then fail "no bad promotion" "recovery container is still running after corruption"
  else pass "no half-replayed cluster promoted"; fi
  check_source_writer_advancing
}
