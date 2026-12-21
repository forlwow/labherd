-- Flatten current links back to the manual values understood by the old workspace.
UPDATE projects p SET environment = e.name, environment_id = NULL
FROM environments e WHERE e.user_id = p.user_id AND e.id = p.environment_id;
UPDATE projects p SET dataset_path = d.path, dataset_id = NULL
FROM datasets d WHERE d.user_id = p.user_id AND d.id = p.dataset_id;
ALTER TABLE projects DROP COLUMN environment_id, DROP COLUMN dataset_id;
DROP TABLE datasets, environments;
DELETE FROM schema_migrations WHERE id = '0002_project_resources.up.sql';
