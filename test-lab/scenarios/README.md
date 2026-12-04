# Test-lab scenarios

Each subdirectory is one automated recovery scenario. A scenario is a small shell file,
`scenarios/<name>/scenario.sh`, sourced by [`../scripts/run-scenario.sh`](../scripts/run-scenario.sh)
after it has brought up a fresh, isolated lab. The runner records a structured result
(PASS / FAIL / SKIP with per-check detail) into a run directory under [`../reports/`](../reports/).

## Running

```sh
./scripts/run-scenario.sh basic-pitr      # one scenario, fresh lab, its own report
./scripts/run-all.sh                       # every scenario except the slow large-database
RUN_LARGE=1 ./scripts/run-all.sh           # include large-database
./scripts/run-all.sh basic-pitr wal-gap    # only the named scenarios
```

Every scenario **resets and rebuilds the lab** first, so scenarios never affect one another
and a full run takes a while. See [../TESTING.md](../TESTING.md#automated-scenario-runner) for
the full workflow, report format, and CI.

## The catalog

| Scenario | Phase | What it proves | Expected result |
| --- | --- | --- | --- |
| `basic-pitr` | P0 | Happy-path PITR | Dropped `customers` recovered to 100; event cut-off at T; nothing after T; source untouched. |
| `dropped-table` | P3 | Accidental deletion | `DELETE` of 40 customers recovered to all 100; source still shows the deletion. |
| `interrupted-backup` | P0 | Killed backup | A SIGKILLed backup is never a completed/recoverable point; a fresh backup then succeeds. |
| `missing-wal` | P0 | Missing tail WAL | Recovery fails with a clear coverage message; no half-recovered cluster. |
| `wal-gap` | P0 | Mid-archive gap | Tail-only coverage check misses it; replay stops at the gap; restore fails (known limitation). |
| `corrupted-wal` | P1 | Corrupt segment | Bad CRC fails recovery; no promotion of a half-replayed cluster; source untouched. |
| `wal-interruption` | P1 | S3 outage, archiving | Archiver records failures during the outage, then catches up once S3 returns. |
| `s3-outage` | P3 | S3 outage, backup | Interrupted backup is not registered as completed; the next backup succeeds. |
| `restore-interruption` | P1 | Killed restore | Re-running the restore auto-removes the stale container and completes; a foreign container is refused. |
| `timeline-recovery` | P1 | Two timestamps, timeline | Recovery to t1 (100, no 9999) and t2 (101, with 9999) from one base backup. |
| `large-database` | P3 | Scale + timing | Larger dataset backs up and recovers; durations and DB size recorded as metrics. |

Scenarios that exercise mid-process kills (`interrupted-backup`, `s3-outage`,
`restore-interruption`) are timing-sensitive on the tiny lab database: a step may finish
before the fault lands. Those scenarios downgrade to WARN (not FAIL) and say so, and the
retry/invariant they ultimately assert still holds. Widen the window by seeding more data.

## Writing a new scenario

Create `scenarios/<name>/scenario.sh` with:

```sh
# <name> — one-line purpose, and the expected result.
SCENARIO_TITLE="Human-readable title"
SCENARIO_PHASE="P0"            # P0 / P1 / P3 — for the report
SCENARIO_SETUP=backup          # backup | wal | none (how much baseline the runner applies)

scenario_main() {
  bid="$BASELINE_BACKUP_ID"    # set when SCENARIO_SETUP=backup
  # ... use the helpers from ../scripts/lib.sh ...
  pass "a check" "detail"      # or: warn / fail / skip_scenario "reason"
}
```

`SCENARIO_SETUP` levels (applied to a freshly reset lab):
- `none` — lab is up only.
- `wal` — database and S3 registered, WAL archiving active and confirmed.
- `backup` — the above plus one completed physical base backup (its id is `$BASELINE_BACKUP_ID`).

Helpers available (defined in [../scripts/lib.sh](../scripts/lib.sh)):
- Run commands: `tb <acrynite args>`, `tbsh '<shell line in toolbox>'`, `tbbg '<line>' <logname>`,
  `src_sql '<sql>'`, `rec_sql '<sql>'`, `awsl <args>`.
- Flow: `now_utc`, `force_wal_archive`, `wait_first_wal`, `wait_bucket_ready`, `wal_count`,
  `lab_take_backup`, `lab_restore <id> <target|"">`, `wait_recovery_ready`, `recovery_running`.
- Checks (record PASS/WARN/FAIL): `check_recovered_customers <n> <label>`, `check_seq_cutoff <T>`,
  `check_no_rows_after <T>`, `check_source_customers_missing`, `check_source_writer_advancing`.
- Recording: `pass`/`warn`/`fail`/`skip_scenario`, `set_backup_id`, `set_target_time`,
  `set_metric <k> <v>`, `record_wal_counts`.

Then add the scenario's name to the `ALL` list in [../scripts/run-all.sh](../scripts/run-all.sh)
so it runs as part of the suite, and add a row to the catalog table above.
