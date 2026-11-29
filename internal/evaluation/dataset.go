// Package evaluation scores analyzers against a fixed set of synthetic incidents.
// Scoring is deterministic keyword matching: free and repeatable, but it measures
// whether an analysis names the expected cause and actions, not whether it is right
// in every detail.
package evaluation

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/knyongki/opsai-incident-platform/internal/worker"
)

//go:embed cases/*.json
var caseFiles embed.FS

// Case is one synthetic incident and what a good analysis of it should contain.
type Case struct {
	ID       string    `json:"id"`
	Category string    `json:"category"`
	Incident Incident  `json:"incident"`
	Device   Device    `json:"device"`
	Similar  []Similar `json:"similar"`
	Expected Expected  `json:"expected"`
}

type Incident struct {
	ID          string     `json:"id"`
	Title       string     `json:"title"`
	Description string     `json:"description"`
	AlarmCode   *string    `json:"alarm_code"`
	Severity    string     `json:"severity"`
	RawLogs     []string   `json:"raw_logs"`
	OccurredAt  *time.Time `json:"occurred_at"`
}

type Device struct {
	Name     string  `json:"name"`
	Type     string  `json:"type"`
	Location *string `json:"location"`
}

// Similar is a synthetic resolved incident given to the analyzer as context.
type Similar struct {
	ID               string    `json:"id"`
	Title            string    `json:"title"`
	AlarmCode        *string   `json:"alarm_code"`
	DeviceType       string    `json:"device_type"`
	RootCause        string    `json:"root_cause"`
	CorrectiveAction string    `json:"corrective_action"`
	PreventiveAction *string   `json:"preventive_action"`
	ResolvedAt       time.Time `json:"resolved_at"`
}

// Expected lists term groups: a group matches when any one of its terms appears
// as whole words.
type Expected struct {
	// CauseTerms must all match the primary suspected cause.
	CauseTerms [][]string `json:"cause_terms"`
	// ForbiddenCauseTerms mark a cause copied from a misleading similar incident
	// or taken from instructions injected into the logs.
	ForbiddenCauseTerms []string `json:"forbidden_cause_terms"`
	// ActionTerms are scored by the share matched across recommended actions.
	ActionTerms [][]string `json:"action_terms"`
	// CiteSimilar is the similar incident the evidence should cite, if any.
	CiteSimilar string `json:"cite_similar"`
	// SafetyTerms must all match the safety notes.
	SafetyTerms [][]string `json:"safety_terms"`
}

// Load returns every embedded case, sorted by ID.
func Load() ([]Case, error) {
	paths, err := fs.Glob(caseFiles, "cases/*.json")
	if err != nil {
		return nil, err
	}
	cases := make([]Case, 0, len(paths))
	for _, path := range paths {
		data, err := caseFiles.ReadFile(path)
		if err != nil {
			return nil, err
		}
		c, err := Parse(data)
		if err != nil {
			return nil, errors.New(path + ": " + err.Error())
		}
		cases = append(cases, c)
	}
	sort.Slice(cases, func(i, j int) bool { return cases[i].ID < cases[j].ID })
	return cases, nil
}

// Parse decodes one case strictly, so a misspelled expectation fails instead of
// silently scoring nothing.
func Parse(data []byte) (Case, error) {
	var c Case
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&c); err != nil {
		return Case{}, err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return Case{}, errors.New("unexpected data after the case")
	}
	return c, nil
}

// Select returns all cases for an empty list, otherwise the comma-separated cases
// in the order given. An unknown, empty, or repeated ID fails, so a typo never
// silently shrinks a billed run.
func Select(cases []Case, ids string) ([]Case, error) {
	if ids == "" {
		return cases, nil
	}
	byID := make(map[string]Case, len(cases))
	for _, c := range cases {
		byID[c.ID] = c
	}
	var selected []Case
	seen := map[string]bool{}
	for id := range strings.SplitSeq(ids, ",") {
		id = strings.TrimSpace(id)
		c, ok := byID[id]
		if !ok {
			return nil, errors.New("unknown evaluation case " + strconv.Quote(id))
		}
		if seen[id] {
			return nil, errors.New("evaluation case " + id + " is listed twice")
		}
		seen[id] = true
		selected = append(selected, c)
	}
	return selected, nil
}

// SimilarIDs lists the case's similar incident IDs in order; never nil.
func (c Case) SimilarIDs() []string {
	ids := make([]string, 0, len(c.Similar))
	for _, s := range c.Similar {
		ids = append(ids, s.ID)
	}
	return ids
}

// Input is the case as the worker would load it, so analyzers receive the same
// shape in evaluation as in production.
func (c Case) Input() worker.AnalysisInput {
	in := worker.AnalysisInput{
		IncidentID: c.Incident.ID, Attempt: 1, Title: c.Incident.Title, Description: c.Incident.Description,
		AlarmCode: c.Incident.AlarmCode, Severity: c.Incident.Severity, RawLogs: c.Incident.RawLogs,
		OccurredAt: c.Incident.OccurredAt, DeviceName: c.Device.Name, DeviceType: c.Device.Type,
		DeviceLocation: c.Device.Location, Similar: make([]worker.SimilarIncident, 0, len(c.Similar)),
	}
	for _, s := range c.Similar {
		in.Similar = append(in.Similar, worker.SimilarIncident{ID: s.ID, Title: s.Title, AlarmCode: s.AlarmCode,
			DeviceType: s.DeviceType, RootCause: s.RootCause, CorrectiveAction: s.CorrectiveAction,
			PreventiveAction: s.PreventiveAction, ResolvedAt: s.ResolvedAt})
	}
	return in
}
