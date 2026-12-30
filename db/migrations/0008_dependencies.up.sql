BEGIN;
-- StudentInTeam grants pair the student owner with a stable team ID.
ALTER TABLE resources ADD COLUMN team_id bigint REFERENCES teams(id) ON DELETE RESTRICT;
CREATE INDEX resource_grant_owner ON resources(resource_set_id,owner_id,team_id);
-- Bindings are immutable. New sets can only reference existing sets.
CREATE TABLE set_dependencies (
    set_id bigint NOT NULL REFERENCES resource_sets(id) ON DELETE CASCADE,
    name text NOT NULL CHECK (name <> ''),
    prerequisite_id bigint NOT NULL REFERENCES resource_sets(id),
    PRIMARY KEY (set_id, name),
    CHECK (set_id <> prerequisite_id)
);
CREATE INDEX set_dependents ON set_dependencies(prerequisite_id);
CREATE TABLE grant_dependencies (
    grant_id bigint NOT NULL REFERENCES resources(id) ON DELETE CASCADE,
    name text NOT NULL CHECK (name <> ''),
    prerequisite_id bigint NOT NULL REFERENCES resources(id) ON DELETE RESTRICT,
    PRIMARY KEY (grant_id, name),
    CHECK (grant_id <> prerequisite_id)
);
CREATE INDEX grant_dependents ON grant_dependencies(prerequisite_id);
COMMIT;
