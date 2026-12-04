# fixtures

Optional data fixtures used by scenarios.

- [`large-seed.sql`](large-seed.sql) — bulk rows for the `large-database` scenario (which also
  seeds inline via `LARGE_ROWS`). Use it by hand to grow the dataset, e.g. to widen the
  timing window for the `interrupted-backup` / `s3-outage` scenarios on a fast machine.

The baseline schema and the fixed 100-row `customers` table are created by the PostgreSQL
init scripts in [../postgres/initdb/](../postgres/initdb/), not here.
