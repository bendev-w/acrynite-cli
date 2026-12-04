# Acrynite Test Lab

Take a physical backup, archive WAL to S3, lose data, and restore to a chosen minute in
a throwaway container — in about 20 minutes, with **only Docker installed**. No Go, no
PostgreSQL client, no AWS account, no real database touched.

The lab proves four things:

1. **Backup** — `acrynite backup run --type physical` uploads a base backup to S3 (LocalStack).
2. **Archiving** — `acrynite wal enable` makes PostgreSQL push WAL segments to S3 continuously.
3. **Recovery** — `acrynite restore run --target-time` recovers into a Docker container whose newest row is at or just before the chosen time.
4. **Safety** — the source database is untouched throughout.

> **S3 backend:** the lab uses **LocalStack** (a faithful, anonymously pullable S3
> emulator). MinIO's images now require a Docker Hub / quay login, which would break the
> "no account needed" promise. To use a different backend, override `S3_IMAGE` in `.env`.

## Prerequisites

- Docker Engine 24+ or Docker Desktop with Compose v2
- ~3 GB free disk (the LocalStack image is ~1 GB)
- Ports **55432**, **4566**, and **55433** free (all bound to `127.0.0.1`; change them in `.env`)
- On Windows: run everything from **WSL2** so `LAB_WORK` is a Linux path Docker Desktop can mount.

## How it works (the one trick)

`acrynite wal enable` writes an `archive_command` that points at the Acrynite binary's
absolute path and working directory. For PostgreSQL to run that same binary, the lab
mounts one host folder, `work/`, at an **identical absolute path** (`LAB_WORK`) inside
both the `postgres` and `toolbox` containers. The same mount lets the recovery container's
bind mounts resolve on the host. See [TESTING.md](TESTING.md) for the full architecture.

## Walkthrough

Use **two terminals**, both in `test-lab/`:

- **Terminal A** — inside the toolbox (`./lab.sh shell`), for every `acrynite` command.
- **Terminal B** — on the host, for `./lab.sh` and `./scripts/…`.

### 1. Start the lab — Terminal B

```sh
./lab.sh up        # builds images, starts 4 services, generates .env with random passwords
./lab.sh shell     # opens Terminal A in the toolbox
```

### 2. Register and enable WAL — Terminal A

```sh
acrynite database register lab --host postgres --port 5432 \
  --username acrynite_backup --database lab_app \
  --password "$ACRYNITE_BACKUP_PASSWORD" --ssl-mode disable
acrynite database test-connection lab

acrynite storage register s3 --provider s3 --bucket acrynite-lab \
  --prefix lab --region us-east-1 --endpoint http://localstack:4566

acrynite wal enable lab --storage s3
exit               # leave the toolbox shell
```

> Storage is registered **without** `--access-key`/`--secret-key` on purpose: Acrynite
> then uses the AWS environment variables, which are present in both the toolbox and the
> `postgres` container, so WAL pushes from PostgreSQL authenticate correctly. (LocalStack
> ignores the credential values, but they must be set for the AWS SDK.)

### 3. Activate archiving — Terminal B

```sh
./lab.sh restart-db     # archive_mode=on needs a restart
./lab.sh shell          # back into Terminal A
```

### 4. Confirm WAL and take a backup — Terminal A

```sh
acrynite wal status lab          # repeat until a successful WAL segment appears
acrynite backup run --database lab --type physical --storage s3
# note the backup ID it prints
```

### 5. Choose a target time and lose data — Terminal B

```sh
# wait ~2 minutes so WAL accumulates past the backup
./scripts/checkpoint.sh          # prints T=... and saves it to work/checkpoint
# wait ~1 more minute
./scripts/break-things.sh drop   # DROP TABLE customers, then forces WAL to archive
```

### 6. Restore to the chosen minute — Terminal A

```sh
acrynite restore plan --backup-id <id> --target-time <T> --target docker
acrynite restore run  --backup-id <id> --target-time <T> --target docker \
  --container-name acrynite-lab-recovery --publish-port 55433
```

(`<T>` is the time `checkpoint.sh` printed, e.g. `2026-11-17T14:05:00Z`.)

### 7. Verify — Terminal B

```sh
./scripts/verify-restore.sh      # PASS/WARN/FAIL for each acceptance check
```

Then fill in the **Tester report** in [TESTING.md](TESTING.md#tester-report).

## Going further: recovery scenarios

The walkthrough proves the happy path. To prove Acrynite behaves correctly when things go
wrong — missing or corrupt WAL, an unavailable S3 backend, an interrupted backup or restore,
recovery to several points in time — work through the **Recovery scenarios** in
[TESTING.md](TESTING.md#recovery-scenarios). Two helper scripts drive the faults (both touch
the lab only, never the source):

```sh
./scripts/break-things.sh          # data-change faults: drop, truncate, delete, update, insert, changes
./scripts/fault.sh                 # storage/process faults: missing/corrupt WAL, S3 down, killed backup/restore
```

Run either with no argument to list its modes.

## Automated scenarios

The faults above also drive an **automated scenario suite** that sets up a fresh lab, injects
one failure, verifies the outcome, and writes a structured PASS/FAIL/SKIP report — no manual
steps. Each scenario resets and rebuilds the lab first, so they are fully isolated.

```sh
./scripts/setup.sh                  # bring up a fresh lab + WAL + one base backup (manual work)
./scripts/run-scenario.sh basic-pitr   # run one scenario in its own fresh lab
./scripts/run-all.sh                # run the whole suite, then write a report
RUN_LARGE=1 ./scripts/run-all.sh    # also run the slow large-database scenario
./scripts/cleanup.sh                # reset (or: ./scripts/cleanup.sh destroy)
```

### The scenarios

Each name below is a scenario you can run on its own with
`./scripts/run-scenario.sh <name>` (add `--keep` to leave the recovery container up for
inspection). They are also the names `run-all.sh` accepts. Every scenario resets and
rebuilds the lab first, so each is fully isolated.

| Scenario | Phase | What it tests | Run it |
| --- | --- | --- | --- |
| `basic-pitr` | P0 | Happy-path PITR: drop `customers`, recover to 100 rows at `T` | `./scripts/run-scenario.sh basic-pitr` |
| `dropped-table` | P3 | Accidental `DELETE` of 40 rows, recovered to all 100 | `./scripts/run-scenario.sh dropped-table` |
| `interrupted-backup` | P0 | SIGKILLed backup is never a recoverable point; next backup succeeds | `./scripts/run-scenario.sh interrupted-backup` |
| `missing-wal` | P0 | Missing tail WAL → recovery fails with a clear coverage message | `./scripts/run-scenario.sh missing-wal` |
| `wal-gap` | P0 | Mid-archive gap → replay stops at the gap (tail-only check misses it) | `./scripts/run-scenario.sh wal-gap` |
| `corrupted-wal` | P1 | Bad CRC fails recovery; no half-replayed cluster promoted | `./scripts/run-scenario.sh corrupted-wal` |
| `wal-interruption` | P1 | S3 outage during archiving → failures recorded, then catch-up | `./scripts/run-scenario.sh wal-interruption` |
| `s3-outage` | P3 | S3 outage during a backup → not registered; next backup succeeds | `./scripts/run-scenario.sh s3-outage` |
| `restore-interruption` | P1 | Killed restore → re-run auto-clears its container; foreign one refused | `./scripts/run-scenario.sh restore-interruption` |
| `timeline-recovery` | P1 | Two targets (t1=100, t2=101) from one base backup across a timeline bump | `./scripts/run-scenario.sh timeline-recovery` |
| `large-database` | P3 | Larger dataset backs up and recovers; durations/size recorded (needs `RUN_LARGE=1`) | `RUN_LARGE=1 ./scripts/run-scenario.sh large-database` |

Each automated scenario mirrors a **manual** recovery scenario you can also walk through by
hand — the fault scripts, step-by-step commands, and the exact message to expect are in
[TESTING.md](TESTING.md#recovery-scenarios), and the automated↔manual mapping is in
[TESTING.md](TESTING.md#what-each-scenario-maps-to).

Reports land in `reports/run-<timestamp>/`: a `summary.md` table, machine-readable
`summary.json` / `results.ndjson`, and per-scenario logs. See
[scenarios/README.md](scenarios/README.md) for the catalog with full expected results, a
sample report in [reports/sample/](reports/sample/), and
[TESTING.md](TESTING.md#automated-scenario-runner) for the full reference.

### Layout

```text
test-lab/
├── scenarios/<name>/scenario.sh   # one file per automated scenario (+ catalog README)
├── scripts/
│   ├── lib.sh                      # shared helpers (runners, baseline, checks, reporting)
│   ├── setup.sh / cleanup.sh       # fresh lab / teardown
│   ├── run-scenario.sh / run-all.sh
│   ├── generate-report.sh
│   ├── break-things.sh / fault.sh  # data-change and storage/process fault drivers
│   └── checkpoint.sh / verify-restore.sh
├── reports/                        # run outputs (git-ignored) + a committed sample/
├── fixtures/                       # optional data (e.g. large-seed.sql)
├── docker-compose.yml · lab.sh · README.md · TESTING.md
```

## lab.sh reference

| Command | Does |
| --- | --- |
| `up` | Build + start; generate `.env` on first run; wait until healthy |
| `shell` | Open a toolbox shell (prints the registration commands) |
| `status` | Containers, last 5 writer rows, `acrynite wal status lab` |
| `restart-db` | Restart PostgreSQL (needed after `wal enable`); shows `archive_mode` |
| `down` | Stop containers, keep data volumes |
| `reset` | Remove containers + data (pgdata, S3 state, work/{storage,tmp,home}); keep the binary |
| `destroy` | `reset` + remove the installed binary and built images |

## Testing an unreleased build

By default the toolbox downloads the latest released Linux binary. To test local code,
build a Linux binary into the shared folder and point `ACRYNITE_BINARY` at it (in `.env`):

```sh
# from the repo root
GOOS=linux GOARCH=amd64 go build -o test-lab/work/bin/acrynite .
# in test-lab/.env
ACRYNITE_BINARY=${LAB_WORK}/bin/acrynite
./lab.sh up
```

## Troubleshooting

- **`wal status` shows failures** — make sure you ran `./lab.sh restart-db` after `wal enable`, and that LocalStack is up (`./lab.sh status`).
- **Nothing archives on an idle DB** — the lab sets `archive_timeout=30s` (via `ARCHIVE_TIMEOUT_LAB`); the writer also keeps WAL flowing.
- **`restore run` says the container already exists** — remove it (`docker rm -f acrynite-lab-recovery`) or pass a different `--container-name`.
- **Port clash** — change `PG_HOST_PORT`, `MINIO_CONSOLE_PORT`, or `RECOVERY_PORT` in `.env`, then `./lab.sh up`.
