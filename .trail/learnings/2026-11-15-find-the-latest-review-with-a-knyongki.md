---
title: "Find the latest review with a plain LEFT JOIN, not a LATERAL subquery, because sqlc types LATERAL columns as non-null"
author: Knyongki
date: 2026-11-15
branch: main
cost: { minutes: 46, tokens: 246881 }
id: l-8a31af21
scope: repo
status: active
src: agent
touches:
  - internal/incident/review_test.go
  - internal/incident/review.go
  - internal/platform/database/reviews_migration_integration_test.go
  - internal/platform/database/incident_reviews.go
  - internal/transport/http/incident_reviews_test.go
  - internal/transport/http/incident_reviews.go
  - db/migrations/00007_add_reviews_and_resolutions.sql
  - internal/platform/database/incident_reviews_integration_test.go
  - db/migrations/00008_add_cancelled_job_status.sql
  - db/queries/incidents.sql
---

## Decided
- The incident detail query picks the latest review with a plain LEFT JOIN plus a NOT EXISTS check for a newer review. Each check is an index probe and review histories per incident are small.

## Tried and ruled out
- A LEFT JOIN LATERAL (... ORDER BY created_at DESC, id DESC LIMIT 1) subquery. sqlc generates non-null Go types (string) for its NOT NULL columns, so reading an incident with no review would fail when scanning NULL into a string. Plain LEFT JOIN columns are generated as nullable pgtype values.

## Watch out
- After changing GetIncident, check the generated GetIncidentRow: every review and resolution column must be a pgtype (nullable) type.

In the code: db/queries/incidents.sql (GetIncident), internal/platform/database/dbgen/incidents.sql.go (GetIncidentRow), internal/platform/database/incident_reads.go (incidentReview).
