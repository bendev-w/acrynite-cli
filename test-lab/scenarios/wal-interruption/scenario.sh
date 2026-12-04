# wal-interruption — WAL archiving survives a transient S3 outage.
#
# Flow: with WAL archiving active and the writer committing, take S3 (LocalStack) away for
# ~20s, then bring it back and force a WAL switch.
#
# Expected result: the archiver records failures during the outage (pg_stat_archiver
# failed_count rises), then catches up once S3 returns (a new segment archives). No manual
# intervention is needed.
#
# Note: LocalStack keeps S3 in memory, so a stop/start recreates an empty bucket (the init
# hook re-creates it on start). This scenario only checks the failure/catch-up behaviour,
# not the survival of previously archived objects.
SCENARIO_TITLE="WAL archiving survives an S3 outage (fails, then catches up)"
SCENARIO_PHASE="P1"
SCENARIO_SETUP=wal

scenario_main() {
  before_fail="$(failed_wal_count)"; before_ok="$(last_archived_wal)"
  log_info "before: last_archived=$before_ok failed_count=${before_fail:-0}"

  log_step "Flapping S3 for 20s while the writer keeps committing"
  ./scripts/fault.sh s3-flap 20 >>"$SCEN_LOG" 2>&1 || true
  wait_bucket_ready || warn "bucket" "bucket not confirmed back after the flap"

  mid_fail="$(failed_wal_count)"
  if [ "${mid_fail:-0}" -gt "${before_fail:-0}" ] 2>/dev/null; then
    pass "archiver recorded failures during the outage" "failed_count ${before_fail:-0} -> ${mid_fail:-0}"
  else
    warn "archiver failures" "failed_count did not rise (outage too short, or archiver was idle)"
  fi

  log_step "Forcing a WAL switch and waiting for the archiver to catch up"
  if force_wal_archive; then pass "archiver catches up after S3 returns" "a new segment archived past $before_ok"
  else fail "archiver catch-up" "no new WAL archived within the timeout after S3 returned"; fi
  record_wal_counts
}
