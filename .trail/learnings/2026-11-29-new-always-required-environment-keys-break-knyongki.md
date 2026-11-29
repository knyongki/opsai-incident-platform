---
title: "New always-required environment keys break existing setups, so the evaluation analyzer choice stays a terminal setting"
author: Knyongki
date: 2026-11-29
branch: main
cost: { minutes: 23, tokens: 153823 }
id: l-938aa332
scope: repo
status: active
src: agent
touches:
  - docs/Tasks.md
  - AGENTS.md
  - internal/analyzer/provider/provider.go
  - cmd/worker/main.go
  - internal/evaluation/dataset_test.go
  - internal/evaluation/score_test.go
  - internal/evaluation/run_test.go
  - internal/config/evaluation_test.go
  - cmd/evaluate/main_test.go
  - internal/config/evaluation.go
---

## Decided
- The evaluation command's analyzer choice (EVAL_ANALYZER) is set per run in the terminal and is not listed in .env.example. The shared .env loader requires every .env.example key outside the WORKER_ and JOB_ prefixes to be present in private .env, so adding a new key there makes start-local.ps1 and check-local.ps1 fail for every existing setup until people edit their .env. Keeping it out of .env also means a billed evaluation never starts from a saved file.
- Evaluation scores safety with required term groups, not "safety notes are non-empty": result validation already demands at least one safety note, so a non-empty check would score 1 for every valid result.

## Tried and ruled out
- Adding EVAL_ANALYZER=fake to .env.example (the original plan): breaks the loader's "Missing KEY in .env" check for existing .env files.

## Watch out
- Any new optional setting needs either a WORKER_ or JOB_ prefix, or a change to the loader's exemption, before it goes into .env.example.

In the code: scripts/local-environment.ps1 (Read-LocalEnvironment, the WORKER_|JOB_ exemption), internal/config/evaluation.go (LoadEvaluation), internal/evaluation/score.go (CheckSafety), docs/Local-Automation-Setup.md#evaluate-an-analyzer.
