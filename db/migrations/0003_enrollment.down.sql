UPDATE courses SET team_lock_date = add_drop_deadline WHERE team_lock_date IS NULL;
ALTER TABLE courses ALTER COLUMN team_lock_date SET NOT NULL;
