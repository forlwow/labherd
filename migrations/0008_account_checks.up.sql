ALTER TABLE server_accounts
    ADD COLUMN last_check jsonb,
    ADD COLUMN checked_at timestamptz,
    ADD CONSTRAINT check_timestamp_pair CHECK ((last_check IS NULL) = (checked_at IS NULL));
