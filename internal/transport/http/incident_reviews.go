package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"unicode/utf8"

	"github.com/knyongki/opsai-incident-platform/internal/incident"
)

const maxReviewBody = 64 * 1024

// reviewRoutes registers the only incident update endpoints: an append-only review
// of the stored analysis and the one-time resolution.
func reviewRoutes(rt router, svc IncidentService, serve func(int, func(context.Context, http.ResponseWriter, *http.Request) (any, error)) http.HandlerFunc) {
	rt.route("/api/v1/incidents/{id}/review", "POST", map[string]http.HandlerFunc{
		http.MethodPost: serve(http.StatusCreated, func(ctx context.Context, w http.ResponseWriter, r *http.Request) (any, error) {
			id := r.PathValue("id")
			if !incident.ValidID(id) {
				return nil, incident.ErrInvalid
			}
			in, err := decodeReview(w, r)
			if err != nil {
				return nil, err
			}
			return svc.Review(ctx, id, in)
		}),
	})
	rt.route("/api/v1/incidents/{id}/resolve", "POST", map[string]http.HandlerFunc{
		http.MethodPost: serve(http.StatusCreated, func(ctx context.Context, w http.ResponseWriter, r *http.Request) (any, error) {
			id := r.PathValue("id")
			if !incident.ValidID(id) {
				return nil, incident.ErrInvalid
			}
			in, err := decodeResolution(w, r)
			if err != nil {
				return nil, err
			}
			return svc.Resolve(ctx, id, in)
		}),
	})
}

// decodeObject is the shared body reader for incident POST requests: one bounded
// JSON object in valid UTF-8, with no trailing JSON and no duplicate keys. Keys are
// compared after unescaping, so "\u0064ecision" duplicates "decision".
func decodeObject(w http.ResponseWriter, r *http.Request, limit int64) (map[string]json.RawMessage, error) {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil || !utf8.Valid(data) {
		return nil, incident.ErrInvalid
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, incident.ErrInvalid
	}
	fields := map[string]json.RawMessage{}
	for dec.More() {
		tok, err := dec.Token()
		key, ok := tok.(string)
		if err != nil || !ok {
			return nil, incident.ErrInvalid
		}
		if _, dup := fields[key]; dup {
			return nil, incident.ErrInvalid
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return nil, incident.ErrInvalid
		}
		fields[key] = value
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') {
		return nil, incident.ErrInvalid
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, incident.ErrInvalid
	}
	return fields, nil
}

func requiredString(value json.RawMessage, dest *string) error {
	if bytes.Equal(bytes.TrimSpace(value), []byte("null")) || json.Unmarshal(value, dest) != nil {
		return incident.ErrInvalid
	}
	return nil
}

func optionalString(value json.RawMessage, dest **string) error {
	if json.Unmarshal(value, dest) != nil {
		return incident.ErrInvalid
	}
	return nil
}

func decodeReview(w http.ResponseWriter, r *http.Request) (incident.ReviewInput, error) {
	var in incident.ReviewInput
	fields, err := decodeObject(w, r, maxReviewBody)
	if err != nil {
		return in, err
	}
	for key, value := range fields {
		switch key {
		case "decision":
			err = requiredString(value, &in.Decision)
		case "notes":
			err = optionalString(value, &in.Notes)
		case "reviewed_by":
			err = requiredString(value, &in.ReviewedBy)
		default:
			err = incident.ErrInvalid
		}
		if err != nil {
			return in, err
		}
	}
	return in, incident.ValidateReview(in)
}

func decodeResolution(w http.ResponseWriter, r *http.Request) (incident.ResolutionInput, error) {
	var in incident.ResolutionInput
	fields, err := decodeObject(w, r, maxReviewBody)
	if err != nil {
		return in, err
	}
	for key, value := range fields {
		switch key {
		case "root_cause":
			err = requiredString(value, &in.RootCause)
		case "corrective_action":
			err = requiredString(value, &in.CorrectiveAction)
		case "preventive_action":
			err = optionalString(value, &in.PreventiveAction)
		case "resolved_by":
			err = requiredString(value, &in.ResolvedBy)
		default:
			err = incident.ErrInvalid
		}
		if err != nil {
			return in, err
		}
	}
	return in, incident.ValidateResolution(in)
}
