-- Personal annotations are independent of frozen commands and Runner observations.
ALTER TABLE runs
    ADD COLUMN name text NOT NULL DEFAULT '',
    ADD COLUMN note text NOT NULL DEFAULT '';
CREATE INDEX idx_runs_user_id_project_id_created_at
    ON runs (user_id,project_id,created_at DESC,id DESC) WHERE confirmed_at IS NOT NULL;

-- Only transfer and cleanup summaries are durable. File views never enter SQL.
CREATE TABLE result_tasks (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id uuid NOT NULL REFERENCES users,
    run_id uuid NOT NULL REFERENCES runs,
    runner_id uuid NOT NULL,
    request jsonb NOT NULL CHECK (request->>'action' IN ('pull','clean')),
    state text NOT NULL DEFAULT 'queued' CHECK (state IN ('queued','running','ready','done','failed')),
    result jsonb CHECK (NOT (result ?| ARRAY['data','entry','entries'])),
    progress jsonb,
    error text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX idx_result_tasks_user_id_updated_at ON result_tasks(user_id,updated_at DESC,id DESC);
CREATE INDEX idx_result_tasks_user_id_run_id ON result_tasks(user_id,run_id,updated_at DESC,id DESC);
CREATE UNIQUE INDEX uq_result_tasks_active_run_id ON result_tasks(run_id)
    WHERE state IN ('queued','running');

CREATE TABLE notifications (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id uuid NOT NULL REFERENCES users,
    run_id uuid NOT NULL REFERENCES runs,
    kind text NOT NULL,
    message text NOT NULL,
    is_read boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX idx_notifications_user_id_created_at ON notifications(user_id,created_at DESC);
CREATE INDEX idx_notifications_user_id_unread ON notifications(user_id) WHERE NOT is_read;

-- Emit once per transition, even when a lost poll acknowledgement is retried.
-- Keep excerpts out of the inbox. They belong to the private run details.
CREATE FUNCTION notify_run_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.state <> OLD.state AND NEW.state IN ('succeeded','failed','unknown','canceled') THEN
        INSERT INTO notifications(user_id,run_id,kind,message)
        VALUES (NEW.user_id,NEW.id,'run_' || NEW.state,
            CASE NEW.state WHEN 'succeeded' THEN '训练已完成' WHEN 'failed' THEN '实验失败'
            WHEN 'unknown' THEN '实验状态待核实' ELSE '实验已取消' END ||
            COALESCE(' · ' || (NEW.status #>> '{diagnosis,summary}'),''));
    ELSIF NEW.status #>> '{diagnosis,kind}' IS NOT NULL AND
          NEW.status #>> '{diagnosis,kind}' IS DISTINCT FROM OLD.status #>> '{diagnosis,kind}' THEN
        INSERT INTO notifications(user_id,run_id,kind,message)
        VALUES (NEW.user_id,NEW.id,'diagnosis',NEW.status #>> '{diagnosis,summary}');
    END IF;
    RETURN NULL;
END $$;

CREATE TRIGGER notify_run AFTER UPDATE OF state,status ON runs
    FOR EACH ROW WHEN (NEW.confirmed_at IS NOT NULL) EXECUTE FUNCTION notify_run_change();

CREATE FUNCTION notify_result_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO notifications(user_id,run_id,kind,message)
    VALUES (NEW.user_id,NEW.run_id,(NEW.request->>'action') || '_' || NEW.state,
        CASE WHEN NEW.request->>'action' = 'pull' THEN '取回结果' ELSE '清理临时文件' END ||
        CASE WHEN NEW.state = 'done' THEN '已完成' ELSE '失败' END);
    RETURN NULL;
END $$;

CREATE TRIGGER notify_result AFTER UPDATE OF state ON result_tasks
    FOR EACH ROW WHEN (NEW.state <> OLD.state AND NEW.state IN ('done','failed') AND NEW.request ? 'version')
    EXECUTE FUNCTION notify_result_change();
