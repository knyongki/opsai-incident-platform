package database

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/knyongki/opsai-incident-platform/internal/analysis"
	"github.com/knyongki/opsai-incident-platform/internal/platform/database/dbgen"
	"github.com/knyongki/opsai-incident-platform/internal/worker"
)

// minSharedWords is how many title/description words (English lexemes) a resolved
// incident without the same alarm code must share to count as similar. One shared
// word such as "failure" matches nearly everything.
const minSharedWords = 2

type JobRepository struct {
	db     transactionBeginner
	policy worker.Policy
}

func NewJobRepository(db transactionBeginner, policy worker.Policy) (*JobRepository, error) {
	if err := policy.Validate(); err != nil {
		return nil, err
	}
	return &JobRepository{db, policy}, nil
}
func (r *JobRepository) transaction(ctx context.Context, fn func(context.Context, *dbgen.Queries) error) (result error) {
	ctx, cancel := context.WithTimeout(ctx, r.policy.DatabaseTimeout)
	defer cancel()
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return worker.ErrRepository
	}
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), r.policy.DatabaseTimeout)
		defer stop()
		if err := tx.Rollback(cleanup); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
			result = worker.ErrRepository
		}
	}()
	if err := fn(ctx, dbgen.New(tx)); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return worker.ErrRepository
	}
	return nil
}
func (r *JobRepository) Claim(ctx context.Context) (worker.Job, error) {
	token := pgtype.UUID{Valid: true}
	if _, err := rand.Read(token.Bytes[:]); err != nil {
		return worker.Job{}, worker.ErrRepository
	}
	token.Bytes[6] = (token.Bytes[6] & 15) | 64
	token.Bytes[8] = (token.Bytes[8] & 63) | 128
	var job worker.Job
	err := r.transaction(ctx, func(ctx context.Context, q *dbgen.Queries) error {
		row, err := q.ClaimAnalysisJob(ctx, dbgen.ClaimAnalysisJobParams{
			ClaimToken: token, LeaseMs: r.policy.Lease.Milliseconds(), MaxAttempts: int32(r.policy.MaxAttempts)})
		if errors.Is(err, pgx.ErrNoRows) {
			return worker.ErrEmpty
		}
		if err != nil {
			return worker.ErrRepository
		}
		job = worker.Job{ID: uuidString(row.ID), IncidentID: uuidString(row.IncidentID),
			Token: uuidString(row.ClaimToken), Attempt: int(row.AttemptCount)}
		return setIncidentStatus(ctx, q, row.IncidentID, row.Status)
	})
	if err != nil {
		return worker.Job{}, err
	}
	return job, nil
}

func (r *JobRepository) LoadAnalysisInput(ctx context.Context, job worker.Job) (worker.AnalysisInput, error) {
	if job.Attempt < 1 {
		return worker.AnalysisInput{}, worker.ErrOwnership
	}
	id, err := uuid(job.ID)
	if err != nil {
		return worker.AnalysisInput{}, worker.ErrOwnership
	}
	token, err := uuid(job.Token)
	if err != nil {
		return worker.AnalysisInput{}, worker.ErrOwnership
	}
	ctx, cancel := context.WithTimeout(ctx, r.policy.DatabaseTimeout)
	defer cancel()
	row, err := dbgen.New(r.db).GetClaimedAnalysisInput(ctx, dbgen.GetClaimedAnalysisInputParams{
		JobID: id, ClaimToken: token,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return worker.AnalysisInput{}, worker.ErrOwnership
	}
	if err != nil {
		return worker.AnalysisInput{}, worker.ErrRepository
	}
	input := worker.AnalysisInput{
		IncidentID: uuidString(row.ID), Attempt: job.Attempt, Title: row.Title,
		Description: row.Description, Severity: row.Severity, RawLogs: row.RawLogs,
		DeviceName: row.DeviceName, DeviceType: row.DeviceType,
	}
	if row.DeviceLocation.Valid {
		value := row.DeviceLocation.String
		input.DeviceLocation = &value
	}
	if row.AlarmCode.Valid {
		value := row.AlarmCode.String
		input.AlarmCode = &value
	}
	if row.OccurredAt.Valid {
		value := row.OccurredAt.Time
		input.OccurredAt = &value
	}
	// The retrieval statement re-checks the claim, so a claim lost after the read
	// above still stops the job before any resolution reaches a billed prompt.
	similar, err := dbgen.New(r.db).ListSimilarResolvedIncidents(ctx, dbgen.ListSimilarResolvedIncidentsParams{
		JobID: id, ClaimToken: token, MinSharedWords: minSharedWords, RowLimit: analysis.MaxSimilarIncidents,
	})
	if err != nil {
		return worker.AnalysisInput{}, worker.ErrRepository
	}
	if len(similar) == 0 {
		return worker.AnalysisInput{}, worker.ErrOwnership
	}
	input.Similar = make([]worker.SimilarIncident, 0, len(similar))
	for _, s := range similar {
		if !s.ID.Valid {
			continue // the marker row of an owned job without matches
		}
		item := worker.SimilarIncident{ID: uuidString(s.ID), Title: s.Title.String, DeviceType: s.DeviceType.String,
			RootCause: s.RootCause.String, CorrectiveAction: s.CorrectiveAction.String, ResolvedAt: s.ResolvedAt.Time.UTC()}
		if s.AlarmCode.Valid {
			value := s.AlarmCode.String
			item.AlarmCode = &value
		}
		if s.PreventiveAction.Valid {
			value := s.PreventiveAction.String
			item.PreventiveAction = &value
		}
		input.Similar = append(input.Similar, item)
	}
	return input, nil
}

func (r *JobRepository) Finish(ctx context.Context, job worker.Job, outcome worker.Outcome) error {
	id, err := uuid(job.ID)
	if err != nil {
		return worker.ErrOwnership
	}
	token, err := uuid(job.Token)
	if err != nil {
		return worker.ErrOwnership
	}
	if !worker.ValidOutcome(outcome) {
		return worker.ErrRepository
	}
	return r.transaction(ctx, func(ctx context.Context, q *dbgen.Queries) error {
		// Acquire the lock before evaluating expiry: waiting must not extend ownership.
		row, err := q.LockAnalysisJob(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return worker.ErrOwnership
		}
		if err != nil {
			return worker.ErrRepository
		}
		if row.Status != "running" || row.ClaimToken != token {
			return worker.ErrOwnership
		}
		if outcome.Status == "pending" && int(row.AttemptCount) >= r.policy.MaxAttempts {
			outcome.Status, outcome.Delay = "failed", 0
		}
		if outcome, err = cancelIfResolved(ctx, q, row.IncidentID, outcome); err != nil {
			return err
		}
		if err := finishOwned(ctx, q, id, token, outcome); err != nil {
			return err
		}
		return setIncidentStatus(ctx, q, row.IncidentID, outcome.Status)
	})
}

// Release returns an owned job to pending, gives its attempt back, and reopens the
// incident, so a configuration problem never fails or charges the job. A job whose
// incident is already resolved is cancelled instead and the incident stays resolved.
func (r *JobRepository) Release(ctx context.Context, job worker.Job, code string) error {
	id, err := uuid(job.ID)
	if err != nil {
		return worker.ErrOwnership
	}
	token, err := uuid(job.Token)
	if err != nil {
		return worker.ErrOwnership
	}
	return r.transaction(ctx, func(ctx context.Context, q *dbgen.Queries) error {
		row, err := q.LockAnalysisJob(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return worker.ErrOwnership
		}
		if err != nil {
			return worker.ErrRepository
		}
		if row.Status != "running" || row.ClaimToken != token {
			return worker.ErrOwnership
		}
		next, err := cancelIfResolved(ctx, q, row.IncidentID, worker.Outcome{Status: "pending"})
		if err != nil {
			return err
		}
		if next.Status == "cancelled" {
			return finishOwned(ctx, q, id, token, next)
		}
		n, err := q.ReleaseAnalysisJob(ctx, dbgen.ReleaseAnalysisJobParams{
			ID: id, ClaimToken: token, ErrorCode: code, DelayMs: r.policy.RetryBase.Milliseconds(),
		})
		if err != nil {
			return worker.ErrRepository
		}
		if n != 1 {
			return worker.ErrOwnership
		}
		if err := q.SetIncidentAnalysisStatus(ctx, dbgen.SetIncidentAnalysisStatusParams{ID: row.IncidentID, Status: "open"}); err != nil {
			return worker.ErrRepository
		}
		return nil
	})
}

// FinishWithResult stores a validated analysis with its provenance and the similar
// incidents it received, and completes its owned job atomically.
func (r *JobRepository) FinishWithResult(ctx context.Context, job worker.Job, result analysis.Result, p analysis.Provenance, similarIDs []string) error {
	if err := p.Validate(); err != nil {
		return analysis.ErrInvalid
	}
	id, err := uuid(job.ID)
	if err != nil {
		return worker.ErrOwnership
	}
	token, err := uuid(job.Token)
	if err != nil {
		return worker.ErrOwnership
	}
	analysisID := pgtype.UUID{Valid: true}
	if _, err := rand.Read(analysisID.Bytes[:]); err != nil {
		return worker.ErrRepository
	}
	analysisID.Bytes[6] = (analysisID.Bytes[6] & 15) | 64
	analysisID.Bytes[8] = (analysisID.Bytes[8] & 63) | 128
	return r.transaction(ctx, func(ctx context.Context, q *dbgen.Queries) error {
		row, err := q.LockAnalysisJob(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return worker.ErrOwnership
		}
		if err != nil {
			return worker.ErrRepository
		}
		if row.Status != "running" || row.ClaimToken != token {
			return worker.ErrOwnership
		}
		incidentID := uuidString(row.IncidentID)
		// The retrieved-ID list comes from LoadAnalysisInput, not the analyzer, so a
		// bad list is a repository failure, checked only once ownership is confirmed.
		if analysis.ValidateRelated(incidentID, similarIDs) != nil {
			return worker.ErrRepository
		}
		similar := make([]pgtype.UUID, 0, len(similarIDs))
		for _, sid := range similarIDs {
			key, err := uuid(sid)
			if err != nil {
				return worker.ErrRepository
			}
			similar = append(similar, key)
		}
		if err := analysis.Validate(result, incidentID, similarIDs...); err != nil {
			return analysis.ErrInvalid
		}
		encoded, err := json.Marshal(result)
		if err != nil {
			return analysis.ErrInvalid
		}
		if err := q.InsertIncidentAnalysis(ctx, dbgen.InsertIncidentAnalysisParams{
			ID: analysisID, IncidentID: row.IncidentID, SchemaVersion: analysis.SchemaVersion,
			Source: p.Source, Result: encoded,
			ModelName:          pgtype.Text{String: p.ModelName, Valid: p.ModelName != ""},
			PromptVersion:      pgtype.Text{String: p.PromptVersion, Valid: p.PromptVersion != ""},
			SimilarIncidentIds: similar,
		}); err != nil {
			return worker.ErrRepository
		}
		if err := finishOwned(ctx, q, id, token, worker.Outcome{Status: "completed"}); err != nil {
			return err
		}
		return setIncidentStatus(ctx, q, row.IncidentID, "completed")
	})
}
func (r *JobRepository) Recover(ctx context.Context) error {
	return r.transaction(ctx, func(ctx context.Context, q *dbgen.Queries) error {
		rows, err := q.LockRecoverableAnalysisJobs(ctx, int32(r.policy.MaxAttempts))
		if err != nil {
			return worker.ErrRepository
		}
		for _, row := range rows {
			code := "LEASE_EXPIRED"
			if row.Status == "pending" {
				code = "ATTEMPTS_EXHAUSTED"
			}
			outcome := resolvedOutcome(row.IncidentResolved, r.policy.Failure(int(row.AttemptCount), code, true))
			n, err := q.RecoverAnalysisJob(ctx, dbgen.RecoverAnalysisJobParams{
				ID: row.ID, ClaimToken: row.ClaimToken, MaxAttempts: int32(r.policy.MaxAttempts),
				NextStatus: outcome.Status, DelayMs: outcome.Delay.Milliseconds(), ErrorCode: outcome.Code,
			})
			if err != nil || n != 1 {
				return worker.ErrRepository
			}
			if err := setIncidentStatus(ctx, q, row.IncidentID, outcome.Status); err != nil {
				return err
			}
		}
		return nil
	})
}

// resolvedOutcome turns a job that would go back to the queue into a cancelled job
// when its incident is already resolved, so no further provider call is made. The
// claim query also skips resolved incidents, as a second safeguard.
func resolvedOutcome(resolved bool, outcome worker.Outcome) worker.Outcome {
	if resolved && outcome.Status == "pending" {
		return worker.Outcome{Status: "cancelled", Code: "INCIDENT_RESOLVED"}
	}
	return outcome
}

// cancelIfResolved applies resolvedOutcome after the job row is locked, so it sees
// any committed resolution.
func cancelIfResolved(ctx context.Context, q *dbgen.Queries, incidentID pgtype.UUID, outcome worker.Outcome) (worker.Outcome, error) {
	if outcome.Status != "pending" {
		return outcome, nil
	}
	resolved, err := q.IncidentIsResolved(ctx, incidentID)
	if err != nil {
		return outcome, worker.ErrRepository
	}
	return resolvedOutcome(resolved, outcome), nil
}

// finishOwned writes a job's final or retry state; it applies only while the caller
// still owns an unexpired claim.
func finishOwned(ctx context.Context, q *dbgen.Queries, id, token pgtype.UUID, outcome worker.Outcome) error {
	n, err := q.FinishAnalysisJob(ctx, dbgen.FinishAnalysisJobParams{
		ID: id, ClaimToken: token, NextStatus: outcome.Status, DelayMs: outcome.Delay.Milliseconds(),
		ErrorCode: pgtype.Text{String: outcome.Code, Valid: outcome.Code != ""},
	})
	if err != nil {
		return worker.ErrRepository
	}
	if n != 1 {
		return worker.ErrOwnership
	}
	return nil
}

// setIncidentStatus moves the incident with its job inside the same transaction.
// A job going back to pending leaves the incident analyzing until a terminal outcome.
func setIncidentStatus(ctx context.Context, q *dbgen.Queries, incidentID pgtype.UUID, jobStatus string) error {
	var status string
	switch jobStatus {
	case "running":
		status = "analyzing"
	case "completed":
		status = "analyzed"
	case "failed":
		status = "analysis_failed"
	default:
		return nil
	}
	if err := q.SetIncidentAnalysisStatus(ctx, dbgen.SetIncidentAnalysisStatusParams{ID: incidentID, Status: status}); err != nil {
		return worker.ErrRepository
	}
	return nil
}
