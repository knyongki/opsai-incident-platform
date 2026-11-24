-- +goose Up
-- Engineer reviews are append-only history: several per analysis, the latest wins.
-- Reviewer and resolver names are unverified free text until authentication exists.
CREATE TABLE analysis_reviews (
    id UUID PRIMARY KEY,
    analysis_id UUID NOT NULL REFERENCES incident_analyses(id) ON DELETE RESTRICT,
    incident_id UUID NOT NULL REFERENCES incidents(id) ON DELETE RESTRICT,
    decision TEXT NOT NULL CHECK (decision IN ('accepted', 'rejected')),
    notes TEXT CHECK (decision <> 'rejected' OR btrim(coalesce(notes, '')) <> ''),
    reviewed_by TEXT NOT NULL CHECK (btrim(reviewed_by) <> ''),
    created_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp()
);
CREATE INDEX analysis_reviews_latest_idx ON analysis_reviews (incident_id, created_at DESC, id DESC);

-- One verified resolution per incident.
CREATE TABLE incident_resolutions (
    id UUID PRIMARY KEY,
    incident_id UUID NOT NULL UNIQUE REFERENCES incidents(id) ON DELETE RESTRICT,
    root_cause TEXT NOT NULL CHECK (btrim(root_cause) <> ''),
    corrective_action TEXT NOT NULL CHECK (btrim(corrective_action) <> ''),
    preventive_action TEXT,
    resolved_by TEXT NOT NULL CHECK (btrim(resolved_by) <> ''),
    created_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp()
);

-- +goose Down
DROP TABLE incident_resolutions;
DROP TABLE analysis_reviews;
