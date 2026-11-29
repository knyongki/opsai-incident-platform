package config

import (
	"errors"
	"os"
	"time"

	"github.com/knyongki/opsai-incident-platform/internal/worker"
)

// EvaluationConfig configures cmd/evaluate, which calls an analyzer directly and
// never connects to a database.
type EvaluationConfig struct {
	Analyzer string
	Fake     worker.FakeAnalyzer
	AI       AIConfig
	// Timeout bounds each case's analyzer call, like the worker's attempt timeout.
	Timeout time.Duration
	// Attempts and RetryDelay retry transient failures as the worker's defaults do,
	// so one rate limit does not change a run's score.
	Attempts   int
	RetryDelay time.Duration
}

// LoadEvaluation requires an explicit EVAL_ANALYZER, separate from WORKER_ANALYZER,
// so configuring a billed worker never makes an evaluation run billed by accident.
// Real analyzers reuse the worker's WORKER_AI_* keys.
func LoadEvaluation() (EvaluationConfig, error) {
	policy := worker.DefaultPolicy()
	cfg := EvaluationConfig{Analyzer: os.Getenv("EVAL_ANALYZER"), Attempts: policy.MaxAttempts, RetryDelay: policy.RetryBase}
	switch cfg.Analyzer {
	case AnalyzerFake:
		cfg.Fake = worker.FakeAnalyzer{Outcome: "success"}
		cfg.Timeout = policy.AttemptTimeout
		return cfg, nil
	case AnalyzerClaude, AnalyzerOpenAI:
		cfg.Timeout = realAttemptTimeout
		return cfg, loadAI(&cfg.AI, cfg.Analyzer)
	}
	return cfg, errors.New("EVAL_ANALYZER must explicitly be fake, claude, or openai")
}
