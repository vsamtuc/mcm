BEGIN;
DO $$ BEGIN
    IF EXISTS (SELECT FROM resources WHERE team_id IS NOT NULL)
       OR EXISTS (SELECT FROM resource_sets s JOIN resources r ON r.resource_set_id=s.id
                  JOIN resource_classes c ON c.id=s.resource_class_id
                  WHERE s.owner_type IN ('Student','StudentInTeam') AND c.name='demo' AND c.version='v1')
       OR EXISTS (SELECT FROM set_dependencies)
       OR EXISTS (SELECT FROM grant_dependencies) THEN
        RAISE EXCEPTION 'Remove dependent sets and student or membership grants before downgrading';
    END IF;
END $$;
DROP TABLE grant_dependencies, set_dependencies;
DROP INDEX resource_grant_owner;
ALTER TABLE resources DROP COLUMN team_id;
COMMIT;
