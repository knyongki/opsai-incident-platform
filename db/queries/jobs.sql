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

-- name: ListSimilarResolvedIncidents :many
-- Analysis context for a claimed job: resolved incidents with an engineer-recorded
-- resolution that share the alarm code, or at least min_shared_words title and
-- description words (English lexemes). Ranking: same alarm code, same device type,
-- more shared words, newest resolution.
-- The claim check is part of this statement: no rows means the claim was lost, and
-- an owned job without matches returns one marker row whose similar columns are null.
-- Each candidate branch matches one partial index (incidents_resolved_alarm_idx,
-- incidents_resolved_search_idx); an OR across both would scan every incident. The
-- word expression must match incidents_resolved_search_idx exactly. Lexeme arrays
-- are compared directly, so no incident text is ever parsed as a query.
WITH target AS (
    SELECT i.id, NULLIF(i.alarm_code, '') AS alarm_code, d.type AS device_type,
           tsvector_to_array(to_tsvector('english', i.title || ' ' || i.description)) AS words
    FROM analysis_jobs j
    JOIN incidents i ON i.id = j.incident_id
    JOIN devices d ON d.id = i.device_id
    WHERE j.id = sqlc.arg(job_id)::uuid
        AND j.claim_token = sqlc.arg(claim_token)::uuid
        AND j.status = 'running'
        AND j.lease_expires_at > clock_timestamp()
), candidates AS (
    SELECT s.id
    FROM target t
    JOIN incidents s ON s.status = 'resolved' AND s.alarm_code = t.alarm_code
    WHERE s.id <> t.id
    UNION
    -- A scalar subquery, not a join to target, lets the planner push the words into
    -- the GIN index condition.
    SELECT s.id
    FROM incidents s
    WHERE s.status = 'resolved'
        AND tsvector_to_array(to_tsvector('english', s.title || ' ' || s.description)) && (SELECT words FROM target)
        AND s.id <> (SELECT id FROM target)
), scored AS (
    SELECT s.id, s.title, s.alarm_code, d.type AS device_type,
           r.root_cause, r.corrective_action, r.preventive_action, r.created_at AS resolved_at,
           (s.alarm_code = t.alarm_code) IS TRUE AS same_alarm,
           d.type = t.device_type AS same_type,
           cardinality(ARRAY(
               SELECT unnest(tsvector_to_array(to_tsvector('english', s.title || ' ' || s.description)))
               INTERSECT SELECT unnest(t.words))) AS shared_words
    FROM target t
    JOIN candidates c ON true
    JOIN incidents s ON s.id = c.id
    JOIN incident_resolutions r ON r.incident_id = s.id
    JOIN devices d ON d.id = s.device_id
), ranked AS (
    SELECT id, title, alarm_code, device_type, root_cause, corrective_action,
           preventive_action, resolved_at, same_alarm, same_type, shared_words
    FROM scored
    WHERE same_alarm OR shared_words >= sqlc.arg(min_shared_words)::int
    ORDER BY same_alarm DESC, same_type DESC, shared_words DESC, resolved_at DESC, id
    LIMIT sqlc.arg(row_limit)::int
)
SELECT k.id, k.title, k.alarm_code, k.device_type, k.root_cause, k.corrective_action,
       k.preventive_action, k.resolved_at
FROM target t
LEFT JOIN ranked k ON true
ORDER BY k.same_alarm DESC, k.same_type DESC, k.shared_words DESC, k.resolved_at DESC, k.id;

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
INSERT INTO incident_analyses (id, incident_id, schema_version, source, result, model_name, prompt_version,
                               similar_incident_ids)
VALUES (sqlc.arg(id)::uuid, sqlc.arg(incident_id)::uuid, sqlc.arg(schema_version)::integer,
        sqlc.arg(source)::text, sqlc.arg(result)::jsonb,
        sqlc.narg(model_name)::text, sqlc.narg(prompt_version)::text,
        sqlc.arg(similar_incident_ids)::uuid[]);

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
