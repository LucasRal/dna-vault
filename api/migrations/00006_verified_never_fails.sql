-- Two rules about failed packages.
--
-- 1. A package whose read-back was verified never becomes "failed". Once
--    verified_at is set, the platform may already have deleted its copies:
--    the vault holds the only one. Marking such a package failed would
--    strand a good sequence. The code retries the purge for as long as it
--    takes; this constraint makes the database refuse the other outcome,
--    whatever code asks for it.
--
-- 2. A failed package keeps its files for a while (FAILED_RETENTION), then
--    the worker deletes them and sets purged_at. So purged_at now has two
--    meanings, told apart by the status: "purged when vaulted" and "cleaned
--    up after a failure". No column is added for that.

-- +goose Up

ALTER TABLE packages ADD CONSTRAINT packages_verified_never_failed CHECK (
    NOT (status = 'failed' AND verified_at IS NOT NULL)
);

-- The sweep looks for failed packages that still have files.
CREATE INDEX packages_failed_unpurged_idx ON packages (updated_at)
    WHERE status = 'failed' AND purged_at IS NULL;

-- +goose Down

DROP INDEX packages_failed_unpurged_idx;
ALTER TABLE packages DROP CONSTRAINT packages_verified_never_failed;
