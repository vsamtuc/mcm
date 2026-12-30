BEGIN;
ALTER TABLE resource_sets ADD COLUMN deleting BOOLEAN NOT NULL DEFAULT false;
-- Only the worker may discard a grant after the driver confirms deletion.
ALTER TABLE resources DROP CONSTRAINT resources_resource_set_id_fkey,
    ADD CONSTRAINT resources_resource_set_id_fkey FOREIGN KEY (resource_set_id)
    REFERENCES resource_sets(id) ON DELETE RESTRICT;
COMMIT;
