-- +goose Up
-- The similar resolved incidents an analysis received as context. Its evidence may
-- cite only these and the incident itself; older analyses keep an empty list.
ALTER TABLE incident_analyses
    ADD COLUMN similar_incident_ids UUID[] NOT NULL DEFAULT '{}'
        CHECK (cardinality(similar_incident_ids) <= 3);

-- Word (English lexeme) lookup for similar-incident retrieval. The expression must
-- match ListSimilarResolvedIncidents exactly for the planner to use this index.
CREATE INDEX incidents_resolved_search_idx ON incidents
    USING GIN (tsvector_to_array(to_tsvector('english', title || ' ' || description)))
    WHERE status = 'resolved';

-- +goose Down
DROP INDEX incidents_resolved_search_idx;
ALTER TABLE incident_analyses DROP COLUMN similar_incident_ids;
