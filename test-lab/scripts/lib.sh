#!/bin/sh
# Shared library for the Acrynite test-lab scenario runner. POSIX sh.
#
# Sourced by run-scenario.sh, run-all.sh, setup.sh, cleanup.sh and generate-report.sh.
# Every sourcing script first changes into the test-lab root (the parent of scripts/),
# so all helpers assume the current directory is test-lab/.
#
# It provides:
#   - command runners for each container (toolbox / postgres / recovery / localstack)
#   - baseline lab setup that mirrors the README walkthrough (register, WAL, backup)
#   - reusable acceptance checks (recovered row counts, cut-off, source untouched)
#   - structured result emission (one NDJSON object + one TSV row per scenario)
#
# Nothing here touches the SOURCE database destructively beyond the documented faults;
# faults act on the lab's own data, S3 (LocalStack) and recovery containers only.
set -u

COMPOSE="docker compose"
REC="acrynite-lab-recovery"          # the recovery container name used throughout the lab

# ---------- environment ----------

lab_env() { grep "^$1=" .env 2>/dev/null | head -n1 | cut -d= -f2-; }

BUCKET="$(lab_env S3_BUCKET)";        : "${BUCKET:=acrynite-lab}"
PREFIX="${S3_PREFIX:-lab}"            # the --prefix passed to `storage register`
RECOVERY_PORT="$(lab_env RECOVERY_PORT)"; : "${RECOVERY_PORT:=55433}"
WAL_URI="s3://$BUCKET/$PREFIX/wal"

# ---------- command runners ----------

# Run a command in the toolbox (acrynite is on PATH there; HOME/TMPDIR/AWS vars are set).
tb()  { $COMPOSE exec -T toolbox "$@"; }
# Run a shell line in the toolbox so toolbox env vars (e.g. $ACRYNITE_BACKUP_PASSWORD) expand there.
tbsh() { $COMPOSE exec -T toolbox sh -c "$1"; }
# Detach a shell line in the toolbox, logging to $LAB_WORK/$2 (readable on the host at work/$2).
tbbg() { $COMPOSE exec -dT toolbox sh -c "$1 >\"\$LAB_WORK/$2\" 2>&1"; }

# psql against the source database (as superuser) and the recovered container.
src_sql() { $COMPOSE exec -T postgres psql -U postgres -d lab_app -Atq -c "$1" 2>/dev/null; }
src_su()  { $COMPOSE exec -T postgres psql -U postgres -d lab_app -Atq "$@"; }
rec_sql() { docker exec "$REC" psql -U postgres -d lab_app -Atq -c "$1" 2>/dev/null; }

# awslocal inside the LocalStack container.
awsl() { $COMPOSE exec -T localstack awslocal "$@"; }

# ---------- logging ----------
# Every line goes to stdout and, if SCEN_LOG is set, is appended to the scenario log.

_ts() { date -u +%H:%M:%S; }
_emit() { # level message...
  lvl="$1"; shift
  line="$(_ts) [$lvl] $*"
  # Console output goes to stderr so it never pollutes a command substitution that captures
  # a helper's stdout (e.g. bid="$(lab_take_backup)"). The log file still records it.
  printf '%s\n' "$line" >&2
  [ -n "${SCEN_LOG:-}" ] && printf '%s\n' "$line" >>"$SCEN_LOG"
  return 0
}
log_info() { _emit INFO "$*"; }
log_step() { _emit STEP "$*"; }
log_ok()   { _emit "PASS" "$*"; }
log_warn() { _emit "WARN" "$*"; }
log_err()  { _emit "FAIL" "$*"; }

# Capture a toolbox acrynite command: output to $CAP (and the scenario log), returns its rc.
CAP="${CAP:-/tmp/acr-cap}"
acr_cap() { # acrynite args...
  set -- acrynite "$@"
  log_step "toolbox: $*"
  $COMPOSE exec -T toolbox "$@" >"$CAP" 2>&1
  rc=$?
  [ -n "${SCEN_LOG:-}" ] && cat "$CAP" >>"$SCEN_LOG"
  sed 's/^/    | /' "$CAP"
  return $rc
}
cap_has() { grep -qi -- "$1" "$CAP"; }   # did the last captured output contain this text?

# ---------- JSON / result accumulation ----------

json_escape() { printf '%s' "$1" | sed 's/\\/\\\\/g; s/"/\\"/g; s/\t/ /g' | tr '\n' ' '; }

reset_checks() { CHECK_PASS=0; CHECK_WARN=0; CHECK_FAIL=0; CHECKS_JSON=""; SCEN_SKIP=""; SCEN_REASON=""; }

_add_check() { # name status detail
  d="$(json_escape "$3")"
  CHECKS_JSON="${CHECKS_JSON:+$CHECKS_JSON,}{\"name\":\"$(json_escape "$1")\",\"status\":\"$2\",\"detail\":\"$d\"}"
}
pass() { CHECK_PASS=$((CHECK_PASS+1)); _add_check "$1" PASS "${2:-}"; log_ok  "$1 ${2:+— $2}"; }
warn() { CHECK_WARN=$((CHECK_WARN+1)); _add_check "$1" WARN "${2:-}"; log_warn "$1 ${2:+— $2}"; }
fail() { CHECK_FAIL=$((CHECK_FAIL+1)); _add_check "$1" FAIL "${2:-}"; log_err "$1 ${2:+— $2}"; }

# Mark the whole scenario skipped (an environment precondition was not met — not a test failure).
skip_scenario() { SCEN_SKIP=1; SCEN_REASON="$1"; log_warn "SKIP — $1"; }

# Optional result metadata a scenario may set.
set_backup_id()  { SCEN_BACKUP_ID="$1"; }
set_target_time(){ SCEN_TARGET="$1"; }
set_metric()     { SCEN_METRICS="${SCEN_METRICS:+$SCEN_METRICS,}\"$(json_escape "$1")\":\"$(json_escape "$2")\""; }

scenario_status() {
  [ -n "${SCEN_SKIP:-}" ] && { echo SKIP; return; }
  [ "${CHECK_FAIL:-0}" -gt 0 ] && { echo FAIL; return; }
  [ "${CHECK_PASS:-0}" -eq 0 ] && { echo FAIL; return; }   # a scenario that asserted nothing is a failure
  echo PASS
}

# emit_result <name> <title> <phase> <started_epoch> — appends NDJSON + a TSV row to RUN_DIR.
emit_result() {
  _name="$1"; _title="$2"; _phase="$3"; _start="$4"
  _end="$(date -u +%s)"; _dur=$(( _end - _start ))
  _status="$(scenario_status)"
  _started_iso="$(date -u -d "@$_start" +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || date -u +%Y-%m-%dT%H:%M:%SZ)"
  _reason="$(json_escape "${SCEN_REASON:-}")"
  _metrics="${SCEN_METRICS:-}"
  printf '{"scenario":"%s","title":"%s","phase":"%s","status":"%s","started_at":"%s","duration_s":%d,"backup_id":"%s","target_time":"%s","wal_archived":%s,"wal_removed":%s,"pass":%d,"warn":%d,"fail":%d,"metrics":{%s},"checks":[%s],"reason":"%s","log":"logs/%s.log"}\n' \
    "$_name" "$(json_escape "$_title")" "$_phase" "$_status" "$_started_iso" "$_dur" \
    "${SCEN_BACKUP_ID:-}" "${SCEN_TARGET:-}" "${SCEN_WAL_ARCHIVED:-0}" "${SCEN_WAL_REMOVED:-0}" \
    "${CHECK_PASS:-0}" "${CHECK_WARN:-0}" "${CHECK_FAIL:-0}" "$_metrics" "${CHECKS_JSON:-}" "$_reason" "$_name" \
    >>"$RUN_DIR/results.ndjson"
  printf '%s\t%s\t%s\t%d/%d/%d\t%ds\t%s\n' \
    "$_status" "$_phase" "$_name" "${CHECK_PASS:-0}" "${CHECK_WARN:-0}" "${CHECK_FAIL:-0}" "$_dur" "${SCEN_REASON:-}" \
    >>"$RUN_DIR/rows.tsv"
}

# ---------- WAL helpers ----------

# Space/line separated list of archived WAL segment names (24 hex chars; ignores .history).
wal_segments() {
  awsl s3api list-objects-v2 --bucket "$BUCKET" --prefix "$PREFIX/wal/" \
    --query 'Contents[].Key' --output text 2>/dev/null \
    | tr '\t' '\n' | sed 's#.*/##' | grep -E '^[0-9A-F]{24}$' | sort
}
# grep -c prints the count (0 when empty) and exits non-zero on no match; we want the number.
wal_count() { wal_segments | grep -c . 2>/dev/null; }
record_wal_counts() { SCEN_WAL_ARCHIVED="$(wal_count)"; }

# Last successful WAL segment the source has archived (empty until archiving starts).
last_archived_wal() { src_sql "SELECT COALESCE(last_archived_wal,'') FROM pg_stat_archiver"; }
failed_wal_count()  { src_sql "SELECT failed_count FROM pg_stat_archiver"; }

# Current source time as an RFC3339 UTC string, suitable for --target-time.
now_utc() { src_sql "SELECT to_char(now() AT TIME ZONE 'UTC','YYYY-MM-DD\"T\"HH24:MI:SS\"Z\"')"; }

# Wait until the S3 bucket is listable (LocalStack is in-memory, so a stop/start recreates it).
wait_bucket_ready() {
  i=0
  while [ "$i" -lt 60 ]; do
    awsl s3 ls "s3://$BUCKET" >/dev/null 2>&1 && return 0
    sleep 2; i=$((i+2))
  done
  return 1
}

# Force a WAL switch on the source and wait until a NEW segment reaches S3, so the WAL
# covering a chosen target time is archived before a restore. Returns 0 on success.
force_wal_archive() {
  before="$(last_archived_wal)"
  src_sql "SELECT pg_switch_wal()" >/dev/null
  i=0
  while [ "$i" -lt 90 ]; do
    after="$(last_archived_wal)"
    if [ -n "$after" ] && [ "$after" != "$before" ]; then return 0; fi
    sleep 1; i=$((i+1))
  done
  return 1
}

# Wait until the source has archived at least one WAL segment.
wait_first_wal() {
  i=0
  while [ "$i" -lt 90 ]; do
    [ -n "$(last_archived_wal)" ] && return 0
    sleep 2; i=$((i+2))
  done
  return 1
}

# ---------- baseline lab setup (mirrors the README walkthrough) ----------

lab_up_fresh() {
  log_step "Resetting and starting a fresh lab"
  ./lab.sh reset  >>"${SCEN_LOG:-/dev/null}" 2>&1 || true
  ./lab.sh up     >>"${SCEN_LOG:-/dev/null}" 2>&1 || return 1
  return 0
}

lab_register() {
  log_step "Registering database and S3 storage"
  tbsh 'acrynite database register lab --host postgres --port 5432 --username acrynite_backup --database lab_app --password "$ACRYNITE_BACKUP_PASSWORD" --ssl-mode disable' >>"${SCEN_LOG:-/dev/null}" 2>&1 || return 1
  tbsh 'acrynite database test-connection lab' >>"${SCEN_LOG:-/dev/null}" 2>&1 || return 1
  tbsh "acrynite storage register s3 --provider s3 --bucket $BUCKET --prefix $PREFIX --region us-east-1 --endpoint http://localstack:4566" >>"${SCEN_LOG:-/dev/null}" 2>&1 || return 1
  return 0
}

lab_enable_wal() {
  log_step "Enabling WAL archiving and restarting PostgreSQL"
  tbsh 'acrynite wal enable lab --storage s3' >>"${SCEN_LOG:-/dev/null}" 2>&1 || return 1
  ./lab.sh restart-db >>"${SCEN_LOG:-/dev/null}" 2>&1 || return 1
  log_step "Waiting for the first archived WAL segment"
  wait_first_wal || return 1
  return 0
}

# Take a physical base backup and echo its backup ID.
lab_take_backup() {
  log_step "Taking a physical base backup"
  tb acrynite backup run --database lab --type physical --storage s3 >"$CAP" 2>&1 || { cat "$CAP" >>"${SCEN_LOG:-/dev/null}"; return 1; }
  cat "$CAP" >>"${SCEN_LOG:-/dev/null}"
  sed -n 's/^Backup completed: \([^ ]*\).*/\1/p' "$CAP" | head -n1
}

# lab_baseline <level> where level is: none | wal | backup
#   none   — fresh lab only
#   wal    — + registered, WAL archiving active and confirmed
#   backup — + one completed physical base backup (echoed as the backup id)
lab_baseline() {
  level="${1:-backup}"
  lab_up_fresh || { skip_scenario "lab failed to start (see log)"; return 1; }
  [ "$level" = none ] && return 0
  lab_register || { skip_scenario "registration failed (see log)"; return 1; }
  lab_enable_wal || { skip_scenario "WAL archiving did not start (see log)"; return 1; }
  [ "$level" = wal ] && return 0
  bid="$(lab_take_backup)"
  [ -n "$bid" ] || { skip_scenario "baseline backup failed (see log)"; return 1; }
  set_backup_id "$bid"
  BASELINE_BACKUP_ID="$bid"
  log_info "Baseline backup id: $bid"
  return 0
}

# ---------- reusable acceptance checks ----------

# Wait until the recovery container accepts connections. Returns 1 if it never does.
wait_recovery_ready() {
  i=0
  while [ "$i" -lt 60 ]; do
    docker exec "$REC" pg_isready -U postgres >/dev/null 2>&1 && return 0
    sleep 1; i=$((i+1))
  done
  return 1
}

recovery_running() { [ "$(docker inspect -f '{{.State.Running}}' "$REC" 2>/dev/null)" = true ]; }

check_recovered_customers() { # expected-count  label
  n="$(rec_sql 'SELECT count(*) FROM customers')"
  if [ "${n:-x}" = "$1" ]; then pass "${2:-recovered customers}" "customers=$n (expected $1)"
  else fail "${2:-recovered customers}" "customers=${n:-<missing>} (expected $1)"; fi
}

check_seq_cutoff() { # target-time
  rmax="$(rec_sql 'SELECT COALESCE(MAX(seq),0) FROM events')"
  smax="$(src_sql "SELECT COALESCE(MAX(seq),0) FROM events WHERE created_at <= TIMESTAMPTZ '$1'")"
  if [ "${rmax:-x}" = "${smax:-y}" ]; then pass "recovery stopped at T" "recovered max(seq)=$rmax == source cut-off $smax"
  elif [ "${rmax:-}" = "$((smax - 1))" ] 2>/dev/null; then warn "recovery stopped at T" "recovered max(seq)=$rmax is one below cut-off $smax (row committed just after T)"
  else fail "recovery stopped at T" "recovered max(seq)=$rmax, source cut-off=$smax"; fi
}

check_no_rows_after() { # target-time
  a="$(rec_sql "SELECT count(*) FROM events WHERE created_at > TIMESTAMPTZ '$1' + INTERVAL '1 second'")"
  if [ "${a:-0}" = 0 ]; then pass "nothing after T+1s"
  else fail "nothing after T+1s" "$a recovered rows exist after T+1s"; fi
}

check_source_customers_missing() {
  m="$(src_sql "SELECT to_regclass('public.customers') IS NULL")"
  if [ "${m:-}" = t ]; then pass "source untouched (customers still dropped)"
  else fail "source untouched" "source customers is present — did the restore touch the source?"; fi
}

check_source_writer_advancing() {
  s1="$(src_sql 'SELECT COALESCE(MAX(seq),0) FROM events')"; sleep 4
  s2="$(src_sql 'SELECT COALESCE(MAX(seq),0) FROM events')"
  if [ "${s2:-0}" -gt "${s1:-0}" ] 2>/dev/null; then pass "source writer still advancing" "$s1 -> $s2"
  else fail "source writer advancing" "writer not advancing ($s1 -> $s2)"; fi
}

# Run one PITR restore into the recovery container; returns the acrynite rc. Output in $CAP.
lab_restore() { # backup-id  target-time(empty for --latest)
  rm -f "$CAP"
  if [ -n "$2" ]; then
    acr_cap restore run --backup-id "$1" --target-time "$2" --target docker \
      --container-name "$REC" --publish-port "$RECOVERY_PORT"
  else
    acr_cap restore run --backup-id "$1" --latest --target docker \
      --container-name "$REC" --publish-port "$RECOVERY_PORT"
  fi
}
