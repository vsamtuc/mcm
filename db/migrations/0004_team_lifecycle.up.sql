BEGIN;
ALTER TABLE courses
    ADD COLUMN min_team_size INTEGER NOT NULL DEFAULT 1,
    ADD COLUMN team_formation_policy TEXT NOT NULL DEFAULT 'student'
        CHECK (team_formation_policy IN ('student','approval','instructor')),
    ADD CONSTRAINT team_size_range CHECK (min_team_size >= 1 AND min_team_size <= max_team_size);

ALTER TABLE teams ADD COLUMN finalized_at TIMESTAMPTZ,
                  ADD COLUMN disbanded_at TIMESTAMPTZ,
                  ALTER COLUMN status SET DEFAULT 'forming';
ALTER TABLE team_memberships ADD COLUMN ready_at TIMESTAMPTZ;

-- The old active/pending labels carried no consent or approval information.
-- Preserve eligibility for teams with existing allocations.
UPDATE teams t SET status=CASE WHEN EXISTS (
    SELECT 1 FROM resources r JOIN resource_sets rs ON rs.id=r.resource_set_id
    WHERE rs.course_id=t.course_id AND rs.owner_type='Team' AND r.owner_id=t.id
) THEN 'finalized' ELSE 'forming' END WHERE status IN ('active','pending');
ALTER TABLE teams ADD CONSTRAINT team_lifecycle CHECK (status IN ('forming','pending','finalized','disbanded'));
ALTER TABLE teams DROP CONSTRAINT teams_course_id_name_key;
CREATE UNIQUE INDEX current_team_name ON teams(course_id,name) WHERE status <> 'disbanded';
COMMIT;
