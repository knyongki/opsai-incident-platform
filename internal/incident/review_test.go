package incident

import (
	"context"
	"errors"
	"strings"
	"testing"
)

const reviewIncidentID = "12345678-1234-4234-8234-123456789abc"

func ptr(s string) *string { return &s }

type reviewRepository struct {
	Repository
	review     ReviewCreation
	resolution ResolutionCreation
	calls      int
	err        error
}

func (r *reviewRepository) Review(_ context.Context, c ReviewCreation) (Review, error) {
	r.calls++
	r.review = c
	return Review{ID: c.ID, Decision: c.Decision}, r.err
}

func (r *reviewRepository) Resolve(_ context.Context, c ResolutionCreation) (Resolution, error) {
	r.calls++
	r.resolution = c
	return Resolution{ID: c.ID, IncidentID: c.IncidentID}, r.err
}

func TestValidateReview(t *testing.T) {
	valid := []ReviewInput{
		{Decision: "accepted", ReviewedBy: "Engineer A"},
		{Decision: "accepted", Notes: ptr("Matches the field check."), ReviewedBy: "Engineer A"},
		{Decision: "rejected", Notes: ptr("The QR label was fine; the cause was a blocked sensor."), ReviewedBy: "Engineer B"},
		{Decision: "accepted", Notes: ptr(strings.Repeat("界", 2000)), ReviewedBy: strings.Repeat("n", 200)},
	}
	for _, in := range valid {
		if err := ValidateReview(in); err != nil {
			t.Errorf("valid review rejected: %+v", in)
		}
	}
	for name, in := range map[string]ReviewInput{
		"unknown decision":       {Decision: "maybe", ReviewedBy: "A"},
		"missing decision":       {ReviewedBy: "A"},
		"rejected without notes": {Decision: "rejected", ReviewedBy: "A"},
		"rejected blank notes":   {Decision: "rejected", Notes: ptr("   "), ReviewedBy: "A"},
		"notes too long":         {Decision: "accepted", Notes: ptr(strings.Repeat("x", 2001)), ReviewedBy: "A"},
		"notes with NUL":         {Decision: "accepted", Notes: ptr("a\x00b"), ReviewedBy: "A"},
		"blank reviewer":         {Decision: "accepted", ReviewedBy: "  "},
		"reviewer too long":      {Decision: "accepted", ReviewedBy: strings.Repeat("n", 201)},
		"reviewer invalid UTF-8": {Decision: "accepted", ReviewedBy: "\xff"},
	} {
		if err := ValidateReview(in); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestValidateResolution(t *testing.T) {
	ok := ResolutionInput{RootCause: "Blocked rack sensor", CorrectiveAction: "Cleaned the sensor", ResolvedBy: "Engineer A"}
	if err := ValidateResolution(ok); err != nil {
		t.Fatal("valid resolution rejected")
	}
	withPrevention := ok
	withPrevention.PreventiveAction = ptr("Weekly sensor cleaning")
	if err := ValidateResolution(withPrevention); err != nil {
		t.Fatal("valid resolution with prevention rejected")
	}
	for name, change := range map[string]func(*ResolutionInput){
		"blank root cause":        func(r *ResolutionInput) { r.RootCause = " " },
		"blank corrective action": func(r *ResolutionInput) { r.CorrectiveAction = "" },
		"root cause too long":     func(r *ResolutionInput) { r.RootCause = strings.Repeat("x", 2001) },
		"prevention too long":     func(r *ResolutionInput) { r.PreventiveAction = ptr(strings.Repeat("x", 2001)) },
		"prevention with NUL":     func(r *ResolutionInput) { r.PreventiveAction = ptr("\x00") },
		"blank resolver":          func(r *ResolutionInput) { r.ResolvedBy = "" },
		"resolver too long":       func(r *ResolutionInput) { r.ResolvedBy = strings.Repeat("n", 201) },
	} {
		in := ok
		change(&in)
		if err := ValidateResolution(in); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestServiceReviewAndResolve(t *testing.T) {
	repo := &reviewRepository{}
	svc := NewService(repo)
	upper := strings.ToUpper(reviewIncidentID)
	got, err := svc.Review(context.Background(), upper, ReviewInput{Decision: "accepted", ReviewedBy: "Engineer A"})
	if err != nil || repo.review.IncidentID != reviewIncidentID || !validID(repo.review.ID) || got.ID != repo.review.ID {
		t.Fatalf("review not passed through: %+v %v", repo.review, err)
	}
	res, err := svc.Resolve(context.Background(), upper, ResolutionInput{RootCause: "c", CorrectiveAction: "a", ResolvedBy: "B"})
	if err != nil || repo.resolution.IncidentID != reviewIncidentID || !validID(repo.resolution.ID) || res.ID != repo.resolution.ID {
		t.Fatalf("resolution not passed through: %+v %v", repo.resolution, err)
	}

	repo.calls = 0
	if _, err := svc.Review(context.Background(), "bad", ReviewInput{Decision: "accepted", ReviewedBy: "A"}); !errors.Is(err, ErrInvalid) {
		t.Error("invalid incident ID accepted for review")
	}
	if _, err := svc.Resolve(context.Background(), reviewIncidentID, ResolutionInput{}); !errors.Is(err, ErrInvalid) {
		t.Error("invalid resolution reached the repository")
	}
	if repo.calls != 0 {
		t.Error("invalid input reached the repository")
	}

	repo.err = ErrConflict
	if _, err := svc.Resolve(context.Background(), reviewIncidentID, ResolutionInput{RootCause: "c", CorrectiveAction: "a", ResolvedBy: "B"}); !errors.Is(err, ErrConflict) {
		t.Error("repository conflict not returned")
	}
}
