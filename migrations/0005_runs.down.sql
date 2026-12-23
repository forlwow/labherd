-- Do not discard the only durable record of a live or unverified container.
DO $$
BEGIN
    LOCK TABLE runs IN ACCESS EXCLUSIVE MODE;
    IF EXISTS (SELECT 1 FROM runs WHERE confirmed_at IS NOT NULL AND finished_at IS NULL) THEN
        RAISE EXCEPTION 'verify and stop active experiments before rollback';
    END IF;
    DROP TABLE runs;
    DELETE FROM schema_migrations WHERE id = '0005_runs.up.sql';
END $$;
