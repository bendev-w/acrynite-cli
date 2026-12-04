-- Optional bulk seed for the large-database scenario, for manual use.
-- The large-database scenario seeds this inline (configurable via LARGE_ROWS); this file is
-- the same thing you can run by hand against the source to grow the dataset:
--
--   docker compose exec -T postgres psql -U postgres -d lab_app -f - < fixtures/large-seed.sql
--
-- Adjust the row count to taste.
CREATE TABLE IF NOT EXISTS bulk (
    id      bigserial PRIMARY KEY,
    payload text
);

INSERT INTO bulk (payload)
SELECT md5(g::text)
FROM generate_series(1, 200000) AS g;

SELECT pg_size_pretty(pg_database_size('lab_app')) AS database_size;
