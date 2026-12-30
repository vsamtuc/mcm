BEGIN;
DO $$ BEGIN
    IF EXISTS (SELECT FROM resources WHERE next_attempt IS NOT NULL) THEN
        RAISE EXCEPTION 'Cannot downgrade with pending resource operations';
    END IF;
END $$;
ALTER TABLE resources DROP COLUMN desired_state, DROP COLUMN phase, DROP COLUMN generation, DROP COLUMN next_attempt;
ALTER TABLE resource_sets DROP COLUMN provisioner_id;
DROP TABLE provisioners;
COMMIT;
