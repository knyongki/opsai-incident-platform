-- name: ClaimAnalysisJob :one
WITH candidate AS (
    SELECT id FROM analysis_jobs
    WHERE status = 'pending' AND available_at <= clock_timestamp()
        AND attempt_count < sqlc.arg(max_attempts)::integer
        -- A resolved incident is never analyzed, even if a path forgot to cancel its job.
        AND NOT EXISTS (SELECT 1 FROM incidents i
                        WHERE i.id = analysis_jobs.incident_id AND i.status = 'resolved')
    ORDER BY available_at, id
    LIMIT 1 FOR UPDATE SKIP LOCKED
)
UPDATE analysis_jobs j
SET status = 'running', attempt_count = j.attempt_count + 1,
    claim_token = sqlc.arg(claim_token)::uuid, locked_at = clock_timestamp(),
    lease_expires_at = clock_timestamp() + sqlc.arg(lease_ms)::bigint * interval '1 millisecond',
    updated_at = clock_timestamp()
FROM candidate WHERE j.id = candidate.id
RETURNING j.*;

-- name: LockAnalysisJob :one
SELECT * FROM analysis_jobs WHERE id = $1 FOR UPDATE;

-- name: GetClaimedAnalysisInput :one
SELECT i.id, i.title, i.description, i.alarm_code, i.severity, i.raw_logs, i.occurred_at,
       d.name AS device_name, d.type AS device_type, d.location AS device_location
FROM analysis_jobs j
JOIN incidents i ON i.id = j.incident_id
JOIN devices d ON d.id = i.device_id
WHERE j.id = sqlc.arg(job_id)::uuid
    AND j.claim_token = sqlc.arg(claim_token)::uuid
    AND j.status = 'running'
    AND j.lease_expires_at > clock_timestamp();

-- name: FinishAnalysisJob :execrows
UPDATE analysis_jobs
SET status = sqlc.arg(next_status)::text,
    available_at = clock_timestamp() + sqlc.arg(delay_ms)::bigint * interval '1 millisecond',
    last_error = sqlc.narg(error_code)::text,
    claim_token = NULL, locked_at = NULL, lease_expires_at = NULL,
    updated_at = clock_timestamp()
WHERE id = sqlc.arg(id)::uuid AND status = 'running'
    AND claim_token = sqlc.arg(claim_token)::uuid
    AND lease_expires_at > clock_timestamp();

-- name: InsertIncidentAnalysis :exec
INSERT INTO incident_analyses (id, incident_id, schema_version, source, result, model_name, prompt_version)
VALUES (sqlc.arg(id)::uuid, sqlc.arg(incident_id)::uuid, sqlc.arg(schema_version)::integer,
        sqlc.arg(source)::text, sqlc.arg(result)::jsonb,
        sqlc.narg(model_name)::text, sqlc.narg(prompt_version)::text);

-- name: LockRecoverableAnalysisJobs :many
-- incident_resolved is read with the job, so recovery needs no extra query per row.
SELECT j.*, (i.status = 'resolved')::boolean AS incident_resolved
FROM analysis_jobs j
JOIN incidents i ON i.id = j.incident_id
WHERE (j.status = 'running' AND j.lease_expires_at <= clock_timestamp())
   OR (j.status = 'pending' AND j.attempt_count >= sqlc.arg(max_attempts)::integer)
ORDER BY j.available_at, j.id
LIMIT 100 FOR UPDATE OF j SKIP LOCKED;

-- name: RecoverAnalysisJob :execrows
UPDATE analysis_jobs
SET status = sqlc.arg(next_status)::text,
    available_at = clock_timestamp() + sqlc.arg(delay_ms)::bigint * interval '1 millisecond',
    last_error = sqlc.arg(error_code)::text,
    claim_token = NULL, locked_at = NULL, lease_expires_at = NULL,
    updated_at = clock_timestamp()
WHERE id = sqlc.arg(id)::uuid
  AND ((status = 'running' AND claim_token = sqlc.narg(claim_token)::uuid
        AND lease_expires_at <= clock_timestamp())
    OR (status = 'pending' AND attempt_count >= sqlc.arg(max_attempts)::integer));

-- name: SetIncidentAnalysisStatus :exec
-- Runs inside a job-owned transaction; a resolved incident keeps its status.
UPDATE incidents
SET status = sqlc.arg(status)::text, updated_at = clock_timestamp()
WHERE id = sqlc.arg(id)::uuid AND status <> 'resolved';

-- name: ReleaseAnalysisJob :execrows
-- Returns an owned job to the queue without consuming its attempt, for failures
-- caused by worker configuration rather than by the job.
UPDATE analysis_jobs
SET status = 'pending', attempt_count = attempt_count - 1,
    available_at = clock_timestamp() + sqlc.arg(delay_ms)::bigint * interval '1 millisecond',
    last_error = sqlc.arg(error_code)::text,
    claim_token = NULL, locked_at = NULL, lease_expires_at = NULL,
    updated_at = clock_timestamp()
WHERE id = sqlc.arg(id)::uuid AND status = 'running'
    AND claim_token = sqlc.arg(claim_token)::uuid
    AND lease_expires_at > clock_timestamp()
    AND attempt_count > 0;

-- name: IncidentIsResolved :one
SELECT status = 'resolved' AS resolved FROM incidents WHERE id = $1;
