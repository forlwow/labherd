-- Never lose track of a pending transfer or a cleanup that could still be running.
DO $$
BEGIN
    LOCK TABLE runs, result_tasks IN ACCESS EXCLUSIVE MODE;
    IF EXISTS (SELECT 1 FROM result_tasks WHERE state IN ('queued','running') AND request ? 'version') THEN
        RAISE EXCEPTION 'verify and stop active result operations before rollback';
    END IF;
    DROP TRIGGER notify_run ON runs;
    DROP FUNCTION notify_run_change();
    DROP TABLE notifications, result_tasks;
    DROP FUNCTION notify_result_change();
    DROP INDEX idx_runs_user_id_project_id_created_at;
    ALTER TABLE runs DROP COLUMN name, DROP COLUMN note;
    DELETE FROM schema_migrations WHERE id = '0006_results.up.sql';
END $$;
