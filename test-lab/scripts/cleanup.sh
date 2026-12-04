#!/bin/sh
# Tear the lab down between runs.
#
#   ./scripts/cleanup.sh            Remove containers + data (keeps the built binary)  [reset]
#   ./scripts/cleanup.sh destroy    Also remove the binary and built images
#
# Recovery containers are removed first so a reset never leaves one behind.
set -u

cd "$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)"

case "${1:-reset}" in
  reset)   ./lab.sh reset ;;
  destroy) ./lab.sh destroy ;;
  *) echo "usage: ./scripts/cleanup.sh [reset|destroy]" >&2; exit 2 ;;
esac
