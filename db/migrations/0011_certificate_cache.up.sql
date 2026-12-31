CREATE TABLE kubernetes_certificate_cache (
    resource_set_id bigint NOT NULL REFERENCES resource_sets(id) ON DELETE CASCADE,
    student_id bigint NOT NULL REFERENCES students(id) ON DELETE CASCADE,
    expires_at timestamptz NOT NULL,
    ciphertext text NOT NULL CHECK (ciphertext <> ''),
    PRIMARY KEY (resource_set_id, student_id)
);
CREATE INDEX kubernetes_certificate_expiry ON kubernetes_certificate_cache(expires_at);
