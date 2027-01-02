-- Undo a fresh installation only. Refuse to discard application data.
BEGIN;

DO $$
BEGIN
    IF EXISTS (SELECT FROM courses)
        OR EXISTS (SELECT FROM professors)
        OR EXISTS (SELECT FROM students)
        OR EXISTS (SELECT FROM resource_classes)
        OR EXISTS (SELECT FROM provisioners WHERE id NOT IN (0, 1)
            OR (id = 1 AND (name <> 'demo' OR type <> 'demo' OR spec <> '{}')))
    THEN
        RAISE EXCEPTION 'Cannot remove the MCM baseline from a populated database';
    END IF;
END $$;

DROP TABLE kubernetes_certificate_cache, grant_dependencies, set_dependencies,
    resources, resource_sets, resource_classes, provisioners, team_change_requests,
    team_memberships, teams, course_enrollments, course_instructors, courses,
    students, professors;

COMMIT;
