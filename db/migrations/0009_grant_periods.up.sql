ALTER TABLE resource_sets ADD COLUMN expires_at timestamptz;
CREATE INDEX resource_sets_expiry ON resource_sets(expires_at) WHERE expires_at IS NOT NULL;
