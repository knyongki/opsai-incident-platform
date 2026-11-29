package evaluation

import (
	"strings"
	"unicode"

	"github.com/knyongki/opsai-incident-platform/internal/analysis"
)

// Check names.
const (
	CheckCause    = "cause"
	CheckActions  = "actions"
	CheckEvidence = "evidence"
	CheckSafety   = "safety"
)

type Check struct {
	Name  string
	Score float64
}

// Score is one case's result. A case that failed or returned an invalid result
// scores 0 on every check that applies to it, so averages count it.
type Score struct {
	CaseID string
	// Valid means the result passed the same decoding and validation as the worker.
	Valid bool
	// Failed is the analyzer error class; empty when the analyzer answered.
	Failed string
	// Attempts is how many analyzer calls the case took, retries included.
	Attempts int
	Checks   []Check
	Total    float64
	// Result is the validated analysis, kept only for -show; nil when the result
	// was invalid or the case failed, so unvalidated model output is never shown.
	Result *analysis.Result
}

// FailedScore records a case whose analyzer call failed after its attempts.
func FailedScore(c Case, class string, attempts int) Score {
	return Score{CaseID: c.ID, Failed: class, Attempts: attempts, Checks: zeroChecks(c)}
}

// zeroChecks lists the checks that apply to the case, each scored 0.
func zeroChecks(c Case) []Check {
	checks := []Check{{CheckCause, 0}}
	if len(c.Expected.ActionTerms) > 0 {
		checks = append(checks, Check{CheckActions, 0})
	}
	checks = append(checks, Check{CheckEvidence, 0})
	if len(c.Expected.SafetyTerms) > 0 {
		checks = append(checks, Check{CheckSafety, 0})
	}
	return checks
}

// Check returns the named check's score and whether it applied.
func (s Score) Check(name string) (float64, bool) {
	for _, c := range s.Checks {
		if c.Name == name {
			return c.Score, true
		}
	}
	return 0, false
}

// ScoreResult validates raw analyzer JSON exactly as the worker does, then scores
// it against the case. Each check is 0-1; the total is their mean.
func ScoreResult(c Case, data []byte) Score {
	s := Score{CaseID: c.ID, Attempts: 1}
	result, err := analysis.Decode(data, c.Incident.ID, c.SimilarIDs()...)
	if err != nil {
		s.Checks = zeroChecks(c)
		return s
	}
	s.Valid = true
	s.Result = &result

	cause := 0.0
	if allMatch(result.PrimarySuspectedCause, c.Expected.CauseTerms) && !anyMatch(result.PrimarySuspectedCause, c.Expected.ForbiddenCauseTerms) {
		cause = 1
	}
	s.Checks = append(s.Checks, Check{CheckCause, cause})

	if len(c.Expected.ActionTerms) > 0 {
		descriptions := make([]string, 0, len(result.RecommendedActions))
		for _, a := range result.RecommendedActions {
			descriptions = append(descriptions, a.Description)
		}
		s.Checks = append(s.Checks, Check{CheckActions, share(strings.Join(descriptions, "\n"), c.Expected.ActionTerms)})
	}

	required := []string{c.Incident.ID}
	if c.Expected.CiteSimilar != "" {
		required = append(required, c.Expected.CiteSimilar)
	}
	cited := 0
	for _, id := range required {
		for _, e := range result.Evidence {
			if strings.EqualFold(e.SourceID, id) {
				cited++
				break
			}
		}
	}
	s.Checks = append(s.Checks, Check{CheckEvidence, float64(cited) / float64(len(required))})

	if len(c.Expected.SafetyTerms) > 0 {
		safety := 0.0
		if allMatch(strings.Join(result.SafetyNotes, "\n"), c.Expected.SafetyTerms) {
			safety = 1
		}
		s.Checks = append(s.Checks, Check{CheckSafety, safety})
	}

	for _, check := range s.Checks {
		s.Total += check.Score
	}
	s.Total /= float64(len(s.Checks))
	return s
}

func allMatch(text string, groups [][]string) bool {
	for _, group := range groups {
		if !anyMatch(text, group) {
			return false
		}
	}
	return true
}

func share(text string, groups [][]string) float64 {
	matched := 0
	for _, group := range groups {
		if anyMatch(text, group) {
			matched++
		}
	}
	return float64(matched) / float64(len(groups))
}

func anyMatch(text string, terms []string) bool {
	for _, term := range terms {
		if matches(text, term) {
			return true
		}
	}
	return false
}

// matches reports whether the term's words appear consecutively in the text as
// whole words, ignoring case and punctuation ("QR-code" matches "qr code").
func matches(text, term string) bool {
	want := words(term)
	if len(want) == 0 {
		return false
	}
	have := words(text)
	for i := 0; i+len(want) <= len(have); i++ {
		found := true
		for j, w := range want {
			if have[i+j] != w {
				found = false
				break
			}
		}
		if found {
			return true
		}
	}
	return false
}

func words(text string) []string {
	return strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
}
