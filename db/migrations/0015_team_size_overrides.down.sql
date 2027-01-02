DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM teams
        WHERE status <> 'disbanded'
          AND (min_team_size IS NOT NULL OR max_team_size IS NOT NULL)
    ) THEN
        RAISE EXCEPTION 'Clear team size overrides on current teams before downgrading';
    END IF;
END $$;

ALTER TABLE teams
    DROP COLUMN min_team_size,
    DROP COLUMN max_team_size;
