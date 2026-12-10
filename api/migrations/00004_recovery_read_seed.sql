-- Remember the seed of the read made for a recovery.
--
-- The simulated lab damages its read on purpose, with a random generator
-- started from a seed. The same sequence, rate and seed always give the same
-- read. Keeping the seed next to the error rate makes any recovery, and in
-- particular a failed one, reproducible afterwards.

-- +goose Up

-- read_seed: the seed the lab reported for its read. NULL until the read.
-- A whole number that fits in 32 bits, so every tool shows it exactly.
ALTER TABLE recovery_requests ADD COLUMN read_seed bigint
    CHECK (read_seed >= 0 AND read_seed <= 4294967295);

-- +goose Down

ALTER TABLE recovery_requests DROP COLUMN read_seed;
