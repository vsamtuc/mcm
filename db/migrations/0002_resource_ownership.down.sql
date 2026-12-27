-- Return to the current v1 contract, retaining compatibility repairs.
-- Avoid silently discarding assignments made after upgrading.
DO $$
BEGIN
    IF EXISTS (SELECT FROM resources WHERE owner_id IS NOT NULL) THEN
        RAISE EXCEPTION 'Cannot drop owner_id while resource assignments exist';
    END IF;
END $$;
ALTER TABLE resources DROP COLUMN owner_id;
