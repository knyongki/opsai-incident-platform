---
title: Find the latest review with an indexed LIMIT 1 subquery inside a plain LEFT JOIN
author: Knyongki
date: 2026-11-15
branch: main
cost: { minutes: 6, tokens: 21185 }
id: l-bddbb1b5
scope: repo
status: active
replaces: l-8a31af21
src: agent
touches:
  - db/queries/incidents.sql
  - internal/platform/database/dbgen/incidents.sql.go
---

## Decided
- Incident detail picks the latest review with LEFT JOIN analysis_reviews r ON r.id = (SELECT ar.id ... WHERE ar.incident_id = i.id ORDER BY ar.created_at DESC, ar.id DESC LIMIT 1). It does one index-only lookup on analysis_reviews_latest_idx and stays flat as history grows (measured about 0.07-0.14 ms from 5 to 10,000 reviews), while the join stays a plain LEFT JOIN, so sqlc generates nullable column types.

## Tried and ruled out
- LEFT JOIN LATERAL (... LIMIT 1): fast, but sqlc types its NOT NULL columns as non-null Go strings, so reading an incident without reviews fails when scanning NULL.
- LEFT JOIN with NOT EXISTS (no newer review): correct, but PostgreSQL scanned the review table once per review; measured 28-82 ms at 1,000 reviews and about 3 s at 10,000 on one incident.

## Watch out
- After changing GetIncident, check the generated GetIncidentRow: every review and resolution column must stay a pgtype (nullable) type. Measure with EXPLAIN ANALYZE in a rolled-back transaction before claiming a query uses the index.

In the code: db/queries/incidents.sql (GetIncident), internal/platform/database/dbgen/incidents.sql.go (GetIncidentRow), migration 00007 (analysis_reviews_latest_idx).
