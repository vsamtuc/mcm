BEGIN;
INSERT INTO provisioners(id,name,type) VALUES(0,'Null','null');
ALTER TABLE provisioners ADD CONSTRAINT provisioner_null_identity
    CHECK ((id=0 AND type='null' AND name='Null' AND spec='{}'::jsonb)
        OR (id>0 AND type<>'null'));
UPDATE resource_sets SET provisioner_id=0 WHERE provisioner_id IS NULL;
ALTER TABLE resource_sets ALTER COLUMN provisioner_id SET NOT NULL;
CREATE INDEX resource_sets_provisioner_idx ON resource_sets(provisioner_id);
COMMIT;
