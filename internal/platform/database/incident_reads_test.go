package database

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/knyongki/opsai-incident-platform/internal/analysis"
	"github.com/knyongki/opsai-incident-platform/internal/incident"
	"github.com/knyongki/opsai-incident-platform/internal/platform/database/dbgen"
)

func TestAnalysisStatusMapping(t *testing.T) {
	for db, want := range map[string]string{"pending": "queued", "running": "running", "completed": "completed", "failed": "failed"} {
		got, err := analysisStatus(pgtype.Text{String: db, Valid: true})
		if err != nil || got != want {
			t.Fatalf("%s => %s %v", db, got, err)
		}
	}
	for _, value := range []pgtype.Text{{}, {String: "unknown", Valid: true}} {
		if _, err := analysisStatus(value); !errors.Is(err, incident.ErrRepository) {
			t.Fatal("invalid/missing job status accepted")
		}
	}
}
func TestIncidentReadConversion(t *testing.T) {
	id, _ := uuid("12345678-1234-4234-8234-123456789abc")
	now := time.Date(2026, 1, 1, 10, 0, 0, 123456000, time.FixedZone("offset", 7*3600))
	row := dbgen.ListIncidentsRow{ID: id, DeviceID: id, Title: "Summary", Severity: "high", Status: "open", JobStatus: pgtype.Text{String: "pending", Valid: true}, CreatedAt: pgtype.Timestamptz{Time: now, Valid: true}, UpdatedAt: pgtype.Timestamptz{Time: now, Valid: true}}
	got, err := incidentSummary(row)
	if err != nil || got.AlarmCode != nil || got.OccurredAt != nil || got.ID != "12345678-1234-4234-8234-123456789abc" || got.AnalysisStatus != "queued" || got.CreatedAt.Location() != time.UTC || !got.CreatedAt.Equal(now) {
		t.Fatal("nullable summary conversion")
	}
	row.AlarmCode = pgtype.Text{String: "", Valid: true}
	row.OccurredAt = row.CreatedAt
	got, err = incidentSummary(row)
	if err != nil || got.AlarmCode == nil || *got.AlarmCode != "" || got.OccurredAt == nil || !got.OccurredAt.Equal(now) {
		t.Fatal("present empty/null conversion")
	}
	if !errors.Is(incidentReadError(pgx.ErrNoRows), incident.ErrNotFound) || !errors.Is(incidentReadError(errors.New("sensitive driver error")), incident.ErrRepository) {
		t.Fatal("read error mapping")
	}
}

func storedAnalysisJSON(t *testing.T, evidenceID string) []byte {
	t.Helper()
	data, err := json.Marshal(analysis.Result{
		Summary: "Synthetic summary", PrimarySuspectedCause: "No diagnosis was performed",
		ContributingFactors: []string{}, ObservedConditions: []string{"Synthetic input"},
		RecommendedActions: []analysis.Action{}, SafetyNotes: []string{"Test output only"},
		Confidence: 0, Evidence: []analysis.Evidence{{SourceID: evidenceID, Claim: "Synthetic incident record"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestIncidentAnalysisConversion(t *testing.T) {
	const incidentID = "12345678-1234-4234-8234-123456789abc"
	const analysisID = "87654321-4321-4321-8321-cba987654321"
	id, _ := uuid(incidentID)
	aid, _ := uuid(analysisID)
	created := time.Date(2026, 11, 14, 14, 0, 0, 0, time.FixedZone("offset", 7*3600))
	stored := func() dbgen.GetIncidentRow {
		return dbgen.GetIncidentRow{ID: id, AnalysisID: aid,
			AnalysisSchemaVersion: pgtype.Int4{Int32: 1, Valid: true}, AnalysisSource: pgtype.Text{String: "fake", Valid: true},
			AnalysisResult: storedAnalysisJSON(t, incidentID), AnalysisCreatedAt: pgtype.Timestamptz{Time: created, Valid: true}}
	}

	if got, err := incidentAnalysis(dbgen.GetIncidentRow{ID: id}, "completed"); err != nil || got != nil {
		t.Fatal("completed job without a stored row must return null analysis")
	}
	got, err := incidentAnalysis(stored(), "completed")
	if err != nil || got == nil || got.ID != analysisID || got.SchemaVersion != 1 || got.Source != "fake" ||
		got.CreatedAt.Location() != time.UTC || !got.CreatedAt.Equal(created) ||
		got.Result.Summary != "Synthetic summary" || len(got.Result.Evidence) != 1 || got.Result.Evidence[0].SourceID != incidentID ||
		got.ModelName != nil || got.PromptVersion != nil {
		t.Fatalf("stored analysis conversion: %+v %v", got, err)
	}
	claudeRow := stored()
	claudeRow.AnalysisSource.String = "claude"
	claudeRow.AnalysisModelName = pgtype.Text{String: "claude-opus-5-5", Valid: true}
	claudeRow.AnalysisPromptVersion = pgtype.Text{String: "incident-analysis-v1", Valid: true}
	got, err = incidentAnalysis(claudeRow, "completed")
	if err != nil || got == nil || got.Source != "claude" || got.ModelName == nil || *got.ModelName != "claude-opus-5-5" ||
		got.PromptVersion == nil || *got.PromptVersion != "incident-analysis-v1" {
		t.Fatalf("claude analysis conversion: %+v %v", got, err)
	}
	openaiRow := claudeRow
	openaiRow.AnalysisSource.String = "openai"
	openaiRow.AnalysisModelName.String = "example-model"
	if got, err := incidentAnalysis(openaiRow, "completed"); err != nil || got == nil || got.Source != "openai" ||
		*got.ModelName != "example-model" {
		t.Fatalf("openai analysis conversion: %+v %v", got, err)
	}

	for _, tc := range []struct {
		name   string
		status string
		mutate func(*dbgen.GetIncidentRow)
	}{
		{"queued job", "queued", func(*dbgen.GetIncidentRow) {}},
		{"running job", "running", func(*dbgen.GetIncidentRow) {}},
		{"failed job", "failed", func(*dbgen.GetIncidentRow) {}},
		{"unsupported version", "completed", func(r *dbgen.GetIncidentRow) { r.AnalysisSchemaVersion.Int32 = 2 }},
		{"missing version", "completed", func(r *dbgen.GetIncidentRow) { r.AnalysisSchemaVersion.Valid = false }},
		{"unsupported source", "completed", func(r *dbgen.GetIncidentRow) { r.AnalysisSource.String = "model" }},
		{"missing timestamp", "completed", func(r *dbgen.GetIncidentRow) { r.AnalysisCreatedAt.Valid = false }},
		{"malformed result", "completed", func(r *dbgen.GetIncidentRow) { r.AnalysisResult = []byte(`{"summary":"sensitive stored text"}`) }},
		{"evidence for another incident", "completed", func(r *dbgen.GetIncidentRow) { r.AnalysisResult = storedAnalysisJSON(t, analysisID) }},
		{"claude without provenance", "completed", func(r *dbgen.GetIncidentRow) { r.AnalysisSource.String = "claude" }},
		{"fake with provenance", "completed", func(r *dbgen.GetIncidentRow) {
			r.AnalysisModelName = pgtype.Text{String: "claude-opus-5-5", Valid: true}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := stored()
			tc.mutate(&row)
			got, err := incidentAnalysis(row, tc.status)
			if got != nil || !errors.Is(err, incident.ErrRepository) {
				t.Fatalf("invalid stored analysis accepted: %+v %v", got, err)
			}
		})
	}
}

func TestIncidentAnalysisSimilarIncidents(t *testing.T) {
	const incidentID = "12345678-1234-4234-8234-123456789abc"
	const similarID = "22222222-2222-4222-8222-222222222222"
	id, _ := uuid(incidentID)
	aid, _ := uuid("87654321-4321-4321-8321-cba987654321")
	sid, _ := uuid(similarID)
	var result analysis.Result
	if err := json.Unmarshal(storedAnalysisJSON(t, incidentID), &result); err != nil {
		t.Fatal(err)
	}
	result.Evidence = append(result.Evidence, analysis.Evidence{SourceID: similarID, Claim: "A similar resolved incident"})
	citing, _ := json.Marshal(result)
	row := dbgen.GetIncidentRow{ID: id, AnalysisID: aid,
		AnalysisSchemaVersion: pgtype.Int4{Int32: 1, Valid: true}, AnalysisSource: pgtype.Text{String: "fake", Valid: true},
		AnalysisResult: citing, AnalysisCreatedAt: pgtype.Timestamptz{Time: time.Now(), Valid: true},
		AnalysisSimilarIncidentIds: []pgtype.UUID{sid}}
	got, err := incidentAnalysis(row, "completed")
	if err != nil || got == nil || len(got.SimilarIncidentIDs) != 1 || got.SimilarIncidentIDs[0] != similarID {
		t.Fatalf("stored similar incidents: %+v %v", got, err)
	}
	row.AnalysisSimilarIncidentIds = nil
	if got, err := incidentAnalysis(row, "completed"); got != nil || !errors.Is(err, incident.ErrRepository) {
		t.Fatalf("evidence outside the stored similar incidents accepted: %+v %v", got, err)
	}
	row.AnalysisResult = storedAnalysisJSON(t, incidentID)
	got, err = incidentAnalysis(row, "completed")
	if err != nil || got == nil || got.SimilarIncidentIDs == nil || len(got.SimilarIncidentIDs) != 0 {
		t.Fatalf("older analyses must report an empty list: %+v %v", got, err)
	}
}

func TestIncidentReviewAndResolutionConversion(t *testing.T) {
	analysisID, _ := uuid("87654321-4321-4321-8321-cba987654321")
	reviewID, _ := uuid("11111111-1111-4111-8111-111111111111")
	resolutionID, _ := uuid("22222222-2222-4222-8222-222222222222")
	at := pgtype.Timestamptz{Time: time.Date(2026, 11, 15, 16, 0, 0, 0, time.FixedZone("offset", 7*3600)), Valid: true}
	reviewed := func() dbgen.GetIncidentRow {
		return dbgen.GetIncidentRow{AnalysisID: analysisID, ReviewID: reviewID, ReviewAnalysisID: analysisID,
			ReviewDecision: pgtype.Text{String: "accepted", Valid: true}, ReviewReviewedBy: pgtype.Text{String: "Engineer A", Valid: true},
			ReviewCreatedAt: at}
	}
	if got, err := incidentReview(dbgen.GetIncidentRow{}); got != nil || err != nil {
		t.Fatal("no review row must map to null")
	}
	got, err := incidentReview(reviewed())
	if err != nil || got == nil || got.Decision != "accepted" || got.Notes != nil || got.ReviewedBy != "Engineer A" ||
		got.AnalysisID != "87654321-4321-4321-8321-cba987654321" || got.CreatedAt.Location() != time.UTC {
		t.Fatalf("review conversion: %+v %v", got, err)
	}
	for name, mutate := range map[string]func(*dbgen.GetIncidentRow){
		"review of another analysis": func(r *dbgen.GetIncidentRow) { r.ReviewAnalysisID = reviewID },
		"review without analysis":    func(r *dbgen.GetIncidentRow) { r.AnalysisID = pgtype.UUID{} },
		"unknown decision":           func(r *dbgen.GetIncidentRow) { r.ReviewDecision.String = "maybe" },
		"missing timestamp":          func(r *dbgen.GetIncidentRow) { r.ReviewCreatedAt.Valid = false },
	} {
		row := reviewed()
		mutate(&row)
		if got, err := incidentReview(row); got != nil || !errors.Is(err, incident.ErrRepository) {
			t.Errorf("%s accepted: %+v %v", name, got, err)
		}
	}

	resolved := func() dbgen.GetIncidentRow {
		return dbgen.GetIncidentRow{Status: "resolved", ResolvedAt: at, ResolutionID: resolutionID,
			ResolutionRootCause: pgtype.Text{String: "Blocked sensor", Valid: true}, ResolutionCorrectiveAction: pgtype.Text{String: "Cleaned", Valid: true},
			ResolutionResolvedBy: pgtype.Text{String: "Engineer B", Valid: true}, ResolutionCreatedAt: at}
	}
	if got, err := incidentResolution(dbgen.GetIncidentRow{Status: "resolved"}); got != nil || err != nil {
		t.Fatal("a resolved incident from before 5A without a resolution row must map to null")
	}
	res, err := incidentResolution(resolved())
	if err != nil || res == nil || res.RootCause != "Blocked sensor" || res.PreventiveAction != nil || res.CreatedAt.Location() != time.UTC {
		t.Fatalf("resolution conversion: %+v %v", res, err)
	}
	for name, mutate := range map[string]func(*dbgen.GetIncidentRow){
		"resolution on an open incident": func(r *dbgen.GetIncidentRow) { r.Status = "open" },
		"resolution without resolved_at": func(r *dbgen.GetIncidentRow) { r.ResolvedAt.Valid = false },
	} {
		row := resolved()
		mutate(&row)
		if got, err := incidentResolution(row); got != nil || !errors.Is(err, incident.ErrRepository) {
			t.Errorf("%s accepted: %+v %v", name, got, err)
		}
	}
}

// Stored reviews and resolutions are read with database-guaranteed checks only, so
// a later change to write limits cannot make old records unreadable.
func TestStoredReviewsSurviveLimitChanges(t *testing.T) {
	analysisID, _ := uuid("87654321-4321-4321-8321-cba987654321")
	reviewID, _ := uuid("11111111-1111-4111-8111-111111111111")
	at := pgtype.Timestamptz{Time: time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC), Valid: true}
	long := strings.Repeat("x", 5000)
	row := dbgen.GetIncidentRow{Status: "resolved", ResolvedAt: at, AnalysisID: analysisID, ReviewID: reviewID, ReviewAnalysisID: analysisID,
		ReviewDecision: pgtype.Text{String: "rejected", Valid: true}, ReviewNotes: pgtype.Text{String: long, Valid: true},
		ReviewReviewedBy: pgtype.Text{String: strings.Repeat("n", 300), Valid: true}, ReviewCreatedAt: at,
		ResolutionID: reviewID, ResolutionRootCause: pgtype.Text{String: long, Valid: true},
		ResolutionCorrectiveAction: pgtype.Text{String: long, Valid: true}, ResolutionResolvedBy: pgtype.Text{String: "A", Valid: true},
		ResolutionCreatedAt: at}
	if r, err := incidentReview(row); err != nil || r == nil || len(*r.Notes) != 5000 {
		t.Fatalf("an old review longer than today's limits is unreadable: %v", err)
	}
	if r, err := incidentResolution(row); err != nil || r == nil || len(r.RootCause) != 5000 {
		t.Fatalf("an old resolution longer than today's limits is unreadable: %v", err)
	}
}

func TestCancelledAnalysisStatus(t *testing.T) {
	if got, err := analysisStatus(pgtype.Text{String: "cancelled", Valid: true}); err != nil || got != "cancelled" {
		t.Fatalf("cancelled job maps to %q, %v", got, err)
	}
}
