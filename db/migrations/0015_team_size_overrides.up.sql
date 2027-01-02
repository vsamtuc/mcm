ALTER TABLE teams
    ADD COLUMN min_team_size INTEGER CHECK (min_team_size >= 1),
    ADD COLUMN max_team_size INTEGER CHECK (max_team_size >= 1),
    ADD CONSTRAINT team_override_range CHECK (min_team_size <= max_team_size);
