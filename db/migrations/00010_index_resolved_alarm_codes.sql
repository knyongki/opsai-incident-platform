-- +goose Up
-- Alarm-code lookup for similar-incident retrieval. Together with
-- incidents_resolved_search_idx it lets each candidate branch of
-- ListSimilarResolvedIncidents use an index instead of scanning every incident.
CREATE INDEX incidents_resolved_alarm_idx ON incidents (alarm_code)
    WHERE status = 'resolved' AND alarm_code IS NOT NULL;

-- +goose Down
DROP INDEX incidents_resolved_alarm_idx;
