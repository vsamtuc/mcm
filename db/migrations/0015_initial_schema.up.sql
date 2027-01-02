-- The first supported baseline retains the version of the last development schema.
BEGIN;

CREATE TABLE professors (
    id BIGSERIAL PRIMARY KEY,
    keycloak_id UUID NOT NULL UNIQUE,
    username TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE students (
    id BIGSERIAL PRIMARY KEY,
    keycloak_id UUID NOT NULL UNIQUE,
    university_id VARCHAR(32) UNIQUE,
    username TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE courses (
    id BIGSERIAL PRIMARY KEY,
    code VARCHAR(16) NOT NULL UNIQUE,
    title TEXT NOT NULL,
    term VARCHAR(16) NOT NULL,
    active BOOLEAN NOT NULL DEFAULT true,
    max_team_size INTEGER NOT NULL DEFAULT 4 CHECK (max_team_size >= 0),
    add_drop_deadline TIMESTAMPTZ NOT NULL,
    team_lock_date TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    min_team_size INTEGER NOT NULL DEFAULT 1,
    team_formation_policy TEXT NOT NULL DEFAULT 'student'
        CHECK (team_formation_policy IN ('student', 'approval', 'instructor')),
    enrollment_password TEXT NOT NULL DEFAULT '',
    CHECK (team_lock_date >= add_drop_deadline),
    CONSTRAINT team_size_range CHECK (min_team_size >= 1 AND min_team_size <= max_team_size)
);

CREATE TABLE course_instructors (
    id BIGSERIAL PRIMARY KEY,
    course_id BIGINT NOT NULL REFERENCES courses(id) ON DELETE CASCADE,
    professor_id BIGINT NOT NULL REFERENCES professors(id) ON DELETE CASCADE,
    role VARCHAR(32) NOT NULL DEFAULT 'primary',
    added_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (course_id, professor_id)
);
CREATE INDEX idx_course_instructors_course ON course_instructors(course_id);
CREATE INDEX idx_course_instructors_professor ON course_instructors(professor_id);

CREATE TABLE course_enrollments (
    id BIGSERIAL PRIMARY KEY,
    course_id BIGINT NOT NULL REFERENCES courses(id) ON DELETE CASCADE,
    student_id BIGINT NOT NULL REFERENCES students(id) ON DELETE CASCADE,
    role VARCHAR(16) NOT NULL DEFAULT 'student',
    enrolled_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (course_id, student_id)
);
CREATE INDEX idx_course_enrollments_course ON course_enrollments(course_id);
CREATE INDEX idx_course_enrollments_student ON course_enrollments(student_id);

CREATE TABLE teams (
    id BIGSERIAL PRIMARY KEY,
    course_id BIGINT NOT NULL REFERENCES courses(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    status VARCHAR(16) NOT NULL DEFAULT 'forming',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    finalized_at TIMESTAMPTZ,
    disbanded_at TIMESTAMPTZ,
    min_team_size INTEGER CHECK (min_team_size >= 1),
    max_team_size INTEGER CHECK (max_team_size >= 1),
    CONSTRAINT team_lifecycle CHECK (status IN ('forming', 'pending', 'finalized', 'disbanded')),
    CONSTRAINT team_override_range CHECK (min_team_size <= max_team_size)
);
CREATE INDEX idx_teams_course ON teams(course_id);
CREATE UNIQUE INDEX current_team_name ON teams(course_id, name) WHERE status <> 'disbanded';

CREATE TABLE team_memberships (
    id BIGSERIAL PRIMARY KEY,
    team_id BIGINT NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
    student_id BIGINT NOT NULL REFERENCES students(id) ON DELETE CASCADE,
    added_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    ready_at TIMESTAMPTZ,
    UNIQUE (team_id, student_id)
);
CREATE INDEX idx_team_memberships_student ON team_memberships(student_id);
CREATE INDEX idx_team_memberships_team ON team_memberships(team_id);

CREATE TABLE team_change_requests (
    id BIGSERIAL PRIMARY KEY,
    team_id BIGINT NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
    requested_by_id BIGINT NOT NULL REFERENCES students(id) ON DELETE RESTRICT,
    request_type VARCHAR(32) NOT NULL,
    payload JSONB NOT NULL,
    status VARCHAR(16) NOT NULL DEFAULT 'pending',
    reviewed_by_id BIGINT REFERENCES professors(id) ON DELETE SET NULL,
    reviewed_at TIMESTAMPTZ,
    decision_note TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX idx_team_change_requests_team ON team_change_requests(team_id);

CREATE TABLE provisioners (
    id BIGSERIAL PRIMARY KEY,
    name TEXT NOT NULL UNIQUE,
    type TEXT NOT NULL,
    spec JSONB NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(spec) = 'object'),
    CONSTRAINT provisioner_null_identity CHECK (
        (id = 0 AND type = 'null' AND name = 'Null' AND spec = '{}')
        OR (id > 0 AND type <> 'null')
    )
);
-- The demo provisioner takes the first generated ID. Null always uses ID zero.
INSERT INTO provisioners(name, type) VALUES ('demo', 'demo');
INSERT INTO provisioners(id, name, type) VALUES (0, 'Null', 'null');

CREATE TABLE resource_classes (
    id BIGSERIAL PRIMARY KEY,
    name TEXT NOT NULL,
    version TEXT NOT NULL DEFAULT '',
    description TEXT NOT NULL DEFAULT ''
);

CREATE TABLE resource_sets (
    id BIGSERIAL PRIMARY KEY,
    course_id BIGINT NOT NULL REFERENCES courses(id) ON DELETE CASCADE,
    resource_class_id BIGINT NOT NULL REFERENCES resource_classes(id),
    owner_type TEXT NOT NULL,
    spec JSONB NOT NULL DEFAULT '{}',
    status JSONB NOT NULL DEFAULT '{}',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_updated TIMESTAMPTZ NOT NULL DEFAULT now(),
    provisioner_id BIGINT NOT NULL REFERENCES provisioners(id),
    deleting BOOLEAN NOT NULL DEFAULT false,
    expires_at TIMESTAMPTZ,
    name TEXT NOT NULL,
    UNIQUE (course_id, name),
    CONSTRAINT set_name_format CHECK (length(name) <= 63 AND name ~ '^[a-z]([a-z0-9-]*[a-z0-9])?$')
);
CREATE INDEX resource_sets_course_id_idx ON resource_sets(course_id);
CREATE INDEX resource_sets_class_id_idx ON resource_sets(resource_class_id);
CREATE INDEX resource_sets_provisioner_idx ON resource_sets(provisioner_id);
CREATE INDEX resource_sets_expiry ON resource_sets(expires_at) WHERE expires_at IS NOT NULL;

CREATE TABLE resources (
    id BIGSERIAL PRIMARY KEY,
    resource_set_id BIGINT NOT NULL REFERENCES resource_sets(id) ON DELETE RESTRICT,
    resource_class_id BIGINT NOT NULL REFERENCES resource_classes(id),
    spec JSONB NOT NULL DEFAULT '{}',
    status JSONB NOT NULL DEFAULT '{}',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_updated TIMESTAMPTZ NOT NULL DEFAULT now(),
    owner_id BIGINT CHECK (owner_id > 0),
    desired_state TEXT NOT NULL DEFAULT 'present' CHECK (desired_state IN ('present', 'absent')),
    phase TEXT NOT NULL DEFAULT 'active' CHECK (phase IN ('pending', 'applying', 'active', 'deleting', 'failed')),
    generation BIGINT NOT NULL DEFAULT 1,
    next_attempt TIMESTAMPTZ,
    team_id BIGINT REFERENCES teams(id) ON DELETE RESTRICT,
    secrets_ciphertext TEXT
);
CREATE INDEX resources_set_id_idx ON resources(resource_set_id);
CREATE INDEX resource_grant_owner ON resources(resource_set_id, owner_id, team_id);
CREATE INDEX resources_due ON resources(next_attempt, id) WHERE next_attempt IS NOT NULL;

CREATE TABLE set_dependencies (
    set_id BIGINT NOT NULL REFERENCES resource_sets(id) ON DELETE CASCADE,
    name TEXT NOT NULL CHECK (name <> ''),
    prerequisite_id BIGINT NOT NULL REFERENCES resource_sets(id),
    PRIMARY KEY (set_id, name),
    CHECK (set_id <> prerequisite_id)
);
CREATE INDEX set_dependents ON set_dependencies(prerequisite_id);

CREATE TABLE grant_dependencies (
    grant_id BIGINT NOT NULL REFERENCES resources(id) ON DELETE CASCADE,
    name TEXT NOT NULL CHECK (name <> ''),
    prerequisite_id BIGINT NOT NULL REFERENCES resources(id) ON DELETE RESTRICT,
    PRIMARY KEY (grant_id, name),
    CHECK (grant_id <> prerequisite_id)
);
CREATE INDEX grant_dependents ON grant_dependencies(prerequisite_id);

CREATE TABLE kubernetes_certificate_cache (
    resource_set_id BIGINT NOT NULL REFERENCES resource_sets(id) ON DELETE CASCADE,
    student_id BIGINT NOT NULL REFERENCES students(id) ON DELETE CASCADE,
    expires_at TIMESTAMPTZ NOT NULL,
    ciphertext TEXT NOT NULL CHECK (ciphertext <> ''),
    PRIMARY KEY (resource_set_id, student_id)
);
CREATE INDEX kubernetes_certificate_expiry ON kubernetes_certificate_cache(expires_at);

COMMIT;
