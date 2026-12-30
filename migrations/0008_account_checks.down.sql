DO $$
BEGIN
    ALTER TABLE server_accounts DROP COLUMN last_check, DROP COLUMN checked_at;
    DELETE FROM schema_migrations WHERE id = '0008_account_checks.up.sql';
END $$;
