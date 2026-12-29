BEGIN;
-- The old uniqueness rule prevents rollback if a disbanded name was reused.
ALTER TABLE teams ADD UNIQUE (course_id,name);
DROP INDEX current_team_name;
ALTER TABLE teams DROP CONSTRAINT team_lifecycle,
                  DROP COLUMN finalized_at, DROP COLUMN disbanded_at,
                  ALTER COLUMN status SET DEFAULT 'pending';
UPDATE teams SET status='active' WHERE status IN ('forming','finalized');
ALTER TABLE team_memberships DROP COLUMN ready_at;
ALTER TABLE courses DROP COLUMN min_team_size, DROP COLUMN team_formation_policy;
COMMIT;
