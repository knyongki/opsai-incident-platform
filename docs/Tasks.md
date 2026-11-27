# OpsAI tasks

Use this file for current status and active tasks. The
[project blueprint](OpsAI-Project-Blueprint.md) keeps the general milestone roadmap;
the [README](../README.md) describes the product, and the [API reference](API-Reference.md),
[worker and analysis guide](Worker-and-Analysis.md), and [setup guide](Local-Automation-Setup.md)
describe implemented behavior and operating instructions.

## Status overview

| Milestone | Status | Outcome or next step |
| --- | --- | --- |
| 1 - Go API foundation | Finished | Configuration, logging, health/readiness, graceful shutdown, and unit tests |
| 2A - PostgreSQL foundation | Finished | Compose, connection pooling, database readiness, Goose migrations, and sqlc |
| 2B - Device management | Finished | Device CRUD, validation, HTTP tests, and repository integration tests |
| 3A - Incident creation and durable jobs | Finished | Reviewed, verified, and committed as b9c4e4d |
| 3B - Incident list/detail | Finished | Read APIs implemented and reviewed; unit, integration, Postman, and live pagination checks passed |
| 4A - Durable worker foundation | Finished | Fake worker, leases, recovery/retries, and validation passed; user accepted; committed as e2e9d1c |
| 4B - Structured analysis results | Finished | Result contract, migration 00004, atomic worker persistence, detail `analysis` field, and Postman worker-result checks; accepted 2026-11-14 |
| H1 - HTTP hardening and test automation | Finished | ServeMux routing with the unchanged JSON contract, `X-Request-ID`, access logs, panic recovery, and `check-local.ps1 -Integration`; accepted 2026-11-14 |
| L1 - Main-database fake worker and incident lifecycle | Finished | Explicit `WORKER_DATABASE_TARGET=main` and incident status transitions (`analyzing`, `analyzed`, `analysis_failed`) in the job transactions; no migration; accepted 2026-11-14 |
| 4C - Real AI analyzers (Claude, OpenAI) | Finished | Shared versioned prompt, Claude and OpenAI adapters (official SDKs), provenance with migrations 00005 and 00006, worker release on provider-config errors, review fixes, and Postman cloud sync; verified with stand-in servers, free bad-key checks for both providers, and a live OpenAI run (gpt-5.4-mini: 3 synthetic incidents analyzed, Postman Worker Result 21/21, no incident text in logs); Claude not run live; accepted 2026-11-15 |
| 5A - Review and resolution | Finished | Review (append-only history) and resolve endpoints, migrations 00007 and 00008 (job status `cancelled`: resolving stops analysis), detail `review` and `resolution`, two code review rounds fixed (review race, claim safeguard, duplicate JSON keys, indexed latest review), and Postman Review and Resolution folder; accepted 2026-11-15 |
| 5B - Similar-incident retrieval | In review | Implemented test-first with migrations 00009 and 00010 (approved 2026-11-27), code review fixes applied; all checks passed; see [the 5B section](#5b---similar-incident-retrieval-in-review) |

The full incident and AI workflows remain on the blueprint. Results come from the
fake, Claude, or OpenAI analyzer, labeled with `source`, `model_name`, and
`prompt_version`; engineers review analyses and record resolutions, and each
analysis receives similar resolved incidents as context. Reanalysis, result
history, embeddings or document retrieval, and AI tools need a new plan and an
explicit request.
Lasting contracts and commands are in the [API reference](API-Reference.md)
(including [incident analysis](API-Reference.md#analysis)), the
[worker and analysis guide](Worker-and-Analysis.md) (including the
[analysis contract](Worker-and-Analysis.md#analysis-result-contract) and
[storage](Worker-and-Analysis.md#storage)), and the
[worker setup guide](Local-Automation-Setup.md#isolated-fake-worker).

## 5B - Similar-incident retrieval (In review)

The user approved implementation and migration 00009 on 2026-11-27. Goal (blueprint
§13 and Milestone 5): the worker gives the analyzer past resolved incidents that
resemble the new one, and analysis evidence may cite only incidents that were
actually retrieved. This enables steps 6 and 8 of the MVP acceptance scenario.
The lasting contract is in the worker guide
([similar resolved incidents](Worker-and-Analysis.md#similar-resolved-incidents),
[storage](Worker-and-Analysis.md#storage)) and the
[API reference](API-Reference.md#analysis).

Decisions (2026-11-27):

- A past incident is eligible when its status is `resolved` and it has an
  `incident_resolutions` row. The engineer's resolution is the verified record; no
  accepted review is required.
- The retrieved incident IDs are stored with the analysis, so incident detail can
  check stored evidence against the same set.
- Prompt v2 also replaces "AMRs" with general equipment terms.

### Design

- **Retrieval:** a new sqlc query `ListSimilarResolvedIncidents` in `db/queries/jobs.sql`,
  using only PostgreSQL (no embeddings, no new dependencies). Candidates are eligible
  incidents other than the current one that share the same `alarm_code` or at least
  two English lexemes of title and description (one was too loose; see the review
  fixes below). Order: same alarm code, then same
  device type, then more shared lexemes, newest resolution, and id. The limit is a
  fixed 3 (`analysis.MaxSimilarIncidents`, not an environment key). The query
  returns id, title, alarm code, device type, root cause, corrective action,
  preventive action, and resolution time; it does not return raw logs.
  *Changed during implementation:* the plan named `plainto_tsquery` and `ts_rank`.
  `plainto_tsquery` ANDs every word of the new incident, which is far too strict, and
  building an OR query from incident text would need escaping, where one unparsable
  word would fail that incident's analysis on every attempt. Comparing lexeme arrays
  (`tsvector_to_array(...) && ...`) cannot fail on any input. It is indexed only since
  the review fixes: two `UNION` branches, each with its own partial index.
- **Migration 00009:** adds `incident_analyses.similar_incident_ids UUID[] NOT NULL
  DEFAULT '{}'` (at most 3) and a GIN expression index on the title and description
  lexeme array, partial on `status = 'resolved'`. Down drops both. Existing analyses
  keep an empty array and today's validation rules.
- **Worker input:** `worker.AnalysisInput` gains `Similar []SimilarIncident`, loaded in
  `JobRepository.LoadAnalysisInput` within the same database timeout. Since the review
  fixes, the retrieval statement repeats the claim check itself.
  A retrieval failure stays `ErrRepository`, so it uses the existing retryable
  `ANALYSIS_INPUT_UNAVAILABLE` path.
- **Validation:** `analysis.Decode` and `analysis.Validate` take the allowed related IDs.
  Every evidence `source_id` must be the incident itself or one of those IDs.
  `Worker.Step` passes the retrieved IDs, `FinishWithResult` validates again and stores
  them, and incident detail validates against the stored column.
- **Prompt v2:** `Version = "incident-analysis-v2"`. The record gains
  `similar_resolved_incidents` inside the same untrusted `<incident_data>` block. The
  rules say these are past verified resolutions: they may inform suspected causes and
  actions but are never observations of the current incident, and evidence may cite
  only the incident or those IDs. Equipment is described as robots, conveyors, and
  PLC-connected machines. The output schema is unchanged; `TestVersionPinned` gets the
  new hash.
- **Fake analyzer:** when similar incidents exist, it adds one evidence item that cites
  the first one, so the free path demonstrates retrieval end to end.
- **API (additive):** incident detail returns `analysis.similar_incident_ids` (an empty
  array for older analyses). The API reference, the worker and analysis guide, and the
  README roadmap are updated.

### Tests to write first

Each test must fail for the expected reason before the implementation:

1. `internal/analysis`: evidence citing an allowed related ID passes; evidence citing an
   unknown UUID, or citing a related ID when none were retrieved, fails.
2. `internal/analyzer/prompt`: the user message includes the similar incidents (and `[]`
   when there are none); the pinned v2 hash; `System` no longer contains "AMR".
3. `internal/worker`: `Step` passes the retrieved IDs to decoding and persistence; a
   result citing an unretrieved ID fails with `ANALYSIS_INVALID_OUTPUT`; the fake
   analyzer cites the first similar incident.
4. Tagged integration tests in `internal/platform/database`: eligibility (only resolved
   incidents with a resolution; excludes the incident itself and unresolved incidents),
   alarm-code priority, and the limit of 3; `FinishWithResult` stores the IDs; detail
   reads reject evidence outside the stored IDs; migration 00009 applies to existing rows.
5. `internal/transport/http`: incident detail JSON includes `similar_incident_ids`.
6. Local Postman Worker Result flow: resolve incident A, create a similar incident B, and
   assert that B's analysis cites A and lists it in `similar_incident_ids`. It runs with
   the fake worker on the isolated worker database through a second API process.

### Acceptance evidence (2026-11-27)

- Tests 1-5 were written first and failed to compile against the missing API
  (`Validate`/`Decode` related IDs, `MaxSimilarIncidents`, `worker.SimilarIncident`,
  `AnalysisInput.Similar`, the new `FinishWithResult` argument,
  `Analysis.SimilarIncidentIDs`, `GetIncidentRow.AnalysisSimilarIncidentIds`). Test 6
  (new Postman folder **Incidents - Similar Retrieval**, plus `similar_incident_ids` in
  the existing Worker Result and Manual detail assertions) was written before the
  implementation.
- Existing tests updated for the intended contract change: the pinned prompt hash
  (v2), the exact analysis field count in the HTTP detail test (7 to 8), and the
  worker integration test that expected exactly one fake evidence item (resolved
  incidents left in the shared test database now legitimately match its fixture).
- `gofmt`, `go mod tidy` (no change), `go vet ./...` with and without the
  `integration` tag, `go test ./...`, and `docker compose config --quiet` passed.
- `check-local.ps1 -Integration` passed: PostgreSQL healthy, migrations through 00009
  on the main database, normal-database integration tests, collection lint, and
  Postman System 9/9.
- The worker test database was migrated through 00009, and the full manual job and
  worker suite passed, including `TestSimilarIncidentRetrievalIntegration`,
  `TestSimilarIncidentsWithoutMatchesIntegration`, and
  `TestSimilarIncidentsMigrationIntegration` (PASS, none skipped).
- Live fake run on the isolated worker database (temporary API on port 18081): Postman
  **Incidents - Worker Result** and **Incidents - Similar Retrieval** 25/25 assertions;
  the new incident retrieved the resolved one first and the fake analysis cited it.
  The API and worker logs contained no connection strings, keys, or incident text.
- Not run: a live Claude or OpenAI analysis with prompt v2 (billed; needs a go-ahead).
- Postman cloud: the OpsAI API collection was updated to match the repo through MCP
  (2 folders added, 5 items updated, description and variables); no other workspace
  item was touched.

### Code review fixes (2026-11-27)

A `/code-review` of 5B found five issues; the user approved fixing them, including
migration 00010. Tests were written first and failed for the expected reason:

1. **Retrieval was not indexed.** The `OR` across alarm code and words forced a full
   scan of incidents. Fix: two `UNION` candidate branches, the words compared through a
   scalar subquery so they reach the GIN index condition, and migration
   `00010_index_resolved_alarm_codes.sql` (partial alarm-code index on resolved
   incidents). Test `TestSimilarIncidentQueryUsesIndexesIntegration` (EXPLAIN with
   sequential and plain index scans disabled) failed until both partial indexes were used.
   A first version that only rejected "Seq Scan" passed against the old query, because
   a full primary-key scan hid the problem; it was tightened before the fix.
2. **One shared word was enough.** Fix: at least two shared lexemes without an
   alarm-code match (`minSharedWords`). Test
   `TestSimilarIncidentsNeedTwoSharedWordsIntegration` failed by retrieving the
   one-word incident.
3. **Retrieval ignored the claim.** Fix: the query's target joins the job with its
   claim token, running status, and unexpired lease, and returns a marker row for an
   owned job without matches; no rows means `ErrOwnership`. Test
   `TestSimilarIncidentQueryRequiresClaimIntegration` failed to compile against the
   old parameters.
4. **A bad retrieved-ID list was blamed on the analyzer.** Fix:
   `analysis.ValidateRelated`, checked in `FinishWithResult` after ownership, returns
   `ErrRepository`. Tests `TestValidateRelated` (failed to compile) and
   `TestFinishWithResultRejectsBadSimilarIDsAsRepositoryErrorIntegration` (got
   `ErrInvalid`) came first.
5. **A loosened worker test.** The fake-worker integration test gets unique fixture
   text and again asserts exactly one evidence item and empty `similar_incident_ids`.

Evidence: `gofmt`, `go mod tidy` (no change), `go vet` with and without the
`integration` tag, and `go test ./...` passed; the worker test database was migrated
through 00010 and the full job and worker suite passed; `check-local.ps1 -Integration`
passed (main database migrated through 00010, collection lint clean, Postman System
9/9); the live fake run passed Postman Worker Result and Similar Retrieval 24/24.
Not changed (reviewed and left as is): rolling back 00009 is already documented as
breaking reads of cited analyses, and alarm codes stay exact and case-sensitive like
the list filter.

### Out of scope

Embeddings and vector search, document RAG, AI tools, reanalysis, a configurable
retrieval limit, the evaluation dataset (5C), and live Claude or OpenAI runs without a
go-ahead for each run.

## How to maintain this file

- **Planned:** a candidate task; listing it does not authorize implementation.
- **In progress:** authorized implementation is underway.
- **In review:** implementation and required checks are complete; review remains.
- **Finished:** required work and review are complete.
- Keep detailed checklists and acceptance evidence only for active/planned work.
- When a milestone is finished, remove its detailed task section and retain its
  status and short outcome in the overview. Preserve lasting contracts in README
  or the relevant guide first.
- Keep this single task file instead of separate milestone/progress documents.
- Follow [AGENTS.md](../AGENTS.md). Do not commit without an explicit request,
  push, or start later features merely because they appear here.
