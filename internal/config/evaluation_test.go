package config

import (
	"testing"
	"time"
)

func evaluationEnv(t *testing.T, analyzer string) {
	t.Helper()
	for _, key := range []string{"WORKER_AI_API_KEY", "WORKER_AI_MODEL", "WORKER_AI_EFFORT",
		"DATABASE_URL", "WORKER_DATABASE_URL", "WORKER_ANALYZER"} {
		t.Setenv(key, "")
	}
	t.Setenv("EVAL_ANALYZER", analyzer)
}

func TestLoadEvaluationFakeNeedsNoDatabase(t *testing.T) {
	evaluationEnv(t, "fake")
	cfg, err := LoadEvaluation()
	if err != nil {
		t.Fatalf("LoadEvaluation: %v", err)
	}
	// Retries match the worker's defaults: three attempts, starting 2s apart.
	if cfg.Analyzer != AnalyzerFake || cfg.Fake.Outcome != "success" || cfg.Fake.Delay != 0 || cfg.Timeout <= 0 ||
		cfg.Attempts != 3 || cfg.RetryDelay != 2*time.Second {
		t.Fatalf("config: %+v", cfg)
	}
}

func TestLoadEvaluationRequiresExplicitAnalyzer(t *testing.T) {
	for _, analyzer := range []string{"", "Fake", "gemini"} {
		evaluationEnv(t, analyzer)
		// WORKER_ANALYZER never stands in for the evaluation choice.
		t.Setenv("WORKER_ANALYZER", "fake")
		if _, err := LoadEvaluation(); err == nil {
			t.Fatalf("EVAL_ANALYZER %q accepted", analyzer)
		}
	}
}

func TestLoadEvaluationRealAnalyzers(t *testing.T) {
	for _, analyzer := range []string{"claude", "openai"} {
		evaluationEnv(t, analyzer)
		if _, err := LoadEvaluation(); err == nil {
			t.Fatalf("%s accepted without a key", analyzer)
		}
		t.Setenv("WORKER_AI_API_KEY", "test-key-not-real")
		t.Setenv("WORKER_AI_MODEL", "example-model")
		cfg, err := LoadEvaluation()
		if err != nil {
			t.Fatalf("%s: %v", analyzer, err)
		}
		if cfg.AI.APIKey != "test-key-not-real" || cfg.AI.Model != "example-model" || cfg.AI.Effort != "high" ||
			cfg.Timeout != 120*time.Second {
			t.Fatalf("%s config: model %q effort %q timeout %v", analyzer, cfg.AI.Model, cfg.AI.Effort, cfg.Timeout)
		}
	}
}
