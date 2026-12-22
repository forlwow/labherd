DROP TABLE storage_reports;
DELETE FROM preparations WHERE project_id IS NULL;
ALTER TABLE preparations ALTER COLUMN project_id SET NOT NULL;
ALTER TABLE projects DROP COLUMN input_paths;
DELETE FROM schema_migrations WHERE id = '0004_storage.up.sql';
