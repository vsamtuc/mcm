-- Shared course admission text, retrievable by course managers for distribution.
ALTER TABLE courses ADD COLUMN enrollment_password text NOT NULL DEFAULT '';
