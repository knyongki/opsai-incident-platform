---
title: "Describe equipment in general terms like robot or conveyor, never a specific product category such as AMR"
author: Knyongki
date: 2026-11-15
branch: main
cost: { minutes: 74, tokens: 200867 }
id: l-53aecd7b
scope: repo
status: active
src: agent
touches:
  - ".env.example"
  - AGENTS.md
  - docs/Local-Automation-Setup.md
  - docs/Tasks.md
  - docs/Worker-and-Analysis.md
  - README.md
  - api/postman/OpsAI API/.resources/definition.yaml
  - api/postman/OpsAI API/Incidents - Manual/Get Created Incident.request.yaml
  - api/postman/OpsAI API/Incidents - Worker Result/Poll Worker Result.request.yaml
  - cmd/worker/main.go
---

## Decided
- The project owner does not want docs to name a specific product category such as AMR. Use general terms: robot, conveyor, PLC-connected machine, other equipment. Example devices are named like Robot-07 with type robot; the suggested device types are robot, conveyor, plc, and other.
- The API still accepts any non-blank device type, so this is wording, not behavior.

## Watch out
- AMR still appears outside the docs: the shared AI prompt (changing it requires a new prompt version and pinned hash), Postman device requests (changing them needs a cloud sync), and Go test fixtures. Remove those only on an explicit request.

In the code: README.md, docs/API-Reference.md, docs/OpsAI-Project-Blueprint.md (wording updated); internal/analyzer/prompt/prompt.go System prompt (still says AMRs, version incident-analysis-v1).
