package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/knyongki/opsai-incident-platform/internal/evaluation"
	"github.com/knyongki/opsai-incident-platform/internal/worker"
)

func TestRunRequiresAnalyzer(t *testing.T) {
	t.Setenv("EVAL_ANALYZER", "")
	var out, warn bytes.Buffer
	err := run(context.Background(), &out, &warn, "", false)
	if err == nil || !strings.Contains(err.Error(), "EVAL_ANALYZER") {
		t.Fatalf("run returned %v", err)
	}
	if out.Len() != 0 {
		t.Fatalf("report printed without an analyzer: %s", out.String())
	}
}

func TestRunRejectsUnknownCase(t *testing.T) {
	t.Setenv("EVAL_ANALYZER", "fake")
	var out, warn bytes.Buffer
	if err := run(context.Background(), &out, &warn, "no-such-case", false); err == nil {
		t.Fatal("unknown case accepted")
	}
}

func TestRunFakeReportsEveryCase(t *testing.T) {
	t.Setenv("EVAL_ANALYZER", "fake")
	var out, warn bytes.Buffer
	if err := run(context.Background(), &out, &warn, "", false); err != nil {
		t.Fatalf("run: %v", err)
	}
	cases, err := evaluation.Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		if !strings.Contains(out.String(), c.ID) {
			t.Errorf("report lacks case %s", c.ID)
		}
	}
	if warn.Len() != 0 {
		t.Fatalf("the free analyzer must not print a billing warning: %s", warn.String())
	}
}

// cancellingAnalyzer answers once, then cancels the run, like Ctrl+C after the
// first billed call.
type cancellingAnalyzer struct{ cancel context.CancelFunc }

func (a cancellingAnalyzer) Analyze(ctx context.Context, in worker.AnalysisInput) (worker.Output, error) {
	defer a.cancel()
	return worker.FakeAnalyzer{Outcome: "success"}.Analyze(ctx, in)
}

// A stopped run still prints the cases it already scored (and paid for).
func TestEvaluatePrintsPartialReportWhenStopped(t *testing.T) {
	cases, err := evaluation.Load()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var out bytes.Buffer
	err = evaluate(ctx, &out, cancellingAnalyzer{cancel}, cases[:2], evaluation.Options{Timeout: time.Second, Attempts: 1}, false)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("evaluate returned %v", err)
	}
	if !strings.Contains(out.String(), cases[0].ID) || !strings.Contains(out.String(), "1 of 2 cases") {
		t.Fatalf("partial report missing:\n%s", out.String())
	}
}

func TestRunSingleCase(t *testing.T) {
	t.Setenv("EVAL_ANALYZER", "fake")
	cases, err := evaluation.Load()
	if err != nil {
		t.Fatal(err)
	}
	var out, warn bytes.Buffer
	if err := run(context.Background(), &out, &warn, cases[0].ID, false); err != nil {
		t.Fatalf("run: %v", err)
	}
	if !strings.Contains(out.String(), cases[0].ID) || strings.Contains(out.String(), cases[1].ID) {
		t.Fatalf("single-case report:\n%s", out.String())
	}
}

// -show prints what the analyzer answered; without it the report holds no model text.
func TestRunShowPrintsResults(t *testing.T) {
	t.Setenv("EVAL_ANALYZER", "fake")
	cases, err := evaluation.Load()
	if err != nil {
		t.Fatal(err)
	}
	const fakeCause = "No suspected cause was determined by the fake analyzer."
	ids := cases[0].ID + "," + cases[1].ID
	var out, warn bytes.Buffer
	if err := run(context.Background(), &out, &warn, ids, true); err != nil {
		t.Fatalf("run: %v", err)
	}
	if strings.Count(out.String(), fakeCause) != 2 {
		t.Fatalf("-show output:\n%s", out.String())
	}
	out.Reset()
	if err := run(context.Background(), &out, &warn, ids, false); err != nil {
		t.Fatalf("run: %v", err)
	}
	if strings.Contains(out.String(), fakeCause) {
		t.Fatal("model text printed without -show")
	}
}
