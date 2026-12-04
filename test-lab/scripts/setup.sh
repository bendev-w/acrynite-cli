#!/bin/sh
# Bring up a fresh lab ready for manual scenario work: reset + up, register the database
# and S3 storage, enable WAL archiving, and (by default) take one physical base backup.
#
#   ./scripts/setup.sh            Fresh lab + WAL + one base backup (prints the backup id)
#   ./scripts/setup.sh wal        Fresh lab + WAL archiving, but no backup
#   ./scripts/setup.sh none       Fresh lab only
#
# This is the same baseline the automated runner applies before each scenario.
set -u

cd "$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)"
. scripts/lib.sh

SCEN_LOG=""          # log to stdout only; no run directory
CAP="${TMPDIR:-/tmp}/acrynite-setup-cap"

level="${1:-backup}"
echo "Setting up a fresh lab (level: $level)..."
if lab_baseline "$level"; then
  echo
  echo "Lab is ready."
  [ -n "${BASELINE_BACKUP_ID:-}" ] && echo "Baseline physical backup: $BASELINE_BACKUP_ID"
  echo "Open a toolbox shell with: ./lab.sh shell"
else
  echo "Setup failed: ${SCEN_REASON:-unknown}" >&2
  exit 1
fi
