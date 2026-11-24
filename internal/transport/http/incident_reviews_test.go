package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/knyongki/opsai-incident-platform/internal/incident"
)

const reviewedIncident = "12345678-1234-4234-8234-123456789abc"

type reviewStub struct {
	IncidentService
	reviewID, resolveID string
	review              incident.ReviewInput
	resolution          incident.ResolutionInput
	calls               int
	err                 error
}

func (s *reviewStub) Review(_ context.Context, id string, in incident.ReviewInput) (incident.Review, error) {
	s.calls++
	s.reviewID, s.review = id, in
	return incident.Review{ID: "87654321-4321-4321-8321-cba987654321", AnalysisID: "11111111-1111-4111-8111-111111111111",
		Decision: in.Decision, Notes: in.Notes, ReviewedBy: in.ReviewedBy,
		CreatedAt: time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC)}, s.err
}

func (s *reviewStub) Resolve(_ context.Context, id string, in incident.ResolutionInput) (incident.Resolution, error) {
	s.calls++
	s.resolveID, s.resolution = id, in
	return incident.Resolution{ID: "22222222-2222-4222-8222-222222222222", IncidentID: id, RootCause: in.RootCause,
		CorrectiveAction: in.CorrectiveAction, PreventiveAction: in.PreventiveAction, ResolvedBy: in.ResolvedBy,
		CreatedAt: time.Date(2026, 11, 15, 9, 5, 0, 0, time.UTC)}, s.err
}

func reviewHandler(s *reviewStub) http.Handler {
	return NewHandler(slog.New(slog.NewJSONHandler(io.Discard, nil)), Dependencies{Incidents: s})
}

func post(h http.Handler, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("POST", path, strings.NewReader(body)))
	return w
}

func TestReviewEndpoint(t *testing.T) {
	s := &reviewStub{}
	w := post(reviewHandler(s), "/api/v1/incidents/"+reviewedIncident+"/review",
		`{"decision":"rejected","notes":"Sensor was blocked","reviewed_by":"Engineer A"}`)
	if w.Code != 201 || s.reviewID != reviewedIncident || s.review.Decision != "rejected" ||
		s.review.Notes == nil || *s.review.Notes != "Sensor was blocked" || s.review.ReviewedBy != "Engineer A" {
		t.Fatalf("review not created: %d %s", w.Code, w.Body.String())
	}
	var body struct {
		Data map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"id", "analysis_id", "decision", "notes", "reviewed_by", "created_at"} {
		if _, ok := body.Data[key]; !ok {
			t.Errorf("review response is missing %s", key)
		}
	}
	if len(body.Data) != 6 || string(body.Data["created_at"]) != `"2026-11-15T09:00:00Z"` {
		t.Errorf("unexpected review response: %s", w.Body.String())
	}

	s = &reviewStub{}
	if w := post(reviewHandler(s), "/api/v1/incidents/"+reviewedIncident+"/review", `{"decision":"accepted","notes":null,"reviewed_by":"A"}`); w.Code != 201 || s.review.Notes != nil {
		t.Fatalf("null notes rejected or kept: %d", w.Code)
	}
}

func TestResolveEndpoint(t *testing.T) {
	s := &reviewStub{}
	w := post(reviewHandler(s), "/api/v1/incidents/"+reviewedIncident+"/resolve",
		`{"root_cause":"Blocked sensor","corrective_action":"Cleaned it","preventive_action":"Weekly cleaning","resolved_by":"Engineer B"}`)
	if w.Code != 201 || s.resolveID != reviewedIncident || s.resolution.RootCause != "Blocked sensor" ||
		s.resolution.PreventiveAction == nil || s.resolution.ResolvedBy != "Engineer B" {
		t.Fatalf("resolution not created: %d %s", w.Code, w.Body.String())
	}
	var body struct {
		Data map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || len(body.Data) != 7 {
		t.Fatalf("unexpected resolution response: %s", w.Body.String())
	}
}

func TestReviewAndResolveErrors(t *testing.T) {
	const reviewPath = "/api/v1/incidents/" + reviewedIncident + "/review"
	const resolvePath = "/api/v1/incidents/" + reviewedIncident + "/resolve"
	okReview := `{"decision":"accepted","reviewed_by":"A"}`
	okResolve := `{"root_cause":"c","corrective_action":"a","resolved_by":"B"}`
	for _, tc := range []struct {
		name, path, body string
		err              error
		status           int
		code             string
		calls            int
	}{
		{"malformed", reviewPath, `{`, nil, 400, "VALIDATION_ERROR", 0},
		{"array", reviewPath, `[]`, nil, 400, "VALIDATION_ERROR", 0},
		{"unknown field", reviewPath, `{"decision":"accepted","reviewed_by":"A","score":5}`, nil, 400, "VALIDATION_ERROR", 0},
		{"wrong type", reviewPath, `{"decision":1,"reviewed_by":"A"}`, nil, 400, "VALIDATION_ERROR", 0},
		{"null decision", reviewPath, `{"decision":null,"reviewed_by":"A"}`, nil, 400, "VALIDATION_ERROR", 0},
		{"trailing JSON", reviewPath, okReview + ` {}`, nil, 400, "VALIDATION_ERROR", 0},
		{"oversized", reviewPath, `{"decision":"accepted","reviewed_by":"` + strings.Repeat("a", 70*1024) + `"}`, nil, 400, "VALIDATION_ERROR", 0},
		{"invalid id", "/api/v1/incidents/bad/review", okReview, nil, 400, "VALIDATION_ERROR", 0},
		{"missing incident", reviewPath, okReview, incident.ErrNotFound, 404, "NOT_FOUND", 1},
		{"no analysis", reviewPath, okReview, incident.ErrConflict, 409, "CONFLICT", 1},
		{"storage failure", reviewPath, okReview, incident.ErrRepository, 500, "INTERNAL_ERROR", 1},
		{"null resolver", resolvePath, `{"root_cause":"c","corrective_action":"a","resolved_by":null}`, nil, 400, "VALIDATION_ERROR", 0},
		{"unknown resolve field", resolvePath, `{"root_cause":"c","corrective_action":"a","resolved_by":"B","status":"x"}`, nil, 400, "VALIDATION_ERROR", 0},
		{"already resolved", resolvePath, okResolve, incident.ErrConflict, 409, "CONFLICT", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &reviewStub{err: tc.err}
			w := post(reviewHandler(s), tc.path, tc.body)
			var body errorResponse
			_ = json.Unmarshal(w.Body.Bytes(), &body)
			if w.Code != tc.status || body.Error.Code != tc.code || s.calls != tc.calls {
				t.Fatalf("got %d %s (calls %d), want %d %s (calls %d)", w.Code, body.Error.Code, s.calls, tc.status, tc.code, tc.calls)
			}
		})
	}
	for _, path := range []string{"/api/v1/incidents/" + reviewedIncident + "/review", "/api/v1/incidents/" + reviewedIncident + "/resolve"} {
		w := httptest.NewRecorder()
		reviewHandler(&reviewStub{}).ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 405 || w.Header().Get("Allow") != "POST" {
			t.Errorf("GET %s: %d Allow=%q, want 405 Allow=POST", path, w.Code, w.Header().Get("Allow"))
		}
	}
}

// Duplicate keys are ambiguous (different parsers keep different values), so every
// incident POST body rejects them, including escaped spellings of the same key.
func TestDuplicateJSONKeysRejected(t *testing.T) {
	logger := slog.New(slog.NewJSONHandler(io.Discard, nil))
	for _, tc := range []struct{ name, path, body string }{
		{"review", "/api/v1/incidents/" + reviewedIncident + "/review",
			`{"decision":"rejected","notes":"bad cause","reviewed_by":"A","decision":"accepted"}`},
		{"review escaped key", "/api/v1/incidents/" + reviewedIncident + "/review",
			`{"decision":"rejected","notes":"n","reviewed_by":"A","decision":"accepted"}`},
		{"resolve", "/api/v1/incidents/" + reviewedIncident + "/resolve",
			`{"root_cause":"c","corrective_action":"a","resolved_by":"B","root_cause":"other"}`},
		{"create incident", "/api/v1/incidents",
			`{"device_id":"` + reviewedIncident + `","title":"t","description":"d","severity":"high","severity":"low"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &reviewStub{}
			h := NewHandler(logger, Dependencies{Incidents: s})
			w := post(h, tc.path, tc.body)
			var body errorResponse
			_ = json.Unmarshal(w.Body.Bytes(), &body)
			if w.Code != 400 || body.Error.Code != "VALIDATION_ERROR" || s.calls != 0 {
				t.Fatalf("duplicate key: %d %s (calls %d), want 400 VALIDATION_ERROR", w.Code, body.Error.Code, s.calls)
			}
		})
	}
}
