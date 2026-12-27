-- Version 1 was shipped in several forms. Keep historical profile and
-- membership data while allowing new writes from the current stores.
ALTER TABLE courses ADD COLUMN IF NOT EXISTS active BOOLEAN NOT NULL DEFAULT TRUE;
ALTER TABLE courses ADD COLUMN IF NOT EXISTS updated_at TIMESTAMPTZ;
UPDATE courses SET updated_at = created_at WHERE updated_at IS NULL;
ALTER TABLE courses ALTER COLUMN updated_at SET DEFAULT NOW(),
                    ALTER COLUMN updated_at SET NOT NULL;
ALTER TABLE students ALTER COLUMN university_id DROP NOT NULL;

DO $$
BEGIN
    IF EXISTS (SELECT FROM pg_attribute WHERE attrelid = 'professors'::regclass
               AND attname = 'full_name' AND NOT attisdropped) THEN
        ALTER TABLE professors RENAME COLUMN full_name TO username;
        ALTER TABLE professors ALTER COLUMN email DROP NOT NULL;
    END IF;
    IF EXISTS (SELECT FROM pg_attribute WHERE attrelid = 'students'::regclass
               AND attname = 'full_name' AND NOT attisdropped) THEN
        ALTER TABLE students RENAME COLUMN full_name TO username;
        ALTER TABLE students ALTER COLUMN email DROP NOT NULL;
    END IF;
    IF EXISTS (SELECT FROM pg_attribute WHERE attrelid = 'teams'::regclass
               AND attname = 'formed_by_id' AND NOT attisdropped) THEN
        ALTER TABLE teams ALTER COLUMN formed_by_id DROP NOT NULL;
    END IF;
    IF EXISTS (SELECT FROM pg_attribute WHERE attrelid = 'team_memberships'::regclass
               AND attname = 'added_by_id' AND NOT attisdropped) THEN
        ALTER TABLE team_memberships ALTER COLUMN added_by_id DROP NOT NULL;
    END IF;
END $$;

CREATE TABLE IF NOT EXISTS resource_classes (
    id BIGSERIAL PRIMARY KEY,
    name TEXT NOT NULL,
    version TEXT NOT NULL DEFAULT '',
    description TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS resource_sets (
    id BIGSERIAL PRIMARY KEY,
    course_id BIGINT NOT NULL REFERENCES courses(id) ON DELETE CASCADE,
    resource_class_id BIGINT NOT NULL REFERENCES resource_classes(id),
    owner_type TEXT NOT NULL,
    spec JSONB NOT NULL DEFAULT '{}'::jsonb,
    status JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_updated TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS resource_sets_course_id_idx ON resource_sets (course_id);
CREATE INDEX IF NOT EXISTS resource_sets_class_id_idx ON resource_sets (resource_class_id);

CREATE TABLE IF NOT EXISTS resources (
    id BIGSERIAL PRIMARY KEY,
    resource_set_id BIGINT NOT NULL REFERENCES resource_sets(id) ON DELETE CASCADE,
    resource_class_id BIGINT NOT NULL REFERENCES resource_classes(id),
    spec JSONB NOT NULL DEFAULT '{}'::jsonb,
    status JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_updated TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS resources_set_id_idx ON resources (resource_set_id);

-- Historical rows have no recoverable owner. Keep NULL for these rows.
ALTER TABLE resources ADD COLUMN owner_id BIGINT CHECK (owner_id > 0);
