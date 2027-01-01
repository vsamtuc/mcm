-- Match ResourceClass.DefaultSetName for existing sets, reserving explicit
-- names first. Process older sets first so suffix assignment is deterministic.
DO $$
DECLARE
    item record;
    base text;
    candidate text;
    suffix text;
    counter integer;
BEGIN
    FOR item IN
        SELECT s.id, s.course_id, c.name AS class
        FROM resource_sets s JOIN resource_classes c ON c.id = s.resource_class_id
        WHERE s.name IS NULL ORDER BY s.course_id, s.id
    LOOP
        base := CASE item.class
            WHEN 'kubernetes-namespace' THEN 'namespace'
            WHEN 'kubernetes-credentials' THEN 'user-certificate'
            WHEN 'kubernetes-role' THEN 'k8s-role'
            WHEN 'kubernetes-rolebinding' THEN 'k8s-rolebinding'
            ELSE trim(both '-' FROM regexp_replace(lower(item.class), '[^a-z0-9-]+', '-', 'g'))
        END;
        IF base = '' THEN base := 'set';
        ELSIF base ~ '^[0-9]' THEN base := 'set-' || base;
        END IF;
        candidate := rtrim(left(base, 63), '-');
        counter := 1;
        WHILE EXISTS (SELECT FROM resource_sets WHERE course_id = item.course_id AND name = candidate)
        LOOP
            counter := counter + 1;
            suffix := '-' || counter;
            candidate := rtrim(left(base, 63 - length(suffix)), '-') || suffix;
        END LOOP;
        UPDATE resource_sets SET name = candidate WHERE id = item.id;
    END LOOP;
END $$;
ALTER TABLE resource_sets ALTER COLUMN name SET NOT NULL;
