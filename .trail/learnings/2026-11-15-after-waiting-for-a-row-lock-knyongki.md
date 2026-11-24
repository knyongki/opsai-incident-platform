---
title: "After waiting for a row lock, read related rows in a new statement, not through a join in the locking query"
author: Knyongki
date: 2026-11-15
branch: main
cost: { minutes: 1, tokens: 1460 }
id: l-b49114c9
scope: repo
status: active
src: agent
touches:
  - db/queries/incidents.sql
---

## Decided
- Review and resolve lock the incident with a query that reads only the incidents row, then read the analysis ID and whether a resolution exists in separate statements. A statement that starts after the lock is granted sees everything committed meanwhile.

## Tried and ruled out
- SELECT ... FROM incidents LEFT JOIN incident_analyses ... FOR UPDATE OF incidents. In READ COMMITTED, when the query waits for the lock, PostgreSQL re-checks only the locked incident row and keeps the joined rows from its original snapshot. A review that waited while the worker committed an analysis saw "no analysis" and returned a false 409.

## Watch out
- Any new "lock, then decide" query must not decide from joined, unlocked tables. Lock the job row before the incident, the order the worker and resolve use, to avoid deadlocks.

In the code: the LockIncidentForChange, GetIncidentAnalysisID, and IncidentHasResolution queries in db/queries/incidents.sql, and changeIncident in internal/platform/database/incident_reviews.go.
