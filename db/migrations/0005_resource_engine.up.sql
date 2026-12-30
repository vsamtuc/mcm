BEGIN;
CREATE TABLE provisioners (
    id BIGSERIAL PRIMARY KEY,
    name TEXT UNIQUE NOT NULL,
    type TEXT NOT NULL,
    spec JSONB NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(spec)='object')
);
INSERT INTO provisioners(name,type) VALUES ('demo','demo');

-- Preserve old set status data for downgrade. Sets no longer expose a status.
ALTER TABLE resource_sets ADD COLUMN provisioner_id BIGINT REFERENCES provisioners(id);
UPDATE resource_sets s SET provisioner_id=(SELECT id FROM provisioners WHERE name='demo')
    FROM resource_classes c WHERE c.id=s.resource_class_id AND c.name='demo' AND c.version='v1';
-- Do not schedule work for historical resources on upgrade.
ALTER TABLE resources
    ADD COLUMN desired_state TEXT NOT NULL DEFAULT 'present' CHECK (desired_state IN ('present','absent')),
    ADD COLUMN phase TEXT NOT NULL DEFAULT 'active' CHECK (phase IN ('pending','applying','active','deleting','failed')),
    ADD COLUMN generation BIGINT NOT NULL DEFAULT 1,
    ADD COLUMN next_attempt TIMESTAMPTZ;
UPDATE resources SET phase='failed' WHERE status->>'phase'='failed';
CREATE INDEX resources_due ON resources(next_attempt,id) WHERE next_attempt IS NOT NULL;
COMMIT;
