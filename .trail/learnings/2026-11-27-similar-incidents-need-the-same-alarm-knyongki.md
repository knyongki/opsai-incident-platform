---
title: "Similar incidents need the same alarm code or two shared word stems, found through two indexed branches"
author: Knyongki
date: 2026-11-27
branch: main
cost: { minutes: 10, tokens: 89796 }
id: l-381dbb42
scope: repo
status: active
replaces: l-d58e4ea4
src: agent
touches:
  - ".postman/resources.yaml"
  - internal/analysis/result_test.go
  - internal/platform/database/similar_integration_test.go
  - internal/platform/database/jobs_integration_test.go
  - internal/analysis/result.go
  - db/migrations/00010_index_resolved_alarm_codes.sql
  - db/queries/jobs.sql
  - internal/platform/database/jobs.go
  - internal/platform/database/similar_claim_integration_test.go
  - docs/Worker-and-Analysis.md
---

## Decided
- Similar-incident retrieval matches on the same alarm code, or at least two shared English word stems (lexemes) in title and description. One shared stem matched almost everything ("failure", "robot").
- Ranking: same alarm code, same device type, more shared stems, newest resolution; at most 3. Only resolved incidents with an engineer-recorded resolution are eligible.
- Lexeme arrays are compared directly instead of building a text-search query, so no incident text can make retrieval fail.
- The retrieval statement repeats the claim check (job, token, running, unexpired lease); an owned job without matches returns one marker row with null columns, and zero rows means the claim was lost.
- A bad retrieved-ID list in FinishWithResult is a repository error, never ANALYSIS_INVALID_OUTPUT.

## Tried and ruled out
- plainto_tsquery of the new incident's text: it ANDs every word, so almost nothing matches.
- Building an OR tsquery from incident text: needs escaping; one unparsable word fails that incident's analysis on every retry.
- One query with `alarm_code = ... OR words && ...`: PostgreSQL cannot use the two indexes together and scans every incident.
- Joining the target CTE in the words branch: the planner turns it into a join filter over a full scan; a scalar subquery `(SELECT words FROM target)` reaches the GIN index condition.

## Watch out
- An EXPLAIN test that only rejects "Seq Scan" passes even when retrieval reads every row through the primary key. Disable plain index scans too and require each partial index by name.
- The candidate word expression must stay identical to the partial GIN index expression.
- Tests that count fake evidence items need fixture text unique to the test; the shared worker test database keeps resolved incidents from earlier runs.

In the code: db/queries/jobs.sql ListSimilarResolvedIncidents; migrations 00009 (similar_incident_ids, incidents_resolved_search_idx) and 00010 (incidents_resolved_alarm_idx); internal/platform/database/jobs.go minSharedWords, LoadAnalysisInput, FinishWithResult; internal/analysis/result.go ValidateRelated, MaxSimilarIncidents = 3.
