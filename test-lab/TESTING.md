# Acrynite Test Lab — testing reference

This is the detailed companion to [README.md](README.md): architecture, acceptance checks,
edge cases to try on purpose, and the tester report form. It targets **physical PITR only**.

## Architecture

Four services on one bridge network (`lab`):

| Service | Image | Purpose |
| --- | --- | --- |
| `localstack` | `localstack/localstack:4` | S3 stand-in; API at `http://localstack:4566`. An init hook creates the `acrynite-lab` bucket when it is ready |
| `postgres` | built `FROM postgres:17` | The "production" database |
| `writer` | `postgres:17` | Inserts one `events` row every `WRITE_INTERVAL` seconds |
| `toolbox` | built (Debian + `postgresql-client-17` + Docker CLI) | Where the tester runs `acrynite` |

**Why LocalStack and not MinIO.** The spec was written for MinIO, but MinIO's Docker Hub
and quay images now require authentication (`unauthorized: authentication required` on an
anonymous pull), which breaks the "only Docker installed, no account" promise. LocalStack
is anonymously pullable and emulates S3 faithfully (including the multipart uploads that
`pg_basebackup` tars and WAL segments use). Override `S3_IMAGE` in `.env` to swap it.

**The shared-path trick.** `LAB_WORK` is an absolute host path (`$(pwd)/work`, written into
`.env` by `lab.sh`) bind-mounted at that same absolute path in `postgres` and `toolbox`.
`acrynite wal enable` writes an `archive_command` containing the binary path
(`os.Executable()`) and working directory (`os.Getwd()`); because the path is identical in
both containers, PostgreSQL (uid 999) can execute the exact binary the tester ran. The same
mount lets the recovery container's bind mounts (created by `restore run` under `TMPDIR`)
resolve on the host.

**Why these environment choices:**

- `HOME=${LAB_WORK}/home` on **both** `postgres` and `toolbox`. Acrynite reads its catalog
  and storage profile from `$HOME/.acrynite-cli`. `gosu` preserves the environment, so the
  `archive_command` that PostgreSQL runs sees the same `HOME` and finds the config the
  toolbox wrote. (This resolves the spec's open question about credentials for
  `archive_command`.)
- `TMPDIR=${LAB_WORK}/tmp` on `toolbox`. `restore run` uses `os.MkdirTemp("", …)`; the
  recovery folder must exist on the host for the bind mount, so `TMPDIR` points inside the
  shared folder.
- AWS variables on `postgres` and `toolbox`. Storage is registered **without** keys, so the
  AWS SDK default chain uses `AWS_ACCESS_KEY_ID`/`AWS_SECRET_ACCESS_KEY`/`AWS_REGION`
  (LocalStack ignores the values but the SDK requires them set). If you instead register
  with `--access-key`/`--secret-key`, the keys land only in the toolbox's secret store and
  WAL pushes from PostgreSQL fail auth — don't do that in this lab.

**Compose rules honoured:** `archive_mode` / `archive_command` / `archive_timeout` are never
passed with `-c` on the postgres command line (that would override `ALTER SYSTEM` and make
`wal enable` silently ineffective). All published ports bind to `127.0.0.1`.

## PostgreSQL roles

| Role | Attributes | Used by |
| --- | --- | --- |
| `acrynite_backup` | `LOGIN REPLICATION`; `ALTER SYSTEM` on `archive_mode`/`archive_command`/`archive_timeout`; `EXECUTE` on `pg_reload_conf()`; member of `pg_read_all_settings`, `pg_read_all_data`, `pg_monitor` | Acrynite (backups, WAL setup, status) |
| `lab_writer` | `LOGIN`, owns `lab_app` and its tables | The writer service |

`acrynite_backup` is deliberately **not** a superuser, so the lab also exercises Acrynite's
preflight checks. A permission error the preflight missed is a bug worth reporting.

## Acceptance checks

### Restore checks (`verify-restore.sh`)

| # | Check | Pass when |
| --- | --- | --- |
| 1 | Dropped table is back | `SELECT count(*) FROM customers` on the recovered container returns 100 |
| 2 | Recovery stopped at T | Recovered `max(seq)` equals the source's `max(seq) WHERE created_at <= T`. One less is a **WARN**, not a FAIL (a row created just before T can commit just after it) |
| 3 | Nothing after T | No recovered row has `created_at > T + 1 second` |
| 4 | Source untouched | Source `customers` is still missing and the writer is still adding rows (so the restore never touched the source) |

### Lab checks

- From a clean clone, `./lab.sh up` finishes in a few minutes with no manual steps.
- `up` run twice changes nothing; `reset` then `up` gives a fresh lab with no old backups in S3.
- Nothing listens on `0.0.0.0`: every published port binds to `127.0.0.1`.
- Host ports come from `.env` (`PG_HOST_PORT`, `MINIO_CONSOLE_PORT`, `RECOVERY_PORT`).

## Recovery scenarios

The baseline walkthrough proves the happy path. These scenarios prove Acrynite behaves
**correctly when something goes wrong** — the situations a real recovery actually meets.
Each one makes a good tester report: note what you ran, what happened, and whether the
message was clear enough to act on.

Two helper scripts drive the faults (both act on the lab only — never the source database):

| Script | Faults it injects |
| --- | --- |
| `./scripts/break-things.sh <mode>` | Data changes: `drop`, `truncate`, `delete`, `update`, `insert`, `changes` |
| `./scripts/fault.sh <subcommand>` | Storage / process faults: missing WAL, corrupt WAL, S3 down, killed backup/restore |

Run `./scripts/fault.sh` or `./scripts/break-things.sh` with no argument to see every mode.

Unless a scenario says otherwise, start from a lab that has been through the walkthrough once
(a physical backup taken and WAL archiving confirmed). `./lab.sh reset` returns to a clean
slate between scenarios. Commands are marked **(A)** for the toolbox shell (`acrynite …`) and
**(B)** for the host (`./lab.sh …`, `./scripts/…`), matching the two-terminal walkthrough.

### P0 · WAL continuity — missing, delayed, interrupted segments

**Validates:** recovery refuses to pretend a broken WAL chain is complete.

- **Missing tail** (B): `./scripts/fault.sh wal-remove-latest 2` deletes the two newest
  segments, then restore to a `T` after them.
  **Expect:** if the archive no longer reaches past the base backup, `restore run` fails up
  front — *"archived WAL ends at … before the base backup starts … the requested
  --target-time cannot be reached"*. If it still reaches the base backup but not `T`, the
  recovery container exits during startup and Acrynite prints the *"WAL archive ends before
  the requested --target-time"* hint with the last committed time.
- **Interrupted / delayed** (B): `./scripts/fault.sh s3-flap 60` takes S3 away for a minute
  while the writer keeps committing.
  **Expect (A):** `acrynite wal status lab` shows a failed count during the outage, then the
  archiver catches up once S3 returns — no permanent gap.

See also **Incomplete WAL upload** (a gap in the middle) below.

### P0 · Interrupted backup

**Validates:** a backup that dies halfway is never offered as a usable recovery point.

- (A) Start `acrynite backup run --database lab --type physical --storage s3`.
- (B) While it runs, `./scripts/fault.sh kill-backup` (SIGKILLs it in the toolbox).

**Expect:** the killed run never becomes a usable recovery point. `acrynite recovery-points
list` (A), `restore plan --latest` and `restore run` ignore it — they only consider
`completed` backups — and any partial objects left in S3 are not a selectable backup.
Re-running `backup run` succeeds.

**But note:** a SIGKILL cannot be caught, so the catalog keeps the interrupted run as a
`running` entry; `acrynite backup list` (A), which prints every status, therefore still shows
it — as `running`, never `completed`. That lingering `running` row is itself a finding worth
reporting: Acrynite records the manifest *before* `pg_basebackup` starts and does not yet reap
or fail orphaned `running` manifests (see Known limitations). To confirm it is not restorable,
check that `recovery-points list` omits it and `restore plan --latest` skips it.

### P0 · Incomplete WAL upload

**Validates:** recovery when some WAL segments never reached storage.

- (B) `./scripts/fault.sh wal-list` to see what is archived, then
  `./scripts/fault.sh wal-remove-middle` to delete one segment between the first and last.
- (A) Restore to a `T` after the gap.

**Expect:** replay stops at the missing segment. Because `restore run`'s coverage check only
compares the *latest* archived segment to the base backup, it does **not** catch a mid-archive
gap (see Known limitations); PostgreSQL stops there instead and the recovery container exits
with *"requested WAL segment … has already been removed"*. A target **before** the gap still
recovers cleanly. Report whether the failure message made the gap obvious.

### P0 · Recovery to different timestamps

**Validates:** correct recovery to a point *before* and *after* a change — PITR actually
lands on the requested instant, not just "the latest".

- (B) `./scripts/checkpoint.sh t1` (before any change).
- (B) `./scripts/break-things.sh insert` (adds customer 9999), wait ~30s,
  `./scripts/checkpoint.sh t2` (after).
- (B) `./scripts/break-things.sh drop` to make `T2` reachable (forces the covering WAL to
  archive), then restore and verify **each** target in turn:

  ```sh
  # restore to t1, then (B):
  ./scripts/verify-restore.sh "$(cat work/checkpoint.t1)"   # customer 9999 absent, customers=100
  # restore to t2 (new container or reset first), then (B):
  EXPECT_CUSTOMERS=101 ./scripts/verify-restore.sh "$(cat work/checkpoint.t2)"   # customer 9999 present (101 rows)
  ```

**Expect:** the `t1` recovery has 100 customers and no 9999; the `t2` recovery includes 9999
(101 rows — pass `EXPECT_CUSTOMERS=101` so check #1 expects the post-INSERT count).
Check #2 (`max(seq)` cut-off) passes for each saved time.

### P0 · Multiple database changes

**Validates:** INSERT, UPDATE, DELETE and DROP are all replayed and all recoverable.

- (B) `./scripts/checkpoint.sh` (capture `T` before the changes).
- (B) `./scripts/break-things.sh changes` — runs INSERT + UPDATE + DELETE + DROP on
  `customers`, then archives the covering WAL.
- (A) Restore to `T`; (B) `./scripts/verify-restore.sh`.

**Expect:** recovery to `T` restores `customers` to its original 100 rows (check #1), proving
every change type before `T` replayed and the post-`T` DROP was correctly *not* applied.

### P1 · Timeline recovery

**Validates:** recovery still works across a PostgreSQL timeline change.

Every completed PITR promotes, so the recovered cluster is already on timeline 2. Acrynite
compares segments by log/segment number and ignores the timeline prefix, so a second restore
to a different `T` from the **same** base backup and archive succeeds regardless of the
timeline bump from the first.

- Run **Recovery to different timestamps** above, doing the `t2` restore into a *fresh*
  recovery (reset the container) after the `t1` restore has promoted.

**Expect:** the second restore reaches its target normally. **Note:** the recovery container
runs with `archive_mode = off`, so it never pushes its new-timeline WAL back to S3 — a full
"archive the new timeline, then recover across it" flow is out of scope for this lab.

### P1 · Database restart during backup

**Validates:** a base backup stays consistent (or fails cleanly) when PostgreSQL restarts
under it.

- (A) Start `acrynite backup run --database lab --type physical --storage s3`.
- (B) While it runs, `./lab.sh restart-db`.

**Expect:** the in-flight `pg_basebackup` fails with a clear connection/replication error and
no partial backup is registered; the source database comes back healthy; a fresh `backup run`
afterwards succeeds. The writer's `seq` has **no gaps** once it reconnects.

### P1 · Corrupted WAL segment

**Validates:** corruption is detected and recovery fails safely rather than silently
producing wrong data.

- (B) `./scripts/fault.sh wal-corrupt` (overwrites part of a middle archived segment).
- (A) Restore to a `T` beyond that segment.

**Expect:** PostgreSQL reads the segment but hits a bad CRC — the recovery container exits
with *"invalid record length"* / *"incorrect resource manager data checksum"*. Recovery must
**fail**, not promote a half-replayed cluster. (B) `./scripts/verify-restore.sh` check #4
confirms the source was never touched.

### P1 · Storage interruption

**Validates:** S3 becoming unavailable during a backup or a WAL push is handled, not
swallowed.

- **During WAL archiving** (B): `./scripts/fault.sh s3-flap 60`.
  **Expect (A):** `wal status lab` shows failures during the outage, then catches up.
- **During a backup** (A): start `backup run`; (B) `./scripts/fault.sh s3-stop` mid-upload,
  then `./scripts/fault.sh s3-start`.
  **Expect:** the backup fails with a clear S3 error and is not registered; the next
  `backup run` after S3 returns succeeds.

### P1 · Restore interruption

**Validates:** a restore that dies partway leaves a recoverable state, and re-running works.

- (A) Start `acrynite restore run … --target docker --container-name acrynite-lab-recovery …`.
- (B) While it runs, `./scripts/fault.sh kill-restore`.
- (A) Run the **same** `restore run` again.

**Expect:** the re-run removes its own stale (Acrynite-labelled) recovery container
automatically and completes — a partial first attempt does not block the retry. A recovery
container that Acrynite did **not** create is refused with *"container … exists and was not
created by Acrynite; remove it or use --container-name"* (try it: `docker run -d --name
acrynite-lab-recovery postgres:17` then restore). The source database is untouched throughout.

## Automated scenario runner

The recovery scenarios above can also be run **non-interactively**. Each automated scenario
brings up a fresh, isolated lab (reset + rebuild), applies a baseline, injects one fault,
verifies the result, and records PASS / FAIL / SKIP with per-check detail.

### Commands

| Command | Does |
| --- | --- |
| `./scripts/setup.sh [backup\|wal\|none]` | Fresh lab with a baseline (default: + one base backup), for manual work |
| `./scripts/run-scenario.sh <name> [--keep]` | Run one scenario in its own fresh lab; `--keep` leaves the recovery container up |
| `./scripts/run-all.sh [names…]` | Run the suite (or named scenarios); `RUN_LARGE=1` adds `large-database` |
| `./scripts/generate-report.sh <run-dir>` | (Re)build `summary.md` / `summary.json` from a run's results |
| `./scripts/cleanup.sh [reset\|destroy]` | Tear the lab down between runs |

Scenarios live in [scenarios/](scenarios/), one directory each; the catalog, expected result
for every scenario, and the guide to writing new ones are in
[scenarios/README.md](scenarios/README.md).

### What each scenario maps to

The automated scenarios cover the manual recovery scenarios above:

| Automated scenario | Manual scenario(s) it automates |
| --- | --- |
| `basic-pitr` | the baseline walkthrough (happy-path PITR) |
| `dropped-table` | P3 Accidental data deletion |
| `interrupted-backup` | P0 Interrupted backup |
| `missing-wal` | P0 WAL continuity — missing tail |
| `wal-gap` | P0 Incomplete WAL upload (mid-archive gap) |
| `corrupted-wal` | P1 Corrupted WAL segment |
| `wal-interruption` | P0/P1 WAL continuity / Storage interruption (during archiving) |
| `s3-outage` | P1 Storage interruption (during a backup) |
| `restore-interruption` | P1 Restore interruption |
| `timeline-recovery` | P0 Recovery to different timestamps + P1 Timeline recovery |
| `large-database` | P3 Large database recovery |

Not yet automated (still run from the steps above): P1 Database restart during backup, and
P0 Multiple database changes (the `break-things.sh changes` mode). Both make good additions.

### Report format

A run writes to `reports/run-<timestamp>/`:
- `summary.md` — a table of every scenario with its result, per-scenario check counts, and
  duration (see the illustrative [reports/sample/summary.md](reports/sample/summary.md)).
- `results.ndjson` / `summary.json` — one machine-readable object per scenario: status,
  started-at, duration, backup id, target time, archived/removed WAL counts, each check with
  its detail, any scenario metrics (e.g. backup/restore seconds, DB size), and the log path.
- `logs/<scenario>.log` plus `<scenario>.postgres.log` and `<scenario>.recovery.log` for
  diagnostics. (`*.log` is git-ignored.)

`SKIP` means a precondition was not met (an environment problem, not a test failure) and does
not fail the run; `run-all.sh` exits non-zero only if a scenario `FAIL`ed.

### Local vs external infrastructure

Everything runs **locally with only Docker** — PostgreSQL and the S3 backend (LocalStack) are
both containers, so no scenario needs a real cloud account. The lab controls S3 by starting
and stopping the LocalStack container; because LocalStack keeps S3 in memory, a stop/start
recreates an empty bucket (the init hook re-creates it), which the `wal-interruption` and
`s3-outage` scenarios account for. The only external requirement is a working Docker Engine.

The kill-based scenarios (`interrupted-backup`, `s3-outage`, `restore-interruption`) are
timing-sensitive on the tiny lab database and may report WARN if a step finishes before the
fault lands; the retry/invariant they ultimately assert still holds. Seed more data
([fixtures/large-seed.sql](fixtures/large-seed.sql)) to widen the window.

### CI

A manual GitHub Actions workflow, [.github/workflows/test-lab.yml](../.github/workflows/test-lab.yml),
builds a Linux binary, brings up the lab, and runs a fast scenario subset on
`workflow_dispatch`. It is kept off the per-push path because the full Dockerised suite is
heavy; enable more scenarios via the workflow input once it is stable in your environment.

## Known limitations (verified against the code)

- **`restore plan` does not yet check WAL coverage** for the requested T — it only checks
  that a WAL destination exists. `break-things.sh` therefore forces a WAL segment switch and
  waits for it to archive, guaranteeing the WAL covering T is in S3 before you restore.
- **WAL-gap detection is tail-only.** `restore run`'s coverage check compares the *latest*
  archived segment against the base backup's start; it does not detect a segment missing from
  the *middle* of the chain (the `wal-remove-middle` / incomplete-upload scenario). Such a gap
  surfaces only at replay, when PostgreSQL stops at the missing segment. Detecting mid-archive
  gaps before starting recovery would be a worthwhile improvement to report.
- **No `--recovery-dir` flag** — `restore run` uses `os.MkdirTemp("", …)`, so the lab relies
  on `TMPDIR` pointing inside `LAB_WORK`.
- **Direct WAL mode only** on the public `wal enable`. Stream mode exists in the codebase but
  only behind the legacy schedule-based flow; the lab uses the shared-path trick to make
  direct mode work with containerised PostgreSQL. (See the build spec, item 1.)
- **Orphaned `running` backups are not reaped.** `backup run` writes a `running` manifest to
  the catalog *before* `pg_basebackup` starts; if the process is killed (the `kill-backup`
  fault's SIGKILL, a crash, a power loss) the manifest stays `running` forever. It is correctly
  never treated as a recovery point — `recovery-points list` and `restore` only use `completed`
  backups — but `acrynite backup list` keeps showing it as `running`. Expiring or failing stale
  `running` manifests (e.g. on the next `backup run`) would be a worthwhile improvement to report.
- **Physical PITR only.** Logical backup/restore (`--type logical`, `--target-database`) is
  out of scope for this lab.

## Tester report

Copy this into a lab issue after a run.

```
### Environment
- OS / arch:                 (e.g. macOS 15 arm64 / Ubuntu 24.04 amd64 / Windows 11 WSL2)
- Docker:                    (docker version)
- Acrynite:                  (released <version>, or local build <commit>)

### Result
- ./lab.sh up clean:         PASS / FAIL
- wal enable + restart-db:   PASS / FAIL
- backup run (physical):     PASS / FAIL   backup id: __________
- restore run --target-time: PASS / FAIL
- verify-restore.sh:         #1 ___  #2 ___  #3 ___  #4 ___   overall ___

### Timings
- ./lab.sh up:               ____  (target: a few minutes)
- full walkthrough:          ____  (target: ~20 minutes)

### Recovery scenarios run (PASS / FAIL / not run — note the behaviour)
- P0 WAL continuity (missing/delayed segments):
- P0 Interrupted backup:
- P0 Incomplete WAL upload (mid-archive gap):
- P0 Recovery to different timestamps (t1 / t2):
- P0 Multiple database changes:
- P1 Timeline recovery:
- P1 Database restart during backup:
- P1 Corrupted WAL segment:
- P1 Storage interruption:
- P1 Restore interruption:

### Notes / unexpected behaviour / suspected bugs
-
```

## CI reuse

Once stable, a headless CI restore test can reuse this lab: `./lab.sh up`, then the flow and
`verify-restore.sh` non-interactively, across PostgreSQL 15–18 (bump the `postgres` image tag
and `postgresql-client-NN` to match).
