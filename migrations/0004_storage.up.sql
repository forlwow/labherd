-- Storage operations share the personal Runner's exclusive queue.
ALTER TABLE projects ADD COLUMN input_paths text[] NOT NULL DEFAULT '{}';
ALTER TABLE preparations ALTER COLUMN project_id DROP NOT NULL;
CREATE TABLE storage_reports (
    user_id uuid PRIMARY KEY REFERENCES users ON DELETE CASCADE,
    report jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);
