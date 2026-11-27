-- name: CreateIncident :one
INSERT INTO incidents (id, device_id, title, description, alarm_code, severity, raw_logs, occurred_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING *;

-- name: CreateAnalysisJob :one
INSERT INTO analysis_jobs (id, incident_id) VALUES ($1, $2) RETURNING *;

-- name: ListIncidents :many
SELECT i.id, i.device_id, i.title, i.alarm_code, i.severity, i.status,
       i.occurred_at, i.created_at, i.updated_at, j.status AS job_status
FROM incidents i
LEFT JOIN analysis_jobs j ON j.incident_id = i.id
WHERE (sqlc.narg(device_id)::uuid IS NULL OR i.device_id = sqlc.narg(device_id))
  AND (sqlc.narg(status)::text IS NULL OR i.status = sqlc.narg(status))
  AND (sqlc.narg(severity)::text IS NULL OR i.severity = sqlc.narg(severity))
  AND (sqlc.narg(alarm_code)::text IS NULL OR i.alarm_code = sqlc.narg(alarm_code))
  AND (sqlc.narg(before_created_at)::timestamptz IS NULL
       OR (i.created_at, i.id) < (sqlc.narg(before_created_at)::timestamptz, sqlc.narg(before_id)::uuid))
ORDER BY i.created_at DESC, i.id DESC
LIMIT sqlc.arg(row_limit)::int;

-- name: GetIncident :one
-- One statement keeps job status and the optional stored analysis consistent.
SELECT i.*, j.status AS job_status,
       a.id AS analysis_id, a.schema_version AS analysis_schema_version,
       a.source AS analysis_source, a.result AS analysis_result,
       a.created_at AS analysis_created_at,
       a.model_name AS analysis_model_name, a.prompt_version AS analysis_prompt_version,
       a.similar_incident_ids AS analysis_similar_incident_ids,
       r.id AS review_id, r.analysis_id AS review_analysis_id, r.decision AS review_decision,
       r.notes AS review_notes, r.reviewed_by AS review_reviewed_by, r.created_at AS review_created_at,
       s.id AS resolution_id, s.root_cause AS resolution_root_cause,
       s.corrective_action AS resolution_corrective_action,
       s.preventive_action AS resolution_preventive_action,
       s.resolved_by AS resolution_resolved_by, s.created_at AS resolution_created_at
FROM incidents i
LEFT JOIN analysis_jobs j ON j.incident_id = i.id
LEFT JOIN incident_analyses a ON a.incident_id = i.id
-- Only the latest review, chosen with one lookup on analysis_reviews_latest_idx so
-- detail stays fast as history grows. The join itself stays a plain LEFT JOIN: sqlc
-- types LATERAL columns as non-null, which would break unreviewed incidents.
LEFT JOIN analysis_reviews r ON r.id = (
    SELECT ar.id FROM analysis_reviews ar
    WHERE ar.incident_id = i.id
    ORDER BY ar.created_at DESC, ar.id DESC
    LIMIT 1)
LEFT JOIN incident_resolutions s ON s.incident_id = i.id
WHERE i.id = $1;

-- name: LockIncidentForChange :one
-- Serializes review and resolve requests for one incident. It reads only the locked
-- row: after waiting for the lock PostgreSQL re-checks that row but not joined
-- rows, so related rows are read by the separate statements below.
SELECT id, status FROM incidents WHERE id = $1 FOR UPDATE;

-- name: GetIncidentAnalysisID :one
SELECT id FROM incident_analyses WHERE incident_id = $1;

-- name: IncidentHasResolution :one
SELECT EXISTS (SELECT 1 FROM incident_resolutions WHERE incident_id = $1) AS has_resolution;

-- name: LockIncidentJob :many
-- Resolve locks the job before the incident, the same order the worker uses.
SELECT id FROM analysis_jobs WHERE incident_id = $1 FOR UPDATE;

-- name: CancelQueuedAnalysisJob :exec
-- A queued job of a resolved incident is never sent to a provider.
UPDATE analysis_jobs
SET status = 'cancelled', last_error = 'INCIDENT_RESOLVED', updated_at = clock_timestamp()
WHERE incident_id = $1 AND status = 'pending';

-- name: InsertAnalysisReview :one
INSERT INTO analysis_reviews (id, analysis_id, incident_id, decision, notes, reviewed_by)
VALUES ($1, $2, $3, $4, $5, $6)
RETURNING *;

-- name: InsertIncidentResolution :one
INSERT INTO incident_resolutions (id, incident_id, root_cause, corrective_action, preventive_action, resolved_by)
VALUES ($1, $2, $3, $4, $5, $6)
RETURNING *;

-- name: MarkIncidentResolved :execrows
UPDATE incidents
SET status = 'resolved', resolved_at = coalesce(resolved_at, clock_timestamp()),
    updated_at = clock_timestamp()
WHERE id = $1;
