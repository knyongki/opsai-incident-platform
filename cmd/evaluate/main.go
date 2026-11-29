// Command evaluate scores one analyzer against the synthetic evaluation dataset.
// It calls the analyzer directly and never connects to a database.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/knyongki/opsai-incident-platform/internal/analyzer/provider"
	"github.com/knyongki/opsai-incident-platform/internal/config"
	"github.com/knyongki/opsai-incident-platform/internal/evaluation"
	"github.com/knyongki/opsai-incident-platform/internal/worker"
)

func main() {
	caseIDs := flag.String("case", "", "run only these cases, comma-separated (a cheap live check)")
	show := flag.Bool("show", false, "also print each validated result (cause, actions, safety notes, evidence)")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Stdout, os.Stderr, *caseIDs, *show); err != nil {
		fmt.Fprintln(os.Stderr, "evaluate:", err)
		os.Exit(1)
	}
}

// providerChecker is implemented by real analyzers, which verify their key and
// model without generating anything.
type providerChecker interface {
	Check(context.Context) error
}

// run writes the report to out and operator warnings to warn. show adds the
// validated results, the only model text the command prints.
func run(ctx context.Context, out, warn io.Writer, caseIDs string, show bool) error {
	cfg, err := config.LoadEvaluation()
	if err != nil {
		return err
	}
	all, err := evaluation.Load()
	if err != nil {
		return err
	}
	cases, err := evaluation.Select(all, caseIDs)
	if err != nil {
		return err
	}
	analyzer, err := provider.New(cfg.Analyzer, cfg.Fake, cfg.AI)
	if err != nil {
		return err
	}
	if c, ok := analyzer.(providerChecker); ok {
		// A rejected key must fail before any billed call.
		checkCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		err := c.Check(checkCtx)
		cancel()
		if err != nil {
			return checkFailure(cfg.Analyzer, err)
		}
		fmt.Fprintf(warn, "%s analyzer: sending %d synthetic incidents to the provider (model %s, effort %s, up to %d attempts each); each call is billed\n",
			cfg.Analyzer, len(cases), cfg.AI.Model, cfg.AI.Effort, cfg.Attempts)
	}
	err = evaluate(ctx, out, analyzer, cases, evaluation.Options{Timeout: cfg.Timeout, Attempts: cfg.Attempts, RetryDelay: cfg.RetryDelay}, show)
	if errors.Is(err, worker.ErrProviderConfig) {
		return checkFailure(cfg.Analyzer, err)
	}
	return err
}

// evaluate runs the cases and writes the report. A run that stops early still
// writes the cases it scored, which may already be billed.
func evaluate(ctx context.Context, out io.Writer, a worker.Analyzer, cases []evaluation.Case, opts evaluation.Options, show bool) error {
	report, err := evaluation.Run(ctx, a, cases, opts)
	if err != nil && len(report.Scores) == 0 {
		return err
	}
	writeErr := report.Write(out)
	if writeErr == nil && show {
		writeErr = report.WriteResults(out)
	}
	if writeErr != nil {
		return errors.Join(err, writeErr)
	}
	return err
}

func checkFailure(analyzer string, err error) error {
	if errors.Is(err, worker.ErrProviderConfig) {
		return errors.New(analyzer + " provider rejected the configuration; verify WORKER_AI_API_KEY, WORKER_AI_MODEL, and the account")
	}
	if errors.Is(err, context.Canceled) {
		return err
	}
	return errors.New(analyzer + " provider is unreachable or unavailable; check the network and try again")
}
