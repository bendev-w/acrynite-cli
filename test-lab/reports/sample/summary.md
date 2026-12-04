# Acrynite test-lab report

> Illustrative sample — see [README.md](README.md). A live run writes the real file.

- Run directory: `reports/run-20261204T090000Z`
- Generated: 2026-12-04T09:10:00Z
- Totals: **PASS 3 · FAIL 0 · SKIP 1** (of 4 scenarios)

| Result | Phase | Scenario | pass/warn/fail | Time | Note |
| --- | --- | --- | --- | --- | --- |
| ✅ PASS | P0 | `basic-pitr` | 5/0/0 | 182s |  |
| ✅ PASS | P0 | `interrupted-backup` | 2/1/0 | 121s |  |
| ✅ PASS | P0 | `wal-gap` | 2/0/0 | 168s |  |
| ⚪ SKIP | P3 | `large-database` | 0/0/0 | 0s | not selected (run with RUN_LARGE=1) |

pass/warn/fail counts are individual acceptance checks within each scenario.

Per-scenario logs: `reports/run-20261204T090000Z/logs/<scenario>.log` (plus `.postgres.log` and `.recovery.log`).
Machine-readable: `results.ndjson` and `summary.json`.
