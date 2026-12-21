ALTER TABLE projects ADD COLUMN target jsonb NOT NULL DEFAULT '{}';

CREATE TABLE runners (
    user_id uuid PRIMARY KEY REFERENCES users ON DELETE CASCADE,
    id uuid NOT NULL DEFAULT gen_random_uuid(),
    session_id uuid NOT NULL REFERENCES sessions ON DELETE CASCADE,
    secret_hash bytea NOT NULL,
    inventory jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE preparations (
    sequence_no bigint GENERATED ALWAYS AS IDENTITY,
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id uuid NOT NULL REFERENCES users ON DELETE CASCADE,
    runner_id uuid NOT NULL,
    project_id uuid NOT NULL REFERENCES projects ON DELETE CASCADE,
    request jsonb NOT NULL,
    state text NOT NULL DEFAULT 'queued' CHECK (state IN ('queued','running','done','failed')),
    result jsonb,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX uq_preparations_active ON preparations(user_id) WHERE state IN ('queued','running');
CREATE INDEX idx_preparations_history ON preparations(user_id,sequence_no DESC);
CREATE INDEX idx_preparations_preview ON preparations(user_id,(request->>'preview_id')) WHERE state<>'failed';
