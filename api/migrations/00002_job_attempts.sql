-- Count how many times a job has been claimed.
--
-- A worker can die in the middle of a job. Its claim then goes stale and the
-- job returns to the queue. This counter stops that from repeating forever:
-- after 3 attempts the job fails.
--
-- This is a second migration, not an edit of the first one. A database that
-- already applied 00001 would never see a change made to that file; goose only
-- runs files it has not recorded yet.

-- +goose Up

-- attempts: how many times the job was claimed. 0 while it has never been taken.
ALTER TABLE jobs ADD COLUMN attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0);

-- Finding stale claims looks at claimed jobs by claim time. Only claimed rows
-- are indexed, so this stays small.
CREATE INDEX jobs_claimed_idx ON jobs (claimed_at) WHERE status = 'claimed';

-- +goose Down

DROP INDEX jobs_claimed_idx;
ALTER TABLE jobs DROP COLUMN attempts;
