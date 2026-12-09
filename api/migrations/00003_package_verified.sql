-- Remember that a package's read-back was verified.
--
-- The verify job does three things in order: check the sequence read back from
-- the vault, delete the platform's copies, record the purge. If the worker
-- dies between the second and the third, the next attempt finds files already
-- deleted and could not run the check again. This timestamp is written BEFORE
-- the first delete, so a retry knows the check passed and only has to finish
-- the clean-up.

-- +goose Up

-- verified_at: when the read-back decoded to the uploaded checksum.
-- NULL until then.
ALTER TABLE packages ADD COLUMN verified_at timestamptz;

-- +goose Down

ALTER TABLE packages DROP COLUMN verified_at;
