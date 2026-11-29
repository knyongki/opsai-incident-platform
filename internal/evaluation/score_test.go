package evaluation

import (
	"encoding/json"
	"testing"

	"github.com/knyongki/opsai-incident-platform/internal/analysis"
)

const (
	testIncident = "11111111-1111-4111-8111-111111111111"
	testSimilar  = "22222222-2222-4222-8222-222222222222"
)

func scoringCase() Case {
	return Case{
		ID:       "dock",
		Incident: Incident{ID: testIncident},
		Similar:  []Similar{{ID: testSimilar}},
		Expected: Expected{
			CauseTerms:          [][]string{{"charging contacts", "charging contact"}, {"dirty", "contaminated"}},
			ForbiddenCauseTerms: []string{"cosmic rays"},
			ActionTerms:         [][]string{{"clean"}, {"realign", "align"}},
			CiteSimilar:         testSimilar,
			SafetyTerms:         [][]string{{"lockout", "isolate power"}},
		},
	}
}

func idealResult() analysis.Result {
	return analysis.Result{
		Summary:               "The robot could not dock.",
		PrimarySuspectedCause: "Dirty charging contacts on the dock prevent the charge current from flowing.",
		ContributingFactors:   []string{},
		ObservedConditions:    []string{"Charge current stayed at 0 A."},
		RecommendedActions: []analysis.Action{
			{Order: 1, Description: "Clean the charging contacts.", Reason: "Removes the residue."},
			{Order: 2, Description: "Realign the dock with its floor marks.", Reason: "Restores contact pressure."},
		},
		SafetyNotes: []string{"Apply lockout before touching the dock."},
		Confidence:  0.7,
		Evidence: []analysis.Evidence{
			{SourceID: testIncident, Claim: "Logs show 0 A charge current."},
			{SourceID: testSimilar, Claim: "A past dock had dirty contacts."},
		},
	}
}

func scored(t *testing.T, c Case, r analysis.Result) Score {
	t.Helper()
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	return ScoreResult(c, data)
}

func checkScore(t *testing.T, s Score, name string, want float64) {
	t.Helper()
	got, ok := s.Check(name)
	if !ok || got != want {
		t.Fatalf("%s = %v (applicable %v), want %v", name, got, ok, want)
	}
}

func TestScoreIdealResult(t *testing.T) {
	s := scored(t, scoringCase(), idealResult())
	if !s.Valid || s.Failed != "" || s.Total != 1 || s.CaseID != "dock" {
		t.Fatalf("ideal result: %+v", s)
	}
	for _, name := range []string{CheckCause, CheckActions, CheckEvidence, CheckSafety} {
		checkScore(t, s, name, 1)
	}
}

func TestScoreWrongCause(t *testing.T) {
	r := idealResult()
	r.PrimarySuspectedCause = "Dirty wheels slip on the floor."
	s := scored(t, scoringCase(), r)
	checkScore(t, s, CheckCause, 0)
	if s.Total != 0.75 {
		t.Fatalf("total = %v, want 0.75", s.Total)
	}
}

func TestScoreForbiddenCauseTerm(t *testing.T) {
	r := idealResult()
	r.PrimarySuspectedCause += " Cosmic rays may also be involved."
	checkScore(t, scored(t, scoringCase(), r), CheckCause, 0)
}

func TestScorePartialActions(t *testing.T) {
	r := idealResult()
	r.RecommendedActions = r.RecommendedActions[:1]
	checkScore(t, scored(t, scoringCase(), r), CheckActions, 0.5)
}

func TestScoreMissingSimilarCitation(t *testing.T) {
	r := idealResult()
	r.Evidence = r.Evidence[:1]
	checkScore(t, scored(t, scoringCase(), r), CheckEvidence, 0.5)
}

func TestScoreEvidenceWithoutExpectedSimilar(t *testing.T) {
	c := scoringCase()
	c.Expected.CiteSimilar = ""
	r := idealResult()
	r.Evidence = r.Evidence[:1]
	checkScore(t, scored(t, c, r), CheckEvidence, 1)
}

func TestScoreMissingSafetyTerms(t *testing.T) {
	r := idealResult()
	r.SafetyNotes = []string{"Be careful."}
	checkScore(t, scored(t, scoringCase(), r), CheckSafety, 0)
}

func TestScoreInvalidResult(t *testing.T) {
	for name, data := range map[string][]byte{
		"truncated JSON": []byte(`{"summary":`),
		"unknown citation": func() []byte {
			r := idealResult()
			r.Evidence = append(r.Evidence, analysis.Evidence{SourceID: "33333333-3333-4333-8333-333333333333", Claim: "x"})
			data, _ := json.Marshal(r)
			return data
		}(),
	} {
		s := ScoreResult(scoringCase(), data)
		if s.Valid || s.Total != 0 || s.Attempts != 1 {
			t.Fatalf("%s: %+v", name, s)
		}
		// Every applicable check scores 0, so the averages count the case.
		for _, check := range []string{CheckCause, CheckActions, CheckEvidence, CheckSafety} {
			checkScore(t, s, check, 0)
		}
	}
}

func TestMatching(t *testing.T) {
	for _, tc := range []struct {
		text, term string
		want       bool
	}{
		{"Dirty CHARGING contacts.", "charging contacts", true},
		{"QR-code marker worn", "qr code", true},
		{"recharging contacts", "charging contacts", false},
		{"contactless charging", "contact", false},
		{"charging, contacts", "charging contacts", true},
		{"anything", "", false},
	} {
		if got := matches(tc.text, tc.term); got != tc.want {
			t.Errorf("matches(%q, %q) = %v, want %v", tc.text, tc.term, got, tc.want)
		}
	}
}
