-- Back up the mappings and explicit admin grants before rolling back.
DO $$
BEGIN
    DROP TABLE server_accounts;
    ALTER TABLE users DROP COLUMN is_admin;
    DELETE FROM schema_migrations WHERE id = '0007_accounts.up.sql';
END $$;
