BEGIN;
-- Version 6 cannot operate a Null-backed demo set. Legacy classes had
-- no provisioner in version 6 and can safely return to that state.
DO $$ BEGIN
    IF EXISTS (SELECT FROM resource_sets s JOIN resource_classes c
               ON c.id=s.resource_class_id
               WHERE s.provisioner_id=0 AND c.name='demo' AND c.version='v1')
       OR NOT EXISTS (SELECT FROM provisioners WHERE id=1 AND type='demo') THEN
        RAISE EXCEPTION 'Version 6 requires demo provisioner 1 and no Null-backed demo sets';
    END IF;
END $$;
DROP INDEX resource_sets_provisioner_idx;
ALTER TABLE resource_sets ALTER COLUMN provisioner_id DROP NOT NULL;
UPDATE resource_sets SET provisioner_id=NULL WHERE provisioner_id=0;
ALTER TABLE provisioners DROP CONSTRAINT provisioner_null_identity;
DELETE FROM provisioners WHERE id=0;
COMMIT;
