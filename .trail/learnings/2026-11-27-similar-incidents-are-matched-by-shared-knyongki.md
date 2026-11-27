---
title: "Similar incidents are matched by shared word stems and alarm code, not a text-search query"
author: Knyongki
date: 2026-11-27
branch: main
cost: { minutes: 39, tokens: 320464 }
id: l-d58e4ea4
scope: repo
status: active
src: agent
touches:
  - docs/Tasks.md
  - internal/analysis/result_test.go
  - internal/analyzer/prompt/prompt_test.go
  - internal/worker/worker_test.go
  - internal/transport/http/incident_reads_test.go
  - internal/platform/database/incident_reads_test.go
  - internal/platform/database/similar_integration_test.go
  - api/postman/OpsAI API/Incidents - Worker Result/Poll Worker Result.request.yaml
  - api/postman/OpsAI API/Incidents - Manual/Get Created Incident.request.yaml
  - api/postman/OpsAI API/.resources/definition.yaml
---

## Decided
- Similar-incident retrieval matches on the same alarm code or at least one shared English word stem (lexeme) in title and description, and ranks by same alarm code, same device type, number of shared stems, then newest resolution. It compares lexeme arrays directly instead of building a text-search query.
- Only resolved incidents that have an engineer-recorded resolution are eligible; an accepted AI review is not required.
- Each analysis stores the IDs it was given, and evidence may cite only those IDs and the incident itself, checked when saving and again on every detail read.

## Tried and ruled out
- plainto_tsquery of the new incident's text: it ANDs every word, so almost nothing matches.
- Building an OR tsquery from incident text: it needs escaping, and one word that fails to parse would make that incident's analysis fail on every retry.

## Watch out
- The candidate word expression in the query must stay identical to the partial GIN index expression, or the index is not used.
- Tests that count fake evidence items depend on the shared worker test database: leftover resolved incidents legitimately match synthetic fixtures, so the fake then cites one more item.

In the code: db/queries/jobs.sql ListSimilarResolvedIncidents; db/migrations/00009_add_similar_incidents.sql (similar_incident_ids, incidents_resolved_search_idx); internal/analysis/result.go Validate related IDs and MaxSimilarIncidents = 3; internal/platform/database/jobs.go LoadAnalysisInput and FinishWithResult.
