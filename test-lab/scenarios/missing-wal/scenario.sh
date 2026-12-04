# missing-wal — a missing tail of WAL segments makes recovery fail safely.
#
# Flow: accumulate several WAL segments, pick a target time T past them, delete the two
# newest archived segments, then try to recover to T.
#
# Expected result: recovery fails rather than silently promoting a partial cluster. If the
# archive no longer reaches past the base backup, `restore run` fails up front ("archived
# WAL ends at … before the base backup starts … cannot be reached"); otherwise the recovery
# container exits during startup with the "WAL archive ends before the requested
# --target-time" hint. Either way no half-recovered cluster is left running.
SCENARIO_TITLE="Missing tail WAL segments fail safely"
SCENARIO_PHASE="P0"
SCENARIO_SETUP=backup

scenario_main() {
  bid="$BASELINE_BACKUP_ID"
  log_step "Accumulating WAL past the base backup"
  i=0; while [ "$i" -lt 2 ]; do force_wal_archive || true; sleep 1; i=$((i+1)); done
  T="$(now_utc)"; set_target_time "$T"
  force_wal_archive || true

  before="$(wal_count)"
  [ "${before:-0}" -ge 2 ] 2>/dev/null || { skip_scenario "need >=2 archived WAL segments (have ${before:-0})"; return; }
  log_step "Deleting the 2 newest archived WAL segments"
  ./scripts/fault.sh wal-remove-latest 2 >>"$SCEN_LOG" 2>&1 || { skip_scenario "could not remove WAL segments"; return; }
  SCEN_WAL_REMOVED=2; record_wal_counts
  log_info "archived WAL: $before -> $SCEN_WAL_ARCHIVED (removed 2)"

  if lab_restore "$bid" "$T"; then
    warn "restore should fail" "restore run reported success; the removed tail may not have covered T — inspect the log"
  else
    if cap_has "WAL archive ends before the requested --target-time" \
       || cap_has "archived WAL ends at" || cap_has "cannot be reached"; then
      pass "restore fails with a clear WAL-coverage message"
    else
      warn "restore fails" "restore failed, but without the expected coverage message — inspect the log"
    fi
  fi

  if recovery_running; then fail "no half-recovered cluster" "recovery container is still running"
  else pass "no half-recovered cluster promoted"; fi
}
