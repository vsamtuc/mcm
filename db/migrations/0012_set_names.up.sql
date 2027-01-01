ALTER TABLE resource_sets ADD COLUMN name text;
ALTER TABLE resource_sets ADD CONSTRAINT set_name_format
    CHECK (length(name) <= 63 AND name ~ '^[a-z]([a-z0-9-]*[a-z0-9])?$');
ALTER TABLE resource_sets ADD UNIQUE (course_id, name);
