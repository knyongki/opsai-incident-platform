-- +goose Up
-- A job is cancelled when its incident is resolved before analysis runs, so no
-- billed provider call is made for a closed incident.
ALTER TABLE analysis_jobs
    DROP CONSTRAINT analysis_jobs_status_check,
    ADD CONSTRAINT analysis_jobs_status_check
        CHECK (status IN ('pending', 'running', 'completed', 'failed', 'cancelled'));

-- Queued jobs of incidents that are already resolved are cancelled the same way.
UPDATE analysis_jobs j
SET status = 'cancelled', last_error = 'INCIDENT_RESOLVED', updated_at = clock_timestamp()
FROM incidents i
WHERE i.id = j.incident_id AND i.status = 'resolved' AND j.status = 'pending';

-- +goose Down
-- Fails while cancelled jobs exist, so their state is never silently changed.
ALTER TABLE analysis_jobs
    DROP CONSTRAINT analysis_jobs_status_check,
    ADD CONSTRAINT analysis_jobs_status_check
        CHECK (status IN ('pending', 'running', 'completed', 'failed'));
