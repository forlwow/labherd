DROP TABLE preparations, runners;
ALTER TABLE projects DROP COLUMN target;
DELETE FROM schema_migrations WHERE id = '0003_personal_runner.up.sql';
