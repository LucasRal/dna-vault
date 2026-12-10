-- What a recovery request keeps about its outcome.
--
-- The decode writes a small report (how many blocks, how many bytes were
-- corrected, how many blocks could not be repaired). A restored file waits
-- for the customer for a limited time, then is deleted.

-- +goose Up

ALTER TABLE recovery_requests
    -- The codec's report, on success and on failure: three counts, e.g.
    -- {"blocks": 524, "corrected_bytes": 5120, "failed_blocks": 0}.
    ADD COLUMN report        jsonb,
    -- Until when the restored file can be downloaded. Set when restored.
    ADD COLUMN expires_at    timestamptz,
    -- When the customer downloaded it. NULL if never (not yet, or expired).
    ADD COLUMN downloaded_at timestamptz;

-- A restored file always has an end date: nothing waits forever.
ALTER TABLE recovery_requests ADD CONSTRAINT recovery_requests_result_expires CHECK (
    result_key IS NULL OR expires_at IS NOT NULL
);

-- +goose Down

ALTER TABLE recovery_requests DROP CONSTRAINT recovery_requests_result_expires;
ALTER TABLE recovery_requests
    DROP COLUMN report,
    DROP COLUMN expires_at,
    DROP COLUMN downloaded_at;
