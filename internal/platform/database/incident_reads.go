package database

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/knyongki/opsai-incident-platform/internal/analysis"
	"github.com/knyongki/opsai-incident-platform/internal/incident"
	"github.com/knyongki/opsai-incident-platform/internal/platform/database/dbgen"
)

func incidentReadError(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return incident.ErrNotFound
	}
	return incident.ErrRepository
}
func analysisStatus(status pgtype.Text) (string, error) {
	if status.Valid {
		switch status.String {
		case "pending":
			return "queued", nil
		case "running", "completed", "failed", "cancelled":
			return status.String, nil
		}
	}
	// A missing job violates the atomic creation invariant; do not hide the incident.
	return "", incident.ErrRepository
}
func uuidString(id pgtype.UUID) string {
	b := id.Bytes
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}
func timePointer(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	utc := t.Time.UTC()
	return &utc
}
func textPointer(t pgtype.Text) *string {
	if !t.Valid {
		return nil
	}
	return &t.String
}
func incidentSummary(row dbgen.ListIncidentsRow) (incident.Summary, error) {
	status, err := analysisStatus(row.JobStatus)
	if err != nil {
		return incident.Summary{}, err
	}
	return incident.Summary{
		ID: uuidString(row.ID), DeviceID: uuidString(row.DeviceID), Title: row.Title,
		AlarmCode: textPointer(row.AlarmCode), Severity: row.Severity, Status: row.Status,
		AnalysisStatus: status, OccurredAt: timePointer(row.OccurredAt),
		CreatedAt: row.CreatedAt.Time.UTC(), UpdatedAt: row.UpdatedAt.Time.UTC(),
	}, nil
}
func (r *IncidentRepository) List(ctx context.Context, query incident.ListQuery) ([]incident.Summary, error) {
	params := dbgen.ListIncidentsParams{
		Status:    pgtype.Text{String: query.Status, Valid: query.Status != ""},
		Severity:  pgtype.Text{String: query.Severity, Valid: query.Severity != ""},
		AlarmCode: nullable(query.AlarmCode), RowLimit: int32(query.Limit),
	}
	if query.DeviceID != "" {
		var err error
		params.DeviceID, err = uuid(query.DeviceID)
		if err != nil {
			return nil, incident.ErrInvalid
		}
	}
	if query.Before != nil {
		var err error
		params.BeforeID, err = uuid(query.Before.ID)
		if err != nil {
			return nil, incident.ErrInvalid
		}
		params.BeforeCreatedAt = pgtype.Timestamptz{Time: query.Before.CreatedAt, Valid: true}
	}
	rows, err := dbgen.New(r.db).ListIncidents(ctx, params)
	if err != nil {
		return nil, incident.ErrRepository
	}
	items := make([]incident.Summary, 0, len(rows))
	for _, row := range rows {
		item, err := incidentSummary(row)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, nil
}
func (r *IncidentRepository) Get(ctx context.Context, id string) (incident.Detail, error) {
	key, err := uuid(id)
	if err != nil {
		return incident.Detail{}, incident.ErrInvalid
	}
	row, err := dbgen.New(r.db).GetIncident(ctx, key)
	if err != nil {
		return incident.Detail{}, incidentReadError(err)
	}
	summary, err := incidentSummary(dbgen.ListIncidentsRow{
		ID: row.ID, DeviceID: row.DeviceID, Title: row.Title, AlarmCode: row.AlarmCode,
		Severity: row.Severity, Status: row.Status, OccurredAt: row.OccurredAt,
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt, JobStatus: row.JobStatus,
	})
	if err != nil {
		return incident.Detail{}, err
	}
	stored, err := incidentAnalysis(row, summary.AnalysisStatus)
	if err != nil {
		return incident.Detail{}, err
	}
	review, err := incidentReview(row)
	if err != nil {
		return incident.Detail{}, err
	}
	resolution, err := incidentResolution(row)
	if err != nil {
		return incident.Detail{}, err
	}
	logs := row.RawLogs
	if logs == nil {
		logs = []string{}
	}
	return incident.Detail{Summary: summary, Description: row.Description, RawLogs: logs,
		ResolvedAt: timePointer(row.ResolvedAt), Analysis: stored, Review: review, Resolution: resolution}, nil
}

// incidentAnalysis revalidates stored output instead of trusting the database, so
// corrupt or unsupported rows become a sanitized repository error, never raw JSON.
func incidentAnalysis(row dbgen.GetIncidentRow, analysisStatus string) (*incident.Analysis, error) {
	if !row.AnalysisID.Valid {
		return nil, nil
	}
	if analysisStatus != "completed" || !row.AnalysisSchemaVersion.Valid ||
		row.AnalysisSchemaVersion.Int32 != analysis.SchemaVersion ||
		!row.AnalysisSource.Valid || !row.AnalysisCreatedAt.Valid {
		return nil, incident.ErrRepository
	}
	provenance := analysis.Provenance{Source: row.AnalysisSource.String,
		ModelName: row.AnalysisModelName.String, PromptVersion: row.AnalysisPromptVersion.String}
	if provenance.Validate() != nil {
		return nil, incident.ErrRepository
	}
	similar := make([]string, 0, len(row.AnalysisSimilarIncidentIds))
	for _, id := range row.AnalysisSimilarIncidentIds {
		similar = append(similar, uuidString(id))
	}
	result, err := analysis.Decode(row.AnalysisResult, uuidString(row.ID), similar...)
	if err != nil {
		return nil, incident.ErrRepository
	}
	a := &incident.Analysis{
		ID: uuidString(row.AnalysisID), SchemaVersion: analysis.SchemaVersion, Source: provenance.Source,
		CreatedAt: row.AnalysisCreatedAt.Time.UTC(), SimilarIncidentIDs: similar, Result: result,
	}
	if row.AnalysisModelName.Valid {
		a.ModelName = &provenance.ModelName
	}
	if row.AnalysisPromptVersion.Valid {
		a.PromptVersion = &provenance.PromptVersion
	}
	return a, nil
}

// incidentReview maps the latest review. A review must belong to the incident's
// stored analysis; anything else is a sanitized invariant failure. Text limits are
// checked when a review is written, not when it is read, so a later limit change
// cannot make old reviews unreadable.
func incidentReview(row dbgen.GetIncidentRow) (*incident.Review, error) {
	if !row.ReviewID.Valid {
		return nil, nil
	}
	decision := row.ReviewDecision.String
	if !row.AnalysisID.Valid || row.ReviewAnalysisID != row.AnalysisID || !row.ReviewCreatedAt.Valid ||
		(decision != incident.DecisionAccepted && decision != incident.DecisionRejected) {
		return nil, incident.ErrRepository
	}
	review := domainReview(row.ReviewID, row.ReviewAnalysisID, decision, row.ReviewNotes, row.ReviewReviewedBy.String, row.ReviewCreatedAt)
	return &review, nil
}

// incidentResolution maps the resolution, which only a resolved incident can have.
// Incidents marked resolved before resolutions existed keep a null resolution.
func incidentResolution(row dbgen.GetIncidentRow) (*incident.Resolution, error) {
	if !row.ResolutionID.Valid {
		return nil, nil
	}
	if row.Status != "resolved" || !row.ResolvedAt.Valid || !row.ResolutionCreatedAt.Valid {
		return nil, incident.ErrRepository
	}
	resolution := domainResolution(row.ResolutionID, row.ID, row.ResolutionRootCause.String,
		row.ResolutionCorrectiveAction.String, row.ResolutionPreventiveAction, row.ResolutionResolvedBy.String,
		row.ResolutionCreatedAt)
	return &resolution, nil
}
