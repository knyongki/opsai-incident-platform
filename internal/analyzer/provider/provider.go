// Package provider is the only place that knows the analyzers; adding a provider
// means one case here and one adapter package.
package provider

import (
	"errors"

	"github.com/knyongki/opsai-incident-platform/internal/analyzer/claude"
	"github.com/knyongki/opsai-incident-platform/internal/analyzer/openai"
	"github.com/knyongki/opsai-incident-platform/internal/config"
	"github.com/knyongki/opsai-incident-platform/internal/worker"
)

// New builds the chosen analyzer. Configuration loading has already rejected
// unknown names and missing keys.
func New(analyzer string, fake worker.FakeAnalyzer, ai config.AIConfig) (worker.Analyzer, error) {
	switch analyzer {
	case config.AnalyzerFake:
		return fake, nil
	case config.AnalyzerClaude:
		return claude.New(claude.Config{APIKey: ai.APIKey, Model: ai.Model, Effort: ai.Effort})
	case config.AnalyzerOpenAI:
		return openai.New(openai.Config{APIKey: ai.APIKey, Model: ai.Model, Effort: ai.Effort})
	}
	return nil, errors.New("analyzer has no adapter")
}
