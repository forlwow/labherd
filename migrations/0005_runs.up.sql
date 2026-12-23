-- A runner can exit or be replaced without ending the remote container.
-- Keep its instance ID for fencing, without a cascading session dependency.
CREATE TABLE runs (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id uuid NOT NULL REFERENCES users,
    project_id uuid NOT NULL REFERENCES projects,
    runner_id uuid NOT NULL,
    project_binding text NOT NULL,
    spec jsonb NOT NULL,
    plan jsonb,
    status jsonb NOT NULL DEFAULT '{}',
    state text NOT NULL DEFAULT 'inspecting' CHECK (state IN (
        'inspecting','ready','preparing','waiting','building','starting',
        'running','unknown','succeeded','failed','canceled'
    )),
    cancel_requested boolean NOT NULL DEFAULT false,
    confirmed_at timestamptz,
    started_at timestamptz,
    finished_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CHECK ((finished_at IS NOT NULL) = (state IN ('succeeded','failed','canceled'))),
    CHECK (confirmed_at IS NULL OR plan IS NOT NULL)
);
CREATE INDEX idx_runs_user_id_created_at ON runs(user_id,created_at DESC);
-- Unconfirmed previews do not reserve a GPU. Uncertain containers keep their claim.
CREATE UNIQUE INDEX uq_runs_active_device
    ON runs ((spec #>> '{work,target,node_id}'),(spec #>> '{work,target,gpu_uuid}'))
    WHERE confirmed_at IS NOT NULL AND finished_at IS NULL;
