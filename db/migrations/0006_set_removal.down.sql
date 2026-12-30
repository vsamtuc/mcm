BEGIN;
DO $$ BEGIN
    IF EXISTS (SELECT FROM resource_sets WHERE deleting) THEN
        RAISE EXCEPTION 'Cannot downgrade while resource sets are being removed';
    END IF;
END $$;
ALTER TABLE resources DROP CONSTRAINT resources_resource_set_id_fkey,
    ADD CONSTRAINT resources_resource_set_id_fkey FOREIGN KEY (resource_set_id)
    REFERENCES resource_sets(id) ON DELETE CASCADE;
ALTER TABLE resource_sets DROP COLUMN deleting;
COMMIT;
