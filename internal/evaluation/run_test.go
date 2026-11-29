package evaluation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/knyongki/opsai-incident-platform/internal/analysis"
	"github.com/knyongki/opsai-incident-platform/internal/worker"
)

// The fake analyzer diagnoses nothing, so it scores low by design; these pinned
// scores prove the pipeline runs end to end without a provider.
func TestRunFakeAnalyzerOverDataset(t *testing.T) {
	cases, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	report, err := Run(context.Background(), worker.FakeAnalyzer{Outcome: "success"}, cases, Options{Timeout: time.Second, Attempts: 1})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(report.Scores) != len(cases) || report.Provenance.Source != analysis.SourceFake || report.Usage != (worker.Usage{}) {
		t.Fatalf("report: %d scores, provenance %+v, usage %+v", len(report.Scores), report.Provenance, report.Usage)
	}
	for i, s := range report.Scores {
		c := cases[i]
		if s.CaseID != c.ID || !s.Valid || s.Failed != "" {
			t.Fatalf("%s: %+v", c.ID, s)
		}
		checkScore(t, s, CheckCause, 0)
		checkScore(t, s, CheckActions, 0)
		checkScore(t, s, CheckSafety, 0)
		// The fake cites the incident and the first similar incident, if any.
		wantEvidence := 1.0
		if c.Expected.CiteSimilar != "" && !strings.EqualFold(c.Expected.CiteSimilar, c.Similar[0].ID) {
			wantEvidence = 0.5
		}
		checkScore(t, s, CheckEvidence, wantEvidence)
	}
	if report.Invalid() != 0 || report.Failed() != 0 {
		t.Fatalf("invalid %d, failed %d", report.Invalid(), report.Failed())
	}
}

type stubAnalyzer struct {
	errs map[string]error
	// cancelAt cancels the run's context during that call (1-based), after answering it.
	cancelAt int
	cancel   context.CancelFunc
	calls    int
}

func (s *stubAnalyzer) Analyze(ctx context.Context, in worker.AnalysisInput) (worker.Output, error) {
	s.calls++
	if s.cancelAt == s.calls {
		defer s.cancel()
	}
	if err := s.errs[in.IncidentID]; err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			<-ctx.Done()
			return worker.Output{}, ctx.Err()
		}
		return worker.Output{}, err
	}
	return worker.FakeAnalyzer{Outcome: "success"}.Analyze(ctx, in)
}

func threeCases() []Case {
	cases := []Case{scoringCase(), scoringCase(), scoringCase()}
	for i, id := range []string{"a", "b", "c"} {
		cases[i].ID = id
		cases[i].Incident.ID = strings.Repeat(string(rune('a'+i)), 8) + "-1111-4111-8111-111111111111"
	}
	return cases
}

func TestRunRecordsAnalyzerErrorsAndContinues(t *testing.T) {
	cases := threeCases()
	stub := &stubAnalyzer{errs: map[string]error{
		cases[0].Incident.ID: worker.ErrTransient,
		cases[1].Incident.ID: context.DeadlineExceeded,
	}}
	report, err := Run(context.Background(), stub, cases, Options{Timeout: 20 * time.Millisecond, Attempts: 2})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	// Transient failures and timeouts are retried once each; the success is not.
	if stub.calls != 5 || report.Failed() != 2 {
		t.Fatalf("calls %d, failed %d", stub.calls, report.Failed())
	}
	if report.Scores[0].Failed != "transient" || report.Scores[1].Failed != "timeout" || report.Scores[2].Failed != "" {
		t.Fatalf("failure classes: %q %q %q", report.Scores[0].Failed, report.Scores[1].Failed, report.Scores[2].Failed)
	}
	failed := report.Scores[0]
	if failed.Total != 0 || failed.Valid || failed.Attempts != 2 {
		t.Fatalf("a failed case must score 0 after its attempts: %+v", failed)
	}
	for _, name := range []string{CheckCause, CheckActions, CheckEvidence, CheckSafety} {
		checkScore(t, failed, name, 0)
	}
}

func TestRunRetriesTransientFailures(t *testing.T) {
	once := worker.FakeAnalyzer{Outcome: "transient-once"}
	report, err := Run(context.Background(), once, threeCases(), Options{Timeout: time.Second, Attempts: 2})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if report.Failed() != 0 || report.Retries() != 3 {
		t.Fatalf("failed %d, retries %d", report.Failed(), report.Retries())
	}
	for _, s := range report.Scores {
		if !s.Valid || s.Attempts != 2 {
			t.Fatalf("%+v", s)
		}
	}
	report, err = Run(context.Background(), once, threeCases(), Options{Timeout: time.Second, Attempts: 1})
	if err != nil || report.Failed() != 3 || report.Retries() != 0 {
		t.Fatalf("without retries: err %v, failed %d, retries %d", err, report.Failed(), report.Retries())
	}
}

func TestRunDoesNotRetryPermanentFailures(t *testing.T) {
	cases := threeCases()
	errs := map[string]error{}
	for _, c := range cases {
		errs[c.Incident.ID] = worker.ErrPermanent
	}
	stub := &stubAnalyzer{errs: errs}
	if _, err := Run(context.Background(), stub, cases, Options{Timeout: time.Second, Attempts: 3}); err != nil {
		t.Fatal(err)
	}
	if stub.calls != 3 {
		t.Fatalf("calls %d, want one per case", stub.calls)
	}
}

// Cancellation during the retry delay stops the run without another call.
func TestRunCancelsDuringRetryDelay(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	stub := &stubAnalyzer{errs: map[string]error{}, cancelAt: 1, cancel: cancel}
	for _, c := range threeCases() {
		stub.errs[c.Incident.ID] = worker.ErrTransient
	}
	_, err := Run(ctx, stub, threeCases(), Options{Timeout: time.Second, Attempts: 3, RetryDelay: time.Hour})
	if !errors.Is(err, context.Canceled) || stub.calls != 1 {
		t.Fatalf("err %v, calls %d", err, stub.calls)
	}
}

// A rejected key would fail every case and may still be billed, so it stops the
// run, keeping the cases already scored.
func TestRunStopsOnProviderConfigError(t *testing.T) {
	cases := threeCases()
	stub := &stubAnalyzer{errs: map[string]error{cases[1].Incident.ID: worker.ErrProviderConfig}}
	report, err := Run(context.Background(), stub, cases, Options{Timeout: time.Second, Attempts: 3})
	if !errors.Is(err, worker.ErrProviderConfig) {
		t.Fatalf("Run returned %v", err)
	}
	if stub.calls != 2 || len(report.Scores) != 1 || report.Planned != 3 {
		t.Fatalf("calls %d, scores %d, planned %d", stub.calls, len(report.Scores), report.Planned)
	}
}

func TestRunKeepsPartialReportOnCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	stub := &stubAnalyzer{cancelAt: 1, cancel: cancel}
	report, err := Run(ctx, stub, threeCases(), Options{Timeout: time.Second, Attempts: 1})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Run returned %v", err)
	}
	if stub.calls != 1 || len(report.Scores) != 1 || report.Planned != 3 || !report.Scores[0].Valid {
		t.Fatalf("calls %d, report %+v", stub.calls, report)
	}
}

func TestRunStopsOnCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	stub := &stubAnalyzer{}
	if _, err := Run(ctx, stub, threeCases(), Options{Timeout: time.Second, Attempts: 1}); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run returned %v", err)
	}
	if stub.calls != 0 {
		t.Fatalf("calls %d after cancellation", stub.calls)
	}
}

// Per-check means count failed and invalid cases as 0, like the total mean, so a
// less reliable analyzer cannot look better on any column.
func TestCheckMeanCountsFailedCasesAsZero(t *testing.T) {
	c := scoringCase()
	report := Report{Scores: []Score{ScoreResult(c, mustJSON(t, idealResult())), FailedScore(c, "transient", 1),
		ScoreResult(c, []byte(`{"summary":`))}}
	for _, name := range []string{CheckCause, CheckActions, CheckEvidence, CheckSafety} {
		mean, n := report.CheckMean(name)
		if n != 3 || mean != 1.0/3 {
			t.Fatalf("%s mean %v over %d cases, want 1/3 over 3", name, mean, n)
		}
	}
	if report.Mean() != 1.0/3 {
		t.Fatalf("total mean %v", report.Mean())
	}
}

func TestReportWrite(t *testing.T) {
	report := Report{
		Provenance: analysis.Provenance{Source: analysis.SourceClaude, ModelName: "claude-opus-5-5", PromptVersion: "incident-analysis-v2"},
		Usage:      worker.Usage{InputTokens: 1200, OutputTokens: 300},
		Scores: []Score{
			ScoreResult(scoringCase(), mustJSON(t, idealResult())),
			FailedScore(scoringCase(), "transient", 3),
		},
		Planned: 3,
	}
	var out bytes.Buffer
	if err := report.Write(&out); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	for _, want := range []string{"dock", "failed: transient", "claude-opus-5-5", "incident-analysis-v2",
		"1200", "300", "mean", "0.50", "2 of 3 cases", "2 retries"} {
		if !strings.Contains(text, want) {
			t.Errorf("report lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "Dirty charging contacts") {
		t.Error("report must not print model text")
	}
}

// WriteResults is the opt-in view of what the model answered, for finding out why
// a case lost points.
func TestReportWriteResults(t *testing.T) {
	report := Report{Scores: []Score{
		ScoreResult(scoringCase(), mustJSON(t, idealResult())),
		ScoreResult(scoringCase(), []byte(`{"summary":"leaked"`)),
		FailedScore(scoringCase(), "transient", 3),
	}}
	var out bytes.Buffer
	if err := report.WriteResults(&out); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	for _, want := range []string{"Dirty charging contacts", "Clean the charging contacts.", "Realign the dock",
		"Apply lockout", testIncident, testSimilar, "invalid result", "failed: transient"} {
		if !strings.Contains(text, want) {
			t.Errorf("results lack %q:\n%s", want, text)
		}
	}
	// Invalid output is not echoed: it failed validation and may hold anything.
	if strings.Contains(text, "leaked") {
		t.Error("invalid result text was printed")
	}
}

func TestScoreKeepsOnlyValidResults(t *testing.T) {
	if s := ScoreResult(scoringCase(), mustJSON(t, idealResult())); s.Result == nil || s.Result.Summary == "" {
		t.Fatal("valid result not kept")
	}
	if s := ScoreResult(scoringCase(), []byte(`{"summary":`)); s.Result != nil {
		t.Fatal("invalid result kept")
	}
}

func mustJSON(t *testing.T, r analysis.Result) []byte {
	t.Helper()
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
