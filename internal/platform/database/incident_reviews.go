package database

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/knyongki/opsai-incident-platform/internal/incident"
	"github.com/knyongki/opsai-incident-platform/internal/platform/database/dbgen"
)

// changeIncident runs fn in a transaction holding the incident's row lock, so
// reviews and resolutions of one incident are serialized. Driver errors never leave
// the repository.
func (r *IncidentRepository) changeIncident(ctx context.Context, id string, lockJob bool, fn func(*dbgen.Queries, dbgen.LockIncidentForChangeRow) error) (resultErr error) {
	key, err := uuid(id)
	if err != nil {
		return incident.ErrInvalid
	}
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return incident.ErrRepository
	}
	defer func() {
		// A canceled request must not prevent bounded transaction cleanup.
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := tx.Rollback(cleanup); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
			resultErr = incident.ErrRepository
		}
	}()
	q := dbgen.New(tx)
	if lockJob {
		// The worker locks a job before its incident; taking the same order here
		// means resolve and a finishing worker cannot deadlock.
		if _, err := q.LockIncidentJob(ctx, key); err != nil {
			return incident.ErrRepository
		}
	}
	row, err := q.LockIncidentForChange(ctx, key)
	if errors.Is(err, pgx.ErrNoRows) {
		return incident.ErrNotFound
	}
	if err != nil {
		return incident.ErrRepository
	}
	if err := fn(q, row); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return incident.ErrRepository
	}
	return nil
}

func (r *IncidentRepository) Review(ctx context.Context, c incident.ReviewCreation) (incident.Review, error) {
	id, err := uuid(c.ID)
	if err != nil {
		return incident.Review{}, incident.ErrInvalid
	}
	var review incident.Review
	err = r.changeIncident(ctx, c.IncidentID, false, func(q *dbgen.Queries, row dbgen.LockIncidentForChangeRow) error {
		analysisID, err := q.GetIncidentAnalysisID(ctx, row.ID)
		if errors.Is(err, pgx.ErrNoRows) {
			return incident.ErrConflict
		}
		if err != nil {
			return incident.ErrRepository
		}
		stored, err := q.InsertAnalysisReview(ctx, dbgen.InsertAnalysisReviewParams{
			ID: id, AnalysisID: analysisID, IncidentID: row.ID, Decision: c.Decision,
			Notes: nullable(c.Notes), ReviewedBy: c.ReviewedBy,
		})
		if err != nil {
			return incident.ErrRepository
		}
		review = domainReview(stored.ID, stored.AnalysisID, stored.Decision, stored.Notes, stored.ReviewedBy, stored.CreatedAt)
		return nil
	})
	return review, err
}

func (r *IncidentRepository) Resolve(ctx context.Context, c incident.ResolutionCreation) (incident.Resolution, error) {
	id, err := uuid(c.ID)
	if err != nil {
		return incident.Resolution{}, incident.ErrInvalid
	}
	var resolution incident.Resolution
	err = r.changeIncident(ctx, c.IncidentID, true, func(q *dbgen.Queries, row dbgen.LockIncidentForChangeRow) error {
		// Only an existing resolution conflicts; an incident marked resolved without
		// one can still record its verified root cause.
		has, err := q.IncidentHasResolution(ctx, row.ID)
		if err != nil {
			return incident.ErrRepository
		}
		if has {
			return incident.ErrConflict
		}
		stored, err := q.InsertIncidentResolution(ctx, dbgen.InsertIncidentResolutionParams{
			ID: id, IncidentID: row.ID, RootCause: c.RootCause, CorrectiveAction: c.CorrectiveAction,
			PreventiveAction: nullable(c.PreventiveAction), ResolvedBy: c.ResolvedBy,
		})
		var pgerr *pgconn.PgError
		if errors.As(err, &pgerr) && pgerr.Code == "23505" {
			return incident.ErrConflict
		}
		if err != nil {
			return incident.ErrRepository
		}
		n, err := q.MarkIncidentResolved(ctx, row.ID)
		if err != nil {
			return incident.ErrRepository
		}
		if n != 1 {
			return incident.ErrRepository
		}
		if err := q.CancelQueuedAnalysisJob(ctx, row.ID); err != nil {
			return incident.ErrRepository
		}
		resolution = domainResolution(stored.ID, stored.IncidentID, stored.RootCause, stored.CorrectiveAction,
			stored.PreventiveAction, stored.ResolvedBy, stored.CreatedAt)
		return nil
	})
	return resolution, err
}

// domainReview and domainResolution are the single mapping used by both the write
// responses and incident detail, so the two always show a record the same way.
func domainReview(id, analysisID pgtype.UUID, decision string, notes pgtype.Text, by string, created pgtype.Timestamptz) incident.Review {
	return incident.Review{ID: uuidString(id), AnalysisID: uuidString(analysisID), Decision: decision,
		Notes: textPointer(notes), ReviewedBy: by, CreatedAt: created.Time.UTC()}
}

func domainResolution(id, incidentID pgtype.UUID, rootCause, action string, prevention pgtype.Text, by string, created pgtype.Timestamptz) incident.Resolution {
	return incident.Resolution{ID: uuidString(id), IncidentID: uuidString(incidentID), RootCause: rootCause,
		CorrectiveAction: action, PreventiveAction: textPointer(prevention), ResolvedBy: by, CreatedAt: created.Time.UTC()}
}
