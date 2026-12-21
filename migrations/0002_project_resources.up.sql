CREATE TABLE environments (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id uuid NOT NULL REFERENCES users,
    name text NOT NULL,
    description text NOT NULL DEFAULT '',
    archived boolean NOT NULL DEFAULT false,
    revision bigint NOT NULL DEFAULT 1,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT uq_environments_user_id_name UNIQUE (user_id, name),
    CONSTRAINT uq_environments_user_id_id UNIQUE (user_id, id)
);

CREATE TABLE datasets (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id uuid NOT NULL REFERENCES users,
    name text NOT NULL,
    path text NOT NULL,
    description text NOT NULL DEFAULT '',
    archived boolean NOT NULL DEFAULT false,
    revision bigint NOT NULL DEFAULT 1,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT uq_datasets_user_id_name UNIQUE (user_id, name),
    CONSTRAINT uq_datasets_user_id_id UNIQUE (user_id, id)
);

-- Preserve manual values. A link always points to a resource of the same owner and type.
ALTER TABLE projects
    ADD COLUMN environment_id uuid,
    ADD COLUMN dataset_id uuid,
    ADD FOREIGN KEY (user_id, environment_id) REFERENCES environments (user_id, id),
    ADD FOREIGN KEY (user_id, dataset_id) REFERENCES datasets (user_id, id),
    ADD CONSTRAINT environment_source CHECK (environment_id IS NULL OR environment = ''),
    ADD CONSTRAINT dataset_source CHECK (dataset_id IS NULL OR dataset_path = '');
