# wal-gap — a WAL segment missing from the MIDDLE of the archive stops replay at the gap.
#
# Flow: accumulate at least three WAL segments, pick a target time T past them, delete one
# middle segment, then try to recover to T.
#
# Expected result: `restore run`'s coverage check is tail-only (it compares the LATEST
# archived segment to the base backup), so it does NOT catch a mid-archive gap. PostgreSQL
# replays up to the missing segment and the recovery container exits during startup. The
# restore must fail and leave no promoted cluster. (Detecting mid-archive gaps before
# recovery would be a worthwhile engine improvement — see TESTING.md Known limitations.)
SCENARIO_TITLE="Mid-archive WAL gap stops replay (tail-only coverage)"
SCENARIO_PHASE="P0"
SCENARIO_SETUP=backup

scenario_main() {
  bid="$BASELINE_BACKUP_ID"
  log_step "Accumulating several WAL segments to open a middle gap"
  i=0; while [ "$i" -lt 4 ]; do force_wal_archive || true; sleep 1; i=$((i+1)); done
  T="$(now_utc)"; set_target_time "$T"
  force_wal_archive || true

  [ "$(wal_count)" -ge 3 ] 2>/dev/null || { skip_scenario "need >=3 archived WAL segments to open a middle gap"; return; }
  log_step "Removing one middle WAL segment"
  ./scripts/fault.sh wal-remove-middle >>"$SCEN_LOG" 2>&1 || { skip_scenario "could not open a middle gap"; return; }
  SCEN_WAL_REMOVED=1; record_wal_counts

  if lab_restore "$bid" "$T"; then
    fail "restore must not reach T across a gap" "restore reported success despite a mid-archive gap"
  else
    pass "restore fails at the gap" "replay stops at the missing segment (tail-only coverage, known limitation)"
  fi

  if recovery_running; then fail "no promotion past the gap" "recovery container is still running"
  else pass "recovery did not promote past the gap"; fi
}
