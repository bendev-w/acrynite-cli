# restore-interruption — a restore killed partway is retryable; a foreign container is refused.
#
# Flow: drop customers and archive the covering WAL, start a restore in the background and
# SIGKILL it, then re-run the same restore. Finally, create a container with the recovery
# name that Acrynite did NOT create and confirm the restore refuses to touch it.
#
# Expected result: the re-run removes its own stale (Acrynite-labelled) recovery container
# and completes (customers back to 100). A container not created by Acrynite is refused with
# "container … exists and was not created by Acrynite". The source is untouched throughout.
#
# Timing note: the restore is quick, so the SIGKILL may land after it has already created
# (or finished) the container. The retry must still succeed either way — that is the point.
SCENARIO_TITLE="Interrupted restore is retryable; foreign container refused"
SCENARIO_PHASE="P1"
SCENARIO_SETUP=backup

scenario_main() {
  bid="$BASELINE_BACKUP_ID"
  sleep 4; T="$(now_utc)"; set_target_time "$T"; sleep 2
  src_sql "DROP TABLE customers" >/dev/null
  force_wal_archive || { fail "WAL archive" "covering WAL did not reach S3"; return; }
  record_wal_counts

  log_step "Starting a restore in the background, then SIGKILLing it"
  tbbg "acrynite restore run --backup-id $bid --target-time $T --target docker --container-name $REC --publish-port $RECOVERY_PORT" bg-restore-interrupted.log
  sleep 3
  tb pkill -KILL -f 'acrynite restore' >/dev/null 2>&1 || true
  sleep 2

  log_step "Re-running the same restore (auto-removes the stale Acrynite container)"
  if lab_restore "$bid" "$T"; then
    if wait_recovery_ready; then check_recovered_customers 100 "retry recovered the dropped table"
    else fail "retry recovery ready" "recovery container not ready after the retry"; fi
  else
    fail "retry succeeds" "the re-run restore failed"
  fi
  docker rm -f "$REC" >/dev/null 2>&1 || true

  log_step "A container not created by Acrynite must be refused"
  docker run -d --name "$REC" postgres:17 >/dev/null 2>&1 || true
  if lab_restore "$bid" "$T"; then
    fail "foreign container refused" "restore overwrote a container Acrynite did not create"
  else
    if cap_has "was not created by Acrynite"; then pass "foreign container refused with a clear message"
    else warn "foreign container refused" "restore failed, but without the expected message — inspect the log"; fi
  fi
  docker rm -f "$REC" >/dev/null 2>&1 || true
}
