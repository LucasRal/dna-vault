-- A sixth kind of job: discard.
--
-- When the check of a written sequence fails, the package is failed, but its
-- sequence is still in the lab's vault. The platform cannot delete it: it
-- has no way into the lab (rule 2). So it queues a job, and the lab pulls it
-- like any other; an operator then approves the deletion, or refuses it.

-- +goose Up

-- The list of kinds is a CHECK constraint on the column. A constraint cannot
-- be edited: it is dropped and created again with the longer list, in one
-- transaction (goose wraps each migration in one), so there is no moment
-- without it.
ALTER TABLE jobs DROP CONSTRAINT jobs_kind_check;
ALTER TABLE jobs ADD CONSTRAINT jobs_kind_check
    CHECK (kind IN ('encode', 'write', 'verify', 'read', 'decode', 'discard'));

-- +goose Down

-- Going back is only possible once no discard job is left.
DELETE FROM jobs WHERE kind = 'discard';
ALTER TABLE jobs DROP CONSTRAINT jobs_kind_check;
ALTER TABLE jobs ADD CONSTRAINT jobs_kind_check
    CHECK (kind IN ('encode', 'write', 'verify', 'read', 'decode'));
