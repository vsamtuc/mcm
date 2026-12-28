-- An enrollment deadline is required even before team scheduling is configured.
ALTER TABLE courses ALTER COLUMN team_lock_date DROP NOT NULL;

-- Only remove the old automatically generated lock, preserving the deadline.
UPDATE courses SET team_lock_date = NULL
WHERE team_lock_date = created_at AND add_drop_deadline = created_at;
