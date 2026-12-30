DO $$
BEGIN
    IF EXISTS (SELECT FROM resource_sets WHERE expires_at IS NOT NULL) THEN
        RAISE EXCEPTION 'Remove scheduled resource sets before downgrading';
    END IF;
END $$;
ALTER TABLE resource_sets DROP COLUMN expires_at;
