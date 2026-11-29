package evaluation

import (
	"context"
	"errors"
	"fmt"
	"io"
	"text/tabwriter"
	"time"

	"github.com/knyongki/opsai-incident-platform/internal/analysis"
	"github.com/knyongki/opsai-incident-platform/internal/worker"
)

// Report holds the scores of one run. It deliberately keeps no model text.
type Report struct {
	// Provenance comes from the first answered case: which analyzer, model, and
	// prompt version produced the scores.
	Provenance analysis.Provenance
	Usage      worker.Usage
	Scores     []Score
	// Planned is the number of cases the run started with; fewer Scores mean the
	// run stopped early.
	Planned int
}

// Options bound each case: Timeout per analyzer call, and up to Attempts calls
// when a call fails transiently or times out, RetryDelay apart (doubling).
type Options struct {
	Timeout    time.Duration
	Attempts   int
	RetryDelay time.Duration
}

// Run analyzes the cases one after another. A transient failure or timeout is
// retried, like the worker does; a case that still fails is marked failed and the
// run continues. A rejected provider configuration or a cancelled context stops
// the run, because every further call would fail the same way; the report then
// holds the cases already scored, so paid-for results are not lost.
func Run(ctx context.Context, a worker.Analyzer, cases []Case, opts Options) (Report, error) {
	report := Report{Planned: len(cases)}
	attempts := max(opts.Attempts, 1)
	for _, c := range cases {
		var (
			out worker.Output
			err error
			n   int
		)
		for n = 1; n <= attempts; n++ {
			if n > 1 {
				if waitErr := wait(ctx, opts.RetryDelay<<(n-2)); waitErr != nil {
					return report, waitErr
				}
			}
			if ctxErr := ctx.Err(); ctxErr != nil {
				return report, ctxErr
			}
			out, err = analyze(ctx, a, c, n, opts.Timeout)
			report.Usage.InputTokens += out.Usage.InputTokens
			report.Usage.OutputTokens += out.Usage.OutputTokens
			if ctx.Err() != nil && err != nil {
				return report, ctx.Err()
			}
			if !retryable(err) {
				break
			}
		}
		n = min(n, attempts)
		if errors.Is(err, worker.ErrProviderConfig) {
			return report, err
		}
		if err != nil {
			report.Scores = append(report.Scores, FailedScore(c, failureClass(err), n))
		} else {
			if report.Provenance.Source == "" {
				report.Provenance = out.Provenance
			}
			s := ScoreResult(c, out.JSON)
			s.Attempts = n
			report.Scores = append(report.Scores, s)
		}
		// An answer that arrived just before cancellation is kept; the run stops here.
		if ctxErr := ctx.Err(); ctxErr != nil {
			return report, ctxErr
		}
	}
	return report, nil
}

func analyze(ctx context.Context, a worker.Analyzer, c Case, attempt int, timeout time.Duration) (worker.Output, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	in := c.Input()
	in.Attempt = attempt
	return a.Analyze(ctx, in)
}

func retryable(err error) bool {
	return errors.Is(err, worker.ErrTransient) || errors.Is(err, context.DeadlineExceeded)
}

func wait(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func failureClass(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, worker.ErrTransient):
		return "transient"
	case errors.Is(err, worker.ErrRefused):
		return "refused"
	case errors.Is(err, worker.ErrInvalidOutput):
		return "invalid_output"
	case errors.Is(err, worker.ErrPermanent):
		return "permanent"
	}
	return "error"
}

// Mean is the average total over every case; failed and invalid cases count as 0.
func (r Report) Mean() float64 {
	if len(r.Scores) == 0 {
		return 0
	}
	sum := 0.0
	for _, s := range r.Scores {
		sum += s.Total
	}
	return sum / float64(len(r.Scores))
}

// Retries counts the extra analyzer calls the run made after transient failures.
func (r Report) Retries() int {
	n := 0
	for _, s := range r.Scores {
		n += max(s.Attempts-1, 0)
	}
	return n
}

// CheckMean averages one check over the cases where it applies; failed and
// invalid cases count as 0, as in Mean.
func (r Report) CheckMean(name string) (float64, int) {
	sum, n := 0.0, 0
	for _, s := range r.Scores {
		if v, ok := s.Check(name); ok {
			sum += v
			n++
		}
	}
	if n == 0 {
		return 0, 0
	}
	return sum / float64(n), n
}

// Invalid counts answered cases whose result failed validation.
func (r Report) Invalid() int {
	n := 0
	for _, s := range r.Scores {
		if s.Failed == "" && !s.Valid {
			n++
		}
	}
	return n
}

// Failed counts cases where the analyzer returned an error.
func (r Report) Failed() int {
	n := 0
	for _, s := range r.Scores {
		if s.Failed != "" {
			n++
		}
	}
	return n
}

var reportChecks = []string{CheckCause, CheckActions, CheckEvidence, CheckSafety}

// Write prints a table of scores and the run's provenance and token usage.
func (r Report) Write(w io.Writer) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "case\tcause\tactions\tevidence\tsafety\ttotal\tstatus")
	for _, s := range r.Scores {
		fmt.Fprint(tw, s.CaseID)
		for _, name := range reportChecks {
			if v, ok := s.Check(name); ok {
				fmt.Fprintf(tw, "\t%.2f", v)
			} else {
				fmt.Fprint(tw, "\t-")
			}
		}
		status := "ok"
		switch {
		case s.Failed != "":
			status = "failed: " + s.Failed
		case !s.Valid:
			status = "invalid result"
		}
		fmt.Fprintf(tw, "\t%.2f\t%s\n", s.Total, status)
	}
	fmt.Fprint(tw, "mean")
	for _, name := range reportChecks {
		if v, n := r.CheckMean(name); n > 0 {
			fmt.Fprintf(tw, "\t%.2f", v)
		} else {
			fmt.Fprint(tw, "\t-")
		}
	}
	fmt.Fprintf(tw, "\t%.2f\t%d invalid, %d failed\n", r.Mean(), r.Invalid(), r.Failed())
	if err := tw.Flush(); err != nil {
		return err
	}
	p := r.Provenance
	_, err := fmt.Fprintf(w, "\nsource %s, model %s, prompt %s; %d of %d cases, %d retries; tokens: %d input, %d output\n",
		orNone(p.Source), orNone(p.ModelName), orNone(p.PromptVersion), len(r.Scores), max(r.Planned, len(r.Scores)),
		r.Retries(), r.Usage.InputTokens, r.Usage.OutputTokens)
	return err
}

// WriteResults prints what the analyzer answered for each case: the validated
// cause, actions, safety notes, and cited IDs. Invalid output is never printed.
func (r Report) WriteResults(w io.Writer) error {
	for _, s := range r.Scores {
		fmt.Fprintf(w, "\n== %s\n", s.CaseID)
		switch {
		case s.Failed != "":
			fmt.Fprintf(w, "failed: %s\n", s.Failed)
			continue
		case s.Result == nil:
			fmt.Fprintln(w, "invalid result (not shown)")
			continue
		}
		res := s.Result
		fmt.Fprintf(w, "cause: %s\n", res.PrimarySuspectedCause)
		for _, a := range res.RecommendedActions {
			fmt.Fprintf(w, "action %d: %s\n", a.Order, a.Description)
		}
		for _, note := range res.SafetyNotes {
			fmt.Fprintf(w, "safety: %s\n", note)
		}
		for _, e := range res.Evidence {
			fmt.Fprintf(w, "evidence %s: %s\n", e.SourceID, e.Claim)
		}
	}
	_, err := fmt.Fprintln(w)
	return err
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}
