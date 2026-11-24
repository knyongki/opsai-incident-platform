package incident

import (
	"context"
	"errors"
	"strings"
	"time"
)

// ErrConflict means the incident's state does not allow the change: it has no
// stored analysis to review, or it already has a resolution record.
var ErrConflict = errors.New("incident state conflict")

// Review decisions an engineer can record on an AI analysis.
const (
	DecisionAccepted = "accepted"
	DecisionRejected = "rejected"
)

// ReviewInput is an engineer's verdict on the stored analysis. ReviewedBy is a free
// text name: there is no authentication yet, so it is not verified.
type ReviewInput struct {
	Decision   string
	Notes      *string
	ReviewedBy string
}

// ResolutionInput records the verified fix. ResolvedBy is unverified free text.
type ResolutionInput struct {
	RootCause        string
	CorrectiveAction string
	PreventiveAction *string
	ResolvedBy       string
}

type ReviewCreation struct {
	ID, IncidentID string
	ReviewInput
}

type ResolutionCreation struct {
	ID, IncidentID string
	ResolutionInput
}

// Review is one entry of an append-only history; detail shows the latest.
type Review struct {
	ID         string    `json:"id"`
	AnalysisID string    `json:"analysis_id"`
	Decision   string    `json:"decision"`
	Notes      *string   `json:"notes"`
	ReviewedBy string    `json:"reviewed_by"`
	CreatedAt  time.Time `json:"created_at"`
}

type Resolution struct {
	ID               string    `json:"id"`
	IncidentID       string    `json:"incident_id"`
	RootCause        string    `json:"root_cause"`
	CorrectiveAction string    `json:"corrective_action"`
	PreventiveAction *string   `json:"preventive_action"`
	ResolvedBy       string    `json:"resolved_by"`
	CreatedAt        time.Time `json:"created_at"`
}

const (
	maxReviewText = 2000
	maxPersonName = 200
)

func ValidateReview(in ReviewInput) error {
	switch in.Decision {
	case DecisionAccepted, DecisionRejected:
	default:
		return ErrInvalid
	}
	if in.Notes != nil && !validText(*in.Notes, maxReviewText, false) {
		return ErrInvalid
	}
	// A rejection must say why, so the next engineer and retrieval can learn from it.
	if in.Decision == DecisionRejected && (in.Notes == nil || strings.TrimSpace(*in.Notes) == "") {
		return ErrInvalid
	}
	if !validText(in.ReviewedBy, maxPersonName, true) {
		return ErrInvalid
	}
	return nil
}

func ValidateResolution(in ResolutionInput) error {
	if !validText(in.RootCause, maxReviewText, true) || !validText(in.CorrectiveAction, maxReviewText, true) ||
		!validText(in.ResolvedBy, maxPersonName, true) {
		return ErrInvalid
	}
	if in.PreventiveAction != nil && !validText(*in.PreventiveAction, maxReviewText, false) {
		return ErrInvalid
	}
	return nil
}

func (s *Service) Review(ctx context.Context, incidentID string, in ReviewInput) (Review, error) {
	if !validID(incidentID) || ValidateReview(in) != nil {
		return Review{}, ErrInvalid
	}
	id, err := newID()
	if err != nil {
		return Review{}, err
	}
	return s.repo.Review(ctx, ReviewCreation{ID: id, IncidentID: strings.ToLower(incidentID), ReviewInput: in})
}

func (s *Service) Resolve(ctx context.Context, incidentID string, in ResolutionInput) (Resolution, error) {
	if !validID(incidentID) || ValidateResolution(in) != nil {
		return Resolution{}, ErrInvalid
	}
	id, err := newID()
	if err != nil {
		return Resolution{}, err
	}
	return s.repo.Resolve(ctx, ResolutionCreation{ID: id, IncidentID: strings.ToLower(incidentID), ResolutionInput: in})
}
