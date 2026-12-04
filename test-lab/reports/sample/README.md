# Sample report (illustrative)

These files show what a run of [`../../scripts/run-all.sh`](../../scripts/run-all.sh) produces.
They are **hand-written examples**, not the output of a real run — numbers and timings are
representative only. A live run writes the real thing to `reports/run-<timestamp>/`:

- `summary.md` — the human table (shown here).
- `summary.json` / `results.ndjson` — machine-readable results, one object per scenario.
- `logs/<scenario>.log` (+ `.postgres.log`, `.recovery.log`) — per-scenario diagnostics
  (not committed; `*.log` is git-ignored).
