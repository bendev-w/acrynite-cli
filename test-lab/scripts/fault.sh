#!/bin/sh
# Injects storage- and process-level faults for the recovery scenarios in TESTING.md:
# missing / corrupt WAL segments, an unavailable S3 backend, and interrupted backup or
# restore processes. All faults act on the lab only (LocalStack S3 and the lab containers);
# the source database is never touched.
#
#   ./scripts/fault.sh wal-list                 List archived WAL segments in S3
#   ./scripts/fault.sh wal-remove-latest [n]    Delete the n newest WAL segments (default 1)
#   ./scripts/fault.sh wal-remove-middle        Delete one segment between the first and last (a gap)
#   ./scripts/fault.sh wal-corrupt [segment]    Corrupt a segment in place (default: a middle one)
#   ./scripts/fault.sh s3-stop                  Stop LocalStack (storage goes away)
#   ./scripts/fault.sh s3-start                 Start LocalStack again
#   ./scripts/fault.sh s3-flap [seconds]        Stop LocalStack, wait, start (default 60s)
#   ./scripts/fault.sh kill-backup              SIGKILL a running `acrynite backup` in the toolbox
#   ./scripts/fault.sh kill-restore             SIGKILL a running `acrynite restore` in the toolbox
#
# WAL faults expect at least one segment already archived (run the walkthrough through a
# backup and a break-things.sh first). Reverse any fault with `./lab.sh reset`.
set -eu

cd "$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)"

COMPOSE="docker compose"
BUCKET="$(grep '^S3_BUCKET=' .env 2>/dev/null | head -n1 | cut -d= -f2-)"; : "${BUCKET:=acrynite-lab}"
PREFIX="${S3_PREFIX:-lab}"           # the --prefix passed to `storage register` in the walkthrough
WAL_URI="s3://$BUCKET/$PREFIX/wal"

die() { echo "error: $*" >&2; exit 1; }

# awslocal runs inside the LocalStack container and targets its own endpoint.
awsl() { $COMPOSE exec -T localstack awslocal "$@"; }

# Space-separated list of archived WAL segment names (24 hex chars; ignores .history etc.).
wal_segments() {
  awsl s3api list-objects-v2 --bucket "$BUCKET" --prefix "$PREFIX/wal/" \
    --query 'Contents[].Key' --output text 2>/dev/null \
    | tr '\t' '\n' \
    | sed 's#.*/##' \
    | grep -E '^[0-9A-F]{24}$' \
    | sort
}

require_segments() {
  segs="$(wal_segments)"
  [ -n "$segs" ] || die "no archived WAL segments under $WAL_URI. Run a backup and break-things.sh first."
}

cmd_wal_list() {
  echo "Archived WAL under $WAL_URI:"
  segs="$(wal_segments)"
  if [ -z "$segs" ]; then echo "  (none yet)"; return 0; fi
  echo "$segs" | sed 's/^/  /'
  echo
  echo "count: $(echo "$segs" | wc -l | tr -d ' ')"
}

cmd_wal_remove_latest() {
  n="${1:-1}"
  require_segments
  victims="$(echo "$segs" | tail -n "$n")"
  [ -n "$victims" ] || die "no segments to remove."
  echo "Removing the $n newest WAL segment(s) (simulates an incomplete upload / missing tail):"
  for s in $victims; do
    echo "  rm $PREFIX/wal/$s"
    awsl s3 rm "$WAL_URI/$s" >/dev/null
  done
  echo
  echo "Now restore to a --target-time after the earliest removed segment: recovery should stop"
  echo "early and report 'the WAL archive ends before the requested --target-time'."
}

cmd_wal_remove_middle() {
  require_segments
  count="$(echo "$segs" | wc -l | tr -d ' ')"
  [ "$count" -ge 3 ] || die "need at least 3 segments to open a middle gap (have $count). Let more WAL archive."
  mid_line="$(( (count + 1) / 2 ))"
  victim="$(echo "$segs" | sed -n "${mid_line}p")"
  echo "Removing one middle WAL segment to open a gap (the archive still reaches past the base backup):"
  echo "  rm $PREFIX/wal/$victim"
  awsl s3 rm "$WAL_URI/$victim" >/dev/null
  echo
  echo "restore run's WAL-coverage check only compares the LATEST segment to the base backup,"
  echo "so it will NOT catch this gap. PostgreSQL stops replaying at the missing segment instead:"
  echo "the recovery container exits during startup with 'requested WAL segment ... has already"
  echo "been removed' / a 'recovery ended before ... target' hint. (See TESTING.md known limits.)"
}

cmd_wal_corrupt() {
  require_segments
  seg="${1:-}"
  if [ -z "$seg" ]; then
    count="$(echo "$segs" | wc -l | tr -d ' ')"
    mid_line="$(( (count + 1) / 2 ))"
    seg="$(echo "$segs" | sed -n "${mid_line}p")"
  fi
  echo "$segs" | grep -qx "$seg" || die "segment $seg is not archived. ./scripts/fault.sh wal-list"
  echo "Corrupting archived WAL segment $seg in place (512 zero bytes at offset 8192):"
  $COMPOSE exec -T localstack sh -c "
    set -e
    awslocal s3 cp '$WAL_URI/$seg' /tmp/seg >/dev/null
    dd if=/dev/zero of=/tmp/seg bs=1 seek=8192 count=512 conv=notrunc status=none
    awslocal s3 cp /tmp/seg '$WAL_URI/$seg' >/dev/null
    rm -f /tmp/seg
  "
  echo "Done."
  echo
  echo "On restore, PostgreSQL reads the segment but hits a bad CRC: the recovery container exits"
  echo "with 'invalid record length' / 'incorrect resource manager data checksum'. Recovery must"
  echo "fail safely and leave the source untouched (verify-restore.sh #4 still passes)."
}

cmd_s3_stop()  { echo "Stopping LocalStack (storage interruption)..."; $COMPOSE stop localstack; echo "Down. Bring it back with: ./scripts/fault.sh s3-start"; }
cmd_s3_start() { echo "Starting LocalStack..."; $COMPOSE start localstack; echo "Up. Archiving should catch up; check: acrynite wal status lab"; }

cmd_s3_flap() {
  secs="${1:-60}"
  echo "Flapping LocalStack: down for ${secs}s, then back up."
  $COMPOSE stop localstack
  echo "LocalStack is down. WAL pushes and any in-flight upload will fail during this window."
  i=0; while [ "$i" -lt "$secs" ]; do printf '.'; sleep 1; i=$((i + 1)); done; echo
  $COMPOSE start localstack
  echo "LocalStack is back. 'acrynite wal status lab' should show the earlier failures, then catch up."
}

kill_in_toolbox() {
  pat="$1"; label="$2"
  if $COMPOSE exec -T toolbox pkill -KILL -f "$pat" 2>/dev/null; then
    echo "Sent SIGKILL to the running $label process in the toolbox."
    echo "Re-run the same command afterwards; it should start cleanly (recovery re-runs remove the"
    echo "stale Acrynite container automatically)."
  else
    echo "No running $label process found in the toolbox."
    echo "Start it in Terminal A first, then run this from Terminal B while it is mid-flight."
  fi
}

case "${1:-}" in
  wal-list)          cmd_wal_list ;;
  wal-remove-latest) shift; cmd_wal_remove_latest "$@" ;;
  wal-remove-middle) cmd_wal_remove_middle ;;
  wal-corrupt)       shift; cmd_wal_corrupt "$@" ;;
  s3-stop)           cmd_s3_stop ;;
  s3-start)          cmd_s3_start ;;
  s3-flap)           shift; cmd_s3_flap "$@" ;;
  kill-backup)       kill_in_toolbox 'acrynite backup'  'backup' ;;
  kill-restore)      kill_in_toolbox 'acrynite restore' 'restore' ;;
  *)
    echo "usage: ./scripts/fault.sh {wal-list|wal-remove-latest [n]|wal-remove-middle|wal-corrupt [segment]|s3-stop|s3-start|s3-flap [seconds]|kill-backup|kill-restore}" >&2
    exit 2 ;;
esac
