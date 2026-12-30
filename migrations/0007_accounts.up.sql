-- Administrative authority is explicit and independent of the personal role.
ALTER TABLE users ADD COLUMN is_admin boolean NOT NULL DEFAULT false,
    ADD CONSTRAINT admin_requires_user CHECK (NOT is_admin OR role = 'user');

CREATE TABLE server_accounts (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id uuid NOT NULL REFERENCES users ON DELETE CASCADE,
    node_id text NOT NULL,
    account text NOT NULL,
    ssh_host text NOT NULL,
    revision uuid NOT NULL DEFAULT gen_random_uuid(),
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT uq_server_accounts_user_id_node_id UNIQUE (user_id,node_id)
);
